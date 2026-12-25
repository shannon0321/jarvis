package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/inbox/channels"

	"github.com/shannon0321/jarvis/server/internal/channel"
	"github.com/shannon0321/jarvis/server/internal/deeplink"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// The channels: the ways of talking to Persona from a chat app contributed via the channel extension point
// (channels_plugin.go). A message from a channel goes into the conversation the channel talks to, the turn is followed
// and its answer sent back the same way (channels_runs.go); what is asked in a conversation a channel drives goes
// there too. All of that is the assistant's. The hub keeps the plugins' programs, hands the assistant what comes in
// (channels.receive) and posts what it is given (app.call channels.*).
// While the assistant is not connected the hub answers the owner's messages "the assistant can't be reached right now" itself.

// The channels' state: each plugin channel's settings and the conversations its messages went to lately (channels),
// the runs, the asks waiting in text and the messages taken (channels.state). The same keys the hub kept before; only
// the assistant reads and writes them now.
const (
	channelsKey      = "channels"
	channelsStateKey = "channels.state"
)

type channelPrefs struct {
	Target   *channel.Target `json:"target,omitempty"`
	Features map[string]bool `json:"features,omitempty"`
	// Recent are the conversations its messages went to lately (newest first, a few).
	Recent []channel.Conversation `json:"recent,omitempty"`
	// Threads are the conversations of its threads (capabilities.threads), by the thread key its messages carry.
	Threads map[string]*channelThread `json:"threads,omitempty"`
}

const channelRecentKeep = 5

// channelThread is the conversation one of a channel's threads talks to (the thread's first message started it), and
// when a message of the thread last went there.
type channelThread struct {
	MachineID string    `json:"machine_id"`
	SessionID string    `json:"session_id"`
	At        time.Time `json:"at"`
}

// A thread nobody wrote in for channelThreadsKeepFor starts a new conversation; past channelThreadsKeep the oldest go.
const (
	channelThreadsKeep    = 500
	channelThreadsKeepFor = 30 * 24 * time.Hour
)

type channelsState struct {
	Runs channels.RunQueue `json:"runs,omitempty"`
	Asks []*channel.Ask    `json:"asks,omitempty"`
	// Seen are, by channel, the ids of the latest messages taken (the chat apps deliver some again).
	Seen map[string][]string `json:"seen,omitempty"`
}

// channelsBook is the channels' state in memory.
type channelsBook struct {
	mu     sync.Mutex
	domain *channels.Domain
	loaded bool
	prefs  map[string]*channelPrefs
	// st is what the runs wait on (channels_runs.go), loaded apart from prefs.
	st       channelsState
	stLoaded bool
	live     map[string]*chanLive // run id -> its live progress (not persisted)
	// answered: conversation -> when its last run was answered (no "finished" push, no mirror for it)
	answered map[[2]string]time.Time
	// answering: the runs whose answer is going out now (finishChannelRun): a later message is not folded into them
	answering map[string]bool
	// follows: how many runs follow each conversation (session.follow)
	follows map[[2]string]int
	// followRetry: the followed conversations whose session.follow failed -> when a run's watcher asks again
	followRetry map[[2]string]time.Time
	// announced: the cards this process heard of (interaction.announced, or pending when it first connected); one
	// that came while it was not connected is taken when it is back (channelsCatchUp).
	announced map[string]bool
	connected bool
	// ended: the cards that ended lately (interaction.ended), by when: one still being sent to a channel then is closed
	// (or not asked) as soon as it is out.
	ended      map[string]time.Time
	askHistory channels.AskHistory
	// generation changes on unbind so an in-flight message or question cannot restore the old binding's state.
	generation map[string]uint64
	// list is the hub's list of the channels, kept a moment (the runs look at it every second).
	list   []channel.View
	listAt time.Time
	now    func() time.Time // tests
}

func (c *channelsBook) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (s *Service) loadChannelsLocked(ctx context.Context) {
	c := &s.chans
	if c.loaded {
		return
	}
	c.prefs = map[string]*channelPrefs{}
	if st := s.store(); st != nil {
		if _, err := st.Setting(ctx, channelsKey, &c.prefs); err != nil {
			s.logf("channels: load: %v", err)
			return // not marked loaded: the next look tries again
		}
	}
	if c.prefs == nil {
		c.prefs = map[string]*channelPrefs{}
	}
	c.loaded = true
}

