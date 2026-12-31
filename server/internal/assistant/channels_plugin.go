package assistant

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/inbox/channels"
	"github.com/shannon0321/jarvis/server/internal/channel"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/deeplink"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The channels plugins contribute (the channel extension point): the program
// talks to its chat app through the hub — the owner's messages come as channels.receive, what is sent goes as
// channels.send — and everything else is here: commands, where a message goes, the turn (channels_runs.go), what is
// asked answered in text, pushes and the sync mirror.

// channelTell sends a line to channel id's owner, logging a failure (never the text).
func (s *Service) channelTell(ctx context.Context, id, replyTo, text, kind string) error {
	err := s.channelSend(ctx, id, randomHex(8), text, kind, replyTo)
	if err != nil {
		s.logf("channels: %s: send: %v", id, err)
	}
	return err
}

// extensionSink is a plugin's channel as the pipeline's sink: text, and "typing" when it has it.
type extensionSink struct {
	s  *Service
	id string
}

// answer sends the answer in the pieces the channel takes, each by its ref: tried again (an error) unless there is
// nowhere to send it (cannot_send, the channel gone).
func (e extensionSink) answer(ctx context.Context, r *channel.Run, answer, note string, _ time.Duration, _, quiet bool, _ channel.End) error {
	if quiet {
		return nil
	}
	text := strings.TrimSpace(strings.TrimSpace(answer) + "\n\n" + note)
	err := e.s.channelSend(ctx, e.id, r.ID+":"+fmt.Sprint(r.Base), text, channel.OutAnswer, r.ReplyTo)
	if errors.Is(err, channels.ErrRefused) {
		// A rule of the owner's refused it: the run is over, the answer stays in the app, and the chat is told once. A
		// rule that refuses that line too ends it there.
		e.s.logf("channels: %s: a hook refused an answer: %v", e.id, err)
		_ = e.s.channelTell(ctx, e.id, r.ReplyTo, i18n.T(e.s.botLang(ctx), "assistant-channels_plugin.answer_refused",
			i18n.Args{"error": i18n.Verbatim(err.Error())}), channel.OutNote)
		return nil
	}
	if errors.Is(err, channels.ErrCannotSend) || errors.Is(err, channels.ErrNoChannel) {
		e.s.logf("channels: %s: an answer could not be sent: %v", e.id, err)
		return nil
	}
	return err
}

func (e extensionSink) typing(ctx context.Context, on bool) {
	if v, ok := e.s.pluginChannel(ctx, e.id); ok && v.Capabilities.Typing {
		_ = e.s.appCall(ctx, AppChannels, ChannelsTyping, map[string]any{"channel": e.id, "on": on}, nil)
	}
}

// --- a message from the owner ---

// channelReceive takes one of the owner's messages: a command, the answer to what was asked, or a message for the
// conversation the channel talks to.
// action is the owner's action the hub handed over with it: what it answers, it answers with that.
func (s *Service) channelReceive(id string, m channel.Message, action string) {
	s.chans.domain.Route(id, m, action, s.channelGeneration(id))
}

