package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// a2aTool calls tool name for session from with args and returns its text and whether it failed.
func a2aTool(t *testing.T, s *Domain, from Ref, name string, args any) (string, bool) {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	res := s.Tool(t.Context(), from, name, raw)
	if name == "a2a_send" && len(res.StructuredContent) != 0 {
		t.Fatalf("a2a_send returned a second receipt: %s", res.StructuredContent)
	}
	return resultText(res), res.IsError
}

// a2aSendOK sends text from session from to session to and returns what a2a_send answered.
func a2aSendOK(t *testing.T, s *Domain, from Ref, args map[string]any) a2aSent {
	t.Helper()
	text, failed := a2aTool(t, s, from, "a2a_send", args)
	var out a2aSent
	if failed || json.Unmarshal([]byte(text), &out) != nil {
		t.Fatalf("a2a_send %v: %s", args, text)
	}
	return out
}

// a2aStored is the message c stored for text to to, now, whatever became of it.
func a2aStored(t *testing.T, s *Domain, st Store, c Caller, to Ref, text string) *message {
	t.Helper()
	m, err := decodeMessage(st.A2ARequest(t.Context(), c.Owner, a2aRetryKeys(a2aFingerprint(to, text, nil), s.clock.Now())[0]))
	if err != nil || m == nil {
		t.Fatalf("no stored message to %+v: %v", to, err)
	}
	return m
}

func a2aReload(t *testing.T, st Store, id string) *message {
	t.Helper()
	m, err := decodeMessage(st.A2AGet(context.Background(), id))
	if err != nil || m == nil {
		t.Fatalf("message %s: %+v, %v", id, m, err)
	}
	return m
}

// a2aBounceOf is Persona's notice to the sender of message id, nil when there is none.
func a2aBounceOf(t *testing.T, st Store, id string) *message {
	t.Helper()
	m, err := decodeMessage(st.A2ARequest(context.Background(), noticeOwner, "undelivered-"+id))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func a2aRefused(message string) error {
	return &rpc.Error{Code: "agent_busy", Message: message}
}

// a2aMessageID is the message a node call delivered, by its client_msg_id.
func a2aMessageID(t *testing.T, params map[string]any) string {
	t.Helper()
	id, _ := params["client_msg_id"].(string)
	if !strings.HasPrefix(id, proto.A2ADeliveryPrefix) {
		t.Fatalf("no delivery id in %+v", params)
	}
	return strings.TrimPrefix(id, proto.A2ADeliveryPrefix)
}

func TestA2ARefusesNewAndAlreadyQueuedMessagesToAssistantConversations(t *testing.T) {
	t.Parallel()
	s, h, st, _, from, to := a2aFixture(t)
	h.offline[to.Machine] = true
	queued := a2aSendOK(t, s, from.Ref, map[string]any{"session_id": to.Session, "text": "Already waiting."})
	h.setSession(to.Machine, to.Session, func(row *proto.Session) { row.Assistant = true })
	args := map[string]any{"session_id": to.Session, "text": "Another message."}
	if got, failed := a2aTool(t, s, from.Ref, "a2a_send", args); !failed || got != errA2AAssistant.Error() {
		t.Fatalf("assistant target: %q", got)
	}
	if got, _ := a2aTool(t, s, from.Ref, "a2a_sessions", map[string]any{}); strings.Contains(got, to.Session) {
		t.Fatalf("discovery offered an assistant conversation: %s", got)
	}
	h.offline[to.Machine] = false
	id := strings.TrimPrefix(queued.InputID, proto.A2ADeliveryPrefix)
	if err := s.ProcessMessage(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if got := a2aReload(t, st, id); got.State != a2aFailed || got.Why != errA2AAssistant.Error() {
		t.Fatalf("queued message: %s, %q", got.State, got.Why)
	}
	if sent := h.sends(); len(sent) != 0 {
		t.Fatalf("assistant conversation received a peer message: %+v", sent)
	}
}

// A peer that is running gets a message at once through the node's ordinary send, whatever it is doing: the harness
// takes it into a running turn (or its own queue) or starts a turn with it. Nothing waits for the peer to go idle.
func TestA2ASendReachesARunningPeerAtOnce(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		change func(*proto.Session)
	}{
		{"idle", func(x *proto.Session) { x.Status = proto.StatusIdle }},
		{"done", func(x *proto.Session) { x.Status = proto.StatusDone }},
		{"working", func(x *proto.Session) { x.Status = proto.StatusWorking }},
		{"working with background tasks", func(x *proto.Session) { x.Status, x.BackgroundWorking = proto.StatusIdle, true }},
		{"waiting on a dialog", func(x *proto.Session) { x.Status = proto.StatusBlocked }},
		{"starting", func(x *proto.Session) { x.Status, x.Starting = proto.StatusWorking, true }},
		{"with queued input", func(x *proto.Session) { x.Status, x.Queued = proto.StatusWorking, []string{"later"} }},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s, h, _, _, from, to := a2aFixture(t)
			h.setSession(to.Machine, to.Session, c.change)
			out := a2aSendOK(t, s, from.Ref, map[string]any{"session_id": to.Session, "text": "Use the v2 schema."})
			if out.Delivery != "delivered" || out.Ref != to || out.Title != "Builder" || out.Note != "" {
				t.Fatalf("a2a_send answered %+v", out)
			}
			sends := h.sends()
			if len(sends) != 1 || sends[0]["machine"] != to.Machine || sends[0]["session_id"] != to.Session {
				t.Fatalf("sends %+v", sends)
			}
			id, _ := sends[0]["client_msg_id"].(string)
			text, _ := sends[0]["text"].(string)
			if !strings.HasPrefix(id, proto.A2ADeliveryPrefix) || prompts.RelayMessageID(text) != id || out.InputID != id {
				t.Fatalf("delivery id %q in %q", id, text)
			}
			for _, want := range []string{`"kind":"conversation"`, `"conversation_id":"caller-0001"`, "“Planner” (caller-0001 on mac)",
				`persona_call {"name":"a2a_send","arguments":{"session_id":"caller-0001","text":"…"}}`} {
				if !strings.Contains(text, want) {
					t.Fatalf("the delivered text lacks %q:\n%s", want, text)
				}
			}
			if !strings.HasSuffix(text, ")\n\nUse the v2 schema.") {
				t.Fatalf("the sender's text is not last:\n%s", text)
			}
			source, _ := sends[0]["message_source"].(map[string]any)
			if source["kind"] != proto.SourceConversation || source["conversation_id"] != "caller-0001" || source["title"] != "Planner" ||
				source["machine_id"] != from.Ref.Machine {
				t.Fatalf("message source %+v", source)
			}
			want := &proto.MessageSource{Kind: proto.SourceConversation, ConversationID: from.Ref.Session, MachineID: from.Ref.Machine, Title: "Planner", TurnID: "turn-example"}
			item := proto.Item{Role: "user", Kind: proto.KindText, ClientMsgID: id, Text: prompts.MessageSourceText(text, want)}
			if got := prompts.ItemSource(item); got == nil || *got != *want || prompts.RelayMessageID(item.Text) != id || prompts.TranscriptInjection(item) != nil {
				t.Fatalf("echo separated the sender from its delivery: %+v", got)
			}
			item.Text = prompts.ProtectUserMessage(item.Text)
			if prompts.ItemSource(item) != nil || prompts.RelayMessageID(item.Text) != "" {
				t.Fatal("the owner's pasted copy acquired the peer's identity")
			}
		})
	}
}

// A peer that ended without the owner's Stop is resumed with the message as its first input (session.start with
// resume_delegated, which the node rechecks), whatever ended it: its own end, an idle retirement, a finished task, a
// restart (listed as interrupted), /exit, a failed resume or compaction, a usage limit.
func TestA2ASendResumesAPeerThatEndedWithoutTheOwnersStop(t *testing.T) {
	t.Parallel()
	s, h, st, _, from, to := a2aFixture(t)
	causes := []proto.StopCause{proto.StopUnknown, proto.StopIdle, proto.StopTaskCompleted, proto.StopRestart, proto.StopExit,
		proto.StopResumeFailed, proto.StopCompactFailed, proto.StopUsageLimit, proto.StopTransientError}
	for i, cause := range causes {
		id := fmt.Sprintf("ended-%d", i)
		status := proto.StatusOffline
		if cause == proto.StopRestart {
			status = proto.StatusInterrupted
		}
		h.mu.Lock()
		h.sessions[to.Machine] = append(h.sessions[to.Machine], proto.Session{SessionID: id, Status: status, Agent: "codex", Title: "Ended " + id,
			SourceKind: "runtime", Capabilities: &proto.SessionCapabilities{StopCause: cause, DelegatedResume: true}})
		h.mu.Unlock()
		text := "Rebase onto main. " + id
		out := a2aSendOK(t, s, from.Ref, map[string]any{"session_id": id, "text": text})
		// A fast asynchronous resume may finish before the first reply is read back.
		if out.Delivery != "delivering" && out.Delivery != "delivered" {
			t.Fatalf("%s: a2a_send answered %+v", cause, out)
		}
		<-h.resumed
		m := a2aStored(t, s, st, from, Ref{to.Machine, id}, text)
		st.waitForUpdate(t, "the resume's answer", func() bool { return a2aReload(t, st, m.ID).State == a2aDelivered })
		resume := h.resumedWith()[i]
		prompt, _ := resume["prompt"].(string)
		if resume["resume_session_id"] != id || resume["resume_automatic"] != true || resume["resume_delegated"] != true ||
			resume["client_msg_id"] != a2aDeliveryID(m.ID) || prompts.RelayMessageID(prompt) != a2aDeliveryID(m.ID) ||
			!strings.HasSuffix(prompt, "\n\n"+text) {
			t.Fatalf("%s: resume %+v", cause, resume)
		}
	}
	if sends := h.sends(); len(sends) != 0 {
		t.Fatalf("an ended session was sent to instead of resumed: %+v", sends)
	}
}

// A session the owner stopped stays stopped: a2a_send refuses it at once, says what to do instead, and lists it no
// more; a stop cause this build does not know may be the owner's and is treated as one.
func TestA2ASendLeavesASessionTheOwnerStoppedAlone(t *testing.T) {
	t.Parallel()
	s, h, _, _, from, to := a2aFixture(t)
	for _, cause := range []proto.StopCause{proto.StopUser, "a_cause_from_a_later_node"} {
		h.setSession(to.Machine, to.Session, func(x *proto.Session) {
			x.Status, x.Capabilities = proto.StatusOffline, &proto.SessionCapabilities{StopCause: cause}
		})
		text, failed := a2aTool(t, s, from.Ref, "a2a_send", map[string]any{"session_id": to.Session, "text": "Continue."})
		if !failed || text != errA2AOwnStop.Error() {
			t.Fatalf("%s: a2a_send answered %q", cause, text)
		}
		if listed, _ := a2aTool(t, s, from.Ref, "a2a_sessions", map[string]any{}); strings.Contains(listed, to.Session) {
			t.Fatalf("%s: a2a_sessions lists it: %s", cause, listed)
		}
	}
	if len(h.sends()) != 0 || len(h.resumedWith()) != 0 {
		t.Fatalf("sends %+v, resumes %+v", h.sends(), h.resumedWith())
	}
}

