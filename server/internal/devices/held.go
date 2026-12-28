package devices

// The manager keeps messages in held_operations when their computer is away
// (NodeCall.Hold), a native interaction refused a direct send before delivery
// (InteractionHold), or earlier messages are waiting in the same queue. It answers
// CodeHeld: the hub tells the app it goes later, and every client draws it on the session's row
// (proto.Session.Undelivered with Computer set, read through HeldMessages). Once the node is back (configured and
// listed) the held calls go at once, per session in the order they were held, each exactly as the hub sent it: Call
// again with its caller, submission and share authority, under the same client_msg_id. Sent, a message leaves the row.
//
// Only a try known to have written nothing goes again by itself.
// A try whose outcome is unknown (the connection dropped with it out, its time ran out, the node said delivered
// "unknown", the manager stopped during it) never does: it fails as unclear, and the later ones of its session wait
// behind it until the owner retries or deletes it, or its transcript, read once per connection, has a line the node
// tied to its client_msg_id (it did arrive: it leaves the rows). A delivery is judged on the node's call alone: refused when the
// node refused it or it was never asked (its preparation here failed), with why; delivered once the node took it.
// A message still waiting for its computer a day after it was held fails as expired (not one behind a message that may
// have arrived: that one waits for the owner). Retry and Delete are the owner's
// (POST …/held/{msg}/retry, DELETE …/held/{msg}; the assistant's undelivered routes end here for older apps).

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/bus"
	"github.com/shannon0321/jarvis/server/internal/devices/heldbox"
	"github.com/shannon0321/jarvis/server/internal/devices/inputdelivery"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

type heldBook struct {
	once  sync.Once
	queue *heldbox.Book
	now   func() time.Time
	tick  time.Duration
}

type heldClock func() time.Time

func (c heldClock) Now() time.Time { return c() }

func (d *Devices) heldQueue() *heldbox.Book {
	h := &d.held
	h.once.Do(func() {
		var store heldbox.Store
		if s := d.heldStore(); s != nil {
			store = heldStorage{s}
		}
		h.queue = heldbox.New(heldbox.Dependencies{
			Store: store, Clock: heldClock(func() time.Time {
				if h.now != nil {
					return h.now()
				}
				return time.Now()
			}),
			AdmitAttempt: func(ctx context.Context, machine, session string) (context.Context, func(), error) {
				raw, _ := json.Marshal(proto.SessionEchoParams{SessionID: session})
				return d.admitAgentInput(ctx, machine, "session.send", raw)
			},
			Machine: d.heldMachine, Changed: d.heldChanged, Deliver: func(ctx context.Context, raw json.RawMessage, lang string, checkUnseen bool) (heldbox.Outcome, string) {
				outcome, reason := d.heldDeliver(ctx, raw, lang, checkUnseen)
				return heldDeliveryOutcome(outcome), reason
			}, Logf: d.logf,
			Dispatch: func(run func()) {
				d.workers.Add(1)
				go func() {
					defer d.workers.Done()
					run()
				}()
			},
		})
	})
	return h.queue
}

func (d *Devices) heldLoad(ctx context.Context) bool { return d.heldQueue().Load(ctx) }

func (d *Devices) heldLoop(ctx context.Context) {
	d.heldQueue().Run(ctx, cmp.Or(d.held.tick, 15*time.Second))
}

var heldListWait = 2 * time.Minute // wait for the node's session list after reconnecting
const heldSendTimeout = heldbox.SendTimeout

var errEchoStatusUnsupported = errors.New("node does not support held-message echo checks")

// codeHeldNotKept: an eligible message that had to wait behind held ones could not be kept (the store failed);
// nothing was typed.
const codeHeldNotKept = "held_not_kept"

// codeHeldFull: a message that would be held was refused, nothing typed: its session holds heldPerSession already.
const codeHeldFull = "held_full"

// codeHeldAhead: a message kept in order (NodeCall.Ordered) without Hold was refused, nothing typed, while older ones
// of its session are held: it would have overtaken them.
const codeHeldAhead = "held_ahead"

