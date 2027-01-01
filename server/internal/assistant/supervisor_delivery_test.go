package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/digestfmt"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// supervisorOutbox is a worker's blocked report on its way to supervisor Agent s1 on box, with every digest driven by
// the test, and what each send to s1 carried.
type supervisorOutbox struct {
	t      *testing.T
	s      *Service
	f      *fakeHub
	worker Todo
	report superviseSignal
	now    time.Time
	sends  []map[string]any
	answer func(try int) error // what the node says of the try-th send (nil: taken)
}

func newSupervisorOutbox(t *testing.T) *supervisorOutbox {
	t.Helper()
	s, f := newQuietServiceOn(t, planUpdateStore{&planMemStore{memStore: &memStore{}, plans: map[string]managerstore.TaskPlanRow{}}})
	startTaskLeader(t, s, f)
	o := &supervisorOutbox{t: t, s: s, f: f, worker: planWorker(t, s, f, nil), now: time.Now(), answer: func(int) error { return nil }}
	freezeDigestTimers(t.Context(), s)
	s.superviseTimes = superviseTimings{gather: time.Nanosecond, every: time.Nanosecond, urgent: time.Minute}
	o.listen(s, f)
	o.report = superviseSignal{Todo: o.worker.ID, Kind: sigWorkerInput, Report: upReportBlocked, Machine: "box", Session: o.worker.Agents[0].SessionID,
		Key: "blocked-1", Detail: "waiting for the staging account", At: o.now}
	s.signal(o.report)
	return o
}

func (o *supervisorOutbox) listen(s *Service, f *fakeHub) {
	f.answerNode(DeviceSessionSend, func(_ string, raw json.RawMessage) (any, error) {
		var p map[string]any
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if p["session_id"] == "s1" {
			o.sends = append(o.sends, p)
			if err := o.answer(len(o.sends)); err != nil {
				return nil, err
			}
		}
		return map[string]any{"ok": true}, nil
	})
}

// deliver runs one digest's delivery to the supervisor at now with what waits in the outbox and is due.
func (o *supervisorOutbox) deliver(s *Service) bool {
	o.t.Helper()
	b := &s.supervise
	b.mu.Lock()
	var due []superviseSignal
	for id, g := range b.Pending {
		if !g.NotBefore.After(o.now) && !g.SupervisorUp {
			due = append(due, g)
			delete(b.Pending, id)
		}
	}
	b.mu.Unlock()
	if len(due) == 0 {
		return false
	}
	b.dedupMu.Lock()
	defer b.dedupMu.Unlock()
	return s.deliverToLeaderAgent(o.t.Context(), TodoAgent{MachineID: "box", SessionID: "s1"}, due, testWeb, o.now)
}

func (o *supervisorOutbox) id(try int) string {
	id, _ := o.sends[try]["client_msg_id"].(string)
	return id
}

var errUnconfirmed = &rpc.Error{Code: "peer_unconfirmed", Message: "not seen taken", Data: json.RawMessage(`{"delivered":"unknown"}`)}

// The message id was rebuilt from the to-do's current revision on every try, and the text was the first try's: a scope
// change in between made a lost reply a second message, with the old scope in it.
func TestARetriedSupervisorMessageKeepsItsIDAndTellsCurrentFacts(t *testing.T) {
	o := newSupervisorOutbox(t)
	o.answer = func(try int) error {
		if try == 1 {
			return errUnconfirmed
		}
		return nil
	}
	if o.deliver(o.s) || len(o.sends) != 1 || o.id(0) == "" {
		t.Fatalf("first try: %+v", o.sends)
	}
	saved := storedSupervisePending(t, o.s)[o.report.id()]
	if saved.Delivery == nil || saved.Delivery.ID != o.id(0) || saved.Delivery.To != "box/s1" || saved.Delivery.Tries != 1 {
		t.Fatalf("the outbox does not name the message that was sent: %+v", saved.Delivery)
	}
	if _, _, err := o.s.updateSupervision(t.Context(), o.worker.ID, func(v *Supervision) bool { v.Revision++; return true }); err != nil {
		t.Fatal(err)
	}
	title := "改登录页和注册页"
	if _, err := o.s.editTodo(t.Context(), o.worker.ID, managerstore.TodoEdit{Title: &title}); err != nil {
		t.Fatal(err)
	}
	if o.deliver(o.s) || len(o.sends) != 1 {
		t.Fatalf("sent again before its retry was due: %d sends", len(o.sends))
	}
	o.now = o.now.Add(2 * time.Minute)
	if !o.deliver(o.s) || len(o.sends) != 2 {
		t.Fatalf("the retry did not go: %d sends", len(o.sends))
	}
	if o.id(1) != o.id(0) {
		t.Errorf("the retry changed its id: %s then %s", o.id(0), o.id(1))
	}
	if text, _ := o.sends[1]["text"].(string); !strings.Contains(text, title) || !strings.Contains(text, o.report.Detail) {
		t.Errorf("the retry does not tell the to-do as it is now:\n%s", text)
	}
	if left := storedSupervisePending(t, o.s); len(left) != 0 {
		t.Errorf("the confirmed message is still in the outbox: %+v", left)
	}
}

