package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
)

// hooked is one exchange the domain put to a hook.
type hooked struct {
	Session Ref
	Cause   hookwire.CausalContext
	Payload hookwire.A2APayload
}

// hookLog records what the domain puts to the hooks. Each call writes to the store and takes the admission lock, which
// no caller of a hook may hold.
type hookLog struct {
	t       *testing.T
	hub     *a2aTestHub
	st      *testStore
	rows    atomic.Int64
	landing chan struct{}                // told of each arrival
	rule    func(hooked) (string, error) // of A2ASend; nil passes
	mu      sync.Mutex
	sent    []hooked
	landed  []hooked
}

func newHookLog(t *testing.T, s *Domain, h *a2aTestHub, st *testStore) *hookLog {
	log := &hookLog{t: t, hub: h, st: st, landing: make(chan struct{}, 64)}
	s.hooks = log
	return log
}

func (l *hookLog) free(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	id := fmt.Sprintf("probe-%d", l.rows.Add(1))
	if _, err := l.st.A2ACreate(ctx, managerstore.A2ARow{ID: id, Owner: "probe", Request: id, State: a2aObserved, Body: []byte(`{}`)}); err != nil {
		l.t.Errorf("a hook could not write to the store: %v", err)
	}
	if !l.hub.admit.TryLock() {
		l.t.Error("a hook runs under the admission lock")
		return
	}
	l.hub.admit.Unlock()
}

func (l *hookLog) Send(ctx context.Context, from Ref, cause hookwire.CausalContext, p hookwire.A2APayload,
	fits func(string) bool) (string, error) {
	l.free(ctx)
	call := hooked{from, cause, p}
	l.mu.Lock()
	l.sent = append(l.sent, call)
	l.mu.Unlock()
	if l.rule == nil {
		return p.Text, nil
	}
	text, err := l.rule(call)
	if err == nil && !fits(text) {
		err = errors.New("the rewritten words cannot be sent")
	}
	return text, err
}

func (l *hookLog) Received(ctx context.Context, to Ref, cause hookwire.CausalContext, p hookwire.A2APayload) {
	l.free(ctx)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.landed = append(l.landed, hooked{to, cause, p})
	l.landing <- struct{}{}
}

func (l *hookLog) calls() (sent, landed []hooked) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]hooked(nil), l.sent...), append([]hooked(nil), l.landed...)
}

// sendAs is from's a2a_send of text to session to, in the work of cause.
func sendAs(t *testing.T, s *Domain, cause managerstore.CausalLineage, from, to Ref, text string) (string, bool) {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"session_id": to.Session, "text": text})
	res := s.Tool(managerstore.WithCausal(t.Context(), cause), from, "a2a_send", raw)
	return resultText(res), res.IsError
}

