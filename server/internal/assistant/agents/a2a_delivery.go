package agents

// The delivery worker brings each stored message to its target as soon as the target can take it:
//
//   - a running session (working, idle, or busy with background work) gets it through the node's ordinary send, which
//     each harness takes at once: mid-turn where it can (Claude's input queue, Codex turn/steer, Antigravity),
//     as a new turn otherwise;
//   - a session that ended without the owner's Stop is resumed with the message as its first input (session.start
//     resume_delegated: the node rechecks that only an owner's Stop refuses it);
//   - a session the owner stopped, closed or archived does not get it, and the sender is told (a2aBounce).
//
// A refusal that says nothing was delivered (the computer offline, a harness that takes input only between turns)
// keeps the message waiting, tried again with growing pauses, for a day; one that can never pass fails it at once. A
// delivery whose outcome is unknown is confirmed by its echo in the target's conversation. One sender's messages to a
// session arrive in the order they were sent: a message waits while an earlier one to the same session is on its way.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

func deliveryCausal(ctx context.Context, c managerstore.CausalLineage) context.Context {
	if c.Trust == "" {
		c.DispatchGen, c.Trust = 1, string(hookwire.TrustInternal)
	}
	return managerstore.WithCausal(ctx, c)
}

const (
	// a2aConfirmFor: a delivery whose echo is not seen this long after the attempt is given up as unconfirmed.
	a2aConfirmFor = 10 * time.Minute
	// a2aWaitFor: how long a message waits for a target that cannot take it yet.
	a2aWaitFor = 24 * time.Hour
	// a2aResumeRefusals: a resume its computer refused this many times running is given up (past a start's settling).
	a2aResumeRefusals = 8
)

func (s *Domain) RunDelivery(ctx context.Context) {
	// A new delivery wakes us immediately. Recheck a quiet store within one
	// claim lease, even if a wake was missed during a database replacement.
	wait := time.Second
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.clock.After(wait):
		case <-s.wake:
		}
		wait = time.Second
		cfg := s.config(ctx)
		if cfg.Disabled {
			continue
		}
		st, err := s.store()
		if err != nil {
			continue
		}
		rows, err := st.A2AClaim(ctx, 12)
		if err != nil {
			s.logf("A2A delivery: %v", err)
			continue
		}
		if len(rows) == 0 {
			if next, err := st.A2ANextCheck(ctx); err == nil {
				wait = 8 * time.Second
				if !next.IsZero() {
					wait = min(wait, max(time.Second, next.Sub(s.clock.Now())))
				}
			}
			continue
		}
		var workers sync.WaitGroup
		for _, r := range rows {
			workers.Go(func() {
				ctx, cancel := s.clock.WithTimeout(ctx, a2aAttempt)
				defer cancel()
				m, err := decodeMessage(&r, nil)
				if err == nil {
					err = s.process(ctx, st, cfg, m)
				}
				if err != nil && !errors.Is(err, errA2AConflict) && ctx.Err() == nil {
					s.logf("A2A %s: %v", r.ID, err)
				}
			})
		}
		workers.Wait()
	}
}

// ProcessMessage runs one delivery step of a stored message now.
func (s *Domain) ProcessMessage(ctx context.Context, id string) error {
	st, err := s.store()
	if err != nil {
		return err
	}
	m, err := decodeMessage(st.A2AGet(ctx, id))
	if err != nil || m == nil {
		return err
	}
	return s.process(ctx, st, s.config(ctx), m)
}

func (s *Domain) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// a2aDeliveryID is the client_msg_id message id is delivered under, and the relay id its text carries.
func a2aDeliveryID(id string) string { return proto.A2ADeliveryPrefix + id }

// process takes message m one step further.
func (s *Domain) process(ctx context.Context, st Store, cfg assistantwire.A2AConfig, m *message) error {
	if m.settled() || m.Text == "" {
		return nil
	}
	if m.Start != nil && m.Start.Pending {
		return s.deliverLaunch(ctx, st, m)
	}
	before := m.Input
	if err := s.advanceSend(ctx, st, cfg, m); err != nil {
		return err
	}
	return s.reportSend(ctx, st, m, before)
}