// A refusal that says nothing arrived (a harness that takes input only between turns, a computer that is away) keeps
// the message waiting with the reason; it is tried again with growing pauses and arrives once the target takes it.
// Waiting longer than a day fails it, and the sender is told.
func TestA2AMessageWaitsWhileItsTargetCannotTakeIt(t *testing.T) {
	t.Parallel()
	s, h, st, _, from, to := a2aFixture(t)
	since := h.clock.Now()
	replies := 0
	s.peerReplied = func(_ context.Context, peer, target Ref) {
		if peer != from.Ref || target != to {
			t.Errorf("reply from %v to %v", peer, target)
		}
		replies++
	}
	h.sendErr, h.delivered = a2aRefused("busy until its turn ends"), "none"
	out := a2aSendOK(t, s, from.Ref, map[string]any{"session_id": to.Session, "text": "Ping."})
	if out.Delivery != "waiting" || !strings.Contains(out.Note, "busy until its turn ends") {
		t.Fatalf("a refused send answered %+v", out)
	}
	m := a2aStored(t, s, st, from, to, "Ping.")
	if m.State != a2aQueued || m.Tries != 1 {
		t.Fatalf("refused message %+v", m)
	}
	if replies != 0 || s.alreadyReplied(from.Ref, to, since) {
		t.Errorf("queued reply suppressed the opening watch, callbacks=%d", replies)
	}
	h.mu.Lock()
	h.sendErr, h.offline[to.Machine] = nil, true
	h.mu.Unlock()
	if err := s.ProcessMessage(t.Context(), m.ID); err != nil {
		t.Fatal(err)
	}
	if m = a2aReload(t, st, m.ID); m.State != a2aQueued || !strings.Contains(m.Why, "computer is offline") || len(h.sends()) != 1 {
		t.Fatalf("while its computer is away: %+v, sends %d", m, len(h.sends()))
	}
	h.mu.Lock()
	h.offline[to.Machine] = false
	h.mu.Unlock()
	if err := s.ProcessMessage(t.Context(), m.ID); err != nil {
		t.Fatal(err)
	}
	if m = a2aReload(t, st, m.ID); m.State != a2aDelivered || len(h.sends()) != 2 || a2aBounceOf(t, st, m.ID) != nil {
		t.Fatalf("once it takes it: %+v, sends %d", m, len(h.sends()))
	}
	a2aSendOK(t, s, from.Ref, map[string]any{"session_id": to.Session, "text": "Ping."})
	if replies != 1 || !s.alreadyReplied(from.Ref, to, since) {
		t.Errorf("delivered reply and replay, callbacks=%d", replies)
	}

	h.mu.Lock()
	h.offline[to.Machine] = true
	h.mu.Unlock()
	late := a2aSendOK(t, s, from.Ref, map[string]any{"session_id": to.Session, "text": "Still there?"})
	if late.Delivery != "waiting" {
		t.Fatalf("to an offline computer: %+v", late)
	}
	m = a2aStored(t, s, st, from, to, "Still there?")
	h.clock.now = h.clock.now.Add(a2aWaitFor + time.Minute)
	if err := s.ProcessMessage(t.Context(), m.ID); err != nil {
		t.Fatal(err)
	}
	if m = a2aReload(t, st, m.ID); m.State != a2aFailed || !strings.Contains(m.Why, "waited a day") || a2aBounceOf(t, st, m.ID) == nil {
		t.Fatalf("after a day: %+v", m)
	}
	if replies != 1 {
		t.Errorf("failed reply suppressed the opening watch, callbacks=%d", replies)
	}
}

func TestA2ANodeQueueWaitsForTheReplyEcho(t *testing.T) {
	t.Parallel()
	s, h, st, _, from, to := a2aFixture(t)
	h.sendOutcome = func(_ context.Context, _ json.RawMessage, result any) error {
		return json.Unmarshal([]byte(`{"ok":true,"queued":true}`), result)
	}
	replies := 0
	s.peerReplied = func(context.Context, Ref, Ref) { replies++ }
	out := a2aSendOK(t, s, from.Ref, map[string]any{"session_id": to.Session, "text": "Review finished."})
	id := strings.TrimPrefix(out.InputID, proto.A2ADeliveryPrefix)
	if out.Delivery != "delivering" || deliveryState(t, s, st, id) != a2aUncertain || replies != 0 {
		t.Fatalf("node queued: %+v, replies=%d", out, replies)
	}
	h.echoes[out.InputID] = true
	if deliveryState(t, s, st, id) != a2aDelivered || replies != 1 || len(h.sends()) != 1 {
		t.Fatalf("echo: replies=%d sends=%d", replies, len(h.sends()))
	}
}

func TestA2AUnknownOutcomeIsSettledByItsEcho(t *testing.T) {
	t.Parallel()
	s, h, st, _, from, to := a2aFixture(t)
	h.sendErr = errors.New("connection reset")
	for i, echo := range []func(id string){
		func(id string) { h.echoes[id] = true },
		func(id string) { h.setItems(proto.Item{Role: "user", Kind: proto.KindText, ClientMsgID: id}) },
	} {
		args := map[string]any{"session_id": to.Session, "text": fmt.Sprintf("Message %d.", i)}
		out := a2aSendOK(t, s, from.Ref, args)
		id := strings.TrimPrefix(out.InputID, proto.A2ADeliveryPrefix)
		if out.Delivery != "delivering" || deliveryState(t, s, st, id) != a2aUncertain {
			t.Fatalf("lost reply: %+v", out)
		}
		if retry := a2aSendOK(t, s, from.Ref, args); retry.InputID != out.InputID {
			t.Fatalf("retry: %+v, want %s", retry, out.InputID)
		}
		echo(out.InputID)
		if state := deliveryState(t, s, st, id); state != a2aDelivered || a2aBounceOf(t, st, id) != nil || len(h.sends()) != i+1 {
			t.Fatalf("delayed echo: state=%s sends=%d", state, len(h.sends()))
		}
	}
}

func TestA2AUnconfirmedSendKeepsTheOriginalRequest(t *testing.T) {
	t.Parallel()
	s, h, st, _, from, to := a2aFixture(t)
	h.sendErr = context.DeadlineExceeded
	out := a2aSendOK(t, s, from.Ref, map[string]any{"session_id": to.Session, "text": "Review the build."})
	id := strings.TrimPrefix(out.InputID, proto.A2ADeliveryPrefix)
	m := a2aReload(t, st, id)
	h.clock.now = m.Attempted.Add(a2aConfirmFor + time.Second)
	checkUnconfirmed(t, s, st, m)
	if len(h.sends()) != 1 {
		t.Fatalf("sent %d times", len(h.sends()))
	}
}

func checkUnconfirmed(t *testing.T, s *Domain, st Store, m *message) *message {
	t.Helper()
	for range 2 {
		if state := deliveryState(t, s, st, m.ID); state != a2aObserved {
			t.Fatalf("unconfirmed %s became %s", m.ID, state)
		}
	}
	got, old, err := s.a2aStore(t.Context(), st, SessionCaller(m.source()), m.target(), m.Text, m.Start, m.Request)
	if err != nil || !old || got.ID != m.ID || got.State != a2aObserved {
		t.Fatalf("repeated request lost its receipt: old=%t, error=%v", old, err)
	}
	if got.Input.State != proto.InputUnconfirmed || got.target() != m.target() || got.Start != nil && got.Start.Pending {
		t.Fatalf("receipt=%+v target=%v start=%+v", got.Input, got.target(), got.Start)
	}
	notice := a2aBounceOf(t, st, m.ID+"-"+proto.InputUnconfirmed)
	if notice == nil || !strings.Contains(notice.Text, m.TargetSession) || !strings.Contains(notice.Text, "could not confirm") ||
		strings.Contains(notice.Text, "No answer will come") || a2aBounceOf(t, st, m.ID) != nil {
		t.Fatalf("expected one uncertainty notice, got %+v", notice)
	}
	return notice
}

// A message that cannot be delivered any more fails with the reason and Persona tells its sender, once, so that it does
// not wait for an answer; that notice reaches the sender like any message and is never bounced itself.
func TestA2AUndeliverableMessageIsBouncedToItsSenderOnce(t *testing.T) {
	t.Parallel()
	s, h, st, cfg, from, to := a2aFixture(t)
	m, _, err := s.a2aPost(t.Context(), st, from, to, "Ship it.", "Ship it.")
	if err != nil {
		t.Fatal(err)
	}
	h.deleted = to
	for range 2 {
		if err := s.process(t.Context(), st, cfg, m); err != nil && !errors.Is(err, errA2AConflict) {
			t.Fatal(err)
		}
	}
	if m = a2aReload(t, st, m.ID); m.State != a2aFailed || !strings.Contains(m.Why, "deleted or archived") {
		t.Fatalf("message to a deleted session: %+v", m)
	}
	bounce := a2aBounceOf(t, st, m.ID)
	if bounce == nil || !bounce.Notice || bounce.target() != from.Ref || bounce.source() != (Ref{}) {
		t.Fatalf("bounce %+v", bounce)
	}
	if err := s.ProcessMessage(t.Context(), bounce.ID); err != nil {
		t.Fatal(err)
	}
	sends := h.sends()
	if len(sends) != 1 || sends[0]["session_id"] != from.Ref.Session {
		t.Fatalf("the notice went to %+v", sends)
	}
	text, _ := sends[0]["text"].(string)
	source, _ := sends[0]["message_source"].(map[string]any)
	if !strings.Contains(text, "was not delivered: that session was deleted or archived.") || !strings.Contains(text, "\n\nShip it.") ||
		strings.Contains(text, "persona-envelope") || source["title"] != "Persona" {
		t.Fatalf("notice %q from %+v", text, source)
	}
	// The sender is gone too: its notice fails without another.
	h.deleted = from.Ref
	n, _, _ := s.a2aPost(t.Context(), st, Caller{Ref: to, Owner: noticeOwner}, from.Ref, "A second notice.", "A second notice.")
	if err := s.ProcessMessage(t.Context(), n.ID); err != nil {
		t.Fatal(err)
	}
	if n = a2aReload(t, st, n.ID); n.State != a2aFailed || a2aBounceOf(t, st, n.ID) != nil {
		t.Fatalf("a failed notice: %+v", n)
	}
}

// The same text to the same session within ten minutes is one message: a retry gets the first one's state and is not
// delivered twice. Another text, or the same text later, is a new message.
func TestA2ASendRetryWithinTenMinutesIsSentOnce(t *testing.T) {
	t.Parallel()
	s, h, _, _, from, to := a2aFixture(t)
	send := map[string]any{"session_id": to.Session, "text": "Run the suite."}
	first := a2aSendOK(t, s, from.Ref, send)
	retry := a2aSendOK(t, s, from.Ref, send)
	if retry.Delivery != "delivered" || first.InputID == "" || retry.InputID != first.InputID ||
		!strings.Contains(retry.Note, "it was not sent again") || len(h.sends()) != 1 {
		t.Fatalf("retry %+v, sends %d", retry, len(h.sends()))
	}
	a2aSendOK(t, s, from.Ref, map[string]any{"session_id": to.Session, "text": "Run the other suite."})
	h.clock.now = h.clock.now.Add(a2aRetryWindow + time.Minute)
	if later := a2aSendOK(t, s, from.Ref, send); later.Note != "" || len(h.sends()) != 3 {
		t.Fatalf("later %+v, sends %d", later, len(h.sends()))
	}
}

