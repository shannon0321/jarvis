package assistant

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// agentStopped leaves task agent s1 on box stopped with reply as its last words, without telling the assistant its turn
// ended: a turn end the hub missed (it restarted in the middle of the turn).
func agentStopped(f *fakeHub, reply string) {
	f.setSessions("box", proto.Session{SessionID: "s1", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusDone,
		State: proto.StateUnread, LastText: reply, UpdatedAt: time.Now()})
}

type doneCheckAnswer struct {
	Verdict    string `json:"verdict"`
	WouldClose bool   `json:"would_close"`
	Skip       string `json:"skip"`
	Applied    *bool  `json:"applied"`
	Stage      string `json:"stage"`
}

func doneCheck(t *testing.T, s *Service, id, body string) doneCheckAnswer {
	t.Helper()
	w := serveAs(s, "full", "POST", "/api/v1/todos/"+id+"/done-check", body)
	var out doneCheckAnswer
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil {
		t.Fatalf("done-check %s: %d %s", body, w.Code, w.Body.String())
	}
	return out
}

// Re-check (#4867): without apply it only answers, as before; with apply it writes the verdict, and the agent's last
// reply never moves the stage. Even a legacy unsupervised task becomes delivered and supervised by the main
// conversation: a judge never closes it (#5732).
func TestDoneCheckApplyMarksAFinishedTaskDelivered(t *testing.T) {
	s, f := newTaskService(t)
	f.judge = `{"verdict":"done","reason":"修好了"}`
	todo := startedTask(t, s, f)
	if todo.Supervision != nil {
		t.Fatalf("supervised: %+v", todo.Supervision)
	}
	setSettings(t, s, func(v *Settings) { v.Main = "conv1" })
	agentStopped(f, "修好了，PR https://github.com/o/r/pull/9 已合并")

	got := doneCheck(t, s, todo.ID, "")
	if got.Verdict != verdictUnsure || got.WouldClose || got.Applied != nil || f.judged != 0 {
		t.Fatalf("answer: %+v, judged=%d", got, f.judged)
	}
	if now := todoNow(s, todo.ID); now.DoneAt != nil || now.Check != nil || stageIndex(now.Stage) >= stageIndex("review") {
		t.Fatalf("written without apply: done %v, check %+v, stage %q", now.DoneAt, now.Check, now.Stage)
	}

	got = doneCheck(t, s, todo.ID, `{"apply":true}`)
	if got.Verdict != verdictUnsure || got.WouldClose || got.Applied == nil || !*got.Applied || stageIndex(got.Stage) >= stageIndex("review") || f.judged != 0 {
		t.Fatalf("applied: %+v, judged=%d", got, f.judged)
	}
	now := todoNow(s, todo.ID)
	if now.DoneAt != nil || now.Check == nil || now.Check.Verdict != verdictUnsure || stageIndex(now.Stage) >= stageIndex("review") || now.PRURL != "" {
		t.Fatalf("after apply: done %v, check %+v, stage %q, pr %q", now.DoneAt, now.Check, now.Stage, now.PRURL)
	}
	if now.Supervision == nil || now.Supervision.Supervisor != "conv1" || now.Supervision.State != reviewPending {
		t.Fatalf("not delivered to the main reviewer: %+v", now.Supervision)
	}
	if again := doneCheck(t, s, todo.ID, `{"apply":true}`); again.Skip != "supervised" || again.WouldClose || again.Applied == nil || *again.Applied || todoNow(s, todo.ID).DoneAt != nil {
		t.Fatalf("a delivered task closed on another check: %+v", again)
	}
}

func TestDoneCheckSkipsManagedWork(t *testing.T) {
	s, f, todo := newSupervisedService(t)
	f.judge = `{"verdict":"done","reason":"The work was delivered."}`
	agentStopped(f, "The fix was merged: https://github.com/o/r/pull/9.")

	for _, body := range []string{"", `{"apply":true}`} {
		got := doneCheck(t, s, todo.ID, body)
		if got.Skip != "supervised" || got.WouldClose || got.Verdict != verdictUnsure {
			t.Fatalf("managed work was judged: %+v", got)
		}
		if body == "" && got.Applied != nil || body != "" && (got.Applied == nil || *got.Applied) {
			t.Fatalf("apply receipt: %+v", got)
		}
	}
	cur := todoNow(s, todo.ID)
	if f.judged != 0 || cur.DoneAt != nil || cur.Check != nil || cur.Stage != todo.Stage || cur.PRURL != todo.PRURL ||
		cur.Supervision.State != todo.Supervision.State || len(cur.Supervision.Reviews) != len(todo.Supervision.Reviews) {
		t.Fatalf("managed work changed: %d model calls, %+v", f.judged, cur)
	}
}

func TestDoneCheckApplyIsDeterministicWithoutModel(t *testing.T) {
	s, f := newTaskService(t)
	f.judge = ""
	todo := startedTask(t, s, f)
	agentStopped(f, "The implementation is finished.")
	got := doneCheck(t, s, todo.ID, `{"apply":true}`)
	if got.Verdict != verdictUnsure || got.WouldClose || got.Applied == nil || !*got.Applied || f.judged != 0 {
		t.Fatalf("deterministic done-check = %+v, judged=%d", got, f.judged)
	}
	if cur := todoNow(s, todo.ID); cur.DoneAt != nil || cur.Supervision != nil || cur.Check == nil || cur.Check.Verdict != verdictUnsure || len(f.pushed()) != 0 {
		t.Fatalf("unexpected state: %+v, pushes=%+v", cur, f.pushed())
	}
}