// HeldWakeSessions is assistant.Devices': what these sessions' held messages wait for may have ended (an owner's card on
// them or their logical conversation), so theirs go now if they can, not at the next heldTick; no other is looked at.
func (d *Devices) HeldWakeSessions(machine string, ids []string) { d.heldWakeOnly(machine, ids) }

func (d *Devices) HeldWake() { d.heldQueue().WakeAll() }

func (d *Devices) heldWake(machine string) { d.heldWakeOnly(machine, nil) }

func (d *Devices) heldWakeOnly(machine string, only []string) {
	d.heldQueue().Wake(machine, only)
}

// heldChanged has machine's rows published again with what is held for them now (Options.HeldChanged).
func (d *Devices) heldChanged(machine string) {
	if f := d.opts.HeldChanged; f != nil {
		go f(machine)
	}
}

type heldEnvelope struct {
	devicewire.NodeCall
	Interaction bool `json:"interaction_guarded,omitempty"`
}

// heldCall is a session.send the hub marked as one that must not overtake held messages (NodeCall.Ordered), or that
// the manager may hold (NodeCall.Hold), as it would be kept.
type heldCall struct {
	machine, session, id string
	lang                 i18n.Lang
	hold                 bool         // it may be held (Hold); else only kept in order (Ordered)
	call                 heldEnvelope // as it came, but for Hold, TimeoutMS and Request
}

// heldCallOf is p as a call kept in order behind held messages, or held; nil when it is neither: not a session.send
// the hub marked, without a session or its own client_msg_id, or no store to keep it in.
func (d *Devices) heldCallOf(ctx context.Context, m *Machine, p devicewire.NodeCall) *heldCall {
	if p.Method != "session.send" || p.Hold == nil && !p.Ordered || d.heldStore() == nil {
		return nil
	}
	var ids struct {
		SessionID string `json:"session_id"`
		ID        string `json:"client_msg_id"`
	}
	if json.Unmarshal(p.Params, &ids) != nil || ids.SessionID == "" || ids.ID == "" {
		return nil
	}
	call := p
	// Kept without what made it held or ordered: its delivery is the call itself, never held or refused again.
	call.Hold, call.Ordered, call.TimeoutMS, call.Request = nil, false, 0, ""
	c := &heldCall{machine: m.cfg.ID, session: ids.SessionID, id: ids.ID, lang: i18n.From(ctx), call: heldEnvelope{NodeCall: call}}
	if p.Hold != nil {
		c.hold, c.lang = true, i18n.Lang(p.Hold.Lang)
	}
	return c
}

// heldNotWritten: err proves the call wrote nothing to the node. Only such a call may be held, or sent again by
// itself; anything less sure is taken as one that may have arrived. What proves it:
//   - errOffline: callOnce found no connection, or one already closed, before the call;
//   - rpc.ErrNotSent: marked only where nothing was written yet (the call's wait for the connection, for the writer or
//     the reload ending first; the connection closing while the call waited to write);
//   - rpc.ErrSuspended: refused before the call was registered;
//   - a hop further on answering machine_offline (it never went out there);
//   - a node that starts again answering node_restarting (refused before any of it started).
//
// Everything Call codes machine_offline (the hub's 503 node_unreachable, delivered "none") is one of these: on this
// path rpc.ErrClosed comes only as NotSent(ErrClosed) or as ErrDropped. Not taken: a bare ErrClosed (a wrapper that
// lost ErrDropped's identity would make a possible delivery look unwritten), and rpc.ErrNotWritten alone, which a
// writer's own context error after part of a frame went out (websocket.NetConn) also yields.
func heldNotWritten(err error) bool {
	if errors.Is(err, errOffline) || errors.Is(err, rpc.ErrNotSent) || errors.Is(err, rpc.ErrSuspended) {
		return true
	}
	var re *rpc.Error
	return errors.As(err, &re) && (re.Code == devicewire.CodeMachineOffline || re.Code == nodeproto.CodeRestarting)
}