// A session is named by its session_id alone when one computer lists it; an id two computers list needs machine_id,
// and the refusal says so; an id nobody lists is not found.
func TestA2AFindsThePeersComputerFromItsSessionID(t *testing.T) {
	t.Parallel()
	s, h, _, _, from, to := a2aFixture(t)
	if out := a2aSendOK(t, s, from.Ref, map[string]any{"session_id": to.Session, "text": "Hello."}); out.Ref != to {
		t.Fatalf("resolved %+v", out.Ref)
	}
	h.mu.Lock()
	h.sessions["mac"] = append(h.sessions["mac"], proto.Session{SessionID: to.Session, Status: proto.StatusIdle, Agent: "claude",
		Capabilities: &proto.SessionCapabilities{Send: true}})
	h.mu.Unlock()
	text, failed := a2aTool(t, s, from.Ref, "a2a_send", map[string]any{"session_id": to.Session, "text": "Hello again."})
	if !failed || !strings.Contains(text, "is on more than one computer (mac, box): give machine_id") {
		t.Fatalf("an id two computers list: %q", text)
	}
	if out := a2aSendOK(t, s, from.Ref, map[string]any{"session_id": to.Session, "machine_id": "mac", "text": "Hello again."}); out.Ref != (Ref{"mac", to.Session}) {
		t.Fatalf("with machine_id: %+v", out)
	}
	if text, failed := a2aTool(t, s, from.Ref, "a2a_read", map[string]any{"session_id": "nobody-0001"}); !failed || text != errA2ANotFound.Error() {
		t.Fatalf("an id nobody lists: %q", text)
	}
	if text, failed := a2aTool(t, s, from.Ref, "a2a_send", map[string]any{"session_id": from.Ref.Session, "text": "Me?"}); !failed ||
		!strings.Contains(text, "your own session") {
		t.Fatalf("to itself: %q", text)
	}
}

// The peer tools take only their own fields: the task fields of the old contract are refused by name, and a2a_get is
// no tool.
func TestA2AToolsTakeOnlyTheirPeerFields(t *testing.T) {
	t.Parallel()
	s, h, _, _, from, to := a2aFixture(t)
	for _, c := range []struct {
		tool  string
		field string
	}{
		{"a2a_send", "task_id"}, {"a2a_send", "message_id"}, {"a2a_send", "state"}, {"a2a_send", "context_id"}, {"a2a_send", "wake"},
		{"a2a_create", "message_id"}, {"a2a_create", "readonly"}, {"a2a_create", "wake"},
		{"a2a_read", "task_id"}, {"a2a_sessions", "before"},
	} {
		args := map[string]any{"session_id": to.Session, "text": "x", "prompt": "x", c.field: "x"}
		switch c.tool {
		case "a2a_read":
			args = map[string]any{"session_id": to.Session, c.field: "x"}
		case "a2a_sessions":
			args = map[string]any{c.field: "x"}
		case "a2a_create":
			delete(args, "session_id")
			delete(args, "text")
		case "a2a_send":
			delete(args, "prompt")
		}
		if text, failed := a2aTool(t, s, from.Ref, c.tool, args); !failed || !strings.Contains(text, `unknown field "`+c.field+`"`) {
			t.Errorf("%s with %s: %q", c.tool, c.field, text)
		}
	}
	if text, failed := a2aTool(t, s, from.Ref, "a2a_get", map[string]any{}); !failed || !strings.Contains(text, "no A2A tool is called a2a_get") {
		t.Errorf("a2a_get: %q", text)
	}
	if len(h.sends()) != 0 || len(h.started()) != 0 {
		t.Fatalf("a refused call reached a node")
	}
}

// a2aCreateThroughWorker runs a new start through the tool and the delivery worker.
func a2aCreateThroughWorker(t *testing.T, s *Domain, h *a2aTestHub, st *testStore, from Caller, args map[string]any) proto.ToolResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	raw, _ := json.Marshal(args)
	before, err := st.A2AStarts(ctx, from.Owner, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan proto.ToolResult, 1)
	go func() { result <- s.Tool(ctx, from.Ref, "a2a_create", raw) }()
	id := ""
	st.waitForUpdate(t, "the stored start", func() bool {
		rows, _ := st.A2AStarts(ctx, from.Owner, time.Time{})
		if len(rows) > len(before) {
			id = rows[0].ID
		}
		return id != ""
	})
	if err := s.ProcessMessage(ctx, id); err != nil {
		t.Fatal(err)
	}
	st.waitForUpdate(t, "the start's outcome", func() bool { return !a2aReload(t, st, id).Start.Pending })
	h.clock.ticks <- h.clock.Now()
	return <-result
}

func a2aCreateOK(t *testing.T, s *Domain, h *a2aTestHub, st *testStore, from Caller, args map[string]any) a2aCreated {
	t.Helper()
	res := a2aCreateThroughWorker(t, s, h, st, from, args)
	var out a2aCreated
	if res.IsError || json.Unmarshal([]byte(resultText(res)), &out) != nil {
		t.Fatalf("a2a_create: %s", resultText(res))
	}
	return out
}

// a2a_create with only a prompt starts a peer on the caller's computer, in its working directory, with the prompt as
// its first message in the peer envelope that names the caller; it answers with the new session to message.
func TestA2ACreateStartsAPeerWhereTheCallerWorks(t *testing.T) {
	t.Parallel()
	s, h, st, _, from, _ := a2aFixture(t)
	out := a2aCreateOK(t, s, h, st, from, map[string]any{"prompt": "Review the parser; send me the findings when done.", "launcher": "codex"})
	starts := h.started()
	if len(starts) != 1 {
		t.Fatalf("starts %+v", starts)
	}
	start := starts[0]
	prompt, _ := start["prompt"].(string)
	if start["cwd"] != "/code/project" || start["launcher"] != "codex" || start["session_id"] != out.Session || start["permission_mode"] != nil ||
		!strings.Contains(prompt, `persona_call {"name":"a2a_send","arguments":{"session_id":"caller-0001","text":"…"}}`) || !strings.HasSuffix(prompt, "\n\nReview the parser; send me the findings when done.") ||
		prompts.RelayMessageID(prompt) != start["client_msg_id"] || out.InputID != start["client_msg_id"] {
		t.Fatalf("start %+v", start)
	}
	if out.Machine != "mac" || out.Session == "" || out.Title != "Started" || out.Launcher != "codex" || !strings.Contains(out.Note, "instead of polling") {
		t.Fatalf("a2a_create answered %+v", out)
	}
	// The same start again is the one already made.
	again, failed := a2aTool(t, s, from.Ref, "a2a_create", map[string]any{"prompt": "Review the parser; send me the findings when done.", "launcher": "codex"})
	var retried a2aCreated
	if failed || json.Unmarshal([]byte(again), &retried) != nil || retried != out || len(h.started()) != 1 {
		t.Fatalf("retry %q, starts %d", again, len(h.started()))
	}
}

func TestA2ACreateReturnsStructuredContextPolicyRefusals(t *testing.T) {
	t.Parallel()
	s, h, _, _, from, _ := a2aFixture(t)
	for _, tc := range []struct{ member, code, field string }{
		{`"auto_compact_token":400`, contextpolicy.Unsupported, "auto_compact_token"},
		{`"auto_compact_tokens":0`, contextpolicy.OutOfRange, "auto_compact_tokens"},
	} {
		args := json.RawMessage(`{"prompt":"Inspect the parser.","context_policy":{` + tc.member + `}}`)
		result := s.Tool(t.Context(), from.Ref, "a2a_create", args)
		var body struct {
			Code    string
			Details struct{ Field string }
		}
		if err := json.Unmarshal(result.StructuredContent, &body); err != nil || !result.IsError ||
			body.Code != tc.code || body.Details.Field != tc.field {
			t.Errorf("a2a_create with %s = %+v, structured content = %s", tc.member, result, result.StructuredContent)
		}
	}
	if starts := h.started(); len(starts) != 0 {
		t.Fatalf("refused tool calls started Agents: %v", starts)
	}
}

func TestA2ACreateReplaysContextPolicyRefusalsAfterAdmission(t *testing.T) {
	t.Parallel()
	capability := &proto.ModelContextCapability{Contract: "thread_context_v1", Version: "fixture", Evidence: "fixture",
		Window: &proto.ContextTokenRange{Min: 100000, Max: 800000}}
	for _, tc := range []struct {
		name, code            string
		requested, max, calls int
		capability            *proto.ModelContextCapability
		nodeError             error
	}{
		{name: "out of range at prepare", code: contextpolicy.OutOfRange, requested: 900000, max: 800000, capability: capability},
		{name: "unverified at prepare", code: contextpolicy.Unverified, requested: 400000},
		{name: "refused by node", code: contextpolicy.OutOfRange, requested: 400000, max: 300000, calls: 1, capability: capability,
			nodeError: &rpc.Error{Code: contextpolicy.OutOfRange, Message: "The catalog limit changed.",
				Data: json.RawMessage(`{"field":"context_window_tokens","requested":400000,"range":{"min":100000,"max":300000}}`)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, h, st, cfg, from, _ := a2aFixture(t)
			h.prepare = func(run Run) error {
				_, err := contextpolicy.Bind(run.Launcher, run.Model, run.Effort, "fixture-catalog", tc.capability, nil,
					contextpolicy.Layer{Policy: run.ContextPolicy, Source: contextpolicy.Override})
				return err
			}
			h.startErr = tc.nodeError
			args := map[string]any{"prompt": "Review the parser.", "context_policy": map[string]int{"context_window_tokens": tc.requested}}
			first := a2aCreateThroughWorker(t, s, h, st, from, args)
			var body struct {
				Code    string
				Details struct {
					Field     string
					Requested int
					Range     *proto.ContextTokenRange
				}
			}
			if err := json.Unmarshal(first.StructuredContent, &body); err != nil || !first.IsError ||
				body.Code != tc.code || body.Details.Field != "context_window_tokens" || body.Details.Requested != tc.requested {
				t.Fatalf("initial tool receipt = %+v, details = %s", first, first.StructuredContent)
			}
			if tc.max != 0 && (body.Details.Range == nil || body.Details.Range.Max != tc.max) {
				t.Fatalf("range missing from receipt: %s", first.StructuredContent)
			}
			rows, err := st.A2AStarts(t.Context(), from.Owner, time.Time{})
			if err != nil || len(rows) != 1 || rows[0].State != a2aFailed {
				t.Fatalf("stored launch = %v, %v", rows, err)
			}
			s = h.domain(t, st)
			raw, err := json.Marshal(args)
			if err != nil {
				t.Fatal(err)
			}
			replayed, err := s.a2aCreate(t.Context(), st, cfg, from, raw)
			if err != nil || replayed.ID != rows[0].ID {
				t.Fatalf("retry admitted a different launch: %+v, %v", replayed, err)
			}
			again := s.Tool(t.Context(), from.Ref, "a2a_create", raw)
			if !again.IsError || resultText(again) != resultText(first) || string(again.StructuredContent) != string(first.StructuredContent) {
				t.Fatalf("replayed tool receipt = %+v, details = %s", again, again.StructuredContent)
			}
			if err := s.ProcessMessage(t.Context(), rows[0].ID); err != nil {
				t.Fatal(err)
			}
			if starts := h.started(); len(h.named) != 1 || len(starts) != tc.calls || a2aBounceOf(t, st, rows[0].ID) != nil {
				t.Fatalf("retry prepared %d times, called Node %d times", len(h.named), len(starts))
			}
			if tc.requested > capability.Window.Max {
				args["context_policy"] = map[string]int{"context_window_tokens": 400000}
				corrected := a2aCreateOK(t, s, h, st, from, args)
				if corrected.Session == "" || len(h.started()) != 1 {
					t.Fatalf("corrected policy start = %+v", corrected)
				}
			}
		})
	}
}

