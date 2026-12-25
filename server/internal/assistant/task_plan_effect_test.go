package assistant

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/effectgate"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func effectTask(title, prompt string, extra map[string]any) map[string]any {
	task := map[string]any{"title": title, "prompt": prompt, "machine": "server", "cwd": "/code/app", "done_when": []string{"Report the outcome"}}
	for k, v := range extra {
		task[k] = v
	}
	return task
}

// A plan shaped like "verify on staging, then merge both changes if it passes" (a verify task that declares merge) is
// refused with the split; the split is admitted, its effect piece waits for its verify piece's acceptance without
// raising todo_ready, and starts then.
func TestTaskPlanSplitsVerificationFromItsEffect(t *testing.T) {
	env := newTodoEnv(t, nil)
	root := requestTestSetup(t, env)
	mixed := effectTask("Staging check and merge", "Deploy both changes to staging and verify checkout. If it passes, merge both changes.",
		map[string]any{"part_of": root.ID, "phase": "verify", "effects": []string{"merge"}})
	pieceRefused(t, env.s, "conv1", "task_plan", map[string]any{"tasks": []map[string]any{mixed}}, "makes merge wait on the outcome of a check")
	if todoCount(env.s) != 1 {
		t.Fatalf("the refused plan wrote to-dos: %d", todoCount(env.s))
	}
	unknown := effectTask("Staging check", "Verify checkout on staging.", map[string]any{"part_of": root.ID, "effects": []string{"merge-later"}})
	pieceRefused(t, env.s, "conv1", "task_plan", map[string]any{"tasks": []map[string]any{unknown}}, "effects")

	verify := effectTask("Verify on staging", "Deploy both changes to staging and verify checkout; report.", map[string]any{"part_of": root.ID, "phase": "verify"})
	effect := effectTask("Merge the changes", "Merge both changes; the staging check was verified.",
		map[string]any{"part_of": root.ID, "phase": "effect", "effects": []string{"merge"}, "after": []string{"#1"}})
	pieceRefused(t, env.s, "conv1", "task_plan", map[string]any{"tasks": []map[string]any{verify, effect}}, "An effect task needs after")
	env.must(http.MethodPatch, "/api/v1/todos/"+root.ID, `{"require_accepted_after":true}`)
	receipt := pieceTool(t, env.s, "conv1", "task_plan", map[string]any{"tasks": []map[string]any{verify, effect}})
	if !strings.Contains(receipt, "[phase verify]") || !strings.Contains(receipt, "[phase effect]") {
		t.Fatalf("the receipt does not show the phases: %s", receipt)
	}
	p := dispatchedFeedPlan(t, env.s, "conv1")
	requestTestIdle(t, env.s)
	v, e := p.Tasks[0], p.Tasks[1]
	if v.Phase != effectgate.PhaseVerify || len(v.Unenforced) != 0 || v.Effects != nil || e.Phase != effectgate.PhaseEffect ||
		len(e.Effects) != 1 || e.Effects[0] != effectgate.Merge {
		t.Fatalf("plan tasks = %+v / %+v", v, e)
	}
	if starts := env.f.started(); len(starts) != 1 || starts[0]["permission_mode"] != proto.ModeBypass {
		t.Fatalf("the verify piece did not start alone in its launcher's usual mode: %v", starts)
	}
	if len(todoNow(env.s, v.TodoID).Agents) != 1 || len(todoNow(env.s, e.TodoID).Agents) != 0 {
		t.Fatal("the effect piece started before its verify piece")
	}
	requestTestBlockers(t, env.s, p.ID, 1, v.TodoID)

	// Done but not accepted by review: the effect piece neither starts nor raises todo_ready.
	if ok, err := env.s.autoDoneTodo(t.Context(), v.TodoID, "Completed", time.Now()); err != nil || !ok {
		t.Fatalf("complete the verify piece: %t, %v", ok, err)
	}
	env.s.sweepAdmissionQueue(t.Context())
	requestTestIdle(t, env.s)
	env.s.supervise.mu.Lock()
	_, ready := env.s.supervise.Pending[e.TodoID+"|"+sigTodoReady]
	env.s.supervise.mu.Unlock()
	if satisfied := env.s.afterOf(t.Context(), todoNow(env.s, e.TodoID)).ready; ready || satisfied || len(todoNow(env.s, e.TodoID).Agents) != 0 {
		t.Fatalf("an unaccepted verify piece let the effect piece go: ready=%t satisfied=%t", ready, satisfied)
	}
}