func (s *Service) channelCommandInGeneration(ctx context.Context, id string, m channel.Message, text string, generation uint64) (bool, string) {
	name, rest, _ := strings.Cut(text, " ")
	rest = strings.TrimSpace(rest)
	l := s.botLang(ctx)
	reply := func(t string) {
		if s.channelGenerationCurrent(id, generation) {
			_ = s.channelTell(ctx, id, m.ID, t, channel.OutNote)
		}
	}
	setTarget := func(t channel.Target) {
		c := &s.chans
		c.mu.Lock()
		if c.generation[id] != generation {
			c.mu.Unlock()
			return
		}
		s.loadChannelsLocked(ctx)
		s.channelPrefLocked(id).Target = &t
		s.saveChannelsLocked()
		c.mu.Unlock()
	}
	switch strings.ToLower(name) {
	case "/help", "/帮助":
		reply(i18n.T(l, "assistant-channels_plugin.help"))
	case "/main", "/主对话":
		setTarget(channel.Target{Kind: channel.TargetMain})
		reply(i18n.T(l, "assistant-channels_plugin.now_to_main"))
	case "/new", "/新对话":
		// In a thread it starts the thread over; the channel's target stays where it is.
		thread := s.channelThreadKey(ctx, id, m)
		if thread != "" {
			s.unbindChannelThread(id, thread, generation)
		} else {
			setTarget(channel.Target{Kind: channel.TargetNew})
		}
		if rest == "" {
			if thread != "" {
				reply(i18n.T(l, "assistant-channels_plugin.thread_next_is_new"))
			} else {
				reply(i18n.T(l, "assistant-channels_plugin.next_is_new"))
			}
			return true, ""
		}
		return false, rest // "/new help me…": the rest starts it
	case "/stop", "/停":
		rt, _, err := s.channelRoute(ctx, id, m)
		if !s.channelGenerationCurrent(id, generation) {
			return true, ""
		}
		switch {
		case err != nil:
			reply(i18n.T(l, "assistant-channels_plugin.not_stopped", i18n.Args{"error": err.Error()}))
		case rt.isNew:
			reply(i18n.T(l, "assistant-channels_plugin.nothing_running"))
		default:
			if err := s.call(ctx, rt.machine, "session.interrupt", map[string]any{"session_id": rt.session.SessionID}, nil); err != nil {
				reply(i18n.T(l, "assistant-channels_plugin.not_stopped", i18n.Args{"error": clip(oneLine(err.Error()), 200)}))
				return true, ""
			}
			c := &s.chans
			c.mu.Lock()
			if c.generation[id] != generation {
				c.mu.Unlock()
				return true, ""
			}
			c.st.Runs = slices.DeleteFunc(c.st.Runs, func(r *channel.Run) bool { return r.Channel == id && r.SessionID == rt.session.SessionID })
			s.saveChannelStateLocked()
			c.mu.Unlock()
			s.channelsChanged()
			extensionSink{s: s, id: id}.typing(ctx, false)
			reply(i18n.T(l, "assistant-channels_plugin.stopped"))
		}
	case "/status", "/状态":
		reply(s.channelStatusText(ctx, id, m))
	default:
		return false, text
	}
	return true, ""
}

func (s *Service) channelStatusText(ctx context.Context, id string, m channel.Message) string {
	l := s.botLang(ctx)
	where := i18n.T(l, "assistant-channels_plugin.main_chat")
	if rt, _, err := s.channelRoute(ctx, id, m); err == nil {
		switch {
		case rt.isNew && !rt.main:
			where = i18n.T(l, "assistant-channels_plugin.next_new_chat")
		case !rt.main:
			where = rt.label
		}
	}
	w := s.channelWaiting(id)
	out := i18n.T(l, "assistant-channels_plugin.status_to", i18n.Args{"target": where})
	if w.Answers > 0 {
		out += i18n.T(l, "assistant-channels_plugin.status_answers", i18n.Args{"count": w.Answers})
	}
	if w.Asks > 0 {
		out += i18n.T(l, "assistant-channels_plugin.status_asks", i18n.Args{"count": w.Asks})
	}
	return out
}

// channelTarget is where channel id's messages go now.
func (s *Service) channelTarget(ctx context.Context, id string) (resolvedTarget, error) {
	v, plugin := s.pluginChannel(ctx, id)
	c := &s.chans
	c.mu.Lock()
	s.loadChannelsLocked(ctx)
	t := channel.Target{Kind: channel.TargetMain}
	if plugin && v.Kind == channel.KindMention {
		t.Kind = channel.TargetNew
	}
	if p := s.channelPrefLocked(id); p.Target != nil {
		t = *p.Target
	}
	c.mu.Unlock()
	switch t.Kind {
	case channel.TargetNew:
		return s.resolveBotTarget(ctx, botTarget{Kind: targetPersona})
	case channel.TargetConversation:
		d, ok := s.device(ctx, t.MachineID)
		if !ok {
			return resolvedTarget{}, errors.New(i18n.T(s.botLang(ctx), "assistant-channels_plugin.machine_gone"))
		}
		sess, ok := s.session(ctx, d.ID, t.SessionID)
		if !ok {
			return resolvedTarget{}, errors.New(i18n.T(s.botLang(ctx), "assistant-channels_plugin.chat_gone"))
		}
		sess.SessionID, sess.MachineID = t.SessionID, d.ID
		main := s.settings(ctx).Main
		return resolvedTarget{machine: d.ID, machineName: d.Name, session: sess, label: conversationName(sess, main), main: t.SessionID == main}, nil
	}
	return s.resolveBotTarget(ctx, botTarget{Kind: targetMain})
}