func TestA2ACreatePreparesSamePolicyAgainAfterStaleBinding(t *testing.T) {
	t.Parallel()
	s, h, st, cfg, from, _ := a2aFixture(t)
	h.startErr = &rpc.Error{Code: contextpolicy.StaleBinding, Message: "The launch catalog changed.", Data: json.RawMessage(`{}`)}
	args := map[string]any{"prompt": "Review the parser.", "context_policy": map[string]int{"context_window_tokens": 400000}}
	first := a2aCreateThroughWorker(t, s, h, st, from, args)
	var refusal struct{ Code string }
	if err := json.Unmarshal(first.StructuredContent, &refusal); err != nil || !first.IsError || refusal.Code != contextpolicy.StaleBinding {
		t.Fatalf("initial refusal = %s", first.StructuredContent)
	}
	// The catalog can now prepare a binding the Node will accept.
	h.mu.Lock()
	h.startErr = nil
	h.mu.Unlock()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	retry, err := s.a2aCreate(t.Context(), st, cfg, from, raw)
	if err != nil {
		t.Fatal(err)
	}
	if retry.State != a2aQueued {
		t.Fatalf("retry %s has state %s, want queued", retry.ID, retry.State)
	}
	if err := s.ProcessMessage(t.Context(), retry.ID); err != nil {
		t.Fatal(err)
	}
	st.waitForUpdate(t, "the retried start", func() bool { return a2aReload(t, st, retry.ID).settled() })
	created, err := s.a2aCreateResult(t.Context(), st, a2aReload(t, st, retry.ID))
	starts := h.started()
	if err != nil || created.Session == "" || len(h.named) != 2 || len(starts) != 2 ||
		starts[0]["session_id"] == starts[1]["session_id"] || starts[1]["session_id"] != created.Session {
		t.Fatalf("retried launch = %+v, %v, preparations = %d, starts = %v", created, err, len(h.named), starts)
	}
}

func TestA2ACreatePassesTheCallingAgentsRunToTheNode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ launcher, agent, model, effort string }{
		{"codex-custom", "codex", "custom-example-model", "xhigh"},
		{"codex", "codex", "codex-example-model", "ultra"},
		{"agy", "agy", "agy-example-model", "high"},
	} {
		t.Run(tc.launcher, func(t *testing.T) {
			s, h, st, _, from, _ := a2aFixture(t)
			h.setSession(from.Ref.Machine, from.Ref.Session, func(row *proto.Session) {
				row.Agent, row.Launcher, row.Effort = tc.agent, tc.launcher, tc.effort
				row.Model, row.RequestedModel = "gateway/reported-model", &tc.model
			})
			a2aCreateOK(t, s, h, st, from, map[string]any{"prompt": "Review the parser."})
			starts := h.started()
			if len(starts) != 1 || starts[0]["launcher"] != tc.launcher ||
				starts[0]["model"] != tc.model || starts[0]["effort"] != tc.effort {
				t.Fatalf("node starts = %+v", starts)
			}
		})
	}
}

// Main speaks for the owner: a launcher it names is the owner's to have. The start keeps that Main made it, as another
// session can be Main by the time it goes. A launcher that an Agent names, and one that nobody named, open nothing.
func TestAStartKeepsThatMainNamedItsLauncher(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, launcher string
		main, want     bool
	}{
		{"Main names one", "codex-relay", true, true},
		{"Main names none", "", true, false},
		{"an Agent names one", "codex-relay", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, h, st, cfg, from, _ := a2aFixture(t)
			if tc.main {
				h.main = from.Ref
			}
			raw, _ := json.Marshal(map[string]any{"prompt": "Review the parser.", "launcher": tc.launcher, "model": "relay-large"})
			m, err := s.a2aCreate(t.Context(), st, cfg, from, raw)
			if err != nil {
				t.Fatal(err)
			}
			h.main = Ref{} // Main is handed over before the start goes
			if err := s.ProcessMessage(t.Context(), m.ID); err != nil {
				t.Fatal(err)
			}
			want := Named{Model: true, Launcher: tc.launcher != "", ByMain: tc.main}
			if len(h.named) != 1 || h.named[0] != want || (h.named[0].Launcher && h.named[0].ByMain) != tc.want {
				t.Fatalf("the start said %+v, want %+v with owner launcher admission %v", h.named, want, tc.want)
			}
		})
	}
}

func TestPeerRunOverridesStayWithTheirLauncher(t *testing.T) {
	t.Parallel()
	caller := proto.Session{SessionID: "caller", Launcher: "codex-custom", Model: "custom-model", Effort: "xhigh"}
	for _, tc := range []struct{ pick, tier, want Run }{
		{Run{Model: "other"}, Run{}, Run{Launcher: "codex-custom", Model: "other", Effort: "xhigh"}},
		{Run{Launcher: "codex"}, Run{}, Run{Launcher: "codex"}},
		{Run{}, Run{Launcher: "agy", Model: "review", Effort: "low"}, Run{Launcher: "agy", Model: "review", Effort: "low"}},
	} {
		if got, err := ResolveRun(tc.pick, tc.tier, caller); err != nil || got != tc.want {
			t.Errorf("pick %+v and tier %+v produced %+v, %v; want %+v", tc.pick, tc.tier, got, err, tc.want)
		}
	}
	caller.OffLauncher = true
	if _, err := ResolveRun(Run{}, Run{}, caller); err == nil {
		t.Fatal("an unmanaged launcher became the default")
	}
}

// On another computer a2a_create needs the working directory there; it never guesses one.
func TestA2ACreateNeedsAWorkingDirectoryOnAnotherComputer(t *testing.T) {
	t.Parallel()
	s, h, _, _, from, _ := a2aFixture(t)
	text, failed := a2aTool(t, s, from.Ref, "a2a_create", map[string]any{"prompt": "Build it.", "machine_id": "box"})
	if !failed || !strings.Contains(text, "give cwd, the working directory on box") || len(h.started()) != 0 {
		t.Fatalf("a2a_create on box without cwd: %q", text)
	}
	if text, failed := a2aTool(t, s, from.Ref, "a2a_create", map[string]any{"prompt": "Build it.", "machine_id": "nowhere"}); !failed ||
		!strings.Contains(text, "nowhere is not a computer you can start Agents on") {
		t.Fatalf("an unknown computer: %q", text)
	}
}

// A direct refusal reaches the caller in the tool response. A launch error discovered later needs a notice.
func TestA2ACreateSaysWhyAnAgentDidNotStart(t *testing.T) {
	t.Parallel()
	s, h, st, cfg, from, _ := a2aFixture(t)
	h.startErr = errors.New("no launcher is called vim")
	raw, _ := json.Marshal(map[string]any{"prompt": "Edit it.", "launcher": "vim"})
	m, err := s.a2aCreate(t.Context(), st, cfg, from, raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ProcessMessage(t.Context(), m.ID); err != nil {
		t.Fatal(err)
	}
	st.waitForUpdate(t, "the refused start", func() bool { return a2aReload(t, st, m.ID).settled() })
	h.clock.ticks <- h.clock.Now()
	if _, err := s.a2aCreateResult(t.Context(), st, a2aReload(t, st, m.ID)); err == nil ||
		err.Error() != "The Agent did not start: no launcher is called vim" || a2aBounceOf(t, st, m.ID) != nil {
		t.Fatalf("refused start: %v", err)
	}

	pending, err := s.a2aCreate(t.Context(), st, cfg, from, json.RawMessage(`{"prompt":"Edit the other one."}`))
	if err != nil {
		t.Fatal(err)
	}
	pending.State, pending.Attempted = a2aSending, h.clock.Now()
	if err := s.save(t.Context(), st, pending, time.Minute); err != nil {
		t.Fatal(err)
	}
	h.sessions[pending.TargetMachine] = append(h.sessions[pending.TargetMachine], proto.Session{
		SessionID: pending.TargetSession, StartError: "the launcher crashed",
	})
	h.clock.now = h.clock.now.Add(s.startTimeout() + 2*time.Minute)
	if err := s.ProcessMessage(t.Context(), pending.ID); err != nil {
		t.Fatal(err)
	}
	if got := a2aReload(t, st, pending.ID); got.State != a2aFailed || got.Why != "The Agent did not start: the launcher crashed" ||
		got.Start.Refusal != nil || a2aBounceOf(t, st, pending.ID) == nil {
		t.Fatalf("reconciled start: %+v", got)
	}
}

type lostLaunchReply struct {
	*a2aTestHub
	lost chan struct{}
}

func (h lostLaunchReply) StartUnknown(error) bool {
	close(h.lost)
	return true
}

func (h lostLaunchReply) Session(context.Context, string, string) (proto.Session, bool, error) {
	return proto.Session{}, false, errors.New("lookup unavailable")
}

func TestA2ALostLaunchReplyUsesTheReservedIdentity(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"unavailable", "inventory only", "delayed echo"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			s, h, st, cfg, from, _ := a2aFixture(t)
			ctx := t.Context()
			h.main = from.Ref
			h.setSession(from.Ref.Machine, from.Ref.Session, func(row *proto.Session) { row.Assistant = true })
			var watched []Ref
			s.watchOpening = func(_ context.Context, _ string, _, peer Ref) error {
				watched = append(watched, peer)
				return nil
			}
			h.startErr = context.DeadlineExceeded
			lost := lostLaunchReply{h, make(chan struct{})}
			s.launches = lost
			raw := json.RawMessage(`{"prompt":"Check the parser.","title":"Parser review"}`)
			m, err := s.a2aCreate(ctx, st, cfg, from, raw)
			if err != nil {
				t.Fatal(err)
			}
			m = s.a2aDetach(ctx, st, m)
			if err := s.ProcessMessage(ctx, m.ID); err != nil {
				t.Fatal(err)
			}
			<-lost.lost
			h.clock.now = h.clock.now.Add(s.startTimeout() + time.Second)
			if scenario == "unavailable" {
				s.nodes = lost
			} else {
				h.sessions[m.TargetMachine] = append(h.sessions[m.TargetMachine], proto.Session{SessionID: m.TargetSession})
			}
			if state := deliveryState(t, s, st, m.ID); state != a2aSending {
				t.Fatalf("no opening echo yet: %s", state)
			}
			h.clock.now = h.clock.now.Add(time.Minute)
			if scenario == "delayed echo" {
				h.echoes[a2aDeliveryID(m.ID)] = true
				if state := deliveryState(t, s, st, m.ID); state != a2aDelivered || a2aBounceOf(t, st, m.ID) != nil {
					t.Fatalf("opening echo: %s", state)
				}
			} else {
				notice := checkUnconfirmed(t, s, st, m)
				s.nodes = h
				for range 2 {
					if state := deliveryState(t, s, st, notice.ID); state != a2aDelivered {
						t.Errorf("notice to Main: %s", state)
					}
				}
				if sends := h.sends(); len(sends) != 1 || sends[0]["session_id"] != from.Ref.Session {
					t.Errorf("notice deliveries: %v", sends)
				}
			}
			if scenario != "unavailable" && (len(watched) != 1 || watched[0] != m.target()) {
				t.Errorf("lost completion watch for the observed session: %v", watched)
			}
			retry, err := s.a2aCreate(ctx, st, cfg, from, raw)
			if err != nil || retry.ID != m.ID || retry.target() != m.target() || len(h.started()) != 1 {
				t.Fatalf("retried launch: %+v, %v, starts=%d", retry, err, len(h.started()))
			}
			reply, err := s.a2aCreateResult(ctx, st, retry)
			if err != nil || reply.InputID != a2aDeliveryID(m.ID) || reply.Ref != m.target() || reply.Note == "" {
				t.Fatalf("launch receipt: %+v, %v", reply, err)
			}
			if name, given := s.StartedName(ctx, m.target()); !given || name != "Parser review" {
				t.Fatalf("lost reserved name: %q", name)
			}
			// The session can first appear after observation has stopped.
			origins, err := st.A2ALaunchOrigins(ctx, m.TargetMachine, []string{m.TargetSession})
			if err != nil || len(origins) != 1 || origins[0].ParentSession != from.Ref.Session {
				t.Fatalf("missing launch origin: %+v, %v", origins, err)
			}
		})
	}
}