// The reply to a send that arrived was lost. The retry finds the message there and does not send it again.
func TestALostReplyIsNotASecondMessage(t *testing.T) {
	o := newSupervisorOutbox(t)
	o.answer = func(int) error { return errors.New("connection lost") }
	seen := false
	o.f.answerNode(proto.MethodSessionEchoStatus, func(_ string, raw json.RawMessage) (any, error) {
		if !seen || !strings.Contains(string(raw), o.id(0)) {
			return proto.SessionEchoStatus{State: proto.EchoUnknown}, nil
		}
		return proto.SessionEchoStatus{State: proto.EchoSeen}, nil
	})
	if o.deliver(o.s) || len(o.sends) != 1 {
		t.Fatalf("first try: %d sends", len(o.sends))
	}
	seen = true
	o.now = o.now.Add(2 * time.Minute)
	if !o.deliver(o.s) || len(o.sends) != 1 {
		t.Fatalf("the retry of a message that arrived sent %d in all", len(o.sends))
	}
	// What the retry rendered was never sent. Its rules and evidence do not count as told: a supervisor that compacted
	// between the two tries would read "unchanged" of evidence it never saw.
	v := todoNow(o.s, o.worker.ID).Supervision
	next := []prompts.SuperviseEntry{{ID: o.worker.ID, Kind: o.report.Kind, Facts: digestfmt.Facts(v.Revision, managerstore.AlignTodoCriteria(v.DoneWhen, v.Criteria), nil)}}
	o.s.supervise.seenRules.Prepare("box/s1", next)
	if lines := next[0].Facts.Lines; len(lines) == 0 || lines[0].Unchanged {
		t.Errorf("evidence that was not sent counts as told: %+v", lines)
	}
	if left := storedSupervisePending(t, o.s); len(left) != 0 {
		t.Fatalf("still in the outbox: %+v", left)
	}
}

// Everything a retry needs is in the outbox: a manager restarted between two tries sends the same message.
func TestARestartBetweenTriesLosesNothing(t *testing.T) {
	o := newSupervisorOutbox(t)
	o.answer = func(try int) error {
		if try == 1 {
			return errUnconfirmed
		}
		return nil
	}
	o.deliver(o.s)
	simulateSupervisionRestart(t, o.s)
	o.s.restoreSupervisePending(context.Background())
	o.now = o.now.Add(2 * time.Minute)
	if !o.deliver(o.s) || len(o.sends) != 2 || o.id(1) != o.id(0) {
		t.Fatalf("after the restart: %d sends, %+v", len(o.sends), o.sends)
	}
}

// While one message to a supervisor is not confirmed, what is new for it waits too, instead of piling up there.
func TestNewSignalsWaitBehindAnUnconfirmedMessage(t *testing.T) {
	o := newSupervisorOutbox(t)
	o.answer = func(try int) error {
		if try == 1 {
			return errUnconfirmed
		}
		return nil
	}
	o.deliver(o.s)
	other := planWorker(t, o.s, o.f, nil)
	clear := superviseSignal{Todo: other.ID, Kind: sigWorkerInput, Report: upReportBlocked, Machine: "box", Session: other.Agents[0].SessionID,
		Key: "blocked-2", Detail: "waiting for a review", At: o.now}
	o.s.signal(clear)
	o.sends = o.sends[:1]
	if o.deliver(o.s); len(o.sends) != 1 {
		t.Fatalf("a new signal went ahead of the unconfirmed message: %d sends", len(o.sends))
	}
	o.now = o.now.Add(2 * time.Minute)
	if !o.deliver(o.s) || len(o.sends) != 3 || o.id(1) != o.id(0) || o.id(2) == o.id(0) {
		t.Fatalf("want the first message again, then the new one: %d sends", len(o.sends))
	}
}

// A signal's own hold, here a channel fault gathering its burst, is not the supervisor's back-off: it delays nothing
// else that goes there. What replaces a signal that waits keeps the later of the two.
func TestASignalsOwnHoldDelaysNothingElseForItsSupervisor(t *testing.T) {
	o := newSupervisorOutbox(t)
	o.answer = func(int) error { return errUnconfirmed }
	o.deliver(o.s)
	retry := o.s.supervise.Pending[o.report.id()].NotBefore
	newer := o.report
	newer.Key, newer.Detail, newer.NotBefore = "blocked-later", "still waiting", o.now.Add(time.Hour)
	o.s.signal(newer)
	b := &o.s.supervise
	b.mu.Lock()
	defer b.mu.Unlock()
	if g := b.Pending[newer.id()]; g.Key != newer.Key || !g.NotBefore.Equal(newer.NotBefore) || g.Delivery == nil || g.Delivery.ID != "" {
		t.Fatalf("the newer signal: %+v %+v", g, g.Delivery)
	}
	if held := b.HeldUntilLocked("box/s1"); !held.Equal(retry) {
		t.Fatalf("the supervisor is held until %s, want its own retry at %s", held, retry)
	}
}