// channelThreadKey is the thread m is in when channel id keeps a conversation per thread (capabilities.threads), ""
// when m goes to the channel's target.
func (s *Service) channelThreadKey(ctx context.Context, id string, m channel.Message) string {
	if v, ok := s.pluginChannel(ctx, id); !ok || !v.Capabilities.Threads {
		return ""
	}
	return strings.TrimSpace(m.Thread)
}

// channelRoute is where channel id's message m goes: its thread's conversation when the channel keeps one per thread
// (a new one for the thread's first message, or when the thread's is gone), else the channel's target. thread is the
// thread's key, "" for the target.
func (s *Service) channelRoute(ctx context.Context, id string, m channel.Message) (rt resolvedTarget, thread string, err error) {
	thread = s.channelThreadKey(ctx, id, m)
	if thread == "" {
		rt, err = s.channelTarget(ctx, id)
		return rt, "", err
	}
	if t := s.channelThreadOf(ctx, id, thread); t != nil {
		if d, ok := s.device(ctx, t.MachineID); ok {
			// Only a conversation its computer says is gone starts the thread over: one that can't be asked now is an
			// error the owner is told, not a reason to lose the thread's history.
			var res struct {
				Session proto.Session `json:"session"`
				OK      bool          `json:"ok"`
			}
			if err := s.call(ctx, d.ID, DeviceSessionGet, map[string]any{"session_id": t.SessionID}, &res); err != nil {
				return resolvedTarget{}, thread, err
			}
			if res.OK {
				sess := res.Session
				sess.SessionID, sess.MachineID = t.SessionID, d.ID
				main := s.settings(ctx).Main
				return resolvedTarget{machine: d.ID, machineName: d.Name, session: sess, label: conversationName(sess, main), main: t.SessionID == main}, thread, nil
			}
		}
	}
	rt, err = s.resolveBotTarget(ctx, botTarget{Kind: targetPersona})
	return rt, thread, err
}

func (s *Service) channelForwardInGeneration(ctx context.Context, id string, m channel.Message, generation uint64) error {
	return s.chans.domain.ForwardMessage(ctx, id, m, generation)
}

func (a channelDomainHost) ConnectedChannel(ctx context.Context, id string) (channel.View, bool) {
	return a.s.pluginChannel(ctx, id)
}

func (a channelDomainHost) RouteMessage(ctx context.Context, id string, m channel.Message) (channels.Conversation, string, error) {
	rt, thread, err := a.s.channelRoute(ctx, id, m)
	return channels.Conversation{MachineID: rt.machine, MachineName: rt.machineName, SessionID: rt.session.SessionID,
		Label: rt.label, New: rt.isNew, Main: rt.main}, thread, err
}

func (a channelDomainHost) MessageProfile(ctx context.Context) channels.MessageProfile {
	hello := a.s.hello(ctx)
	return channels.MessageProfile{Owner: a.s.ownerName(ctx), Locale: i18n.Lang(hello.Locale), AnswerLanguage: answerLanguage(hello.Locale)}
}

func (a channelDomainHost) FitImage(ctx context.Context, data []byte, maxBytes int) (channel.Blob, error) {
	fit, err := a.s.remoteImages.Fit(ctx, data, maxBytes)
	if err != nil {
		return channel.Blob{}, err
	}
	return channel.Blob{MIME: fit.Type, Data: fit.Data}, nil
}

func (a channelDomainHost) UploadAttachment(ctx context.Context, machineID, name string, data []byte) (string, error) {
	return a.s.uploadBytes(ctx, machineID, name, data)
}