// An Antigravity start reserves the native session id its host will use, and a2a_create answers with it.
func TestA2ACreateReservesTheNativeAntigravitySessionID(t *testing.T) {
	t.Parallel()
	s, h, st, _, from, _ := a2aFixture(t)
	out := a2aCreateOK(t, s, h, st, from, map[string]any{"prompt": "Look at the UI.", "launcher": "agy"})
	starts := h.started()
	if len(starts) != 1 || !strings.HasPrefix(out.Session, "agy-session-") || starts[0]["session_id"] != out.Session {
		t.Fatalf("agy start %+v answered %+v", starts, out)
	}
}

// A watch registration error does not hold a confirmed peer launch unsettled; a2a_create still returns the session with a note.
func TestA2ACreateSettlesLaunchEvenWhenOpeningWatchFails(t *testing.T) {
	t.Parallel()
	s, h, st, _, from, _ := a2aFixture(t)
	h.main = from.Ref
	s.watchOpening = func(context.Context, string, Ref, Ref) error { return errors.New("watch limit reached") }
	out := a2aCreateOK(t, s, h, st, from, map[string]any{"prompt": "Inspect the module.", "launcher": "codex"})
	if out.Session == "" || !strings.Contains(out.Note, "completion watch registration failed") {
		t.Fatalf("expected settled session with watch warning, got %+v", out)
	}
}

// a2a_sessions lists the peers a message can reach: running sessions and, by prefix, those that ended without the owner's
// Stop, never the caller itself.
func TestA2ASessionsListsThePeersAMessageReaches(t *testing.T) {
	t.Parallel()
	s, h, _, _, from, to := a2aFixture(t)
	h.mu.Lock()
	h.sessions[to.Machine] = append(h.sessions[to.Machine],
		proto.Session{SessionID: "wrapped-0001", Status: proto.StatusWorking, Agent: "claude", Launcher: "wrapped"},
		proto.Session{SessionID: "ended-0001", Status: proto.StatusOffline, Agent: "claude", UpdatedAt: h.clock.now,
			Capabilities: &proto.SessionCapabilities{StopCause: proto.StopIdle}},
		proto.Session{SessionID: "stopped-0001", Status: proto.StatusOffline, Agent: "claude", UpdatedAt: h.clock.now,
			Capabilities: &proto.SessionCapabilities{StopCause: proto.StopUser}})
	h.mu.Unlock()
	text, failed := a2aTool(t, s, from.Ref, "a2a_sessions", map[string]any{})
	if failed || !strings.Contains(text, to.Session) || strings.Contains(text, from.Ref.Session) || !strings.Contains(text, `"title":"Builder"`) || !strings.Contains(text, `"status":"working","launcher":"wrapped"`) {
		t.Fatalf("a2a_sessions: %s", text)
	}
	for prefix, listed := range map[string]bool{"ended-": true, "stopped-": false, from.Ref.Session: false} {
		text, failed := a2aTool(t, s, from.Ref, "a2a_sessions", map[string]any{"prefix": prefix})
		if failed || strings.Contains(text, prefix) != listed {
			t.Errorf("a2a_sessions prefix %s: %s", prefix, text)
		}
	}
}

type competingDelivery struct {
	Store
	afterInsert func(string)
}

func (st competingDelivery) A2ACreate(ctx context.Context, r managerstore.A2ARow) (*managerstore.A2ARow, error) {
	row, err := st.Store.A2ACreate(ctx, r)
	if err == nil && r.Owner != noticeOwner {
		st.afterInsert(row.ID)
	}
	return row, err
}

func TestA2AToolAndWorkerShareOneReceipt(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"inline refusal", "worker won"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			s, h, st, _, from, to := a2aFixture(t)
			ctx := t.Context()
			s.getStore = func() Store {
				return competingDelivery{st, func(id string) {
					if scenario == "inline refusal" {
						if rows, err := st.A2AClaim(ctx, 1); err != nil || len(rows) != 0 {
							t.Fatalf("worker could take the tool's first attempt: %d rows, %v", len(rows), err)
						}
						h.sendErr = &rpc.Error{Code: "read_only", Message: "not writable"}
						return
					}
					// A worker completed this revision before the tool saw the target close.
					if state := deliveryState(t, s, st, id); state != a2aDelivered {
						t.Fatalf("worker: %s", state)
					}
					h.deleted = to
				}}
			}
			out := a2aSendOK(t, s, from.Ref, map[string]any{"session_id": to.Session, "text": "Check the build."})
			if sends := h.sends(); len(sends) != 1 || a2aBounceOf(t, st, a2aMessageID(t, sends[0])) != nil {
				t.Fatalf("duplicate dispatch or notice: %v", sends)
			}
			if scenario == "inline refusal" && out.Delivery != "failed" || scenario == "worker won" && out.Delivery != "delivered" {
				t.Fatalf("tool returned a stale receipt: %+v", out)
			}
		})
	}
}

// When the call's own attempt and the worker take up one message at once, only one of them sends it.
func TestA2AConcurrentAttemptsSendAMessageOnce(t *testing.T) {
	t.Parallel()
	s, h, st, cfg, from, to := a2aFixture(t)
	m, _, err := s.a2aPost(t.Context(), st, from, to, "Once.", "Once.")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if err := s.process(t.Context(), st, cfg, a2aReload(t, st, m.ID)); err != nil && !errors.Is(err, errA2AConflict) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if sends := h.sends(); len(sends) != 1 || a2aReload(t, st, m.ID).State != a2aDelivered {
		t.Fatalf("sends %+v", sends)
	}
}

// A standby manager (or A2A turned off) offers no A2A, and a refusal of the owner's policy stops a send before
// anything is stored or sent.
func TestA2AIsOffOnStandbyAndKeepsTheOwnersPolicy(t *testing.T) {
	t.Parallel()
	s, h, _, _, from, to := a2aFixture(t)
	h.sendRefusal = errors.New("the owner's policy refuses it")
	if text, failed := a2aTool(t, s, from.Ref, "a2a_send", map[string]any{"session_id": to.Session, "text": "Hi."}); !failed ||
		text != "the owner's policy refuses it" {
		t.Fatalf("a refused send: %q", text)
	}
	h.cfg = assistantwire.A2AConfig{Disabled: true}
	if text, failed := a2aTool(t, s, from.Ref, "a2a_sessions", map[string]any{}); !failed || text != errA2AUnavailable.Error() {
		t.Fatalf("on standby: %q", text)
	}
	if s.Discoverable(t.Context(), from.Ref) || len(h.sends()) != 0 {
		t.Fatal("A2A is still offered on standby")
	}
}

// The store keeps one message per request key and saves only over the revision it was read at.
func TestA2AStoreKeepsOneMessagePerKeyAndRevision(t *testing.T) {
	t.Parallel()
	_, _, st, _, from, to := a2aFixture(t)
	ctx := t.Context()
	row := managerstore.A2ARow{ID: "m-1", Owner: from.Owner, Request: "fp-1", TargetMachine: to.Machine, TargetSession: to.Session,
		SourceMachine: from.Ref.Machine, SourceSession: from.Ref.Session, State: a2aQueued, Body: json.RawMessage(`{"text":"x"}`)}
	first, err := st.A2ACreate(ctx, row)
	if err != nil || first == nil || first.ID != "m-1" {
		t.Fatalf("create: %+v, %v", first, err)
	}
	row.ID = "m-2"
	if again, err := st.A2ACreate(ctx, row); err != nil || again.ID != "m-1" {
		t.Fatalf("same key: %+v, %v", again, err)
	}
	claimed, err := st.A2AClaim(ctx, 10)
	if err != nil || len(claimed) != 1 || claimed[0].ID != "m-1" {
		t.Fatalf("claim: %+v, %v", claimed, err)
	}
	stale := *first
	first.State = a2aDelivered
	if ok, err := st.A2AUpdate(ctx, *first, nil); !ok || err != nil {
		t.Fatalf("update: %v, %v", ok, err)
	}
	if ok, err := st.A2AUpdate(ctx, stale, nil); ok || err != nil {
		t.Fatalf("a stale update was saved: %v, %v", ok, err)
	}
	if claimed, _ := st.A2AClaim(ctx, 10); len(claimed) != 0 {
		t.Fatalf("a settled message was claimed: %+v", claimed)
	}
}

// A send that meets a session ending as it ran is looked at again at once and resumes the session. A resume the node
// refuses for good fails the message at once, and its sender is told: the owner's Stop the node confirms, or a session
// its runtime cannot resume. A resume refused for now (resume_not_allowed) waits, and an owner's Stop the row shows
// by the next look fails it then.
func TestA2ARefusalsOfSendAndResumeReachTheirOutcome(t *testing.T) {
	t.Parallel()
	s, h, st, _, from, to := a2aFixture(t)
	h.sendErr, h.delivered = &rpc.Error{Code: proto.CodeAgentStopped, Message: "the agent stopped"}, "none"
	out := a2aSendOK(t, s, from.Ref, map[string]any{"session_id": to.Session, "text": "Ending race."})
	m := a2aStored(t, s, st, from, to, "Ending race.")
	if out.Delivery != "waiting" || m.State != a2aQueued || m.Tries != 1 || !strings.Contains(m.Why, "ended as the message went") {
		t.Fatalf("a send that met the session's end: %+v, %+v", out, m)
	}
	h.setSession(to.Machine, to.Session, func(x *proto.Session) {
		x.Status, x.Capabilities = proto.StatusOffline, &proto.SessionCapabilities{StopCause: proto.StopIdle}
	})
	if err := s.ProcessMessage(t.Context(), m.ID); err != nil {
		t.Fatal(err)
	}
	<-h.resumed
	st.waitForUpdate(t, "the resume after the race", func() bool { return a2aReload(t, st, m.ID).State == a2aDelivered })

	for _, c := range []struct {
		code, why string
	}{
		{proto.CodeAgentStopped, errA2AOwnStop.Error()},
		{"runtime_session", "that session cannot be resumed"},
		{"not_found", "that session cannot be resumed"},
	} {
		h.resumeErr = &rpc.Error{Code: c.code, Message: "refused: " + c.code}
		text := "Wake up, " + c.code + "."
		a2aSendOK(t, s, from.Ref, map[string]any{"session_id": to.Session, "text": text})
		<-h.resumed
		resumes := h.resumedWith()
		m := a2aReload(t, st, a2aMessageID(t, resumes[len(resumes)-1]))
		st.waitForUpdate(t, "the refused resume's notice", func() bool { return a2aBounceOf(t, st, m.ID) != nil })
		if m = a2aReload(t, st, m.ID); m.State != a2aFailed || !strings.HasPrefix(m.Why, c.why) {
			t.Fatalf("%s: %+v", c.code, m)
		}
	}

	h.resumeErr = &rpc.Error{Code: "resume_not_allowed", Message: "A start of this session began a moment ago; resume it again later."}
	a2aSendOK(t, s, from.Ref, map[string]any{"session_id": to.Session, "text": "Wake up again."})
	<-h.resumed
	resumes := h.resumedWith()
	m = a2aReload(t, st, a2aMessageID(t, resumes[len(resumes)-1]))
	st.waitForUpdate(t, "the parked resume", func() bool { return a2aReload(t, st, m.ID).State == a2aQueued })
	h.setSession(to.Machine, to.Session, func(x *proto.Session) { x.Capabilities.StopCause = proto.StopUser })
	if err := s.ProcessMessage(t.Context(), m.ID); err != nil {
		t.Fatal(err)
	}
	if m = a2aReload(t, st, m.ID); m.State != a2aFailed || m.Why != errA2AOwnStop.Error() || a2aBounceOf(t, st, m.ID) == nil {
		t.Fatalf("an owner's Stop seen on the next look: %+v", m)
	}
}