// advanceSend records one step. The tool returns its own result. Only background
// work and calls whose caller has gone away need a separate notice.
func (s *Domain) advanceSend(ctx context.Context, st Store, cfg assistantwire.A2AConfig, m *message) error {
	if m.Held || m.State == a2aSending || m.State == a2aUncertain {
		return s.a2aObserveDelivery(ctx, st, m)
	}
	to := m.target()
	if s.a2aEndpointClosed(ctx, cfg, to) {
		return s.fail(ctx, st, m, "that session was deleted or archived")
	}
	if !s.a2aAllowed(ctx, cfg, to) {
		return s.wait(ctx, st, m, "that session is not open to other Agents now")
	}
	if s.machines.Offline(s.nodes.ExecutionMachine(ctx, to)) {
		return s.wait(ctx, st, m, "its computer is offline; Persona delivers it when that computer is back")
	}
	sess, ok, err := s.nodes.Session(ctx, to.Machine, to.Session)
	if err != nil || !ok {
		return s.wait(ctx, st, m, "Persona cannot read that session's state now")
	}
	if err := s.a2aReachable(ctx, to, sess, m.Owner); err != nil {
		return s.fail(ctx, st, m, err.Error())
	}
	if earlier, err := st.A2AEarlier(ctx, m.Owner, to.Machine, to.Session, m.Created); err != nil || earlier {
		return s.wait(ctx, st, m, "an earlier message of yours to that session goes first")
	}
	if a2aEnded(sess) {
		return s.a2aResume(ctx, st, m, sess)
	}
	return s.a2aDeliver(ctx, st, m, sess)
}

func (s *Domain) reportSend(ctx context.Context, st Store, m *message, before proto.InputReceipt) error {
	if m.State == a2aFailed || m.State == a2aObserved && m.Input.State == proto.InputUnconfirmed ||
		m.Input.State == proto.InputHeld && before != m.Input {
		return s.a2aBounce(ctx, st, m)
	}
	return nil
}

// a2aEndpointClosed: session ref was deleted, archived or hidden: it takes no messages any more.
func (s *Domain) a2aEndpointClosed(ctx context.Context, cfg assistantwire.A2AConfig, ref Ref) bool {
	if !s.a2aMachineAllowed(ctx, cfg, ref.Machine) {
		return false
	}
	if s.visibility.Deleted(ctx, ref) || s.visibility.Archived(ctx, ref) {
		return true
	}
	row, ok, err := s.nodes.Session(ctx, ref.Machine, ref.Session)
	return err == nil && ok && (row.Archived || row.IsDeleted() || row.HiddenByDirectory() || s.visibility.HiddenByDirectory(ref.Machine, row))
}

// a2aDeliver sends m to running session sess.
func (s *Domain) a2aDeliver(ctx context.Context, st Store, m *message, sess proto.Session) error {
	to := m.target()
	source := s.a2aSource(ctx, m)
	text := a2aText(m, source, s.a2aSessionEntry(ctx, to.Machine, sess))
	m.State, m.Attempted = a2aSending, s.clock.Now().UTC()
	m.PeerTarget = sess.SourceKind == proto.SourceClaudeDesktop
	if err := s.save(ctx, st, m, a2aAttempt+time.Second); err != nil {
		return err // another attempt is under way
	}
	params := map[string]any{"session_id": to.Session, "text": text, "client_msg_id": a2aDeliveryID(m.ID),
		"message_source": source}
	proof := m.Permission
	if proof.Valid() && proof.Session == m.SourceSession && m.Attempted.Sub(proof.At).Abs() <= time.Minute {
		ctx = devicewire.WithSourcePermission(ctx, proof)
	} else {
		ctx = devicewire.WithSourcePermission(ctx, proto.SourcePermission{})
	}
	var receipt a2aDeliveryReceipt
	err := s.nodes.Call(deliveryCausal(ctx, m.Causal), to.Machine, assistantwire.DeviceSessionSend, params, &receipt)
	return s.a2aDeliveryAnswered(ctx, st, m, false, receipt, err)
}

type a2aDeliveryReceipt struct {
	Held   bool               `json:"held_for_interaction"`
	Queued bool               `json:"queued"`
	Input  proto.InputReceipt `json:"input_receipt"`
}