func (a channelDomainHost) StartConversation(ctx context.Context, id string, message channels.ConversationStart) (channels.Conversation, error) {
	sess, err := a.s.Start(ctx, StartParams{Text: message.Text, Images: message.Images, Main: message.Main,
		Origin: OriginChannel, OriginRef: id, Public: message.Public})
	if err != nil {
		return channels.Conversation{}, err
	}
	return channels.Conversation{MachineID: sess.MachineID, SessionID: sess.SessionID}, nil
}

func (a channelDomainHost) BindThread(id, thread, machineID, sessionID string, generation uint64) bool {
	return a.s.bindChannelThread(id, thread, machineID, sessionID, generation)
}

func (a channelDomainHost) BindConversation(ctx context.Context, id, machineID, sessionID string, generation uint64) bool {
	s := a.s
	c := &s.chans
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.generation[id] != generation {
		return false
	}
	s.loadChannelsLocked(ctx)
	s.channelPrefLocked(id).Target = &channel.Target{Kind: channel.TargetConversation, MachineID: machineID, SessionID: sessionID}
	s.saveChannelsLocked()
	return true
}

func (a channelDomainHost) LastSequence(ctx context.Context, machineID, sessionID string) int {
	return a.s.lastSeq(ctx, machineID, sessionID)
}

func (a channelDomainHost) SendOwnerMessage(ctx context.Context, id string, generation uint64, message channels.OwnerMessage) (bool, error) {
	s := a.s
	p := map[string]any{"session_id": message.SessionID, "text": message.Text, "client_msg_id": message.ClientID}
	if message.Public {
		p["public"] = true
	}
	if len(message.Images) > 0 {
		p["images"] = message.Images
	}
	s.UserSpoke(ctx, SessionRef{MachineID: message.MachineID, SessionID: message.SessionID})
	params, err := s.SendParams(ctx, SendParams{MachineID: message.MachineID, SessionID: message.SessionID, Params: p})
	if err != nil || !s.channelGenerationCurrent(id, generation) {
		return false, err
	}
	err = s.sendOnce(ctx, message.MachineID, params)
	return err == nil, err
}

// sendOnce sends a message to a conversation under the hub's once-only guard (session.send_once): a message id the
// chat app delivers again is not sent twice.
func (s *Service) sendOnce(ctx context.Context, machine string, params map[string]any) error {
	return s.deliverNamed(ctx, machine, params, func() error { return s.call(ctx, machine, DeviceSessionSendOnce, params, nil) })
}