// A session that ended for a cause only a delegated resume takes (its own end, /exit) is reached only when its node
// says it takes one; otherwise a2a_send says to ask the user, and nothing is sent.
func TestA2ASendResumesOnlyWhatTheNodeCanResume(t *testing.T) {
	t.Parallel()
	s, h, _, _, from, to := a2aFixture(t)
	h.setSession(to.Machine, to.Session, func(x *proto.Session) {
		x.Status, x.Capabilities = proto.StatusOffline, &proto.SessionCapabilities{StopCause: proto.StopExit}
	})
	if text, failed := a2aTool(t, s, from.Ref, "a2a_send", map[string]any{"session_id": to.Session, "text": "Back?"}); !failed || text != errA2ANoResume.Error() {
		t.Fatalf("a node that takes no delegated resume: %q", text)
	}
	h.setSession(to.Machine, to.Session, func(x *proto.Session) { x.Capabilities.DelegatedResume = true })
	if out := a2aSendOK(t, s, from.Ref, map[string]any{"session_id": to.Session, "text": "Back?"}); out.Delivery != "delivering" {
		t.Fatalf("a node that takes one: %+v", out)
	}
	<-h.resumed
}

func TestA2AResumeSettlesMissingWorkdirsAndRetriesUnsentCalls(t *testing.T) {
	t.Parallel()
	s, h, st, _, from, to := a2aFixture(t)
	h.delivered = "none"
	for _, tc := range []struct {
		name  string
		err   error
		state string
		tries int
	}{
		{"workdir gone", &rpc.Error{Code: proto.CodeWorkdirGone}, a2aFailed, 0},
		{"no folder", &rpc.Error{Code: proto.CodeNoFolder}, a2aFailed, 0},
		{"timeout", rpc.NotSent(context.DeadlineExceeded), a2aQueued, 1},
		{"offline", &rpc.Error{Code: devicewire.CodeMachineOffline}, a2aQueued, 1},
		{"transport closed", rpc.NotSent(rpc.ErrClosed), a2aQueued, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _, err := s.a2aStore(t.Context(), st, from, to, "Resume the session.", nil, tc.name)
			if err != nil {
				t.Fatal(err)
			}
			h.resumeErr = tc.err
			if err := s.a2aResume(t.Context(), st, m, proto.Session{}); err != nil {
				t.Fatal(err)
			}
			<-h.resumed
			st.waitForUpdate(t, "the resume receipt", func() bool {
				return a2aReload(t, st, m.ID).State != a2aSending
			})
			m = a2aReload(t, st, m.ID)
			if m.State != tc.state || m.Tries != tc.tries {
				t.Fatalf("state = %q, tries = %d; want %q, %d", m.State, m.Tries, tc.state, tc.tries)
			}
			if m.State == a2aFailed {
				st.waitForUpdate(t, "the refusal notice", func() bool { return a2aBounceOf(t, st, m.ID) != nil })
			} else if a2aBounceOf(t, st, m.ID) != nil {
				t.Fatal("a queued resume reported failure")
			}
		})
	}
}

func TestA2ASendFailsImmediatelyWhenWorkdirIsGone(t *testing.T) {
	t.Parallel()
	for _, code := range []string{proto.CodeWorkdirGone, proto.CodeNoFolder} {
		t.Run(code, func(t *testing.T) {
			t.Parallel()
			s, h, st, _, from, to := a2aFixture(t)
			h.sendErr, h.delivered = &rpc.Error{Code: code, Message: "working directory removed"}, "none"
			out := a2aSendOK(t, s, from.Ref, map[string]any{"session_id": to.Session, "text": "Check the build."})
			sends := h.sends()
			if len(sends) != 1 {
				t.Fatalf("send attempts = %d, want 1", len(sends))
			}
			id := a2aMessageID(t, sends[0])
			m := a2aReload(t, st, id)
			if out.Delivery != "failed" || m.State != a2aFailed || m.Tries != 0 || out.Note != m.Why || a2aBounceOf(t, st, id) != nil {
				t.Fatalf("first send: delivery=%q state=%q tries=%d duplicate=%v", out.Delivery, m.State, m.Tries, a2aBounceOf(t, st, id) != nil)
			}
			if err := s.ProcessMessage(t.Context(), id); err != nil {
				t.Fatal(err)
			}
			if sends := len(h.sends()); sends != 1 {
				t.Fatalf("send attempts after reprocessing = %d, want 1", sends)
			}
		})
	}
}

func TestA2ASendReportsARefusalAfterTheCallerDetached(t *testing.T) {
	t.Parallel()
	s, h, st, _, from, to := a2aFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h.sendOutcome = func(context.Context, json.RawMessage, any) error {
		cancel()
		return &rpc.Error{Code: "read_only", Message: "not writable"}
	}
	args, _ := json.Marshal(map[string]any{"session_id": to.Session, "text": "Check the docs."})
	s.Tool(ctx, from.Ref, "a2a_send", args)
	id := a2aMessageID(t, h.sends()[0])
	if n := a2aBounceOf(t, st, id); n == nil || n.target() != from.Ref || !strings.Contains(n.Text, "not writable") {
		t.Fatalf("missing detached refusal: %+v", n)
	}
}

type refusalTestClock struct{ Clock }

func (refusalTestClock) WithTimeout(ctx context.Context, _ time.Duration) (context.Context, context.CancelFunc) {
	return context.WithCancel(ctx)
}

// A refusal stops being tried at its limit: a send refused for good (a session that takes no messages from Agents)
// fails at once, a resume refused a2aResumeRefusals times running fails, and any refusal fails a message a day old;
// each time the sender is told.
func TestA2ARefusalsStopAtTheirLimit(t *testing.T) {
	t.Parallel()
	s, h, st, _, from, to := a2aFixture(t)
	// Refusal counts and message age use the fixture clock. Wall-clock
	// SQLite delays must not expire a resume receipt in this test.
	s.clock = refusalTestClock{h.clock}
	h.sendErr, h.delivered = &rpc.Error{Code: "read_only", Message: "this pane was opened by hand"}, "none"
	out := a2aSendOK(t, s, from.Ref, map[string]any{"session_id": to.Session, "text": "Read only?"})
	sends := h.sends()
	m := a2aReload(t, st, a2aMessageID(t, sends[len(sends)-1]))
	if out.Delivery != "failed" || m.State != a2aFailed || !strings.Contains(m.Why, "does not take messages from Agents") || a2aBounceOf(t, st, m.ID) != nil {
		t.Fatalf("a send refused for good: %+v, %+v", out, m)
	}

	h.sendErr = nil
	h.setSession(to.Machine, to.Session, func(x *proto.Session) {
		x.Status, x.Capabilities = proto.StatusOffline, &proto.SessionCapabilities{StopCause: proto.StopIdle}
	})
	h.resumeErr = &rpc.Error{Code: "resume_not_allowed", Message: "not now"}
	a2aSendOK(t, s, from.Ref, map[string]any{"session_id": to.Session, "text": "Resume me eventually."})
	for i := 0; ; i++ {
		<-h.resumed
		resumes := h.resumedWith()
		id := a2aMessageID(t, resumes[len(resumes)-1])
		st.waitForUpdate(t, "the refused resume", func() bool { m = a2aReload(t, st, id); return m.Tries == i+1 })
		if m.State == a2aFailed {
			st.waitForUpdate(t, "its notice", func() bool { return a2aBounceOf(t, st, m.ID) != nil })
			if i+1 != a2aResumeRefusals || !strings.Contains(m.Why, "keeps refusing") {
				t.Fatalf("after %d refusals: %+v", i+1, m)
			}
			break
		}
		if err := s.ProcessMessage(t.Context(), m.ID); err != nil {
			t.Fatal(err)
		}
	}

	h.setSession(to.Machine, to.Session, func(x *proto.Session) {
		x.Status, x.Capabilities = proto.StatusIdle, &proto.SessionCapabilities{Send: true, Read: true}
	})
	h.sendErr = a2aRefused("busy")
	a2aSendOK(t, s, from.Ref, map[string]any{"session_id": to.Session, "text": "Busy for long?"})
	sends = h.sends()
	m = a2aReload(t, st, a2aMessageID(t, sends[len(sends)-1]))
	h.clock.now = h.clock.now.Add(a2aWaitFor + time.Hour)
	if err := s.ProcessMessage(t.Context(), m.ID); err != nil {
		t.Fatal(err)
	}
	if m = a2aReload(t, st, m.ID); m.State != a2aFailed || !strings.Contains(m.Why, "for a day") || a2aBounceOf(t, st, m.ID) == nil {
		t.Fatalf("a send refused for a day: %+v", m)
	}
}

// One sender's messages to a session arrive in the order sent: a later one waits while an earlier one is on its way.
func TestA2AMessagesFromOneSenderKeepTheirOrder(t *testing.T) {
	t.Parallel()
	s, h, st, _, from, to := a2aFixture(t)
	h.sendErr, h.delivered = a2aRefused("busy"), "none"
	a2aSendOK(t, s, from.Ref, map[string]any{"session_id": to.Session, "text": "Do X."})
	first := a2aReload(t, st, a2aMessageID(t, h.sends()[0]))
	h.sendErr = nil
	later := a2aSendOK(t, s, from.Ref, map[string]any{"session_id": to.Session, "text": "Actually, do not do X."})
	if later.Delivery != "waiting" || !strings.Contains(later.Note, "earlier message") || len(h.sends()) != 1 {
		t.Fatalf("the later message: %+v, sends %d", later, len(h.sends()))
	}
	if err := s.ProcessMessage(t.Context(), first.ID); err != nil {
		t.Fatal(err)
	}
	second := a2aStored(t, s, st, from, to, "Actually, do not do X.")
	if err := s.ProcessMessage(t.Context(), second.ID); err != nil {
		t.Fatal(err)
	}
	sends := h.sends()
	if len(sends) != 3 || !strings.HasSuffix(sends[1]["text"].(string), "\n\nDo X.") ||
		!strings.HasSuffix(sends[2]["text"].(string), "\n\nActually, do not do X.") {
		t.Fatalf("order of delivery: %+v", sends)
	}
}

