package assistant

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// wakeTask is a supervised to-do whose one Antigravity Agent has ended its turn and will come back by itself, and what
// the tests drive it with.
type wakeTask struct {
	ft   *fleetTest
	id   string
	row  proto.Session
	mu   sync.Mutex
	long []func() // the armed ends of the short window (supervision.ShortWake)
}

func newWakeTask(t *testing.T, park bool) *wakeTask {
	t.Helper()
	w := &wakeTask{ft: newFleetTestNoStore(t)}
	s := w.ft.s
	s.supervise.mu.Lock()
	s.supervise.afterFunc = func(d time.Duration, fn func()) {
		if d != supervision.ShortWake {
			time.AfterFunc(d, fn)
			return
		}
		w.mu.Lock()
		defer w.mu.Unlock()
		w.long = append(w.long, fn)
	}
	s.supervise.mu.Unlock()
	ctx := context.Background()
	todo, err := s.createTodo(ctx, "等 CI 的任务", "做完等 CI", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.superviseTodo(ctx, todo.ID, "conv1", []string{"CI 通过"}, 0); err != nil {
		t.Fatal(err)
	}
	if err := s.linkTodoAgent(ctx, todo.ID, "mac", "s1", "任务", "/code/app", "agy"); err != nil {
		t.Fatal(err)
	}
	w.id = todo.ID
	w.ft.f.setItems(proto.Item{ID: "ask", Seq: 1, Role: "user", Kind: proto.KindText, Text: "做完等 CI"},
		proto.Item{ID: "reply", Seq: 2, Role: "assistant", Kind: proto.KindText, Text: "看过了，CI 还在跑。"})
	w.row = proto.Session{SessionID: "s1", Cwd: "/code/app", Agent: "agy", Status: proto.StatusIdle, State: proto.StateIdle, UpdatedAt: time.Now()}
	w.ft.sessions("mac", w.row)
	if park {
		seedLegacyPark(t, s, todo.ID, "CI has to pass", parkExternalEvent, "1h")
	}
	return w
}

// wakes has the Agent start a turn on its own, and waits until the manager has taken the list.
func (w *wakeTask) wakes(t *testing.T) {
	t.Helper()
	working := w.row
	working.Status, working.State, working.WokeByTask, working.UpdatedAt = proto.StatusWorking, proto.StateWorking, true, time.Now()
	working.Facets = &proto.SessionFacets{TurnPhase: proto.TurnPhaseThinking}
	w.ft.sessions("mac", working)
	done := make(chan struct{})
	w.ft.s.inOrder(func() { close(done) })
	<-done
}

// ends has that turn end, with a timer to come back by when again.
func (w *wakeTask) ends(again bool) {
	ended := w.row
	ended.WokeByTask, ended.UpdatedAt, ended.Rev = true, time.Now(), 1
	ended.Status, ended.State, ended.LastText = proto.StatusIdle, proto.StateUnread, "看过了，CI 还在跑。"
	if again {
		ended.Loop = &proto.LoopInfo{Kind: "wakeup", NextAt: time.Now().Add(time.Minute)}
	}
	w.ft.sessions("mac", ended)
}

func (w *wakeTask) parked() bool { return todoNow(w.ft.s, w.id).Supervision.Parking() != nil }

func (w *wakeTask) undecided() bool {
	_, ok := w.ft.s.tasks.wakes.Get(w.ft.s.wakeKey("mac", "s1"))
	return ok
}

// stopTold is whether the Agent's stop waits to be told to the to-do's supervisor, or was.
func (w *wakeTask) stopTold() bool {
	if turn, ok := w.ft.s.turnOf(context.Background(), w.id); ok && turn.Signal != nil && turn.Signal.Kind == sigWorkerStopped {
		return true
	}
	w.ft.s.supervise.mu.Lock()
	defer w.ft.s.supervise.mu.Unlock()
	for _, g := range w.ft.s.supervise.Pending {
		if g.Todo == w.id && g.Kind == sigWorkerStopped {
			return true
		}
	}
	return false
}

func (w *wakeTask) window() []func() {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.long
}

// A parked to-do's Agent that wakes itself to look, briefly, and arms another timer leaves the to-do parked and its
// supervisor alone: no receipt, no judgment, no signal.
func TestAShortSelfWakeLeavesAParkedTodoParked(t *testing.T) {
	w := newWakeTask(t, true)
	w.wakes(t)
	if !w.parked() || !w.undecided() || len(w.window()) != 1 {
		t.Fatalf("as it wakes: parked %v, noted %v, %d windows", w.parked(), w.undecided(), len(w.window()))
	}
	w.ends(true)
	waitFor(t, "the end decided", func() bool { return !w.undecided() })
	if !w.parked() || w.stopTold() || len(recoveryReceipts(t, w.ft.s, w.id)) != 0 {
		t.Fatalf("after the look: parked %v, told %v, receipts %+v", w.parked(), w.stopTold(), recoveryReceipts(t, w.ft.s, w.id))
	}
	w.ft.s.taskTurnSettled(context.Background(), "mac", "s1") // the same end again
	w.window()[0]()                                           // the window's end finds it over
	if !w.parked() || w.stopTold() || len(recoveryReceipts(t, w.ft.s, w.id)) != 0 {
		t.Fatalf("told again: parked %v, told %v, receipts %+v", w.parked(), w.stopTold(), recoveryReceipts(t, w.ft.s, w.id))
	}
}

// A self-wake that goes on past two minutes is work on the to-do: it is parked no longer, and its stop is told.
func TestALongSelfWakeEndsThePark(t *testing.T) {
	w := newWakeTask(t, true)
	w.wakes(t)
	w.window()[0]()
	if w.parked() || w.undecided() {
		t.Fatalf("two minutes in: parked %v, noted %v", w.parked(), w.undecided())
	}
	w.ends(true)
	waitFor(t, "the stop told", w.stopTold)
}

// A short self-wake after which nothing brings the Agent back is a stop like any other.
func TestASelfWakeWithNothingToComeBackForIsTold(t *testing.T) {
	w := newWakeTask(t, true)
	w.wakes(t)
	w.ends(false)
	waitFor(t, "the stop told", w.stopTold)
	if w.parked() || len(recoveryReceipts(t, w.ft.s, w.id)) != 1 {
		t.Fatalf("parked %v, receipts %+v", w.parked(), recoveryReceipts(t, w.ft.s, w.id))
	}
}

// A report from the self-wake, or the owner's word to its Agent, makes it work at once.
func TestAReportOrTheOwnersWordEndsThePark(t *testing.T) {
	for _, how := range []string{"report", "owner"} {
		t.Run(how, func(t *testing.T) {
			w := newWakeTask(t, true)
			w.wakes(t)
			if how == "report" {
				res := w.ft.s.agentTool(context.Background(), "mac", "s1", "report_to_supervisor",
					mustJSON(map[string]any{"kind": "progress", "text": "CI passed; merging"}))
				if res.IsError {
					t.Fatal(resultText(res))
				}
			} else {
				w.ft.s.userSpokeText(context.Background(), SessionRef{MachineID: "mac", SessionID: "s1"}, "怎么样了")
			}
			if w.parked() || w.undecided() {
				t.Fatalf("parked %v, noted %v", w.parked(), w.undecided())
			}
		})
	}
}

// A manager's message to the Agent goes into the self-wake (the node queues it) and its row still says nobody started
// that turn: the turn is work, however short, so the park ends and its stop is told. Here another conversation writes,
// whose message ends no park of itself.
func TestAManagersMessageIntoASelfWakeEndsThePark(t *testing.T) {
	w := newWakeTask(t, true)
	w.ft.f.mu.Lock()
	w.ft.f.sessions["mac"] = []proto.Session{w.row} // the fake hub takes a send for a computer it lists
	w.ft.f.mu.Unlock()
	w.wakes(t)
	if _, err := runJSON(t, w.ft.s, "conv2", "agent_send", map[string]any{"machine": "mac", "session_id": "s1", "text": "先跑一遍端到端再合并"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the park ended", func() bool { return !w.parked() })
	w.ends(true)
	waitFor(t, "the stop told", w.stopTold)
	if got := recoveryReceipts(t, w.ft.s, w.id); len(got) != 1 {
		t.Fatalf("receipts %+v", got)
	}
}

// Without a park, a self-started turn is supervised as ever: its first stop is told.
func TestAnUnparkedTodosSelfWakeIsSupervisedAsEver(t *testing.T) {
	w := newWakeTask(t, false)
	w.wakes(t)
	if w.undecided() {
		t.Fatal("noted a wake of a to-do that is not parked")
	}
	w.ends(true)
	waitFor(t, "the stop told", w.stopTold)
}