// lastSeq is the conversation's last line now (0 when it has none yet).
func (s *Service) lastSeq(ctx context.Context, machine, sid string) int {
	var res struct {
		ToSeq int `json:"to_seq"`
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := s.call(cctx, machine, DeviceSessionItems, map[string]any{"session_id": sid, "limit": 1, "lazy_images": true}, &res); err != nil {
		return 0
	}
	return res.ToSeq
}

// uploadBytes saves a file on a machine (its temp directory, like the app's uploads) and returns the path.
func (s *Service) uploadBytes(ctx context.Context, machine, name string, data []byte) (string, error) {
	return s.uploadBytesInto(ctx, machine, name, data, "")
}

// uploadBytesInto is uploadBytes into the node's dest ("": its temp directory; "terminal": uploads/terminal/<date>/,
// swept after 7 days, node/upload_sweep.go).
func (s *Service) uploadBytesInto(ctx context.Context, machine, name string, data []byte, dest string) (string, error) {
	var begin struct {
		UploadID string `json:"upload_id"`
	}
	params := map[string]any{"name": name, "size": len(data)}
	if dest != "" {
		params["dest"] = dest
	}
	if err := s.call(ctx, machine, "file.upload.begin", params, &begin); err != nil {
		return "", err
	}
	for off := 0; off < len(data); off += proto.UploadChunkBytes {
		end := min(off+proto.UploadChunkBytes, len(data))
		if err := s.call(ctx, machine, "file.upload.chunk", map[string]any{"upload_id": begin.UploadID, "offset": off, "data": data[off:end]}, nil); err != nil {
			_ = s.call(context.WithoutCancel(ctx), machine, "file.upload.abort", map[string]any{"upload_id": begin.UploadID}, nil)
			return "", err
		}
	}
	var out proto.UploadedFile
	if err := s.call(ctx, machine, "file.upload.end", map[string]any{"upload_id": begin.UploadID}, &out); err != nil {
		return "", err
	}
	return out.Path, nil
}

// --- what is asked, in text (asks: text) ---

// textChannels are the connected IM plugin channels with their settings: what asks, pushes and the mirror go to.
// Mention channels stay out of this proactive fan-out; only their own request/answer run uses the unified pipeline.
func (s *Service) textChannels(ctx context.Context) []channel.View {
	list, err := s.channelsNow(ctx)
	if err != nil {
		return nil
	}
	var out []channel.View
	for _, v := range list {
		if v.Source == channel.SourcePlugin && v.Kind == channel.KindIM && v.State == channel.StateConnected {
			out = append(out, s.filledChannel(ctx, v))
		}
	}
	return out
}

func featureOn(v channel.View, id string) bool {
	for _, f := range v.Features {
		if f.ID == id {
			return f.On
		}
	}
	return false
}

// channelDrives: channel id drives this conversation — its target, or a run of it is on it.
func (s *Service) channelDrives(ctx context.Context, id, machine, session string) bool {
	for _, r := range s.channelRuns(id) {
		if r.MachineID == machine && r.SessionID == session {
			return true
		}
		// The hub's own approvals (a connector's write) do not name the conversation: one on the assistant's machine while a
		// run goes on is most likely that run's.
		if session == "" && r.MachineID == machine {
			return true
		}
	}
	if session == "" {
		return false
	}
	rt, err := s.channelTarget(ctx, id)
	return err == nil && !rt.isNew && rt.machine == machine && rt.session.SessionID == session
}

// channelInteraction: a new card (interaction.announced): sent as text to the plugin channels that drive its
// conversation (or take every agent's).
func (s *Service) channelInteraction(ix proto.Interaction) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var to []string
	redacted, decided := false, false
	redacts := func() bool { // decided once for every channel, and only when one needs it
		if !decided {
			redacted, decided = s.exitPolicy(ctx, interactionText(ix), ix.SessionID, s.ixSpace(ctx, ix)).Redact, true
		}
		return redacted
	}
	for _, v := range s.textChannels(ctx) {
		if v.Capabilities.Asks != channel.AsksText || !featureOn(v, channel.FeatureAsks) {
			continue
		}
		if ix.Private {
			continue // a Just me turn's card: never in a channel (meeting_justme.go)
		}
		// "All questions" does not take a card that says something sensitive: only one the channel drives itself
		// (health.go, info_use.go).
		if !s.channelDrives(ctx, v.ID, ix.MachineID, ix.SessionID) && (!featureOn(v, channel.FeatureAllAsks) || redacts()) {
			continue
		}
		to = append(to, v.ID)
	}
	eachChannel(context.Background(), to, func(ctx context.Context, id string) { s.askInChannel(ctx, id, ix) })
}

// channelSendTimeout is how long one channel has for what is sent to it, the hub's retries included
// (extmgr/channels_extension.go).
const channelSendTimeout = 30 * time.Second

// eachChannel calls send for every channel in ids at once, each with its own channelSendTimeout from parent, and
// returns when all are done: a channel program that hangs uses up only its own time, never the next channel's.
func eachChannel(parent context.Context, ids []string, send func(ctx context.Context, id string)) {
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(parent, channelSendTimeout)
			defer cancel()
			send(ctx, id)
		})
	}
	wg.Wait()
}

