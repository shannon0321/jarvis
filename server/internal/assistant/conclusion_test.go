package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func conclusionService(t *testing.T, _ bool) (s *Service, f *fakeHub, todo Todo) {
	t.Helper()
	return conclusionServiceOn(t, nil, false)
}

func conclusionServiceOn(t *testing.T, st Store, _ bool) (s *Service, f *fakeHub, todo Todo) {
	t.Helper()
	s, f, todo = newSupervisedServiceOn(t, st)
	f.mu.Lock()
	f.hello.PublicURL = "https://hub.example.com"
	f.mu.Unlock()
	s.reports.mu.Lock()
	s.reports.delay = testReportDelay
	s.reports.mu.Unlock()
	return s, f, todo
}

func reviewTask(t *testing.T, s *Service, todo string, args map[string]any) string {
	t.Helper()
	args["todo_id"] = todo
	raw, _ := json.Marshal(args)
	res, err := s.runTool(context.Background(), "server", "conv1", "task_review", raw)
	if err != nil {
		t.Fatalf("task_review %v: %v", args, err)
	}
	return res
}

func waitsForReview(t *testing.T, s *Service, f *fakeHub, todo, reply string) {
	t.Helper()
	f.judge = `{"verdict":"done","reason":"调研有结论了"}`
	agentTurn(s, f, proto.StatusWorking, "", 0)
	agentTurn(s, f, proto.StatusDone, reply, 0)
	waitFor(t, "the review", func() bool { return todoNow(s, todo).Supervision.State == reviewPending })
}

