package assistant

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// Decisions the owner can answer (#3804, decision.go). All names, ids and texts are placeholders.

// acceptArgs is task_review's accept verb with one proof per current criterion of the to-do.
func acceptArgs(todo Todo) map[string]any {
	var evidence []map[string]any
	if todo.Supervision != nil {
		for i, criterion := range todo.Supervision.DoneWhen {
			evidence = append(evidence, map[string]any{"criterion": i + 1, "proof": "verified: " + criterion})
		}
	}
	return map[string]any{"accept": map[string]any{"evidence": evidence}}
}

// reworkArgs is task_review's rework verb.
func reworkArgs(gaps ...string) map[string]any {
	return map[string]any{"rework": map[string]any{"gaps": gaps}}
}

// closeTaskArgs is task_review's close verb: outcome cannot or unwanted.
func closeTaskArgs(outcome, why string) map[string]any {
	return map[string]any{"close": map[string]any{"outcome": outcome, "why": why}}
}

// waitTaskArgs is task_review's wait verb; source may be empty (a date).
func waitTaskArgs(waitsFor, until, source string) map[string]any {
	w := map[string]any{"for": waitsFor, "until": until}
	if source != "" {
		w["source"] = source
	}
	return map[string]any{"wait": w}
}

// closeTaskArgsFor is the close verb on to-do or plan id.
func closeTaskArgsFor(id, outcome, why string) map[string]any {
	return withTodo(id, closeTaskArgs(outcome, why))
}

// withTodo is verb args for the to-do id, as the tool call carries them.
func withTodo(id string, args map[string]any) map[string]any {
	args["todo_id"] = id
	return args
}

// acceptUncriteria accepts to-do id from the main conversation as Persona itself does (the hub's acceptance): a to-do
// with no criteria has nothing for a model's accept to give a proof of.
func acceptUncriteria(s *Service, id string) (string, error) {
	return s.review(context.Background(), "conv1", reviewRequest{TodoID: id, Verdict: reviewAccepted, Outcome: outcomeDone})
}

// acceptTodoErr accepts to-do id from the main conversation with a proof for each of its criteria: a model's accept. A
// to-do with no criteria has none to give a proof of, so Persona's own acceptance (the hub's) closes it.
func acceptTodoErr(s *Service, id string) (string, error) {
	if cur := todoNow(s, id); cur.Supervision != nil && len(cur.Supervision.DoneWhen) > 0 {
		return reviewErr(s, id, acceptArgs(cur))
	}
	return acceptUncriteria(s, id)
}

// acceptTodo is acceptTodoErr that fails the test on an error.
func acceptTodo(t *testing.T, s *Service, id string) string {
	t.Helper()
	workerReportedDone(t, s, id)
	res, err := acceptTodoErr(s, id)
	if err != nil {
		t.Fatalf("accept %s: %v", id, err)
	}
	return res
}

// reviewVerb runs task_review of to-do from the main conversation with the verb args and returns what it answers.
func reviewVerb(t *testing.T, s *Service, todo string, args map[string]any) string {
	t.Helper()
	res, err := reviewErr(s, todo, args)
	if err != nil {
		t.Fatalf("task_review %v: %v", args, err)
	}
	return res
}

// reviewErr is task_review with args as given (nothing filled in), and its error.
func reviewErr(s *Service, todo string, args map[string]any) (string, error) {
	args["todo_id"] = todo
	raw, _ := json.Marshal(args)
	return s.runTool(context.Background(), "server", "conv1", "task_review", raw)
}

// answerAsk posts body to the accept route of to-do id for the round that waits now.
func answerAsk(s *Service, id string, body map[string]string) *httptest.ResponseRecorder {
	if a := askOf(s, id); a != nil {
		body["asked_at"] = a.AskedAt.Format(timeKeyLayout)
	}
	raw, _ := json.Marshal(body)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/todos/"+id+"/accept", strings.NewReader(string(raw))))
	return rec
}

func pendingKinds(s *Service, id string) (out []string) {
	b := &s.supervise
	b.mu.Lock()
	defer b.mu.Unlock()
	for k := range b.Pending {
		if strings.HasPrefix(k, id+"|") {
			out = append(out, strings.TrimPrefix(k, id+"|"))
		}
	}
	slices.Sort(out)
	return out
}

func (s *Service) answerDecisionText(ctx context.Context, id, asked, text string) (acceptResult, error) {
	s.taskActions.acquire(id)
	defer s.taskActions.release(id)
	return s.answerOutside(ctx, id, asked, outsideAnswer{Text: decisionText(text)})
}