func (s *Service) askInChannel(ctx context.Context, id string, ix proto.Interaction) {
	c := &s.chans
	c.mu.Lock()
	s.loadChannelStateLocked(ctx)
	known := slices.ContainsFunc(c.st.Asks, func(a *channel.Ask) bool { return a.Channel == id && a.ID == ix.ID })
	generation := c.generation[id]
	now := c.clock()
	c.mu.Unlock()
	if known {
		return
	}
	a := channel.NewAsk(id, ix, now)
	text, answerable := channel.AskText(s.botLang(ctx), ix, a)
	reply := ""
	for _, r := range s.channelRuns(id) {
		if r.MachineID == ix.MachineID && r.SessionID == ix.SessionID {
			reply = r.ReplyTo
		}
	}
	if err := s.channelSend(ctx, id, "ask:"+ix.ID, text, channel.OutAsk, reply); err != nil {
		return // not asked there (nowhere to send to yet): the app has it
	}
	if !answerable {
		return
	}
	c.mu.Lock()
	if _, ended := c.ended[ix.ID]; !ended && c.generation[id] == generation && !slices.ContainsFunc(c.st.Asks, func(x *channel.Ask) bool { return x.Channel == id && x.ID == a.ID }) {
		c.st.Asks = append(c.st.Asks, a)
		s.saveChannelStateLocked()
	}
	c.mu.Unlock()
}

// channelInteractionDone: a card is over (answered anywhere, withdrawn, expired). What was sent as text cannot be
// taken back: it only stops waiting, and a reply is then an ordinary message.
func (s *Service) channelInteractionDone(ix proto.Interaction) { s.channelInteractionEnded(ix, false) }

// channelInteractionEnded is channelInteractionDone; inChat: the card was taken back because the user wrote in the
// conversation, so their next words are no late answer to it.
func (s *Service) channelInteractionEnded(ix proto.Interaction, inChat bool) {
	c := &s.chans
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.stLoaded {
		return
	}
	n := len(c.st.Asks)
	c.st.Asks = slices.DeleteFunc(c.st.Asks, func(a *channel.Ask) bool {
		if a.ID != ix.ID {
			return false
		}
		if !inChat {
			c.noteEndedLocked(a)
		}
		return true
	})
	if len(c.st.Asks) != n {
		s.saveChannelStateLocked()
	}
}

func (c *channelsBook) noteEndedLocked(a *channel.Ask) { c.askHistory.Remember(a, c.clock()) }

func (a channelDomainHost) HasWaitingAsk(ctx context.Context, id string) bool {
	c := &a.s.chans
	c.mu.Lock()
	defer c.mu.Unlock()
	a.s.loadChannelStateLocked(ctx)
	return slices.ContainsFunc(c.st.Asks, func(ask *channel.Ask) bool { return ask.Channel == id })
}

func (a channelDomainHost) PendingInteractionIDs(ctx context.Context) map[string]bool {
	return a.s.pendingIDs(ctx)
}

func (a channelDomainHost) BeginAnswer(id, text string, lang i18n.Lang, pending map[string]bool) channels.AnswerAttempt {
	s := a.s
	c := &s.chans
	c.mu.Lock()
	defer c.mu.Unlock()
	n := len(c.st.Asks)
	c.st.Asks = c.askHistory.DropClosed(c.st.Asks, pending, c.clock)
	if len(c.st.Asks) != n {
		s.saveChannelStateLocked()
	}
	answer := c.askHistory.Read(c.st.Asks, id, text, lang)
	if answer.Ask != nil {
		s.saveChannelStateLocked()
	}
	return answer
}

func (a channelDomainHost) TakeLateAnswer(id, text string, textOnly bool) bool {
	c := &a.s.chans
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.askHistory.TakeLate(id, text, textOnly, c.clock())
}

func (a channelDomainHost) ResolveAnswer(ctx context.Context, id, askID string, r proto.Resolution, action string) (bool, error) {
	return a.s.resolveInteraction(ctx, id, askID, r, action)
}

func (a channelDomainHost) EndAnswer(id string, answer channels.AnswerAttempt, resolved bool) int {
	s := a.s
	c := &s.chans
	c.mu.Lock()
	defer c.mu.Unlock()
	asks, left := c.askHistory.Finish(c.st.Asks, id, answer, resolved)
	c.st.Asks = asks
	s.saveChannelStateLocked()
	return left
}