// heldMayHold: a call that failed with err is held. Not when its caller went away (cancelled): nobody waits for the
// answer, and its retry is held then.
func heldMayHold(err error) bool { return heldNotWritten(err) && !errors.Is(err, context.Canceled) }

// holdBehind holds c without calling the node when it must not overtake what its session holds (a message waiting,

func (d *Devices) holdBehind(ctx context.Context, c *heldCall) error {
	if !d.heldLoad(ctx) {
		return nil // cannot tell: as before
	}
	held, blocked := d.heldQueue().Behind(c.machine, c.session, c.id, c.call.InteractionHold != nil)
	switch {
	case held:
		msg := d.heldQueue().Message(c.machine, c.session, c.id, c.lang, func() string { return d.heldComputer(c.machine) })
		return heldAnswer(&msg)
	case !blocked:
		return nil
	case !c.hold:
		return &rpc.Error{Code: codeHeldAhead, Message: i18n.T(c.lang, "devices-held.ahead"), Data: json.RawMessage(`{"delivered":"none"}`)}
	}
	if err := d.hold(ctx, c); err != nil {
		return err
	}
	// Not kept, and it must not go before the ones waiting: nothing was typed, the app may try again.
	return &rpc.Error{Code: codeHeldNotKept, Message: i18n.T(c.lang, "devices-held.not_kept"),
		Data: json.RawMessage(`{"delivered":"none"}`)}
}

// hold keeps c and answers CodeHeld when it was kept.
func (d *Devices) hold(ctx context.Context, c *heldCall) error {
	msg, err := d.heldQueue().Hold(ctx, c.machine, c.session, c.id, c.lang,
		func() string { return d.heldComputer(c.machine) },
		func() ([]byte, error) { return json.Marshal(c.call) })
	if err == heldbox.ErrFull {
		return &rpc.Error{Code: codeHeldFull, Message: i18n.T(c.lang, "devices-held.full"), Data: json.RawMessage(`{"delivered":"none"}`)}
	}
	if msg == nil {
		return nil
	}
	return heldAnswer(msg)
}

func heldAnswer(msg *proto.UndeliveredMessage) error {
	data, _ := json.Marshal(devicewire.HeldAnswer{Delivered: "later", Undelivered: msg})
	return &rpc.Error{Code: devicewire.CodeHeld, Message: msg.Error, Data: data}
}

// heldComputer is what machine is called now.
func (d *Devices) heldComputer(machine string) string {
	if m := d.machineByID(machine); m != nil {
		return m.name()
	}
	return machine
}

// HeldMessages returns the held messages for the machine's sessions, oldest first.
func (d *Devices) HeldMessages(machine string, lang i18n.Lang) map[string][]proto.UndeliveredMessage {
	return d.heldQueue().Messages(machine, lang, func() string { return d.heldComputer(machine) })
}

type heldMachine struct {
	devices *Devices
	machine *Machine
}

func (d *Devices) heldMachine(id string) heldbox.Machine {
	if m := d.machineByID(id); m != nil {
		return heldMachine{d, m}
	}
	return nil
}

func (m heldMachine) Availability(session string) (time.Time, bool) { return m.machine.heldOn(session) }
func (m heldMachine) InteractionPending(session string) bool {
	return m.devices.hasInteraction(m.machine, session)
}
func (m heldMachine) SessionWorking(session string) bool { return m.machine.sessionWorking(session) }
func (m heldMachine) SessionsRevision() uint64           { return m.machine.sessionsRevision() }
func (m heldMachine) Echo(ctx context.Context, session, id string) (proto.SessionEchoState, error) {
	return heldEchoState(ctx, m.machine, session, id)
}