func (s *Domain) a2aDeliveryAnswered(ctx context.Context, st Store, m *message, resumed bool, receipt a2aDeliveryReceipt, err error) error {
	ctx, cancel := s.clock.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if err == nil && receipt.Held {
		m.State, m.Held = a2aQueued, true
		m.Why = "waiting for the owner's open request to be answered or closed"
		return s.save(ctx, st, m, 8*time.Second)
	}
	if input := DeliveryEvidence(receipt.Input, err); input.State != "" || m.PeerTarget && err == nil {
		if input.State == "" {
			input.State = proto.InputUnconfirmed
		}
		return s.saveReceipt(ctx, st, m, input)
	}
	if err == nil && receipt.Queued {
		return s.awaitQueuedEcho(ctx, st, m)
	}
	return s.a2aAnswered(ctx, st, m, resumed, err)
}

// Start the confirmation window when the node takes the input. An interaction hold can outlast it.
func (s *Domain) awaitQueuedEcho(ctx context.Context, st Store, m *message) error {
	m.State, m.Held, m.Why = a2aUncertain, false, ""
	m.Attempted = s.clock.Now().UTC()
	return s.save(ctx, st, m, 2*time.Second)
}

// a2aResume resumes ended session sess with m as its first input.
func (s *Domain) a2aResume(ctx context.Context, st Store, m *message, sess proto.Session) error {
	to := m.target()
	source := s.a2aSource(ctx, m)
	text := a2aText(m, source, s.a2aSessionEntry(ctx, to.Machine, sess))
	m.State, m.Attempted = a2aSending, s.clock.Now().UTC()
	if err := s.save(ctx, st, m, s.startTimeout()+time.Minute); err != nil {
		return err
	}
	params := map[string]any{"resume_session_id": to.Session, "prompt": text, "resume_automatic": true,
		"resume_delegated": true, "client_msg_id": a2aDeliveryID(m.ID), "message_source": source}
	go func(m message) {
		ctx, cancel := s.clock.WithTimeout(s.runContext(), s.startTimeout())
		defer cancel()
		var out struct {
			Session proto.Session
			a2aDeliveryReceipt
		}
		err := s.nodes.Resume(deliveryCausal(ctx, m.Causal), to.Machine, params, &out)
		resumed := out.Session.SessionID
		if err == nil && (resumed != "" && resumed != to.Session || out.Session.StartError != "") {
			err = errors.New(textfmt.FirstNonEmpty(out.Session.StartError, "the session came back under another id"))
		}
		before := m.Input
		if err = s.a2aDeliveryAnswered(ctx, st, &m, true, out.a2aDeliveryReceipt, err); err == nil {
			err = s.reportSend(ctx, st, &m, before)
		}
		if err != nil {
			s.logf("A2A resume %s: %v", m.ID, err)
		}
		s.Wake()
	}(*m)
	return nil
}

// a2aAnswered records how the target's computer answered a send or (resumed) a resume:
//
//   - taken: delivered;
//   - refused for good (a missing working directory or a session that takes no messages from Agents; for a resume,
//     the owner's Stop the node confirms, or a session it cannot find or resume): failed, and the sender is told;
//   - refused for now: waiting, tried again with growing pauses until it is a day old, or, for a resume, until its
//     computer refused a2aResumeRefusals times running. A send refused because the session ended as it ran
//     (agent_stopped, or a companion's unsupported for an ended thread) is looked at again soon, when the session's
//     row decides between a resume and the owner's Stop;
//   - an outcome the node could not tell: uncertain, for its echo to decide.
func (s *Domain) a2aAnswered(ctx context.Context, st Store, m *message, resumed bool, err error) error {
	code := a2aRefusalCode(err)
	why := ""
	if err != nil {
		why = textfmt.Clip(textfmt.OneLine(err.Error()), 300)
	}
	next := 2 * time.Second
	switch {
	case err == nil:
		m.State, m.Why = a2aDelivered, ""
	case resumed && code == proto.CodeAgentStopped:
		m.State, m.Why = a2aFailed, errA2AOwnStop.Error()
	case code == proto.CodeWorkdirGone || code == proto.CodeNoFolder || resumed && a2aResumeImpossible(code):
		m.State, m.Why = a2aFailed, why
		if resumed {
			m.Why = "that session cannot be resumed: " + why
		}
	case !resumed && (code == "read_only" || code == "peer_unsupported"):
		m.State, m.Why = a2aFailed, "that session does not take messages from Agents: "+why
	case s.a2aNoDelivery(err):
		m.Tries++
		m.State, m.Why, next = a2aQueued, why, a2aBackoff(m.Tries)
		if !resumed && (code == proto.CodeAgentStopped || code == "unsupported") {
			m.Why = "that session ended as the message went; Persona resumes it"
		}
		if s.clock.Now().Sub(m.Created) > a2aWaitFor {
			m.State, m.Why = a2aFailed, "Persona could not deliver it for a day: "+why
		} else if resumed && code == "resume_not_allowed" && m.Tries >= a2aResumeRefusals {
			m.State, m.Why = a2aFailed, "its computer keeps refusing to resume that session: "+why
		}
	default:
		m.State = a2aUncertain
	}
	return s.save(ctx, st, m, next)
}