// resolveInteraction answers a card as the user did in channel ch (interactions.resolve), with the owner's action the
// hub handed over with that message or press there (the hub refuses one without it, or one of another channel):
// false when it is no longer pending.
func (s *Service) resolveInteraction(ctx context.Context, ch, id string, r proto.Resolution, action string) (bool, error) {
	var res struct {
		OK bool `json:"ok"`
	}
	err := s.appCall(ctx, AppInteractions, InteractionsResolve, map[string]any{"interaction_id": id, "resolution": r,
		"action": action, "channel": ch}, &res)
	return res.OK, err
}

// --- pushes and the sync mirror ---

// channelPush sends a notice to extension channels with pushes enabled.
func (s *Service) channelPush(machine, session, title, body string) {
	_, _ = s.channelPushTo(context.Background(), machine, session, title, body, "", nil)
}

// channelPushTo is channelPush, each channel's send with its own channelSendTimeout from parent, for a push that may
// be sent again when ref is set: it goes to every channel with ref and the channel's id (ref:id, which that channel
// takes once: a program of several channels tells their copies apart), and to none that took is true of. It returns
// each channel's result, by id; the error is the list's when it could not be read while the hub is away (nothing was
// sent then).
func (s *Service) channelPushTo(parent context.Context, machine, session, title, body, ref string, took func(id string) bool) (map[string]error, error) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	if _, err := s.channelsNow(ctx); err != nil && !answered(err) {
		return nil, err
	}
	var to []string
	for _, v := range s.textChannels(ctx) {
		if v.Capabilities.Push && featureOn(v, channel.FeaturePushes) && (took == nil || !took(v.ID)) {
			to = append(to, v.ID)
		}
	}
	text := strings.TrimSpace("🔔 " + title + "\n\n" + body)
	var mu sync.Mutex
	out := map[string]error{}
	eachChannel(parent, to, func(ctx context.Context, id string) {
		var err error
		if ref == "" {
			err = s.channelTell(ctx, id, "", text, channel.OutPush)
		} else if err = s.channelSend(ctx, id, ref+":"+id, text, channel.OutPush, ""); err != nil {
			s.logf("channels: %s: send: %v", id, err)
		}
		mu.Lock()
		out[id] = err
		mu.Unlock()
	})
	return out, nil
}

// extensionMirror sends a turn that ended without being asked for in a channel: the main conversation's to those
// with sync on, a scheduled task's own conversation's to those with pushes on.
func (s *Service) extensionMirror(ctx context.Context, machine, session string) {
	parent := ctx // what each channel's send gets its own time from (eachChannel)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var to []channel.View
	for _, v := range s.textChannels(ctx) {
		if v.Capabilities.Push && (featureOn(v, channel.FeatureSync) || featureOn(v, channel.FeaturePushes)) {
			to = append(to, v)
		}
	}
	if len(to) == 0 {
		return
	}
	main := s.isMainOn(ctx, machine, session)
	task := s.taskOfConversation(ctx, machine, session)
	if !main && task == "" {
		return
	}
	sess, ok := s.session(ctx, machine, session)
	if !ok || sess.WokeByTask && !main || s.trackPolicy(ctx, spaceOf(sess)).Redact {
		return // the runs of a space that redacts stay off the channels (health.go)
	}
	asked, answer, ok := s.channelLastTurn(ctx, machine, session)
	if !ok {
		return
	}
	var ids []string
	for _, v := range to {
		switch {
		case strings.Contains(asked, `title="`+v.Name+`机器人"`):
			continue // its own message: answered by the run
		case main && featureOn(v, channel.FeatureSync):
		case task != "" && featureOn(v, channel.FeaturePushes):
		default:
			continue
		}
		ids = append(ids, v.ID)
	}
	if len(ids) == 0 {
		return
	}
	l := s.botLang(ctx)
	head := i18n.T(l, "assistant-channels_plugin.main_chat")
	if !main {
		head = i18n.T(l, "assistant-channels_plugin.scheduled_task", i18n.Args{"task": task})
	} else if asked != "" {
		head += i18n.T(l, "assistant-channels_plugin.asked_elsewhere", i18n.Args{"asked": clip(oneLine(stripContext(asked)), 80)})
	}
	eachChannel(parent, ids, func(ctx context.Context, id string) {
		_ = s.channelTell(ctx, id, "", head+"\n\n"+answer, channel.OutPush)
	})
}

