package assistant

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"

	"github.com/shannon0321/jarvis/server/internal/compat"

	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Where an assistant conversation comes from (AGENTS/protocol/protocol.md "Origin of assistant chats", #3264): the user's own (the app,
// a channel's /new) or one the hub opened by itself (a historical Inbox chat, a scheduled task, conversation_new, a
// plugin's /agent, a chat shared with a colleague, which is listed nowhere). The apps keep the user's in "Recent" and
// fold the others away. An origin is noted when the hub starts the conversation and never changes; conversations from
// before are backfilled from what the hub can still tell (backfillOrigins), and what it can't is the user's.
//
// The origins live in the assistant's store (settings assistant.origins) and go to the hub in the snapshot, like
// the titles.

const originsKey = "assistant.origins"

// The origins (proto.Session.Origin).
const (
	OriginUser      = "user"
	OriginChannel   = "channel"
	OriginInbox     = "inbox"
	OriginTask      = "task"
	OriginSpawned   = "spawned"
	OriginLarkAgent = "lark_agent"
	OriginExtension = "extension"
	// OriginRoom is the assistant's conversation of a chat shared with a colleague (assistant/rooms/roomagent).
	OriginRoom = proto.OriginRoom
)

// purposeLarkAgent is the model purpose the Feishu plugin's /agent conversations run under.
const purposeLarkAgent = "lark.agent"

// Who noted an origin: the start itself, or the backfill (which a redo may judge again).
const (
	originByStart    = "start"
	originByBackfill = "backfill"
)

type convOrigin struct {
	MachineID string    `json:"machine_id"`
	Origin    string    `json:"origin"`
	Ref       string    `json:"ref,omitempty"`
	By        string    `json:"by"`
	At        time.Time `json:"at"`
	// Ext is the extension whose token opened it (SessionView.OpenedBy): noted by the start only, never backfilled, so
	// one opened before it was noted has none.
	Ext string `json:"ext,omitempty"`
}

type originBook struct {
	mu     sync.Mutex
	loaded bool
	m      map[string]*convOrigin // by session id
	// checked: the sessions the backfill has seen since the hub started (an origin it could not save is tried again
	// after a restart, not on every list).
	checked map[string]bool
	running bool // a backfill from a list is on (originsChanged): the next list waits for it
}

// originsLocked reads the book once; b.mu is held. A failed read leaves it unloaded (nothing is saved over it).
func (s *Service) originsLocked(ctx context.Context) bool {
	b := &s.origins
	if b.loaded {
		return true
	}
	m := map[string]*convOrigin{}
	if st := s.store(); st != nil {
		if _, err := st.Setting(ctx, originsKey, &m); err != nil {
			s.logf("load conversation origins: %v", err)
			return false
		}
	}
	if m == nil {
		m = map[string]*convOrigin{}
	}
	b.m, b.loaded = m, true
	if b.checked == nil {
		b.checked = map[string]bool{}
	}
	return true
}

func (s *Service) saveOriginsLocked(ctx context.Context) error {
	st := s.store()
	if st == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return st.PutSetting(ctx, originsKey, s.origins.m)
}

// originSet notes where a conversation the hub just started comes from, and the extension that opened it (ext, "" for
// none): it replaces whatever the backfill may have guessed from the list in between.
func (s *Service) originSet(ctx context.Context, machine, id, origin, ref, ext string) {
	if id == "" {
		return
	}
	if origin == "" {
		origin = OriginUser
	}
	b := &s.origins
	b.mu.Lock()
	if !s.originsLocked(ctx) {
		b.mu.Unlock()
		return
	}
	if o := b.m[id]; o != nil && o.By == originByStart && o.Origin == origin && o.Ref == ref && o.Ext == ext {
		b.mu.Unlock()
		return
	}
	b.m[id] = &convOrigin{MachineID: machine, Origin: origin, Ref: ref, Ext: ext, By: originByStart, At: time.Now().UTC()}
	err := s.saveOriginsLocked(ctx)
	b.mu.Unlock()
	if err != nil {
		s.logf("save conversation origins: %v", err)
	}
	s.publish(ctx)
}

// originMadeMain drops the extension that opened conversation id, which becomes the main one: it is the user's from
// then on, also once another one is main. An error (the book could not be read or saved) leaves it as it was.
func (s *Service) originMadeMain(ctx context.Context, id string) error {
	b := &s.origins
	b.mu.Lock()
	if !s.originsLocked(ctx) {
		b.mu.Unlock()
		return errors.New("the conversations' origins could not be read")
	}
	o := b.m[id]
	if o == nil || o.Ext == "" {
		b.mu.Unlock()
		return nil
	}
	mine := *o
	mine.Ext = ""
	b.m[id] = &mine
	err := s.saveOriginsLocked(ctx)
	if err != nil {
		b.m[id] = o
	}
	b.mu.Unlock()
	if err == nil {
		s.publish(ctx)
	}
	return err
}

// originNoted: the book has where conversation id on machine comes from, so this manager's assistant started it (the
// start, or the backfill of one of its assistant rows). false while the book cannot be read.
func (s *Service) originNoted(ctx context.Context, machine, id string) bool {
	if id == "" {
		return false
	}
	b := &s.origins
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.originsLocked(ctx) {
		return false
	}
	o := b.m[id]
	return o != nil && (o.MachineID == "" || o.MachineID == machine)
}

// isRoomConversation: id is the conversation of a chat shared with a colleague.
func (s *Service) isRoomConversation(ctx context.Context, id string) bool {
	b := &s.origins
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.originsLocked(ctx) {
		return false
	}
	o := b.m[id]
	return o != nil && o.Origin == OriginRoom
}

func (s *Service) recordedInbox(ctx context.Context, machine, id string) bool {
	b := &s.origins
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.originsLocked(ctx) {
		return false
	}
	o := b.m[id]
	return o != nil && o.Origin == OriginInbox && (o.MachineID == "" || s.sameMachine(machine, o.MachineID))
}

// taskOwnOrigin verifies that the saved destination belongs to an ordinary task conversation.
func (s *Service) taskOwnOrigin(ctx context.Context, t schedule.Task) bool {
	b := &s.origins
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.originsLocked(ctx) {
		return false
	}
	o := b.m[t.RunSessionID]
	return o != nil && o.Origin == OriginTask && (o.Ref == "" || o.Ref == t.ID) &&
		(o.MachineID == "" || o.MachineID == t.RunMachineID)
}

type shownOrigin struct{ origin, ref, machine, ext string }

// conversationOrigins are the origins to show, by session id; false while they could not be read.
func (s *Service) conversationOrigins() (map[string]shownOrigin, bool) {
	b := &s.origins
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.originsLocked(context.Background()) {
		return nil, false
	}
	out := make(map[string]shownOrigin, len(b.m))
	for id, o := range b.m {
		out[id] = shownOrigin{o.Origin, o.Ref, o.MachineID, o.Ext}
	}
	return out, true
}

// managerOriginDecision returns the only origin attestation a node may trust. A new conversation carries the manager's
// own start origin; an existing one requires a successful origin-book read. A store error is unknown, never ordinary.
func (s *Service) managerOriginDecision(ctx context.Context, machine, session, startOrigin string, newConversation bool) (string, bool) {
	if newConversation {
		return startOrigin, true
	}
	b := &s.origins
	b.mu.Lock()
	if !s.originsLocked(ctx) {
		b.mu.Unlock()
		return "", false
	}
	o := b.m[session]
	if o == nil {
		b.mu.Unlock()
		// Backfill is asynchronous. A guest registration can attest the origin independently of the origin book.
		_, guest, err := s.guestOf(ctx, machine, session)
		if err != nil {
			return "", false
		}
		return "", guest
	}
	origin, originMachine := o.Origin, o.MachineID
	b.mu.Unlock()
	if origin == OriginInbox {
		if originMachine == "" || s.sameMachine(machine, originMachine) {
			return OriginInbox, true
		}
		return "", false
	}
	return "", true
}

// ---- the backfill ----

// originEvidence is what the hub still knows about the conversations it started before origins were noted.
type originEvidence struct {
	tasks map[string]string // a routine's own conversations, indexed by session ID
}

// gatherOriginEvidence reads the routines' current and historical conversations.
func (s *Service) gatherOriginEvidence(ctx context.Context) originEvidence {
	ev := originEvidence{tasks: map[string]string{}}
	if tasks, runs, err := s.sched.Snapshot(ctx); err == nil {
		into := map[string]bool{} // conversations tasks send into: the user's, not the task's
		for _, t := range tasks {
			if t.SessionID != "" {
				into[t.SessionID] = true
			}
		}
		for _, t := range tasks {
			if t.RunSessionID != "" {
				ev.tasks[t.RunSessionID] = t.ID
			}
		}
		for _, r := range runs {
			if r.SessionID != "" && !into[r.SessionID] && ev.tasks[r.SessionID] == "" {
				ev.tasks[r.SessionID] = r.RefID
			}
		}
	}
	return ev
}

// First-message markers for conversations recorded before origin tracking.
var (
	// The retired Inbox automation used these markers in English and Chinese.
	inboxFirsts  = []string{"This is an Inbox matter", "这是收件箱里的一件事"}
	relayFirst   = lazyre.New(`^<` + compat.ContextPattern() + ` kind="context" title="(?:From the conversation “[^"]*”|来自对话「[^"]*」)"[^>]*>\s*(?:The user did not send this message: another Persona conversation \(|这条消息不是用户本人发的，是 Persona 的另一段对话（)([A-Za-z0-9._-]+)[)）]`)
	larkAgentRe  = lazyre.New(`^<` + compat.ContextPattern() + ` kind="instructions" title="给 Agent 的说明">[\s\S]*?/agent`)
	taskFirstPfx = "⏰"
)

// guessOrigin is where a conversation the hub noted nothing about comes from, from the evidence and its first
// message (title: the node's, which is the first message for one nobody named; SessionsChanged has the node's own
// list); the user's when nothing tells.
func guessOrigin(id, title, by string, ev originEvidence) (origin, ref string) {
	if task := ev.tasks[id]; task != "" {
		return OriginTask, task
	}
	switch by {
	case titleByTask:
		return OriginTask, ""
	case titleByInbox:
		return OriginInbox, ""
	}
	raw := strings.TrimSpace(title)
	switch {
	case slices.ContainsFunc(inboxFirsts, func(first string) bool { return strings.HasPrefix(raw, first) }):
		return OriginInbox, ""
	case strings.HasPrefix(raw, taskFirstPfx):
		return OriginTask, ""
	}
	if m := relayFirst.FindStringSubmatch(raw); m != nil {
		return OriginSpawned, m[1]
	}
	if larkAgentRe.MatchString(raw) {
		return OriginLarkAgent, ""
	}
	return OriginUser, ""
}

// hubStarted: the titles book says the hub started the conversation (named after its first turn, or about to be),
// which the app's new conversations, conversation_new's, a channel's and a plugin's all are.
func hubStarted(by string) bool {
	return by == titlePending || by == titleAuto || by == titleByAssistant
}

// firstMessage is the text of a conversation's first user message ("" when it has none); false when it can't be read.
func (s *Service) firstMessage(ctx context.Context, machine, id string) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var res struct {
		Items []proto.Item `json:"items"`
	}
	if err := s.call(ctx, machine, DeviceSessionItems, map[string]any{"session_id": id, "after_seq": 0, "lazy_images": true}, &res); err != nil {
		s.logf("conversation origins: first message of %s: %v", short(id), err)
		return "", false
	}
	for _, it := range res.Items {
		if it.Role == "user" && it.Kind == proto.KindText && strings.TrimSpace(it.Text) != "" {
			return it.Text, true
		}
	}
	return "", true
}

