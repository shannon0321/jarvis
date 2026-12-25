package assistant

import (
	"context"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Transient model errors are continued by default, as a rule, also with the triage off (transient_retry, #3208).

// transientService is a manager whose user never turned the triage on: only transient_retry's default is in force.
func transientService(t *testing.T) (*Service, *fakeHub) {
	t.Helper()
	s, f := workService(t)
	s.work.switches = &TriageSwitches{}
	// Any model call would make the turn the user's: none may happen with the triage off.
	f.triage = `{"phase":"blocked","on":"user","line":"选哪个","questions":[{"question":"A 还是 B？","options":[{"label":"A"},{"label":"B"}]}]}`
	return s, f
}

func TestHerdrIdleStillCancelsAnOpenTaskWake(t *testing.T) {
	s, f := workService(t)
	putTodo(s, Todo{ID: "todo-worker", Agents: []TodoAgent{{MachineID: "box", SessionID: "s1"}}})
	c := stopped("s1", "等 CI 结束后跑测试")
	f.setSessions("box", c)
	seedWorkWake(t, s, c, "等 CI", "CI", "跑测试", 5*time.Minute)
	if e := entryOf(t, s, "s1"); e.WakeAt == nil || e.Work.On != proto.WaitExternal {
		t.Fatalf("external wake was not scheduled: %+v", e)
	}

	c.Status = proto.StatusIdle
	f.setSessions("box", c)
	s.workTick(context.Background(), time.Now().Add(6*time.Minute))
	if got := f.sentToAgents(); len(got) != 0 {
		t.Fatalf("an open task's non-transient wake bypassed the herdr guard: sent %v", got)
	}
}