func deliveryState(t *testing.T, s *Domain, st Store, id string) string {
	t.Helper()
	if err := s.ProcessMessage(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	return a2aReload(t, st, id).State
}

var ownerWork = managerstore.CausalLineage{RootID: "own:1", Trust: string(hookwire.TrustOwner)}

// A send meets its rules once, when it is made: not when the same text is sent again, nor on any of the delivery
// worker's tries. Its arrival is told once, after it, as work rules may make no more of.
func TestA2ASendMeetsItsRulesOnceAndArrivesOnce(t *testing.T) {
	t.Parallel()
	s, h, st, _, from, to := a2aFixture(t)
	log := newHookLog(t, s, h, st)
	h.offline[to.Machine] = true
	if got, failed := sendAs(t, s, ownerWork, from.Ref, to, "Please review."); failed || !strings.Contains(got, `"waiting"`) {
		t.Fatalf("a send to an offline computer: %s", got)
	}
	m := a2aStored(t, s, st, from, to, "Please review.")
	if got, failed := sendAs(t, s, ownerWork, from.Ref, to, "Please review."); failed || !strings.Contains(got, "it was not sent again") {
		t.Fatalf("the same send again: %s", got)
	}
	for range 3 {
		if state := deliveryState(t, s, st, m.ID); state != a2aQueued {
			t.Fatalf("while its computer is away: %s", state)
		}
	}
	h.mu.Lock()
	h.offline[to.Machine], h.sendErr = false, errors.New("connection reset")
	h.mu.Unlock()
	if state := deliveryState(t, s, st, m.ID); state != a2aUncertain {
		t.Fatalf("an unknown outcome: %s", state)
	}
	if _, landed := log.calls(); len(landed) != 0 {
		t.Fatalf("told of an arrival nothing confirmed: %+v", landed)
	}
	h.mu.Lock()
	h.echoes[a2aDeliveryID(m.ID)] = true
	h.mu.Unlock()
	for range 3 {
		if state := deliveryState(t, s, st, m.ID); state != a2aDelivered {
			t.Fatalf("once echoed: %s", state)
		}
	}
	sent, landed := log.calls()
	cause := hookwire.CausalContext{RootID: "own:1", Trust: hookwire.TrustInternal}
	want := hooked{from.Ref, cause, hookwire.A2APayload{PeerKind: hookwire.PeerInternal, PeerID: to.Session, PeerMachineID: to.Machine,
		Text: "Please review."}}
	if len(sent) != 1 || fmt.Sprint(sent[0]) != fmt.Sprint(want) {
		t.Fatalf("A2ASend: %+v, want one %+v", sent, want)
	}
	cause.DispatchGen = 1
	want = hooked{to, cause, hookwire.A2APayload{PeerKind: hookwire.PeerInternal, PeerID: from.Ref.Session,
		PeerMachineID: from.Ref.Machine, Text: "Please review."}}
	if len(landed) != 1 || fmt.Sprint(landed[0]) != fmt.Sprint(want) {
		t.Fatalf("A2AReceived: %+v, want one %+v", landed, want)
	}
}

// A refused send stores and sends nothing, and a rewrite changes the words alone: the message goes to the same
// session, in the same work, and the same send again is the message stored first.
func TestARefusedOrRewrittenSend(t *testing.T) {
	t.Parallel()
	s, h, st, _, from, to := a2aFixture(t)
	log := newHookLog(t, s, h, st)
	log.rule = func(hooked) (string, error) { return "", errors.New("hook dlp (the owner's rule) refused this call") }
	for range 2 {
		if got, failed := sendAs(t, s, ownerWork, from.Ref, to, "token 123"); !failed || !strings.Contains(got, "hook dlp") {
			t.Fatalf("a refused send: %s", got)
		}
	}
	if m, err := st.A2ARequest(t.Context(), from.Owner, a2aRetryKeys(to, "token 123", nil, s.clock.Now())[0]); m != nil || err != nil {
		t.Fatalf("a refused send was stored: %+v, %v", m, err)
	}
	log.rule = func(hooked) (string, error) { return "token [redacted]", nil }
	var turn managerstore.CausalLineage
	h.sendOutcome = func(ctx context.Context, _ json.RawMessage, _ any) error {
		turn = managerstore.CausalFrom(ctx)
		return nil
	}
	if got, failed := sendAs(t, s, ownerWork, from.Ref, to, "token 123"); failed {
		t.Fatal(got)
	}
	sends := h.sends()
	if len(sends) != 1 || sends[0]["session_id"] != to.Session || sends[0]["machine"] != to.Machine {
		t.Fatalf("sends %+v", sends)
	}
	if text, _ := sends[0]["text"].(string); !strings.Contains(text, "token [redacted]") || strings.Contains(text, "token 123") {
		t.Fatalf("delivered %q", text)
	}
	if turn != (managerstore.CausalLineage{RootID: "own:1", Trust: string(hookwire.TrustInternal)}) {
		t.Fatalf("the recipient's turn runs in %+v", turn)
	}
	if got, failed := sendAs(t, s, ownerWork, from.Ref, to, "token 123"); failed || !strings.Contains(got, "it was not sent again") {
		t.Fatalf("the same send again: %s", got)
	}
	if sent, landed := log.calls(); len(sent) != 3 || len(landed) != 1 || landed[0].Payload.Text != "token [redacted]" {
		t.Fatalf("sent %+v, landed %+v", sent, landed)
	}
	// A rewrite that could not be sent is refused, and a send its caller may not make is judged by no rule.
	log.rule = func(hooked) (string, error) { return strings.Repeat("x", a2aMaxText+1), nil }
	if got, failed := sendAs(t, s, ownerWork, from.Ref, to, "short"); !failed {
		t.Fatalf("an oversized rewrite was sent: %s", got)
	}
	h.sendRefusal = errors.New("this conversation may not send")
	if got, failed := sendAs(t, s, ownerWork, from.Ref, to, "another"); !failed || got != h.sendRefusal.Error() {
		t.Fatalf("a send not allowed: %s", got)
	}
	if sent, _ := log.calls(); len(sent) != 4 || len(h.sends()) != 1 {
		t.Fatalf("%d rules ran, %d sends", len(sent), len(h.sends()))
	}
}

// A rule's card can wait past the retry window, and the same send can arrive meanwhile: it is sent once, and sending it
// again finds it.
func TestASendThatWaitedOnACardIsSentOnce(t *testing.T) {
	t.Parallel()
	s, h, st, _, from, to := a2aFixture(t)
	log := newHookLog(t, s, h, st)
	h.clock.now = h.clock.now.Add(-time.Hour) // behind the store's own clock, which dates the messages
	log.rule = func(c hooked) (string, error) {
		h.clock.now = h.clock.now.Add(3 * a2aRetryWindow) // the card
		return c.Payload.Text, nil
	}
	for i := range 2 {
		if got, failed := sendAs(t, s, ownerWork, from.Ref, to, "Deploy."); failed || (i == 1) != strings.Contains(got, "not sent again") {
			t.Fatalf("%d: %s", i, got)
		}
	}
	// The same words from the same caller while the card waits, after which the first call finds them sent.
	waiting := false
	log.rule = func(c hooked) (string, error) {
		if !waiting {
			waiting = true
			if got, failed := sendAs(t, s, ownerWork, from.Ref, to, "Release."); failed {
				t.Error(got)
			}
		}
		return c.Payload.Text, nil
	}
	if got, failed := sendAs(t, s, ownerWork, from.Ref, to, "Release."); failed || !strings.Contains(got, "not sent again") {
		t.Fatalf("after the card: %s", got)
	}
	if sends := h.sends(); len(sends) != 2 {
		t.Fatalf("sends %+v", sends)
	}
}

// Work an outside source tainted stays so from the send to the arrival, and an arrival is always work of a second
// generation. A message with no lineage of its own is observed as such too.
func TestAnExchangesTrustFollowsIt(t *testing.T) {
	t.Parallel()
	s, h, st, _, from, to := a2aFixture(t)
	log := newHookLog(t, s, h, st)
	for i, cause := range []managerstore.CausalLineage{
		{RootID: "xa2a-report", Trust: string(hookwire.TrustExternalUntrusted)},
		{RootID: "rule", DispatchGen: 1, Trust: string(hookwire.TrustInternal)},
		{},
	} {
		if got, failed := sendAs(t, s, cause, from.Ref, to, fmt.Sprintf("Message %d.", i)); failed {
			t.Fatal(got)
		}
		sent, landed := log.calls()
		if len(sent) != i+1 || len(landed) != i+1 {
			t.Fatalf("%d: sent %+v, landed %+v", i, sent, landed)
		}
		want := hookwire.CausalContext{RootID: cause.RootID, DispatchGen: cause.DispatchGen, Trust: hookwire.Trust(cause.Trust)}
		if cause.Trust == "" {
			want = hookwire.CausalContext{DispatchGen: 1, Trust: hookwire.TrustInternal}
		}
		if got := sent[i].Cause; got != want {
			t.Errorf("%d: sent in %+v, want %+v", i, got, want)
		}
		if cause.Trust == "" {
			want.RootID = "sys:" + a2aStored(t, s, st, from, to, fmt.Sprintf("Message %d.", i)).ID
		}
		want.DispatchGen = 1
		if got := landed[i].Cause; got != want {
			t.Errorf("%d: arrived in %+v, want %+v", i, got, want)
		}
	}
}

// Persona's notice that a message did not arrive is no exchange between sessions.
func TestANoticeIsNoArrival(t *testing.T) {
	t.Parallel()
	s, h, st, _, from, to := a2aFixture(t)
	log := newHookLog(t, s, h, st)
	h.offline[to.Machine] = true
	a2aSendOK(t, s, from.Ref, map[string]any{"session_id": to.Session, "text": "Ship it."})
	m := a2aStored(t, s, st, from, to, "Ship it.")
	h.deleted = to
	if state := deliveryState(t, s, st, m.ID); state != a2aFailed {
		t.Fatalf("to a deleted session: %s", state)
	}
	bounce := a2aBounceOf(t, st, m.ID)
	if bounce == nil || deliveryState(t, s, st, bounce.ID) != a2aDelivered {
		t.Fatalf("the notice %+v", bounce)
	}
	if sent, landed := log.calls(); len(sent) != 1 || len(landed) != 0 {
		t.Fatalf("sent %+v, landed %+v", sent, landed)
	}
}

// The first message of a started Agent arrives as any other, from the session that started it; it is no a2a_send.
func TestAStartsFirstMessageArrives(t *testing.T) {
	t.Parallel()
	s, h, st, _, from, _ := a2aFixture(t)
	log := newHookLog(t, s, h, st)
	out := a2aCreateOK(t, s, h, st, from, map[string]any{"prompt": "Review the parser.", "launcher": "codex"})
	select { // the start's answer is recorded aside: the arrival is told after it is stored
	case <-log.landing:
	case <-time.After(60 * time.Second):
		t.Fatal("the first message did not arrive")
	}
	sent, landed := log.calls()
	if len(sent) != 0 || len(landed) != 1 {
		t.Fatalf("sent %+v, landed %+v", sent, landed)
	}
	if got := landed[0]; got.Session != out.Ref || got.Cause.DispatchGen != 1 || got.Payload.PeerID != from.Ref.Session ||
		got.Payload.Text != "Review the parser." {
		t.Fatalf("landed %+v in %+v", got, out.Ref)
	}
}

var _ Hooks = (*hookLog)(nil)