// channelLastTurn is the conversation's last turn: what was asked and its answer (false when it has no answer).
func (s *Service) channelLastTurn(ctx context.Context, machine, session string) (string, string, bool) {
	asked, answer, _, ok := s.channelLastTurnOf(ctx, machine, session)
	return asked, answer, ok
}

// channelLastTurnOf is channelLastTurn with what tells this turn from another with the same words: its last item's ID
// (else its time), so two runs that asked and answered alike are still two turns.
func (s *Service) channelLastTurnOf(ctx context.Context, machine, session string) (string, string, string, bool) {
	var res struct {
		Items []proto.Item `json:"items"`
	}
	if err := s.call(ctx, machine, DeviceSessionItems, map[string]any{"session_id": session, "turns": 1, "lazy_images": true}, &res); err != nil {
		return "", "", "", false
	}
	asked := ""
	for _, it := range res.Items {
		if it.Role == "user" && it.Kind == proto.KindText && asked == "" {
			asked = strings.TrimSpace(it.Text)
		}
	}
	var texts []string
	for _, p := range channel.Answer(res.Items) {
		texts = append(texts, p.Text)
	}
	answer := strings.TrimSpace(strings.Join(texts, "\n\n"))
	turn := ""
	if n := len(res.Items); n > 0 {
		if turn = res.Items[n-1].ID; turn == "" {
			turn = res.Items[n-1].TS.UTC().Format(time.RFC3339Nano)
		}
	}
	return asked, answer, turn, answer != ""
}

// isMainOn: session on machine is the main conversation.
func (s *Service) isMainOn(ctx context.Context, machine, session string) bool {
	cfg := s.settings(ctx)
	return cfg.Main != "" && cfg.Main == session && cfg.MachineID == machine
}

// taskOfConversation is the name of the scheduled task whose own conversation this is, or "".
func (s *Service) taskOfConversation(ctx context.Context, machine, session string) string {
	for _, t := range s.taskViews(ctx) {
		if t.RunSessionID == session && t.RunMachineID == machine {
			return t.Label
		}
	}
	return ""
}

// stripContext leaves out the context blocks of a message (what the user wrote is after them); a block left open
// ends it.
func stripContext(s string) string {
	s = contextBlockRe.ReplaceAllString(s, "")
	if loc := contextOpenRe.FindStringIndex(s); loc != nil {
		s = s[:loc[0]]
	}
	return strings.TrimSpace(s)
}

// contextBlockRe and contextOpenRe are a <persona-context> block.
var (
	contextBlockRe = lazyre.New(`(?s)<` + compat.ContextPattern() + `\b[^>]*>.*?</` + compat.ContextPattern() + `>`)
	contextOpenRe  = lazyre.New(`<` + compat.ContextPattern() + `\b`)
)

func (s *Service) channelSend(ctx context.Context, id, ref, text, kind, replyTo string) error {
	return s.chans.domain.Send(ctx, id, channel.SendParams{Ref: ref, Text: deeplink.Whole(s.webBase(ctx), text), Kind: kind, ReplyTo: replyTo})
}

func (a channelDomainHost) Channel(ctx context.Context, id string) (channel.View, bool, error) {
	return a.s.pluginChannelNow(ctx, id)
}

func (a channelDomainHost) Images(ctx context.Context, id, text string) (string, []channel.Blob) {
	return a.s.channelImages(ctx, id, text)
}

func (a channelDomainHost) SendPart(ctx context.Context, id string, part channel.SendParams, images []channel.Blob) error {
	params := map[string]any{"channel": id, "ref": part.Ref, "text": part.Text, "kind": part.Kind, "reply_to": part.ReplyTo}
	if len(images) > 0 {
		params["images"] = images
	}
	return a.s.appCall(ctx, AppChannels, ChannelsSend, params, nil)
}