// a2aRefusalCode is the node's refusal code of err, "" for any other error.
func a2aRefusalCode(err error) string {
	var re *rpc.Error
	if errors.As(err, &re) {
		return re.Code
	}
	return ""
}

// a2aResumeImpossible covers terminal refusals specific to resume: the session is gone, or its runtime cannot resume it.
// A resume_not_allowed refusal waits up to a2aResumeRefusals times, giving the session's row time to settle.
func a2aResumeImpossible(code string) bool {
	switch code {
	case "runtime_session", "not_found", "invalid_request", "unsupported":
		return true
	}
	return false
}

// a2aBackoff is the pause before the next try of a message refused tries times.
func a2aBackoff(tries int) time.Duration {
	return min(2*time.Second<<min(tries, 10), 5*time.Minute)
}

// a2aNoDelivery: err says the message did not reach the target's harness, so a later try cannot repeat it.
func (s *Domain) a2aNoDelivery(err error) bool {
	if errors.Is(err, apierr.ErrOffline) || errors.Is(err, assistantwire.ErrNoDevice) || errors.Is(err, rpc.ErrNotSent) {
		return true
	}
	var re *rpc.Error
	if !errors.As(err, &re) {
		return false
	}
	return s.nodes.Delivered(re) == "none" || re.Code == devicewire.CodeMachineOffline || re.Code == devicewire.CodeNoDevice ||
		re.Code == proto.CodeAgentStopped
}

// a2aObserveDelivery uses the queue's outcome after a handoff, including a
// crash between committing the hold and receiving its receipt.
func (s *Domain) a2aObserveDelivery(ctx context.Context, st Store, m *message) error {
	if m.Input.State != "" {
		return s.observePeerReceipt(ctx, st, m)
	}
	status, err := st.HeldDeliveryStatus(ctx, a2aDeliveryID(m.ID))
	if err != nil {
		return err
	}
	switch status.State {
	case managerstore.HeldDelivered:
		if m.PeerTarget {
			return s.observePeerReceipt(ctx, st, m)
		}
		m.State, m.Why = a2aDelivered, ""
		return s.save(ctx, st, m, 0)
	case managerstore.HeldWaiting, managerstore.HeldSending:
		if m.Held {
			return nil
		}
		m.State, m.Held, m.Why = a2aQueued, true, "waiting for the target's held input to be delivered"
		return s.save(ctx, st, m, 8*time.Second)
	case managerstore.HeldCancelled:
		return s.fail(ctx, st, m, "the owner removed it from the outbox; send it again if still needed")
	case managerstore.HeldFailed:
		if status.Failure == managerstore.HeldUnconfirmed && m.State != a2aUncertain {
			return s.awaitQueuedEcho(ctx, st, m)
		}
		if m.PeerTarget {
			return s.observePeerReceipt(ctx, st, m)
		}
		switch status.Failure {
		case managerstore.HeldUnclear, managerstore.HeldUnconfirmed:
			return s.a2aConfirm(ctx, st, m)
		default:
			why := textfmt.Clip(textfmt.OneLine(status.Reason), 300)
			if why != "" {
				return s.fail(ctx, st, m, "the outbox refused delivery: "+why)
			}
			return s.fail(ctx, st, m, "the outbox did not deliver it ("+status.Failure+"); resolve the cause and send again")
		}
	default:
		if m.PeerTarget {
			return s.observePeerReceipt(ctx, st, m)
		}
		return s.a2aConfirm(ctx, st, m)
	}
}

