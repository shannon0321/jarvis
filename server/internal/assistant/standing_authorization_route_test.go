package assistant

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/effectgate"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func routeStandingGrant() StandingAuthorization {
	return StandingAuthorization{ID: "sa_route", MachineID: "mac", Directory: "/code/app", Actions: []string{"merge"},
		Conditions: []string{}, Quote: "Merge changes in this repository without asking again.", Source: "Main conversation", GrantedAt: time.Now().UTC(), Reversible: true}
}

func TestStandingAuthorizationConditions(t *testing.T) {
	for _, test := range []string{"pass", "pending", "empty", "incomplete", "conflict", "unknown", "wrong_pr", "unavailable", "draft", "closed"} {
		t.Run(test, func(t *testing.T) {
			s, f := newQuietService(t)
			f.answerNode("git.pr", func(_ string, _ json.RawMessage) (any, error) {
				if test == "unavailable" {
					return nil, errors.New("offline")
				}
				pr := map[string]any{"url": "https://github.com/example/app/pull/12", "head_oid": "abc123", "state": "OPEN", "mergeable": "MERGEABLE", "checks_complete": true, "checks": []map[string]string{{"state": "pass"}}}
				switch test {
				case "pending":
					pr["checks"] = []map[string]string{{"state": "pending"}}
				case "empty":
					pr["checks"] = []any{}
				case "incomplete":
					pr["checks_complete"] = false
				case "conflict":
					pr["mergeable"] = "CONFLICTING"
				case "draft":
					pr["draft"] = true
				case "closed":
					pr["state"] = "MERGED"
				}
				return map[string]any{"pr": pr}, nil
			})
			conditions := []string{"ci_green", "no_conflicts"}
			if test == "unknown" {
				conditions = append(conditions, "trust me")
			}
			target := "https://github.com/example/app/pull/12"
			if test == "wrong_pr" {
				target = "https://github.com/example/another/pull/12"
			}
			got := s.standingConditions(t.Context(), "box", "/code/app", "merge", target, conditions)
			if got != (test == "pass") {
				t.Fatalf("verified=%v", got)
			}
		})
	}
}

// A standing authorization answers a task's card only for an effect the task declared (task_plan's effects, or a
// scope change's), never for a read-only task or one that declared none (unplanned, or planned before effects), and
// never once the owner or a supervisor recorded a call on the task: their words are not read.
func TestStandingTaskAllowsOnlyDeclaredEffects(t *testing.T) {
	database := todoTestDB(t)
	env := newTodoEnv(t, database)
	root := requestTestSetup(t, env)
	pieceTool(t, env.s, "conv1", "task_plan", map[string]any{"tasks": []map[string]any{
		effectTask("Merge it", "Merge PR #12.", map[string]any{"effects": []string{"merge", "merge"}}),
		effectTask("Fix it", "Fix the login bug and open a PR.", nil),
		effectTask("Look at it", "Read the merge queue config.", map[string]any{"effects": []string{"merge"}}),
	}})
	p := dispatchedFeedPlan(t, env.s, "conv1")
	requestTestIdle(t, env.s)
	if !slices.Equal(p.Tasks[0].Effects, []string{effectgate.Merge}) || p.Tasks[1].Effects != nil {
		t.Fatalf("declared effects = %v / %v", p.Tasks[0].Effects, p.Tasks[1].Effects)
	}
	merge, fix, look := todoNow(env.s, p.Tasks[0].TodoID), todoNow(env.s, p.Tasks[1].TodoID), todoNow(env.s, p.Tasks[2].TodoID)
	look = markLegacyReadonly(t, env.s, look.ID)
	ctx := t.Context()
	for _, c := range []struct {
		name   string
		task   Todo
		action string
		allows bool
	}{
		{"declared", merge, effectgate.Merge, true},
		{"its own work", merge, effectgate.Edit, true},
		{"undeclared", merge, effectgate.Push, false},
		{"declared none", fix, effectgate.Merge, false},
		{"read-only", look, effectgate.Merge, false},
		{"unplanned", todoNow(env.s, root.ID), effectgate.Merge, false},
	} {
		if got := env.s.standingTaskAllows(ctx, c.task, c.action); got != c.allows {
			t.Errorf("%s: %s allowed=%t", c.name, c.action, got)
		}
	}
	decide := func(id, source string) {
		t.Helper()
		if _, err := database.InsertTodoDecision(ctx, managerstore.TodoDecisionRow{ID: id, TodoID: merge.ID, Question: "Merge now?", Choice: "Yes",
			Source: source, CreatedAt: time.Now().UTC()}); err != nil {
			t.Fatal(err)
		}
	}
	decide("dec_agent", managerstore.DecisionAgent) // the agent's own call, or a standing answer
	if !env.s.standingTaskAllows(ctx, merge, effectgate.Merge) {
		t.Fatal("an agent's own decision took the declared effect back")
	}
	decide("dec_card", managerstore.DecisionCard)
	if env.s.standingTaskAllows(ctx, merge, effectgate.Merge) {
		t.Fatal("a standing authorization answered a card of a task the owner made a call on")
	}
}