// Main hears of a supervisor that does not take its messages from the stall watch only: once, five minutes after the
// first failure, whatever was tried meanwhile. It hears of an Agent that is gone for good at once
// (TestAStoppedLeadersSignalsMoveToTheConversationAbove).
func TestMainHearsOnceOfASupervisorThatTakesNothing(t *testing.T) {
	for name, fail := range map[string]error{
		"held for approval at its computer": errUnconfirmed,
		"a dialog is open there":            &rpc.Error{Code: "dialog_open", Message: "a dialog has the keyboard", Data: json.RawMessage(`{"delivered":"none"}`)},
		"its computer does not answer":      errors.New("no route"),
	} {
		t.Run(name, func(t *testing.T) {
			o := newSupervisorOutbox(t)
			o.answer = func(int) error { return fail }
			began := o.now
			// The supervisor stays listed and idle without any further activity.
			o.f.setSessions("box", proto.Session{MachineID: "box", SessionID: "s1", Status: proto.StatusIdle, UpdatedAt: began},
				workerRow(o.worker.Agents[0], proto.StatusWorking, began))
			told := func() (superviseSignal, bool) {
				g, ok := pendingFaults(o.s, o.worker.ID)[supervision.FaultTaskStalled]
				return g, ok
			}
			for _, after := range []time.Duration{0, time.Minute, 3 * time.Minute, supervision.StallRecoverWithin - time.Second} {
				o.now = began.Add(after)
				o.deliver(o.s)
				o.s.superviseWatch(t.Context(), o.now)
				if st, shown := o.s.supervise.stalls.Of(o.worker.ID); shown {
					t.Fatalf("listed supervisor at %s: premature stall %+v", after, st)
				}
				if g, ok := told(); ok {
					t.Fatalf("Main was told after %s: %+v", after, g)
				}
			}
			tries := len(o.sends)
			o.now = began.Add(supervision.StallRecoverWithin + time.Second)
			o.s.superviseWatch(t.Context(), o.now)
			g, ok := told()
			if !ok || !g.SupervisorUp || g.To != "conv1" || !strings.Contains(g.Detail, o.report.Detail) || !strings.Contains(g.Detail, supervision.StallWords(supervision.StallWaitOverdue)) {
				t.Fatalf("after five minutes and %d tries: %+v", tries, pendingFaults(o.s, o.worker.ID))
			}
			st, _ := listedTodos(t, o.s)[o.worker.ID]["stalled"].(map[string]any)
			if st["reason"] != supervision.StallWaitOverdue || st["escalated"] != true || st["since"] != began.UTC().Format(time.RFC3339Nano) {
				t.Fatalf("listed supervisor's delivery warning: %+v", st)
			}
			saved := storedSupervisePending(t, o.s)[o.report.id()]
			if d := saved.Delivery; d == nil || d.ID == "" || d.ID != o.id(0) || d.To != "box/s1" || !d.Since.Equal(began) {
				t.Fatalf("the warning changed the original delivery: %+v", saved.Delivery)
			}
			if v := todoNow(o.s, o.worker.ID).Supervision; v.Supervisor != "box/s1" {
				t.Fatalf("a supervisor that is there lost its to-do to %q", v.Supervisor)
			}
			clearPending(o.s) // it went out
			o.s.supervise.mu.Lock()
			o.s.supervise.Pending[o.report.id()] = saved
			o.s.supervise.mu.Unlock()
			o.s.superviseWatch(t.Context(), o.now.Add(time.Hour))
			if g, again := told(); again {
				t.Fatalf("Main was told twice: %+v", g)
			}
		})
	}
}

// What waited for a supervisor Agent goes to whoever supervises the to-do next, without the Agent's back-off.
func TestWhatWaitedForAnOldSupervisorGoesToTheNewOneAtOnce(t *testing.T) {
	o := newSupervisorOutbox(t)
	o.answer = func(int) error { return errUnconfirmed }
	o.deliver(o.s)
	if g, waits := o.s.waitsForSupervisor(o.worker.ID); !waits || g.Delivery == nil || !g.NotBefore.After(o.now) {
		t.Fatalf("setup: %+v %v", g, waits)
	}
	if _, _, err := o.s.updateSupervision(t.Context(), o.worker.ID, func(v *Supervision) bool { v.Supervisor = "conv1"; return true }); err != nil {
		t.Fatal(err)
	}
	todoEdit := o.s.todos.Edit()
	for i := range todoEdit.Item(o.worker.ID).Agents {
		todoEdit.Item(o.worker.ID).Agents[i].Via = ""
	}
	todoEdit.Close()
	if g, waits := o.s.waitsForSupervisor(o.worker.ID); waits {
		t.Fatalf("still waits for the old supervisor: %+v", g)
	}
	o.s.supervise.mu.Lock()
	g := o.s.supervise.Pending[o.report.id()]
	o.s.supervise.mu.Unlock()
	if g.Key != o.report.Key || g.Delivery != nil || !g.NotBefore.IsZero() {
		t.Fatalf("the signal for the new supervisor: %+v", g)
	}
}