// A message that failed gives up its place: the same text sent again is a new message, delivered once it can be.
func TestA2ASendingAgainAfterAFailureIsANewMessage(t *testing.T) {
	t.Parallel()
	s, h, st, _, from, to := a2aFixture(t)
	h.setSession(to.Machine, to.Session, func(x *proto.Session) {
		x.Status, x.Capabilities = proto.StatusOffline, &proto.SessionCapabilities{StopCause: proto.StopIdle}
	})
	h.resumeErr = &rpc.Error{Code: proto.CodeAgentStopped, Message: "stopped"}
	a2aSendOK(t, s, from.Ref, map[string]any{"session_id": to.Session, "text": "Again?"})
	<-h.resumed
	failed := a2aMessageID(t, h.resumedWith()[0])
	st.waitForUpdate(t, "the failure", func() bool { return a2aReload(t, st, failed).settled() })
	h.resumeErr = nil
	out := a2aSendOK(t, s, from.Ref, map[string]any{"session_id": to.Session, "text": "Again?"})
	// The resume can finish before the caller reads the reply.
	if (out.Delivery != "delivering" && out.Delivery != "delivered") || out.Note != "" {
		t.Fatalf("sent again after the failure: %+v", out)
	}
	<-h.resumed
	again := a2aMessageID(t, h.resumedWith()[1])
	if again == failed || out.InputID != a2aDeliveryID(again) {
		t.Fatalf("retry id %q, failed id %q, reply %+v", again, failed, out)
	}
	st.waitForUpdate(t, "delivery of the new message", func() bool { return a2aReload(t, st, again).State == a2aDelivered })
}

// A start whose caller stopped waiting reaches it as a notice when it fails; a caller still waiting reads the failure
// in its answer and gets no notice.
func TestA2ADetachedStartFailureReachesTheCaller(t *testing.T) {
	t.Parallel()
	s, h, st, cfg, from, _ := a2aFixture(t)
	raw, _ := json.Marshal(map[string]any{"prompt": "Start slowly.", "launcher": "codex"})
	m, err := s.a2aCreate(t.Context(), st, cfg, from, raw)
	if err != nil {
		t.Fatal(err)
	}
	m = s.a2aDetach(t.Context(), st, m)
	if !m.Start.Detached {
		t.Fatalf("not detached: %+v", m.Start)
	}
	if err := s.a2aLaunched(t.Context(), st, m, proto.Session{}, errors.New("the launcher crashed"), false); err != nil {
		t.Fatal(err)
	}
	if got := a2aReload(t, st, m.ID); got.State != a2aFailed || a2aBounceOf(t, st, m.ID) == nil {
		t.Fatalf("a detached start that failed: %+v", got)
	}
	_ = h
}

func TestA2AHeldQueueWaitsForEchoAfterLongInteraction(t *testing.T) {
	t.Parallel()
	s, h, st, _, from, to := a2aFixture(t)
	ctx := t.Context()
	replies := 0
	s.peerReplied = func(context.Context, Ref, Ref) { replies++ }
	h.sendOutcome = func(_ context.Context, _ json.RawMessage, out any) error {
		return fakeResult(out, map[string]bool{"held_for_interaction": true, "queued": true})
	}
	out := a2aSendOK(t, s, from.Ref, map[string]any{"session_id": to.Session, "text": "Ready to review."})
	id := strings.TrimPrefix(out.InputID, proto.A2ADeliveryPrefix)
	op, _, err := st.HoldOperation(ctx, managerstore.HeldOperation{Kind: managerstore.HeldKindMessage,
		OpID: out.InputID, MachineID: to.Machine, SessionID: to.Session, Call: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	h.clock.now = h.clock.now.Add(a2aConfirmFor + time.Hour)
	claim, ok, err := st.ClaimHeldOperation(ctx, op.Seq, h.clock.now)
	if err != nil || !ok {
		t.Fatalf("claim: %v, %v", ok, err)
	}
	if ok, err := st.DiscardHeldTry(ctx, op.Seq, claim.Attempts); err != nil || !ok {
		t.Fatalf("queue receipt: %v, %v", ok, err)
	}
	for range 2 {
		if state := deliveryState(t, s, st, id); state != a2aUncertain || replies != 0 || len(h.sends()) != 1 {
			t.Fatalf("before echo: state=%s replies=%d sends=%d", state, replies, len(h.sends()))
		}
	}
	h.echoes[out.InputID] = true
	for range 2 {
		if state := deliveryState(t, s, st, id); state != a2aDelivered || replies != 1 || len(h.sends()) != 1 {
			t.Fatalf("after echo: state=%s replies=%d sends=%d", state, replies, len(h.sends()))
		}
	}
}

func TestA2ASettlesFromDurableOutboxWithoutResending(t *testing.T) {
	t.Parallel()
	for _, state := range []string{managerstore.HeldDelivered, managerstore.HeldFailed, managerstore.HeldCancelled, managerstore.HeldUnconfirmed} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			s, h, st, _, from, to := a2aFixture(t)
			ctx := t.Context()
			h.sendOutcome = func(ctx context.Context, raw json.RawMessage, out any) error {
				var p struct {
					ID string `json:"client_msg_id"`
				}
				_ = json.Unmarshal(raw, &p)
				_, _, err := st.HoldOperation(ctx, managerstore.HeldOperation{Kind: managerstore.HeldKindMessage,
					OpID: p.ID, MachineID: to.Machine, SessionID: to.Session, Call: raw})
				if err != nil {
					return err
				}
				return fakeResult(out, map[string]bool{"held_for_interaction": true})
			}
			const text = "Example request after the owner answers."
			send := func(text string) a2aSent {
				return a2aSendOK(t, s, from.Ref, map[string]any{"session_id": to.Session, "text": text})
			}
			first, second := send(text), send("Next input")
			if first.Delivery != "waiting" || second.Delivery != "waiting" {
				t.Fatalf("durable queue receipts: %+v, %+v", first, second)
			}
			a := strings.TrimPrefix(first.InputID, proto.A2ADeliveryPrefix)
			b := strings.TrimPrefix(second.InputID, proto.A2ADeliveryPrefix)
			if err := s.ProcessMessage(ctx, a); err != nil || len(h.sends()) != 2 {
				t.Fatalf("pending receipt caused a resend: %v, sends=%d", err, len(h.sends()))
			}
			ops, err := st.HeldOperations(ctx, managerstore.HeldKindMessage)
			if err != nil || len(ops) != 2 || ops[0].OpID != first.InputID || ops[1].OpID != second.InputID {
				t.Fatalf("outbox order: %+v, %v", ops, err)
			}

			settle := func(op managerstore.HeldOperation, state string) {
				t.Helper()
				if state == managerstore.HeldCancelled {
					if ok, err := st.DeleteHeldOperation(ctx, op.Seq); err != nil || !ok {
						t.Fatalf("discard: %v, %v", ok, err)
					}
					return
				}
				claimed, ok, err := st.ClaimHeldOperation(ctx, op.Seq, time.Now())
				if err != nil || !ok {
					t.Fatalf("claim: %v, %v", ok, err)
				}
				switch state {
				case managerstore.HeldFailed:
					ok, err = st.SettleHeldTry(ctx, op.Seq, claimed.Attempts, managerstore.HeldFailed, managerstore.HeldRefused, "The target refused the input")
				case managerstore.HeldUnconfirmed:
					ok, err = st.DiscardHeldTry(ctx, op.Seq, claimed.Attempts)
				default:
					ok, err = st.DeleteHeldTry(ctx, op.Seq, claimed.Attempts)
				}
				if err != nil || !ok {
					t.Fatalf("settle: %v, %v", ok, err)
				}
			}
			settle(ops[0], state)
			settle(ops[1], managerstore.HeldDelivered)
			for _, id := range []string{a, b, a} {
				if err := s.ProcessMessage(ctx, id); err != nil {
					t.Fatal(err)
				}
			}
			got := a2aReload(t, st, a)
			switch state {
			case managerstore.HeldUnconfirmed:
				h.clock.now = got.Attempted.Add(a2aConfirmFor)
				checkUnconfirmed(t, s, st, got)
			case managerstore.HeldDelivered:
				if got.State != a2aDelivered || got.Why != "" || a2aBounceOf(t, st, a) != nil {
					t.Fatalf("delivery without native echo failed to settle: %+v", got)
				}
			default:
				if got.State != a2aFailed || got.Why == "" || a2aBounceOf(t, st, a) == nil {
					t.Fatalf("outbox %s did not fail with a reason: %+v", state, got)
				}
			}
			if actual := a2aReload(t, st, b); actual.State != a2aDelivered || len(h.sends()) != 2 {
				t.Fatalf("second input or duplicate delivery: %+v, sends=%d", actual, len(h.sends()))
			}
			if got.State == a2aFailed {
				retried := send(text)
				if retried.Delivery != "waiting" || retried.InputID == first.InputID || len(h.sends()) != 3 {
					t.Fatalf("explicit retry failed to get a new input: %+v", retried)
				}
			}
		})
	}
}

func TestA2ASendReportsDesktopEvidenceWithoutClaimingDelivery(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name             string
		input            proto.InputReceipt
		code, want, note string
	}{
		{"accepted", proto.InputReceipt{State: proto.InputAccepted}, "", proto.InputAccepted, "accepted"},
		{"visible", proto.InputReceipt{State: proto.InputVisible}, "", proto.InputVisible, "appeared"},
		{"held", proto.InputReceipt{State: proto.InputHeld, Reason: proto.InputReasonBypass}, "peer_held", proto.InputHeld, "Bypass permissions"},
		{"expired", proto.InputReceipt{State: proto.InputExpired}, "peer_expired", proto.InputExpired, "expired"},
		{"unconfirmed", proto.InputReceipt{State: proto.InputUnconfirmed}, "peer_unconfirmed", proto.InputUnconfirmed, "could not confirm"},
		{"legacy hold", proto.InputReceipt{}, "peer_held", proto.InputUnconfirmed, "could not confirm"},
		{"legacy transport success", proto.InputReceipt{}, "", proto.InputUnconfirmed, "could not confirm"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, h, st, _, from, to := a2aFixture(t)
			h.setSession(to.Machine, to.Session, func(row *proto.Session) { row.SourceKind = proto.SourceClaudeDesktop })
			h.sendOutcome = func(_ context.Context, _ json.RawMessage, out any) error {
				if tc.code == "" {
					return fakeResult(out, a2aDeliveryReceipt{Input: tc.input})
				}
				data, _ := json.Marshal(map[string]any{"delivered": "unknown", "input_receipt": tc.input})
				return &rpc.Error{Code: tc.code, Data: data}
			}
			out := a2aSendOK(t, s, from.Ref, map[string]any{"session_id": to.Session, "text": "Check the results."})
			if out.Delivery != tc.want || out.InputID == "" || !strings.Contains(out.Note, tc.note) {
				t.Fatalf("receipt %+v; want %q containing %q", out, tc.want, tc.note)
			}
			if tc.want == proto.InputHeld && out.Reason != proto.InputReasonBypass {
				t.Fatalf("hold reason lost: %+v", out)
			}
			if n := a2aBounceOf(t, st, strings.TrimPrefix(out.InputID, proto.A2ADeliveryPrefix)+"-"+tc.want); n != nil {
				t.Fatalf("duplicate immediate receipt: %s", n.Text)
			}
		})
	}
}