func judgeConcluded(t *testing.T, s *Service, todo string) {
	t.Helper()
	ctx := context.Background()
	todoEdit := s.todos.Edit()
	todoEdit.Item(todo).Priority = "high"
	todoEdit.Close()
	if _, _, err := s.updateSupervision(ctx, todo, func(v *Supervision) bool {
		v.State = reviewAccepted
		v.Reviews = append(v.Reviews, TaskReview{At: time.Now().UTC(), Verdict: reviewAccepted, By: reviewerJudge})
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.closeTodo(ctx, todo, reviewClose(true, "判官核对通过"), nil); err != nil || !ok {
		t.Fatalf("close: %v %v", ok, err)
	}
	cur := todoNow(s, todo)
	s.askConclusion(ctx, cur, conclusionInput{Outcome: outcomeCannot, Reason: "对方接口不对外开放", Link: "https://docs.example.com/api",
		Verified: supervisorVerified(cur)})
}

func TestConclusionFindsItsLink(t *testing.T) {
	s, f, todo := conclusionService(t, false)
	waitsForReview(t, s, f, todo.ID, "做完了")
	reviewTask(t, s, todo.ID, map[string]any{"accept": map[string]any{"evidence": []map[string]any{
		{"criterion": 1, "proof": "https://github.com/o/r/pull/7 merged"},
		{"criterion": 2, "proof": "both screenshots verified"},
	}}})
	a := askOf(s, todo.ID)
	if a == nil || a.Link != "https://github.com/o/r/pull/7" || verdictText(s.botLang(context.Background()), a) != "✅ 做完了：达到了派活时要的结果" {
		t.Fatalf("ask %+v", a)
	}
}

func TestBriefingSaysTheSameVerdict(t *testing.T) {
	s, f, todo := conclusionService(t, false)
	ctx := context.Background()
	waitsForReview(t, s, f, todo.ID, "查了，做不了")
	judgeConcluded(t, s, todo.ID)
	const verdict = "⛔ 做不了：对方接口不对外开放"
	facts := s.briefFactsAt(ctx, time.Now(), "")
	body := facts.body(s, "早报")
	var row *briefBodyRow
	for i := range body.Accept {
		if body.Accept[i].ID == todo.ID {
			row = &body.Accept[i]
		}
	}
	if row == nil || row.Verdict != verdict || row.Outcome != outcomeCannot {
		t.Fatalf("the brief's row %+v", row)
	}
	plain := s.briefPlainWithHeader(facts, "早报", "", "")
	if !strings.Contains(plain, verdict) {
		t.Fatalf("the plain briefing does not say it:\n%s", plain)
	}
	var onBoard bool
	for _, r := range s.boardRows(ctx, s.botLang(ctx), s.webBase(ctx), time.Now()) {
		onBoard = onBoard || r.id == todo.ID && strings.Contains(r.summary, verdict)
	}
	if !onBoard {
		t.Fatal("the board does not say it")
	}
}

type conclusionLookupKey struct{}
type conclusionLookupHub struct {
	*fakeHub
	entered, release chan struct{}
}

func (h *conclusionLookupHub) DeviceCall(ctx context.Context, p DeviceCall) (json.RawMessage, error) {
	if p.Method == DeviceSessionsList && ctx.Value(conclusionLookupKey{}) != nil {
		close(h.entered)
		select {
		case <-h.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return h.fakeHub.DeviceCall(ctx, p)
}

func TestLateReworkDoesNotSendAfterCompletion(t *testing.T) {
	for _, reopen := range []bool{false, true} {
		name := map[bool]string{false: "done", true: "reopened"}[reopen]
		t.Run(name, func(t *testing.T) {
			s, f := newQuietService(t)
			h := &conclusionLookupHub{fakeHub: f, entered: make(chan struct{}), release: make(chan struct{})}
			setHub(s, h)
			todo := onBoxTask(t, s, "s1", "conv1", false, "Run tests")
			f.setSessions("box", idleAgent(time.Now().Add(-time.Hour)))
			var release sync.Once
			defer release.Do(func() { close(h.release) })
			ctx, cancel := context.WithTimeout(context.WithValue(context.Background(), conclusionLookupKey{}, true), 5*time.Second)
			defer cancel()
			done := make(chan error, 1)
			sent := len(sentToAgent(f))
			go func() {
				raw, _ := json.Marshal(reworkOneGap(todo.ID, "Run one more test"))
				_, err := s.toolTaskReview(ctx, "conv1", raw)
				done <- err
			}()
			select {
			case <-h.entered:
			case <-ctx.Done():
				t.Fatal("automatic send did not reach session lookup")
			}
			e := &todoEnv{t: t, s: s, f: f}
			e.must("PATCH", "/api/v1/todos/"+todo.ID, `{"done":true}`)
			if reopen {
				e.must("PATCH", "/api/v1/todos/"+todo.ID, `{"done":false}`)
			}
			release.Do(func() { close(h.release) })
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("stale automatic send was not refused")
				}
			case <-ctx.Done():
				t.Fatal("automatic send did not finish after lookup was released")
			}
			if got := len(sentToAgent(f)); got != sent {
				t.Fatalf("stale rework sent %d messages after completion", got-sent)
			}
			if !reopen {
				s.taskWorking(context.Background(), "box", "s1")
				if got := todoNow(s, todo.ID); got.DoneAt == nil || got.DoneBy != "" {
					t.Fatalf("late supervisor work changed the user's completion: %+v", got)
				}
			}
		})
	}
}

func TestCompletedTaskDirectMessageStillReachesAgent(t *testing.T) {
	s, f, todo := newSupervisedService(t)
	c := idleAgent(time.Now().Add(-time.Hour))
	c.Status, c.PaneID = proto.StatusOffline, ""
	f.setSessions("box", c)
	e := &todoEnv{t: t, s: s, f: f}
	e.must("PATCH", "/api/v1/todos/"+todo.ID, `{"done":true}`)
	sent := len(sentToAgent(f))
	started := len(startCalls(f))
	if _, err := s.routeToTask(context.Background(), todo.Origin, todo.ID, "Check one more case"); err != nil {
		t.Fatal(err)
	}
	starts := startCalls(f)[started:]
	prompt := ""
	if len(starts) == 1 {
		prompt, _ = starts[0]["prompt"].(string)
	}
	if len(sentToAgent(f)) != sent || len(starts) != 1 || starts[0]["resume_session_id"] != nil ||
		!strings.HasSuffix(prompt, "Check one more case") {
		t.Fatalf("unknown stop was resumed or lost the user's message: %v", starts)
	}
	s.taskWorking(context.Background(), "box", "s1")
	if todoNow(s, todo.ID).DoneAt == nil {
		t.Fatal("direct user input reopened a user-completed task")
	}
}