// saveChannelsLocked writes the settings, once they were read: saving what is in memory after a failed read would
// write one channel's settings over every other's.
func (s *Service) saveChannelsLocked() {
	st := s.store()
	if st == nil || !s.chans.loaded {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := st.PutSetting(ctx, channelsKey, s.chans.prefs); err != nil {
		s.logf("channels: save: %v", err)
	}
}

// channelPrefLocked is channel id's settings (created on first use; the caller holds s.chans.mu).
func (s *Service) channelPrefLocked(id string) *channelPrefs {
	p := s.chans.prefs[id]
	if p == nil {
		p = &channelPrefs{}
		s.chans.prefs[id] = p
	}
	if p.Features == nil {
		p.Features = map[string]bool{}
		for k, v := range channel.DefaultFeatures {
			p.Features[k] = v
		}
	}
	return p
}

// loadChannelStateLocked reads the runs once (the caller holds s.chans.mu); the runs an older hub kept in the Feishu
// bot's state come over the first time.
//
// The state is decoded into a fresh value, never into c.st: runs and asks started while it could not be read are
// already in c.st, and their watchers read them without the lock. Decoding in place would reuse those pointers and
// write the stored runs' fields over them. They are kept next to what was stored instead.
func (s *Service) loadChannelStateLocked(ctx context.Context) {
	c := &s.chans
	if c.stLoaded {
		return
	}
	var stored channelsState
	if st := s.store(); st != nil {
		if _, err := st.Setting(ctx, channelsStateKey, &stored); err != nil {
			s.logf("channels: load state: %v", err)
			return
		}
	}
	if stored.Seen == nil {
		stored.Seen = map[string][]string{}
	}
	delete(stored.Seen, channel.Feishu)
	stored.Runs = slices.DeleteFunc(stored.Runs, func(r *channel.Run) bool { return r.Channel == channel.Feishu })
	stored.Asks = slices.DeleteFunc(stored.Asks, func(a *channel.Ask) bool { return a.Channel == channel.Feishu })
	var kept int
	stored.Runs, kept = keepLive(stored.Runs, c.st.Runs, func(r *channel.Run) string { return r.ID })
	var asks int
	stored.Asks, asks = keepLive(stored.Asks, c.st.Asks, func(a *channel.Ask) string { return a.ID })
	c.st = stored
	c.stLoaded = true
	if kept+asks > 0 {
		s.saveChannelStateLocked()
		s.logf("channels: %d runs and %d asks started while the state was unreadable kept", kept, asks)
	}
}

// keepLive is stored with the items held in memory added: one with the id of a stored item takes its place (it is
// the one being watched), the others are appended; n is how many came from memory.
func keepLive[T any](stored, live []*T, id func(*T) string) (out []*T, n int) {
	if len(live) == 0 {
		return stored, 0
	}
	at := make(map[string]int, len(stored))
	for i, x := range stored {
		at[id(x)] = i
	}
	for _, x := range live {
		if i, ok := at[id(x)]; ok {
			stored[i] = x
		} else {
			at[id(x)] = len(stored)
			stored = append(stored, x)
		}
		n++
	}
	return stored, n
}

// saveChannelStateLocked writes the runs, asks and seen messages, once they were read (the same as the settings).
func (s *Service) saveChannelStateLocked() error {
	st := s.store()
	if st == nil || !s.chans.stLoaded {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := st.PutSetting(ctx, channelsStateKey, s.chans.st); err != nil {
		s.logf("channels: save state: %v", err)
		return err
	}
	return nil
}

// bindChannelThread notes the conversation only while its accepted binding generation is current.
// Omitting generation is for seeding an existing binding; receive paths always supply their accepted generation.
func (s *Service) bindChannelThread(id, thread, machine, session string, generation ...uint64) bool {
	c := &s.chans
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(generation) > 0 && c.generation[id] != generation[0] {
		return false
	}
	s.loadChannelsLocked(context.Background())
	p := s.channelPrefLocked(id)
	if p.Threads == nil {
		p.Threads = map[string]*channelThread{}
	}
	now := c.clock().UTC()
	p.Threads[thread] = &channelThread{MachineID: machine, SessionID: session, At: now}
	pruneChannelThreads(p.Threads, now)
	s.saveChannelsLocked()
	return true
}

// unbindChannelThread forgets thread's conversation: its next message starts a new one (/new in the thread).
func (s *Service) unbindChannelThread(id, thread string, generation ...uint64) {
	c := &s.chans
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(generation) > 0 && c.generation[id] != generation[0] {
		return
	}
	s.loadChannelsLocked(context.Background())
	p := s.channelPrefLocked(id)
	if _, ok := p.Threads[thread]; !ok {
		return
	}
	delete(p.Threads, thread)
	s.saveChannelsLocked()
}

// channelThreadOf is thread's conversation, nil when it has none (or it went quiet too long ago).
func (s *Service) channelThreadOf(ctx context.Context, id, thread string) *channelThread {
	c := &s.chans
	c.mu.Lock()
	defer c.mu.Unlock()
	s.loadChannelsLocked(ctx)
	t := s.channelPrefLocked(id).Threads[thread]
	if t == nil || c.clock().Sub(t.At) > channelThreadsKeepFor {
		return nil
	}
	cp := *t
	return &cp
}

// pruneChannelThreads drops the threads quiet for longer than channelThreadsKeepFor, then the oldest beyond
// channelThreadsKeep.
func pruneChannelThreads(threads map[string]*channelThread, now time.Time) {
	for key, t := range threads {
		if t == nil || now.Sub(t.At) > channelThreadsKeepFor {
			delete(threads, key)
		}
	}
	if len(threads) <= channelThreadsKeep {
		return
	}
	keys := slices.Collect(maps.Keys(threads))
	slices.SortFunc(keys, func(a, b string) int { return threads[a].At.Compare(threads[b].At) })
	for _, key := range keys[:len(keys)-channelThreadsKeep] {
		delete(threads, key)
	}
}

// noteChannelConversation remembers that channel id's message went to a conversation (the detail's recent list, the
// conversation's source marks).
func (s *Service) noteChannelConversation(id, machine, session string) {
	c := &s.chans
	c.mu.Lock()
	s.loadChannelsLocked(context.Background())
	p := s.channelPrefLocked(id)
	p.Recent = slices.DeleteFunc(p.Recent, func(x channel.Conversation) bool { return x.MachineID == machine && x.SessionID == session })
	p.Recent = append([]channel.Conversation{{MachineID: machine, SessionID: session, At: time.Now().UTC()}}, p.Recent...)
	if len(p.Recent) > channelRecentKeep {
		p.Recent = p.Recent[:channelRecentKeep]
	}
	s.saveChannelsLocked()
	c.mu.Unlock()
}

// channelsReport is what the hub shows of the channels (Snapshot.Channels): the channels each conversation's messages
// came from, the conversations a channel's turn is followed in or was answered in within the hour; nil while the
// state can't be read.
func (s *Service) channelsReport() *ChannelsReport {
	c := &s.chans
	c.mu.Lock()
	defer c.mu.Unlock()
	ctx := context.Background()
	s.loadChannelsLocked(ctx)
	s.loadChannelStateLocked(ctx)
	if !c.loaded || !c.stLoaded {
		return nil
	}
	out := &ChannelsReport{Marks: []ChannelMark{}, Turns: []ChannelTurn{}}
	type mark struct {
		id string
		at time.Time
	}
	marks := map[[2]string][]mark{}
	for id, p := range c.prefs {
		for _, r := range p.Recent {
			k := [2]string{r.MachineID, r.SessionID}
			marks[k] = append(marks[k], mark{id, r.At})
		}
	}
	for k, ms := range marks {
		slices.SortFunc(ms, func(a, b mark) int {
			if n := b.at.Compare(a.at); n != 0 {
				return n
			}
			return compareStrings(a.id, b.id)
		})
		m := ChannelMark{MachineID: k[0], SessionID: k[1]}
		for _, x := range ms {
			m.Channels = append(m.Channels, x.id)
		}
		out.Marks = append(out.Marks, m)
	}
	busy := map[[2]string]bool{}
	for _, r := range c.st.Runs {
		k := [2]string{r.MachineID, r.SessionID}
		if !busy[k] {
			busy[k] = true
			out.Turns = append(out.Turns, ChannelTurn{MachineID: k[0], SessionID: k[1]})
		}
	}
	now := c.clock()
	for k, at := range c.answered {
		if now.Sub(at) > time.Hour {
			delete(c.answered, k)
			continue
		}
		if !busy[k] {
			out.Turns = append(out.Turns, ChannelTurn{MachineID: k[0], SessionID: k[1], Answered: at.UTC()})
		}
	}
	slices.SortFunc(out.Marks, func(a, b ChannelMark) int {
		return compareStrings(a.MachineID+"/"+a.SessionID, b.MachineID+"/"+b.SessionID)
	})
	slices.SortFunc(out.Turns, func(a, b ChannelTurn) int {
		return compareStrings(a.MachineID+"/"+a.SessionID, b.MachineID+"/"+b.SessionID)
	})
	return out
}

func compareStrings(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// channelsChanged reports the snapshot again: the hub shows the channels' marks and turns from it.
func (s *Service) channelsChanged() { go s.publish(context.Background()) }

// channelLoop sweeps every few seconds: turns whose watcher was lost (a restart), every channel's.
func (s *Service) channelLoop(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s.sweepChannelRuns()
	}
}

// botTarget is where a channel message goes: the main conversation, another Persona conversation, or a coding agent.
type botTarget struct {
	Kind      string `json:"kind"` // main | persona | agent
	MachineID string `json:"machine_id,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	TodoID    string `json:"todo_id,omitempty"`
}

const (
	targetMain    = "main"
	targetPersona = "persona"
	targetAgent   = "agent"
)

// resolvedTarget is a target as it is now: the machine and conversation, and what to call it.
type resolvedTarget struct {
	machine     string
	machineName string
	session     proto.Session
	label       string
	secondary   string
	main        bool
	isNew       bool // no conversation yet: the message starts one
}

func sessionDisplayNames(sess proto.Session, preferTab bool) (label, secondary string) {
	if tab := sess.DisplayTabName(preferTab); tab != "" {
		if title := transcript.Title(sess.Title); preferTab && title != tab {
			secondary = clip(oneLine(title), 70)
		}
		return tab, secondary
	}
	return agentLabel(sess), ""
}

func (s *Service) resolveBotTarget(ctx context.Context, t botTarget) (resolvedTarget, error) {
	l := s.botLang(ctx)
	switch t.Kind {
	case targetAgent:
		d, sess, err := s.findAgent(ctx, t.MachineID, t.SessionID)
		if err != nil {
			return resolvedTarget{}, errors.New(i18n.T(l, "assistant-channels.agent_not_found", i18n.Args{"id": short(t.SessionID)}))
		}
		if sess.SourceKind != "" && (sess.Capabilities == nil || !sess.Capabilities.Send) {
			return resolvedTarget{}, errors.New(i18n.T(l, "assistant-channels.agent_read_only", i18n.Args{"reason": sess.ReadOnlyReason}))
		}
		if stoppedAgent(sess) {
			return resolvedTarget{}, errors.New(i18n.T(l, "assistant-channels.agent_stopped"))
		}
		label, secondary := sessionDisplayNames(sess, s.useHerdrTabName(ctx))
		return resolvedTarget{machine: d.ID, machineName: d.Name, session: sess, label: label + " · " + d.Name, secondary: secondary}, nil
	default:
		cfg := s.settings(ctx)
		d, ok := s.device(ctx, cfg.MachineID)
		if !ok {
			return resolvedTarget{}, errors.New(i18n.T(l, "assistant-channels.no_assistant_machine"))
		}
		sid := t.SessionID
		if t.Kind == targetMain {
			sid = cfg.Main
		}
		r := resolvedTarget{machine: d.ID, machineName: d.Name, main: sid != "" && sid == cfg.Main}
		if sid == "" {
			r.isNew, r.main, r.label = true, t.Kind == targetMain, i18n.T(l, "assistant-channels.new_chat")
			if r.main {
				r.label = i18n.T(l, "assistant-channels.main_chat")
			}
			return r, nil
		}
		sess, _ := s.session(ctx, d.ID, sid)
		sess.SessionID, sess.MachineID = sid, d.ID
		r.session = sess
		r.label = conversationName(sess, cfg.Main)
		return r, nil
	}
}

// interactionText is what a card of ix says, for tagging it on its way out: what it asks first, its titles and the
// terminal last.
func interactionText(ix proto.Interaction) string {
	parts := []string{ix.Summary}
	for _, q := range ix.Questions {
		parts = append(parts, q.Header, q.Question)
		for _, o := range q.Options {
			parts = append(parts, o.Label, o.Description)
		}
	}
	parts = append(parts, ix.Plan, ix.Reason, ix.EditableText, ix.ReviewReport)
	if ix.Elicitation != nil {
		parts = append(parts, ix.Elicitation.Message)
	}
	parts = append(parts, jsonStrings(proto.RedactArgs(ix.ToolInput))...)
	parts = append(parts, ix.SessionTitle, ix.TaskTitle, ix.Screen)
	var out []string
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, "\n")
}

// jsonStrings are the string values in raw (a tool's input, its secrets already redacted), not its keys or braces.
func jsonStrings(raw string) []string {
	var v any
	if json.Unmarshal([]byte(raw), &v) != nil {
		return nil
	}
	var out []string
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			out = append(out, v)
		case []any:
			for _, e := range v {
				walk(e)
			}
		case map[string]any:
			keys := slices.Sorted(maps.Keys(v))
			for _, k := range keys {
				walk(v[k])
			}
		}
	}
	walk(v)
	return out
}

// resolutionText says in l how an interaction was answered.
func resolutionText(l i18n.Lang, ix proto.Interaction, r proto.Resolution) string {
	switch {
	case r.Dismiss && r.Reason == proto.DismissedInChat && r.AnsweredBy == "":
		return i18n.T(l, "assistant-channels.replied_in_chat")
	case r.Dismiss && r.Reason == proto.DismissedExpired && r.AnsweredBy == "":
		return i18n.T(l, "assistant-channels.moved_to_todos")
	case r.Dismiss:
		return i18n.T(l, "assistant-channels.dismissed")
	case r.Approve != nil && *r.Approve:
		switch r.Mode {
		case "bypassPermissions":
			return i18n.T(l, "assistant-channels.approved_run")
		case "acceptEdits":
			return i18n.T(l, "assistant-channels.approved_edits")
		}
		return i18n.T(l, "assistant-channels.approved")
	case r.Approve != nil:
		if r.Feedback != "" {
			return i18n.T(l, "assistant-channels.sent_back_note", i18n.Args{"note": clip(r.Feedback, 200)})
		}
		return i18n.T(l, "assistant-channels.sent_back")
	case r.Allow != nil && *r.Allow:
		if r.Always {
			return i18n.T(l, "assistant-channels.allowed_always")
		}
		return i18n.T(l, "assistant-channels.allowed")
	case r.Allow != nil:
		if r.Message != "" {
			return i18n.T(l, "assistant-channels.denied_note", i18n.Args{"note": clip(r.Message, 200)})
		}
		return i18n.T(l, "assistant-channels.denied")
	case len(r.Answers) > 0:
		var parts []string
		for _, q := range ix.Questions {
			if a, ok := r.Answers[q.Question]; ok {
				parts = append(parts, a)
			}
		}
		if len(parts) == 0 {
			for _, a := range r.Answers {
				parts = append(parts, a)
			}
		}
		return i18n.T(l, "assistant-channels.answered_with", i18n.Args{"answers": clip(strings.Join(parts, i18n.T(l, "assistant-channels.answer_sep")), 300)})
	case r.Option != "" && ix.Dialog != nil:
		if o := ix.Dialog.Option(r.Option); o != nil {
			return i18n.T(l, "assistant-channels.picked", i18n.Args{"option": o.Label})
		}
	case len(r.Keys) > 0 || r.Text != "":
		return i18n.T(l, "assistant-channels.responded")
	}
	return i18n.T(l, "assistant-channels.handled")
}

// webBase is the hub's web app (hub.json's public_url) without the trailing slash, "" when the hub does not say.
func (s *Service) webBase(ctx context.Context) string {
	return strings.TrimRight(strings.TrimSpace(s.hello(ctx).PublicURL), "/")
}

// sessionLink is a conversation's page in the web app at web; "" when web is.
func sessionLink(web, machine, session string, assistant bool) string {
	return deeplink.Web(web, sessionPath(machine, session, assistant))
}

// sessionPath is a conversation's path in the route table (AGENTS/protocol/deep-links.md): a Persona conversation is
// /persona/<id>, an agent /s/<machine>/<id>.
func sessionPath(machine, session string, assistant bool) string {
	if assistant {
		return deeplink.Conversation(session)
	}
	return deeplink.Session(machine, session)
}

// todoLink is a todo's page in the web app at web (/todos/<id>), "" when web is.
func todoLink(web, id string) string {
	return deeplink.Web(web, deeplink.Todo(id))
}

func (s *Service) sessionAssistantLocal(machine, session string) bool {
	m, ok := s.fleetMachine(machine)
	sess, found := s.nodeSession(machine, session)
	return ok && found && m.isAssistant(sess)
}
