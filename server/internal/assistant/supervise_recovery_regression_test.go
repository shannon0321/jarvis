package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// A supervisor that stopped gives all it supervises back with where each stands. Only the signal it did not get is told
// the conversation above by itself; one it was told before is not.
func TestAStoppedSupervisorsMixedDeliveryPassesOnOnlyWhatItDidNotGet(t *testing.T) {
	st := planUpdateStore{&planMemStore{memStore: &memStore{}, plans: map[string]managerstore.TaskPlanRow{}}}
	s, f, todo := newSupervisedServiceOn(t, st)
	s.superviseTimes = superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour}
	ctx := context.Background()
	if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool { v.Supervisor, v.State = "box/s1", reviewPending; return true }); err != nil {
		t.Fatal(err)
	}
	putTodo(s, Todo{ID: "leader-task", Title: "Leader", Origin: "conv1", Supervision: &Supervision{Supervisor: "conv1"},
		Agents: []TodoAgent{{MachineID: "box", SessionID: "s1", Source: sourceLeader, Agent: "claude"}}})
	todo = todoNow(s, todo.ID)
	todo.Agents = []TodoAgent{{MachineID: "box", SessionID: "worker", Source: sourceWorker, Via: "leader-task", Agent: "claude"}}
	putTodo(s, todo)
	f.setSessions("box", proto.Session{MachineID: "box", SessionID: "s1", Status: proto.StatusInterrupted, Capabilities: &proto.SessionCapabilities{Read: true, Terminal: true}, UpdatedAt: time.Now()},
		proto.Session{MachineID: "box", SessionID: "worker", Status: proto.StatusDone, State: proto.StateUnread, LastText: "已完成", UpdatedAt: time.Now()})
	other := Todo{ID: "other-worker", Title: "Other worker", Origin: "conv1", Supervision: &Supervision{Supervisor: "box/s1", State: reviewPending}}
	putTodo(s, other)
	old := superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "leader-mixed-acknowledged", At: time.Now()}
	newer := superviseSignal{Todo: other.ID, Kind: sigWorkerStopped, Key: "leader-mixed-new-send", At: time.Now()}
	s.signal(old)
	markLeaderTurnSignalled(t, s, old)
	reserveUndelivered(t, s, old)
	s.ackSupervisePending([]superviseSignal{old})
	s.signal(newer)
	markLeaderTurnSignalled(t, s, newer)
	f.mu.Lock()
	f.failSend = &rpc.Error{Code: proto.CodeAgentStopped, Message: "这个 Agent 已经停了，这次没有发送", Data: json.RawMessage(`{"delivered":"none"}`)}
	f.mu.Unlock()
	lead := TodoAgent{MachineID: "box", SessionID: "s1"}
	if s.deliverToLeaderAgent(ctx, lead, []superviseSignal{old, newer}, testWeb, time.Now()) {
		t.Fatal("a stopped supervisor took the message")
	}
	waitFor(t, "Main to be told", func() bool { return s.taskStarting.Load() == 0 && len(f.notices()) > 0 })
	told := strings.Join(f.notices(), "\n")
	_, stands, _ := strings.Cut(told, "Where each stands:")
	if !strings.Contains(stands, "- "+old.Todo) || !strings.Contains(stands, "- "+newer.Todo) || strings.Count(told, "signal=worker_stopped") != 1 ||
		!strings.Contains(told, "("+newer.Todo+", signal=worker_stopped") || supervisorOf(todoNow(s, old.Todo)) != "conv1" || supervisorOf(todoNow(s, newer.Todo)) != "conv1" {
		t.Fatalf("told: %s", told)
	}
}