// Main hands a worker's question to the owner with what its go-ahead does: the owner's standing authorization that
// covers it answers the card with that option and keeps the decision on the task; one that does not cover it leaves
// the card to the owner, on their apps.
func TestMainEscalationWithStandingIntent(t *testing.T) {
	for _, covered := range []bool{true, false} {
		name := "covered"
		if !covered {
			name = "not_covered"
		}
		t.Run(name, func(t *testing.T) {
			st := todoTestDB(t)
			ft := newFleetTestOn(t, st)
			todo := supervisorQuestionTodo(t, ft, "manual", false)
			// The task declared the push a scope change added (declaredEffects): standing authorization answers only that.
			brief, err := ft.s.ensureTaskBrief(t.Context(), todo)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := ft.s.changeBrief(t.Context(), brief.ID, func(tb *taskBrief) bool {
				tb.st.Log = append(tb.st.Log, BriefEvent{At: time.Now().UTC(), Kind: briefEventScope, Todo: todo.ID, Effects: []string{effectgate.Push}})
				return true
			}); err != nil {
				t.Fatal(err)
			}
			grant := routeStandingGrant()
			grant.Actions = []string{"push"}
			if !covered {
				grant.Actions = []string{"merge"}
			}
			if err := st.PutSetting(t.Context(), standingAuthorizationsKey, StandingAuthorizations{Revision: 1, Authorizations: []StandingAuthorization{grant}}); err != nil {
				t.Fatal(err)
			}
			ix := testNativeQuestion(t, "mac", supervisorQuestionWorker, "", askUserArgs)
			done := startSupervisorQuestion(t, ft, ix)
			if held := ft.s.heldAsks(todo.ID, supervisorQuestionMain); len(held) != 1 || held[0].ID != ix.ID {
				t.Fatalf("the worker's question is not with Main: %+v", held)
			}
			told := len(ft.toldOf(assistantwire.EventFleetInteraction))
			out, err := runTool(ft.s, supervisorQuestionMain, "ask_escalate", map[string]any{"todo_id": todo.ID, "reason": "Push to beta?", "recommend": "Yes",
				"standing": map[string]any{ix.ID: map[string]any{"proceed": "Yes", "actions": []string{"push"}}}})
			if covered && err != nil || !covered && (err == nil || !strings.Contains(err.Error(), "decision_request")) {
				t.Fatal(err)
			}
			decisions, err := st.ListTodoDecisions(t.Context(), todo.ID, false)
			if err != nil {
				t.Fatal(err)
			}
			if !covered {
				if len(done) != 0 || len(decisions) != 0 {
					t.Fatalf("an uncovered card was answered: %q, decisions %+v", out, decisions)
				}
				if card, ok := ft.s.pendingIx(ix.ID); !ok || !card.SupervisorPending || len(ft.toldOf(assistantwire.EventFleetInteraction)) != told {
					t.Fatalf("the uncovered card left its supervisor: %+v", card)
				}
				return
			}
			if !strings.Contains(out, "standing authorization answered card(s) "+ix.ID) {
				t.Fatalf("result: %q", out)
			}
			if r := nativeQuestionResult(t, done); r.AnsweredBy != proto.AnsweredByAssistant || r.Answers["Push it to beta?"] != "Yes" {
				t.Fatalf("the agent's answer: %+v", r)
			}
			if len(decisions) != 1 || decisions[0].Source != managerstore.DecisionAgent || decisions[0].SourceMessage != ix.ID {
				t.Fatalf("decisions: %+v", decisions)
			}
		})
	}
}