// isAssistantRow: c runs in one of this manager's assistant directories (the hub's Assistant flag on a
// decorated list; the node's own lists only have the directory).
func (s *Service) isAssistantRow(c proto.Session) bool {
	return c.Assistant || c.PaneID == "" && c.Cwd != "" && (identity.IsAssistantDirOf(c.Cwd, s.id))
}

// BackfillResult is what one backfill did.
type BackfillResult struct {
	Checked int            `json:"checked"`
	Filled  map[string]int `json:"filled"`
}

// backfillOrigins notes an origin for every assistant conversation of the list that has none (redo: and judges the
// backfill's own again). It never replaces one the start noted, so it can run any number of times.
func (s *Service) backfillOrigins(ctx context.Context, machine string, list []proto.Session, redo bool) (BackfillResult, error) {
	res := BackfillResult{Filled: map[string]int{}}
	b := &s.origins
	b.mu.Lock()
	if !s.originsLocked(ctx) {
		b.mu.Unlock()
		return res, errors.New("conversation origins could not be read")
	}
	var todo []proto.Session
	for _, c := range list {
		if c.SessionID == "" || !s.isAssistantRow(c) {
			continue
		}
		o := b.m[c.SessionID]
		if o != nil && (o.By != originByBackfill || !redo) {
			continue
		}
		if o == nil && !redo && b.checked[c.SessionID] {
			continue
		}
		todo = append(todo, c)
	}
	b.mu.Unlock()
	if len(todo) == 0 {
		return res, nil
	}

	ev := s.gatherOriginEvidence(ctx)
	main := s.settings(ctx).Main
	guesses := make([]originGuess, 0, len(todo))
	for _, c := range todo {
		by, _ := s.titleOf(c.SessionID)
		origin, ref := guessOrigin(c.SessionID, c.Title, by, ev)
		if origin == OriginUser && hubStarted(by) {
			// The node's title has the first message without its context blocks, which is all a relayed message
			// or a /agent request starts with: read the message itself. One that can't be read now is left for the
			// next list rather than taken for the user's.
			first, ok := s.firstMessage(ctx, firstNonEmpty(c.MachineID, machine), c.SessionID)
			if !ok {
				continue
			}
			if first != "" {
				origin, ref = guessOrigin(c.SessionID, first, by, ev)
			}
		}
		if c.SessionID == main {
			origin, ref = OriginUser, ""
		}
		guesses = append(guesses, originGuess{c, origin, ref})
	}

	b.mu.Lock()
	now := time.Now().UTC()
	changed := false
	for _, g := range guesses {
		id := g.c.SessionID
		b.checked[id] = true
		res.Checked++
		if o := b.m[id]; o != nil && (o.By != originByBackfill || !redo) { // the start noted it meanwhile
			continue
		}
		// A redo never takes a backfilled origin back to the user's: the lists the hub decorates have the
		// assistant's titles over the first messages the first backfill read.
		if o := b.m[id]; o != nil && (o.Origin == g.origin && o.Ref == g.ref || g.origin == OriginUser) {
			continue
		}
		mid := firstNonEmpty(g.c.MachineID, machine)
		b.m[id] = &convOrigin{MachineID: mid, Origin: g.origin, Ref: g.ref, By: originByBackfill, At: now}
		res.Filled[g.origin]++
		changed = true
	}
	var err error
	if changed {
		err = s.saveOriginsLocked(ctx)
		if err != nil {
			for _, g := range guesses { // not saved: tried again on the next list
				delete(b.checked, g.c.SessionID)
			}
		}
	}
	b.mu.Unlock()
	if err != nil {
		return res, err
	}
	if changed {
		s.logf("conversation origins: backfilled %d on %s %v", res.Checked, machine, res.Filled)
		s.publish(ctx)
	}
	return res, nil
}

type originGuess struct {
	c           proto.Session
	origin, ref string
}

// originsChanged runs the backfill in the background for a machine's new list (SessionsChanged).
func (s *Service) originsChanged(machine string, list []proto.Session) {
	b := &s.origins
	b.mu.Lock()
	if !s.originsLocked(context.Background()) {
		b.mu.Unlock()
		return
	}
	need := false
	for _, c := range list {
		if c.SessionID != "" && b.m[c.SessionID] == nil && !b.checked[c.SessionID] && s.isAssistantRow(c) {
			need = true
			break
		}
	}
	if !need || b.running {
		b.mu.Unlock()
		return
	}
	b.running = true
	b.mu.Unlock()
	go func() {
		defer func() {
			b.mu.Lock()
			b.running = false
			b.mu.Unlock()
		}()
		// The first run after an upgrade may read the first message of many conversations, one at a time.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		if _, err := s.backfillOrigins(ctx, machine, list, false); err != nil {
			s.logf("conversation origins: backfill on %s: %v", machine, err)
		}
	}()
}