// heldOn is what m's node offers a held message to session now. listed: the start of the connection whose current
// list has the session, whatever its status (the node resumes a stopped one); zero when not connected or not listed.
// ready: a message may go: listed, or heldListWait into the connection without it, and the node's answer decides.
// Right after the handshake an Agent of a runtime is not back yet: sent then, the message would be refused for a
// session that is there a second later.
func (m *Machine) heldOn(session string) (listed time.Time, ready bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.peer == nil {
		return time.Time{}, false
	}
	select {
	case <-m.peer.Done():
		return time.Time{}, false
	default:
	}
	if m.sessionsListed {
		for i := range m.sessions { // by index: a range value copies every (large) session it passes
			if m.sessions[i].SessionID == session {
				return m.connectedAt, true
			}
		}
	}
	return time.Time{}, !m.connectedAt.IsZero() && time.Since(m.connectedAt) >= heldListWait
}

func (m *Machine) sessionWorking(id string) bool {
	row, ok := m.session(id)
	return ok && (row.Status == proto.StatusWorking || row.Status == proto.StatusBlocked || row.Starting)
}

// heldEchoState falls back to the latest turns on older nodes and when the new check has no evidence. A page can
// only prove arrival through a matching client_msg_id on a user item.
func heldEchoState(ctx context.Context, m *Machine, session, id string) (proto.SessionEchoState, error) {
	if m == nil {
		return proto.EchoUnknown, errOffline
	}
	var status proto.SessionEchoStatus
	err := m.call(ctx, proto.MethodSessionEchoStatus, proto.SessionEchoParams{SessionID: session, ClientMsgID: id}, &status)
	if err != nil && !errors.Is(err, errEchoStatusUnsupported) {
		return proto.EchoUnknown, err
	}
	if status.State == proto.EchoKnownUnseen || status.State == proto.EchoSeen {
		return status.State, nil
	}
	var page struct {
		Items []proto.Item `json:"items"`
	}
	err = m.call(ctx, "session.items", map[string]any{"session_id": session, "turns": 3, "lazy_images": true}, &page)
	if err == nil && slices.ContainsFunc(page.Items, func(it proto.Item) bool { return it.Role == "user" && it.ClientMsgID == id }) {
		return proto.EchoSeen, nil
	}
	return proto.EchoUnknown, err
}

// heldTry is a held message's delivery, in its context (heldDeliveryKey): callNode notes whether it called the node
// and what that call answered, so the outcome is judged on the node's call alone.
type heldTry struct {
	called      bool
	checkUnseen bool
	err         error
}

// heldDeliveryKey marks a held message's delivery in its context (a *heldTry): its share receipt is settled only by an
// outcome that is final (callNode).
type heldDeliveryKey struct{}

// heldDeliver sends held call raw as the hub sent it (its caller, submission and share authority with it), and says
// what came of it, judged on the node's call alone: stopped before the node was asked (its preparation here failed),
// nothing was written and it is refused, with why; the node took it, it was delivered whatever came after.
func (d *Devices) heldDeliver(ctx context.Context, raw json.RawMessage, lang string, checkUnseen bool) (heldOutcome, string) {
	l := i18n.Lang(lang)
	var p devicewire.NodeCall
	if err := json.Unmarshal(raw, &p); err != nil {
		return heldRefused, heldReason(l, err)
	}
	p.Hold, p.Ordered = nil, false // never held or refused again by its own delivery (rows kept before this said ordered)
	cctx, cancel := context.WithTimeout(ctx, heldSendTimeout)
	defer cancel()
	if p.Caller != nil && p.Caller.CredentialID != "" {
		id := p.Caller.CredentialID
		if d.heldQueue().Revoked(id) {
			return heldSignedOut, ""
		}
		if d.opts.Hub == nil {
			return heldNotSent, ""
		}
		revoked, err := bus.CredentialRevoked(cctx, d.opts.Hub.Call, id)
		if err != nil {
			d.logf("check held message's device credential: %v", err)
			return heldNotSent, ""
		}
		if revoked {
			d.heldCredentialRevoked(id)
			return heldSignedOut, ""
		}
	}
	try := &heldTry{checkUnseen: checkUnseen}
	cctx = i18n.With(context.WithValue(cctx, heldDeliveryKey{}, try), l)
	_, err := d.callNode(cctx, p)
	switch {
	case !try.called && (ctx.Err() != nil || inputdelivery.PendingRefusal(err)):
		return heldNotSent, "" // the manager stopping before the node was asked: it waits again
	case !try.called:
		return heldRefused, heldReason(l, err)
	case try.err == nil:
		return heldDelivered, "" // the node took it (an answer too large to pass on comes after)
	}
	return heldOutcomeOf(try.err)
}