func TestA2ADesktopReceiptUsesExactRelayAfterAmbiguousWrite(t *testing.T) {
	t.Parallel()
	s, h, st, _, from, to := a2aFixture(t)
	h.setSession(to.Machine, to.Session, func(row *proto.Session) { row.SourceKind = proto.SourceClaudeDesktop })
	h.sendErr = &rpc.Error{Code: "peer_unconfirmed", Data: json.RawMessage(`{"delivered":"unknown"}`)}
	out := a2aSendOK(t, s, from.Ref, map[string]any{"session_id": to.Session, "text": "Check the results."})
	h.echoes[out.InputID] = true
	h.items = []proto.Item{{Role: "user", ClientMsgID: out.InputID, Text: "Check the results on Tuesday."}}
	id := strings.TrimPrefix(out.InputID, proto.A2ADeliveryPrefix)
	if err := s.ProcessMessage(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if got := a2aReload(t, st, id).Input.State; got != proto.InputUnconfirmed {
		t.Fatalf("legacy fuzzy echo promoted receipt to %s", got)
	}
	h.items[0].Text = prompts.RelayMessageText("Check the results.", nil, out.InputID)
	if err := s.ProcessMessage(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if got := a2aReload(t, st, id).Input.State; got != proto.InputVisible {
		t.Fatalf("exact relay echo not projected: %s", got)
	}
	if got := len(h.sends()); got != 1 {
		t.Fatalf("observation retried input: %d writes", got)
	}
}

func TestA2AHeldReceiptExpiresUnderTheSameInputAndPreservesProof(t *testing.T) {
	t.Parallel()
	s, h, st, _, from, to := a2aFixture(t)
	h.setSession(to.Machine, to.Session, func(row *proto.Session) { row.SourceKind = proto.SourceClaudeDesktop })
	inputArgs, _ := json.Marshal(map[string]any{"session_id": to.Session, "text": "Check the results."})
	proof := proto.SourcePermission{At: h.clock.Now().UTC(), Session: from.Ref.Session, Generation: "native-turn", Class: "bypass", Digest: proto.SourceCallDigest("a2a_send", inputArgs)}
	ctx := devicewire.WithSourcePermission(t.Context(), proof)
	h.sendOutcome = func(ctx context.Context, _ json.RawMessage, _ any) error {
		if got := devicewire.SourcePermissionFrom(ctx); got != proof {
			t.Errorf("Manager lost source proof: %+v", got)
		}
		return &rpc.Error{Code: "peer_held", Data: json.RawMessage(`{"delivered":"unknown","input_receipt":{"state":"held","reason":"bypass_permissions"}}`)}
	}
	reply := s.Tool(ctx, from.Ref, "a2a_send", inputArgs)
	var out a2aSent
	if err := json.Unmarshal([]byte(resultText(reply)), &out); err != nil || out.Delivery != proto.InputHeld {
		t.Fatalf("initial receipt: %q", resultText(reply))
	}
	h.inputReceipt = proto.InputReceipt{State: proto.InputExpired, Reason: proto.InputReasonExpired}
	id := strings.TrimPrefix(out.InputID, proto.A2ADeliveryPrefix)
	if err := s.ProcessMessage(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	row := a2aReload(t, st, id)
	if row.Input.State != proto.InputExpired || !row.settled() || len(h.sends()) != 1 || out.InputID != a2aDeliveryID(row.ID) ||
		a2aBounceOf(t, st, id+"-"+proto.InputExpired) == nil {
		t.Fatalf("expired receipt: %+v, %d writes", row, len(h.sends()))
	}
}

func TestA2ACreateDirectoryValidationAndCreateDirGuardrails(t *testing.T) {
	t.Parallel()
	s, h, st, _, from, _ := a2aFixture(t)
	existing := map[string]bool{
		"box:/code":                         true,
		"box:/home/me/.herdr/worktrees/app": true,
	}
	h.resolveDir = func(machine, path string) (proto.Workspace, error) {
		if existing[machine+":"+path] {
			return proto.Workspace{ID: path, Cwd: path, Available: true}, nil
		}
		return proto.Workspace{}, &rpc.Error{Code: proto.CodeNoFolder, Message: "directory " + path + " does not exist"}
	}

	// 1. Missing cwd without create_dir is rejected immediately before storing any A2A row or starting a session.
	if text, failed := a2aTool(t, s, from.Ref, "a2a_create", map[string]any{
		"machine_id": "box", "cwd": "/srv/other/missing", "prompt": "Inspect",
	}); !failed || !strings.Contains(text, "does not exist") {
		t.Fatalf("missing cwd: failed=%v text=%q", failed, text)
	}
	if len(h.started()) != 0 {
		t.Fatalf("refused a2a_create launched a session: %+v", h.started())
	}

	// 2. create_dir=true with missing parent is rejected immediately.
	if text, failed := a2aTool(t, s, from.Ref, "a2a_create", map[string]any{
		"machine_id": "box", "cwd": "/no-parent/sub/app", "create_dir": true, "prompt": "Inspect",
	}); !failed || !strings.Contains(text, "parent directory") {
		t.Fatalf("missing parent: failed=%v text=%q", failed, text)
	}

	// 3. create_dir=true on a managed/worktree path is rejected immediately.
	if text, failed := a2aTool(t, s, from.Ref, "a2a_create", map[string]any{
		"machine_id": "box", "cwd": "/home/me/.herdr/worktrees/app/removed-wt", "create_dir": true, "prompt": "Inspect",
	}); !failed || !strings.Contains(text, "managed or reserved") {
		t.Fatalf("worktree path: failed=%v text=%q", failed, text)
	}
	if rows, err := st.A2AStarts(t.Context(), from.Owner, time.Time{}); err != nil || len(rows) != 0 {
		t.Fatalf("refused a2a_create calls stored rows: %+v, %v", rows, err)
	}

	// 4. create_dir=true with existing parent passes and forwards create_dir=true to session.start.
	done := make(chan struct{})
	var replyText string
	var replyFailed bool
	go func() {
		defer close(done)
		replyText, replyFailed = a2aTool(t, s, from.Ref, "a2a_create", map[string]any{
			"machine_id": "box", "cwd": "/code/new-app", "create_dir": true, "prompt": "Bootstrap",
		})
	}()
	st.waitForUpdate(t, "stored launch", func() bool {
		rows, _ := st.A2AStarts(t.Context(), from.Owner, time.Time{})
		return len(rows) == 1
	})
	rows, _ := st.A2AStarts(t.Context(), from.Owner, time.Time{})
	if err := s.ProcessMessage(t.Context(), rows[0].ID); err != nil {
		t.Fatal(err)
	}
	st.waitForUpdate(t, "settled launch", func() bool {
		return a2aReload(t, st, rows[0].ID).State == a2aDelivered
	})
	h.clock.ticks <- h.clock.Now()
	<-done
	if replyFailed {
		t.Fatalf("valid create_dir a2a_create failed: %q", replyText)
	}
	starts := h.started()
	if len(starts) != 1 || starts[0]["cwd"] != "/code/new-app" || starts[0]["create_dir"] != true {
		t.Fatalf("session.start = %+v, want cwd=/code/new-app create_dir=true", starts)
	}
}

type detachClock struct {
	*testClock
	mu        sync.Mutex
	durations []time.Duration
	expire    func(time.Duration, context.CancelFunc)
}

func (c *detachClock) WithTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	c.mu.Lock()
	c.durations = append(c.durations, d)
	exp := c.expire
	c.mu.Unlock()
	child, cancel := context.WithCancel(ctx)
	if exp != nil {
		exp(d, cancel)
	}
	return child, cancel
}

func TestA2ACreateDetachesAfterSixtySecondsWhileStartKeepsFullTimeout(t *testing.T) {
	t.Parallel()
	s, h, st, _, from, _ := a2aFixture(t)
	s.startTimeout = func() time.Duration { return 5 * time.Minute }
	var cancelWait context.CancelFunc
	waitArmed := make(chan struct{}, 1)
	dc := &detachClock{
		testClock: h.clock,
		expire: func(d time.Duration, cancel context.CancelFunc) {
			if d == a2aCreateWait {
				cancelWait = cancel
				select {
				case waitArmed <- struct{}{}:
				default:
				}
			}
		},
	}
	s.clock = dc
	done := make(chan struct{})
	var replyText string
	var replyFailed bool
	go func() {
		defer close(done)
		replyText, replyFailed = a2aTool(t, s, from.Ref, "a2a_create", map[string]any{
			"prompt": "Slow start test.", "launcher": "codex",
		})
	}()
	<-waitArmed
	cancelWait()
	<-done
	var out a2aCreated
	if replyFailed || json.Unmarshal([]byte(replyText), &out) != nil || out.Session != "" || !strings.Contains(out.Note, "still starting") {
		t.Fatalf("expected detached still-starting receipt at 60s, got failed=%v text=%q", replyFailed, replyText)
	}
	// The queued start itself keeps the full 5-minute timeout when processed in the background.
	rows, _ := st.A2AStarts(t.Context(), from.Owner, time.Time{})
	if len(rows) != 1 {
		t.Fatalf("stored launches = %d, want 1", len(rows))
	}
	if err := s.ProcessMessage(t.Context(), rows[0].ID); err != nil {
		t.Fatal(err)
	}
	st.waitForUpdate(t, "background launch settled", func() bool {
		return a2aReload(t, st, rows[0].ID).State == a2aDelivered
	})
	dc.mu.Lock()
	gotDurations := append([]time.Duration(nil), dc.durations...)
	dc.mu.Unlock()
	has60, has5m := false, false
	for _, d := range gotDurations {
		if d == a2aCreateWait {
			has60 = true
		}
		if d == 5*time.Minute {
			has5m = true
		}
	}
	if !has60 || !has5m {
		t.Fatalf("observed timeouts = %v, want both %v (a2a_create wait) and %v (deliverLaunch)", gotDurations, a2aCreateWait, 5*time.Minute)
	}
}

func TestA2AUnknownFieldRefusalNamesAcceptedFields(t *testing.T) {
	t.Parallel()
	s, _, _, _, from, to := a2aFixture(t)
	text, failed := a2aTool(t, s, from.Ref, "a2a_send", map[string]any{"session_id": to.Session, "message": "hello"})
	if !failed || !strings.Contains(text, `unknown field "message"`) || !strings.Contains(text, "accepted fields:") || !strings.Contains(text, "text") {
		t.Fatalf("unknown field refusal = %q (failed=%v)", text, failed)
	}
	text, failed = a2aTool(t, s, from.Ref, "a2a_create", map[string]any{"prompt": "Review the change.", "unknown": true})
	if !failed || !strings.Contains(text, "deliverable") || strings.Contains(text, "fanout_limit") || strings.Contains(text, "max_turns") {
		t.Fatalf("launch field list = %q (failed=%v)", text, failed)
	}
}