func TestTaskPlanEffectPieceStartsOnceItsVerifyPieceIsAccepted(t *testing.T) {
	env := newTodoEnv(t, nil)
	root := requestTestSetup(t, env)
	env.must(http.MethodPatch, "/api/v1/todos/"+root.ID, `{"require_accepted_after":true}`)
	verify := effectTask("Verify on staging", "Verify checkout on staging and report.", map[string]any{"part_of": root.ID, "phase": "verify"})
	effect := effectTask("Merge the changes", "Merge both changes.", map[string]any{"part_of": root.ID, "phase": "effect", "after": []string{"#1"}})
	pieceTool(t, env.s, "conv1", "task_plan", map[string]any{"tasks": []map[string]any{verify, effect}})
	p := dispatchedFeedPlan(t, env.s, "conv1")
	requestTestIdle(t, env.s)
	acceptTodo(t, env.s, p.Tasks[0].TodoID)
	env.s.sweepAdmissionQueue(t.Context())
	requestTestIdle(t, env.s)
	if len(todoNow(env.s, p.Tasks[1].TodoID).Agents) != 1 {
		t.Fatal("the effect piece did not start once its verify piece was accepted")
	}
}

// A verify task that declares no effect is never refused, whatever its words say (the command boundary holds it to
// checking). An effect task may stand alone after a verify task review accepted already, without a gated root:
// refused while the verify task is not accepted, admitted, started and let run its effect command once it is.
func TestTaskPlanEffectTaskAloneAfterAnAcceptedVerifyTask(t *testing.T) {
	env := newTodoEnv(t, nil)
	requestTestSetup(t, env)
	verify := effectTask("Verify on staging", "Deploy to staging and verify checkout, then merge both changes if it passes.",
		map[string]any{"phase": "verify", "done_when": []string{"Report whether 合入 and the production deploy are safe"}})
	pieceTool(t, env.s, "conv1", "task_plan", map[string]any{"tasks": []map[string]any{verify}})
	v := dispatchedFeedPlan(t, env.s, "conv1").Tasks[0]
	requestTestIdle(t, env.s)
	effect := effectTask("Merge the changes", "Merge both changes.", map[string]any{"phase": "effect", "after": []string{v.TodoID}})
	pieceRefused(t, env.s, "conv1", "task_plan", map[string]any{"tasks": []map[string]any{effect}}, "An effect task needs after")
	acceptTodo(t, env.s, v.TodoID)
	pieceTool(t, env.s, "conv1", "task_plan", map[string]any{"tasks": []map[string]any{effect}})
	requestTestIdle(t, env.s)
	plans, err := env.s.conversationPlans(t.Context(), "conv1")
	if err != nil || len(plans) != 2 {
		t.Fatalf("plans = %v, %v", plans, err)
	}
	e := plans[0].Tasks[0]
	if e.Phase != effectgate.PhaseEffect {
		e = plans[1].Tasks[0]
	}
	todo := todoNow(env.s, e.TodoID)
	if e.RequestGate != "" || len(todo.Agents) != 1 {
		t.Fatalf("the effect task did not start alone after its accepted verify task: %+v", e)
	}
	run := todo.Agents[0]
	if a, ok := (effectAssignments{env.s}).Assignment(t.Context(), run.MachineID, run.SessionID); !ok || !a.Supervised || a.Phase != effectgate.PhaseEffect || len(a.Blockers) != 0 {
		t.Fatalf("the effect task's assignment = %+v, %t", a, ok)
	}
	if v := env.s.effectGate().Decide(t.Context(), effectgate.Check{Machine: run.MachineID, Session: run.SessionID, Action: effectgate.Merge}); !v.Allow {
		t.Fatalf("the effect command was refused: %s", v.Reason)
	}
}