// a2aConfirm settles a delivery whose outcome is not known yet by its echo in the target's conversation.
func (s *Domain) a2aConfirm(ctx context.Context, st Store, m *message) error {
	if s.a2aEchoed(ctx, m.target(), a2aDeliveryID(m.ID)) {
		m.State, m.Why = a2aDelivered, ""
		return s.save(ctx, st, m, 0)
	}
	if s.clock.Now().Sub(m.Attempted) >= a2aConfirmFor {
		return s.saveReceipt(ctx, st, m, proto.InputReceipt{State: proto.InputUnconfirmed})
	}
	return nil
}

// a2aEchoed: message id is in session to's conversation.
func (s *Domain) a2aEchoed(ctx context.Context, to Ref, id string) bool {
	var status proto.SessionEchoStatus
	if err := s.nodes.Call(ctx, to.Machine, proto.MethodSessionEchoStatus,
		proto.SessionEchoParams{SessionID: to.Session, ClientMsgID: id}, &status); err == nil && status.State == proto.EchoSeen {
		return true
	}
	var res struct{ Items []proto.Item }
	if s.nodes.Call(ctx, to.Machine, assistantwire.DeviceSessionItems,
		map[string]any{"session_id": to.Session, "turns": 4, "lazy_images": true}, &res) != nil {
		return false
	}
	return slices.ContainsFunc(res.Items, func(it proto.Item) bool {
		return it.Role == "user" && (it.ClientMsgID == id || prompts.RelayMessageID(it.Text) == id)
	})
}

// wait leaves m waiting, with why; a message that waited a2aWaitFor fails with it.
func (s *Domain) wait(ctx context.Context, st Store, m *message, why string) error {
	if s.clock.Now().Sub(m.Created) > a2aWaitFor {
		if m.Start != nil {
			return s.a2aLaunched(ctx, st, m, proto.Session{}, errors.New(why), true)
		}
		return s.fail(ctx, st, m, "it waited a day: "+why)
	}
	if m.Why == why {
		return nil // the claim already set its next look
	}
	m.Why = why
	return s.save(ctx, st, m, 8*time.Second)
}

// fail records a definitive refusal.
func (s *Domain) fail(ctx context.Context, st Store, m *message, why string) error {
	m.State, m.Why = a2aFailed, why
	return s.save(ctx, st, m, 0)
}

// received tells the observe rules of A2AReceived that m reached its session, after that is stored. It is work a rule
// may make no more of (dispatch generation 1), so that two sessions' rules cannot answer each other for ever.
// Persona's own notices are no message between sessions.
func (s *Domain) received(ctx context.Context, m *message) {
	if m.Owner == noticeOwner || m.SourceSession == "" {
		return
	}
	if m.Start == nil {
		s.noteReply(m.source(), m.target())
		if s.peerReplied != nil {
			s.peerReplied(context.WithoutCancel(ctx), m.source(), m.target())
		}
	}
	if s.hooks == nil {
		return
	}
	cause := causalContext(m.Causal)
	cause.DispatchGen = 1
	s.hooks.Received(context.WithoutCancel(ctx), m.target(), cause, hookwire.A2APayload{PeerKind: hookwire.PeerInternal,
		PeerID: m.SourceSession, PeerMachineID: m.SourceMachine, Text: m.Text})
}