// heldReason is why a held message was refused, in words: the node's (or the manager's coded) message, else that it
// could not be made ready here.
func heldReason(l i18n.Lang, err error) string {
	var re *rpc.Error
	if errors.As(err, &re) && cmp.Or(re.Message, re.Code) != "" {
		return textfmt.Clip(textfmt.OneLine(cmp.Or(re.Message, re.Code)), 300)
	}
	return i18n.T(l, "devices-held.not_prepared")
}

type heldOutcome = inputdelivery.Outcome

const (
	heldDelivered   = inputdelivery.OutcomeDelivered
	heldNotSent     = inputdelivery.OutcomeNotSent
	heldBusy        = inputdelivery.OutcomeBusy
	heldRefused     = inputdelivery.OutcomeRefused
	heldUnclear     = inputdelivery.OutcomeUnclear
	heldEchoUnknown = inputdelivery.OutcomeEchoUnknown
	heldSignedOut   = inputdelivery.OutcomeSignedOut
)

// heldOutcomeOf is what a node call that ended with err did, and the node's words for a refusal.
func heldOutcomeOf(err error) (heldOutcome, string) {
	return inputdelivery.ClassifyOutcome(err, heldNotWritten(err), errors.Is(err, errEchoStatusUnsupported))
}

func heldDeliveryOutcome(outcome heldOutcome) heldbox.Outcome {
	switch outcome {
	case heldDelivered:
		return heldbox.Delivered
	case heldNotSent:
		return heldbox.NotSent
	case heldBusy:
		return heldbox.Busy
	case heldRefused:
		return heldbox.Refused
	case heldEchoUnknown:
		return heldbox.EchoUnknown
	case heldSignedOut:
		return heldbox.SignedOut
	default:
		return heldbox.Unclear
	}
}

var (
	// errHeldSendingNow: the message is being sent this moment: Delete could not take it back.
	errHeldSendingNow = i18n.Err("devices-held.sending_now")
	// errHeldStore: the store did not take the change.
	errHeldStore     = i18n.Err("devices-held.store_failed")
	errHeldSignedOut = i18n.Err("undelivered.signed_out")
)

func heldError(err error) error {
	switch err {
	case heldbox.ErrSendingNow:
		return errHeldSendingNow
	case heldbox.ErrStore:
		return errHeldStore
	case heldbox.ErrSignedOut:
		return errHeldSignedOut
	default:
		return err
	}
}

func (d *Devices) heldRetry(ctx context.Context, machine, session, id string) (bool, error) {
	found, err := d.heldQueue().Retry(ctx, machine, session, id)
	return found, heldError(err)
}

func (d *Devices) heldDelete(ctx context.Context, machine, session, id string) (bool, error) {
	found, err := d.heldQueue().Delete(ctx, machine, session, id)
	return found, heldError(err)
}

// heldRPCError is a Retry's or Delete's error for the assistant's routes: coded, in ctx's language.
func heldRPCError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	code := proto.CodeHeldUnavailable
	if errors.Is(err, errHeldSendingNow) || errors.Is(err, errHeldSignedOut) {
		code = "conflict"
	}
	return &rpc.Error{Code: code, Message: i18n.Localize(err, i18n.From(ctx).Or(i18n.Default))}
}

// HeldRetry is assistant.Devices'.
func (d *Devices) HeldRetry(ctx context.Context, sid, msg string) (bool, error) {
	found, err := d.heldRetry(ctx, "", sid, msg)
	return found, heldRPCError(ctx, err)
}

// HeldDelete is assistant.Devices'.
func (d *Devices) HeldDelete(ctx context.Context, sid, msg string) (bool, error) {
	found, err := d.heldDelete(ctx, "", sid, msg)
	return found, heldRPCError(ctx, err)
}