// a2aBounce reports a delivery update to the sender. A notice is never bounced.
func (s *Domain) a2aBounce(ctx context.Context, st Store, m *message) error {
	if m.Owner == noticeOwner || m.SourceSession == "" {
		return nil
	}
	ctx, cancel := s.clock.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	to := m.target()
	title := to.Session
	if sess, ok := s.a2aListed(ctx, to); ok {
		title = a2aTitle(sess, to)
	}
	text := prompts.RenderA2AUndelivered(prompts.A2AUndelivered{Title: title, Machine: to.Machine, Session: to.Session,
		Why: m.Why, Text: textfmt.Clip(m.Text, 400), Start: m.Start != nil, Pending: m.Input.State == proto.InputUnconfirmed || m.Input.State == proto.InputHeld})
	key := "undelivered-" + m.ID
	if m.Input.State != "" {
		key += "-" + m.Input.State
	}
	n := &message{A2ARow: managerstore.A2ARow{ID: s.newID(), Owner: noticeOwner, Request: key,
		TargetMachine: m.SourceMachine, TargetSession: m.SourceSession, State: a2aQueued, Causal: m.Causal},
		messageBody: messageBody{Text: text, Notice: true}}
	if err := n.encode(); err != nil {
		return err
	}
	_, err := st.A2ACreate(ctx, n.A2ARow)
	s.Wake()
	return err
}

// DeliveryEvidence preserves a node's per-input evidence. Old peer_held
// errors could refer to a different message, so the legacy code is a hint.
func DeliveryEvidence(receipt proto.InputReceipt, err error) proto.InputReceipt {
	var re *rpc.Error
	if errors.As(err, &re) {
		var data a2aDeliveryReceipt
		_ = json.Unmarshal(re.Data, &data)
		receipt = data.Input
		if receipt.State == "" && (re.Code == "peer_held" || re.Code == "peer_unconfirmed") {
			return proto.InputReceipt{State: proto.InputUnconfirmed}
		}
	}
	switch receipt.State {
	case proto.InputAccepted, proto.InputUnconfirmed, proto.InputVisible:
		return proto.InputReceipt{State: receipt.State}
	case proto.InputExpired:
		return proto.InputReceipt{State: proto.InputExpired, Reason: proto.InputReasonExpired}
	case proto.InputHeld:
		switch receipt.Reason {
		case proto.InputReasonBypass, proto.InputReasonModeMismatch:
			return receipt
		default:
			return proto.InputReceipt{State: proto.InputHeld, Reason: proto.InputReasonPermission}
		}
	}
	return proto.InputReceipt{}
}

func (s *Domain) observePeerReceipt(ctx context.Context, st Store, m *message) error {
	id := a2aDeliveryID(m.ID)
	to := m.target()
	var status proto.SessionEchoStatus
	_ = s.nodes.Call(ctx, to.Machine, proto.MethodSessionEchoStatus,
		proto.SessionEchoParams{SessionID: to.Session, ClientMsgID: id}, &status)
	input := DeliveryEvidence(status.Input, nil)
	if input.State != proto.InputVisible && input.State != proto.InputExpired {
		var res struct{ Items []proto.Item }
		if err := s.nodes.Call(ctx, to.Machine, assistantwire.DeviceSessionItems,
			map[string]any{"session_id": to.Session, "turns": 4, "lazy_images": true}, &res); err == nil &&
			slices.ContainsFunc(res.Items, func(it proto.Item) bool {
				return it.Role == "user" && prompts.RelayMessageID(it.Text) == id
			}) {
			input = proto.InputReceipt{State: proto.InputVisible}
		}
	}
	if input.State == "" || (input.State == proto.InputUnconfirmed && m.Input.State != "") {
		input = m.Input
	}
	if input.State == "" {
		input.State = proto.InputUnconfirmed
	}
	return s.saveReceipt(ctx, st, m, input)
}

// saveReceipt stops observing at the deadline without releasing the request or claiming non-delivery.
func (s *Domain) saveReceipt(ctx context.Context, st Store, m *message, input proto.InputReceipt) error {
	keep, cancel := s.clock.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	changed := m.Input != input
	m.State, m.Input, m.Why = a2aUncertain, input, prompts.InputReceiptNote(input)
	switch input.State {
	case proto.InputVisible:
		m.State = a2aDelivered
	case proto.InputExpired:
		m.State = a2aFailed
	default:
		if m.Start != nil || s.clock.Now().Sub(m.Attempted) >= a2aConfirmFor {
			m.State = a2aObserved
		}
	}
	if !changed && !m.settled() {
		return nil
	}
	return s.save(keep, st, m, 8*time.Second)
}
