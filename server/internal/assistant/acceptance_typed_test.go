package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/acceptance"
	"github.com/shannon0321/jarvis/server/internal/assistant/criteria"
	"github.com/shannon0321/jarvis/server/internal/assistant/repository"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

type testHTTPFetch func(context.Context, string) (acceptance.Page, error)

func (fn testHTTPFetch) Fetch(ctx context.Context, url string) (acceptance.Page, error) {
	return fn(ctx, url)
}

func typedService(t *testing.T, fetch testHTTPFetch) (*Service, *fakeHub, Todo) {
	t.Helper()
	s, f, todo := newSupervisedService(t)
	s.acceptanceFetcher = fetch
	return s, f, todo
}

func passingHTTP(context.Context, string) (acceptance.Page, error) {
	return acceptance.Page{Status: 200}, nil
}

func mixedHTTP(_ context.Context, url string) (acceptance.Page, error) {
	if strings.HasSuffix(url, "/second") {
		return acceptance.Page{Status: 503}, nil
	}
	return acceptance.Page{Status: 200}, nil
}

// bindRepos binds GitHub repositories (owner/name) to a to-do the way its page lists them as linked.
func bindRepos(st *memRepoStore, id string, repos ...string) {
	set := repository.TaskSet{SchemaVersion: 1, TodoID: id}
	for _, r := range repos {
		set.Repositories = append(set.Repositories, repository.TaskRepository{RepoID: "repo_" + strings.ReplaceAll(r, "/", "_"),
			SourceSnapshot: repository.SourceSnapshot{Identity: repository.Identity{Provider: "github", InstanceURL: "https://github.com", Path: r,
				CanonicalURL: "https://github.com/" + r}}})
	}
	st.mu.Lock()
	st.sets[id] = set
	st.mu.Unlock()
}

// answerGit has the fake nodes answer git.status (the identity and the full read alike) as a directory whose remote is
// origin and whose branch is branch.
func answerGit(f *fakeHub, origin, branch string) {
	f.answerNode("git.status", func(string, json.RawMessage) (any, error) {
		return map[string]any{"version": 1, "is_repo": true, "cwd": "/code/app", "origin": origin, "branch": branch}, nil
	})
}

func declareChecks(s *Service, id, checks string) (string, error) {
	dw, _ := json.Marshal(todoNow(s, id).Supervision.DoneWhen)
	raw := fmt.Sprintf(`{"id":%q,"done_when":%s,"why":"the hub can check it","checks":%s}`, id, dw, checks)
	return s.toolTodoUpdate(context.Background(), "server", "conv1", json.RawMessage(raw))
}

func ledgerOf(s *Service, id string) *Supervision { return todoNow(s, id).Supervision }

const bothTyped = `[{"criterion":1,"kind":"http","arg":"https://example.com/first"},{"criterion":2,"kind":"http","arg":"https://example.com/second"}]`

func TestEveryCriterionTypedAndMetStillRequiresMain(t *testing.T) {
	s, f, todo := typedService(t, passingHTTP)
	if _, err := declareChecks(s, todo.ID, bothTyped); err != nil {
		t.Fatal(err)
	}
	freezeDigestTimers(t.Context(), s) // send one digest below after the checks and the worker stop
	workerReportedDone(t, s, todo.ID)
	reviewWaits(t, s, todo.ID)
	s.tasks.outcomeRuns.Wait()
	got := todoNow(s, todo.ID)
	if !got.AwaitingMain() {
		t.Fatalf("not submitted: %+v", got.Supervision)
	}
	last := got.Supervision.Reviews[len(got.Supervision.Reviews)-1]
	if last.Verdict != sigMainCloseout || last.By != "hub" || len(last.Checks) != 2 || supervisorVerified(got) {
		t.Fatalf("review: %+v", last)
	}
	for _, c := range got.Supervision.Criteria {
		if c.State != "met" || c.By != "hub" {
			t.Fatalf("criteria: %+v", got.Supervision.Criteria)
		}
	}
	s.sendDigest(t.Context())
	if got := f.notices(); len(got) != 1 || !strings.Contains(got[0], sigMainCloseout) {
		t.Fatalf("expected review for Main: %q", got)
	}
	mainAcceptsVerified(t, s, todo.ID)
}

func TestOneFailingCheckSendsTheReviewOnWithTheHubsEvidence(t *testing.T) {
	s, f, todo := typedService(t, mixedHTTP)
	if _, err := declareChecks(s, todo.ID, bothTyped); err != nil {
		t.Fatal(err)
	}
	reviewWaits(t, s, todo.ID)
	s.tasks.outcomeRuns.Wait()
	got := todoNow(s, todo.ID)
	if got.DoneAt != nil || got.Supervision.State != reviewPending || len(got.Supervision.Reviews) != 0 {
		t.Fatalf("closed or reviewed: %+v", got.Supervision)
	}
	if c := got.Supervision.Criteria; c[0].State != "met" || c[1].State != "not_met" || c[1].By != "hub" || !strings.Contains(c[1].Evidence, "answered 503") {
		t.Fatalf("the hub's evidence: %+v", c)
	}
	waitFor(t, "the review reaches its supervisor", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.sends) > 0 })
}

func TestAnOwnersConfirmationKeepsAHighPriorityTodoOutOfTheHubsAcceptance(t *testing.T) {
	s, _, todo := typedService(t, passingHTTP)
	if _, err := declareChecks(s, todo.ID, bothTyped); err != nil {
		t.Fatal(err)
	}
	high := managerstore.PriorityHigh
	if _, err := s.editTodo(context.Background(), todo.ID, managerstore.TodoEdit{Priority: &high}); err != nil {
		t.Fatal(err)
	}
	reviewWaits(t, s, todo.ID)
	s.tasks.outcomeRuns.Wait()
	if got := todoNow(s, todo.ID); got.DoneAt != nil || got.Supervision.Criteria[0].By != "hub" {
		t.Fatalf("checked but not accepted: %+v", got.Supervision)
	}
}

func TestADroppedOrEditedCriterionTakesItsCheckWithIt(t *testing.T) {
	s, _, todo := typedService(t, passingHTTP)
	if _, err := declareChecks(s, todo.ID, bothTyped); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := s.toolTodoUpdate(ctx, "server", "conv1", json.RawMessage(`{"id":"`+todo.ID+`","why":"owner","done_when":["PR 合并到 master","screenshots in the PR"],"effects":[]}`)); err != nil {
		t.Fatal(err)
	}
	if got := ledgerOf(s, todo.ID).Checks; len(got) != 1 || got[0].Criterion != "PR 合并到 master" {
		t.Fatalf("an edited criterion keeps its check: %+v", got)
	}
	if _, err := s.toolTodoUpdate(ctx, "server", "conv1", json.RawMessage(`{"id":"`+todo.ID+`","why":"owner","done_when":["screenshots in the PR"]}`)); err != nil {
		t.Fatal(err)
	}
	if got := ledgerOf(s, todo.ID).Checks; len(got) != 0 {
		t.Fatalf("a dropped criterion keeps its check: %+v", got)
	}
}

func TestADeclarationThatIsRefusedWritesNothing(t *testing.T) {
	s, _, todo := typedService(t, passingHTTP)
	logged := len(todoBrief(s, todo.ID).Log)
	for _, bad := range []string{
		`[{"criterion":3,"kind":"pr_merged"}]`,
		`[{"criterion":1,"kind":"command","arg":"make test"}]`,
		`[{"criterion":1,"kind":"pr_merged"},{"criterion":2,"kind":"http","arg":"ftp://host/x"}]`,
	} {
		if _, err := declareChecks(s, todo.ID, bad); err == nil || !strings.Contains(err.Error(), "nothing was written") {
			t.Fatalf("%s: %v", bad, err)
		}
	}
	if got := ledgerOf(s, todo.ID); len(got.Checks) != 0 || len(todoBrief(s, todo.ID).Log) != logged {
		t.Fatalf("written: %+v", got)
	}
}

func todoBrief(s *Service, id string) TaskBrief { b, _ := s.briefOfTodo(id); return b }

func TestTheSupervisorAgentsAcceptanceOfAMemberSupervisedTodoPassesTheMainGates(t *testing.T) {
	s, _, todo, lead := supervisedRequest(t)
	ctx := context.Background()
	review := func(evidence string) acceptedReply {
		res := s.mcpCall(ctx, lead.MachineID, lead.SessionID, "task_review", json.RawMessage(`{"todo_id":"`+todo.ID+`","accept":{"evidence":`+evidence+`}}`), false)
		return acceptedReply{res.IsError, res.Content[0].Text}
	}
	workerReportedDone(t, s, todo.ID)
	both := `[{"criterion":1,"proof":"merged"},{"criterion":2,"proof":"seen"}]`

	if r := review(`[{"criterion":1,"proof":"merged"}]`); !r.isError || !strings.Contains(r.text, "has no proof") {
		t.Fatalf("an unchecked criterion: %+v", r)
	}
	if r := review(both); r.isError {
		t.Fatalf("the gates pass: %+v", r)
	}
	if got := todoNow(s, todo.ID); !got.AwaitingMain() {
		t.Fatalf("not submitted: %+v", got.Supervision)
	}
}

type acceptedReply struct {
	isError bool
	text    string
}

// A review that names criteria by number is refused when the list changed while the call ran, and writes nothing. (A
// list that changed between the reviewer's read and the call is not caught: the numbers are read at the call.)
func TestAReviewByNumberIsRefusedWhenTheListChangedDuringTheCall(t *testing.T) {
	st := newMemRepoStore()
	s, _, todo := newSupervisedServiceOn(t, st)
	bindRepos(st, todo.ID, "o/r")
	if _, err := st.SetTodoRepositoryLinks(t.Context(), todo.ID, "repo_o_r", repository.LinksInput{Links: []repository.LinkInput{{URL: "https://github.com/o/r/issues/9"}}}); err != nil {
		t.Fatal(err)
	}
	s.issueForge = testIssueState(func(context.Context, string, int) (string, error) {
		if _, _, err := s.updateSupervision(context.Background(), todo.ID, func(v *Supervision) bool {
			v.DoneWhen = slices.Clone(slices.Concat([]string{"a new criterion"}, v.DoneWhen))
			return true
		}); err != nil {
			t.Error(err)
		}
		return "closed", nil
	})
	workerReportedDone(t, s, todo.ID)
	_, err := s.toolTaskReview(context.Background(), "conv1", json.RawMessage(`{"todo_id":"`+todo.ID+`","accept":{
		"evidence":[{"criterion":1,"proof":"merged"},{"criterion":2,"proof":"seen"}]}}`))
	if !errors.Is(err, criteria.ErrChanged) {
		t.Fatalf("stale numbers: %v", err)
	}
	got := todoNow(s, todo.ID)
	if got.DoneAt != nil || len(got.Supervision.Reviews) != 0 {
		t.Fatalf("written: %+v", got.Supervision)
	}
}

// slowHTTP holds a check in flight until the test closes gate.
func slowHTTP(inner testHTTPFetch) (testHTTPFetch, chan struct{}) {
	gate := make(chan struct{})
	return func(ctx context.Context, url string) (acceptance.Page, error) {
		<-gate
		return inner(ctx, url)
	}, gate
}

func quickDigest(s *Service, hub time.Duration) {
	s.superviseTimes = superviseTimings{gather: time.Millisecond, every: time.Millisecond, urgent: time.Millisecond, hub: hub}
}

func TestTheHubsAcceptanceAndAReviewersOwnTakeEffectOnce(t *testing.T) {
	fetch, gate := slowHTTP(passingHTTP)
	s, _, todo := typedService(t, fetch)
	if _, err := declareChecks(s, todo.ID, bothTyped); err != nil {
		t.Fatal(err)
	}
	workerReportedDone(t, s, todo.ID)
	reviewWaits(t, s, todo.ID) // the hub's run starts and waits at the forge
	var wg sync.WaitGroup
	var reviewerErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, reviewerErr = reviewErr(s, todo.ID, acceptArgs(todoNow(s, todo.ID)))
	}()
	close(gate)
	wg.Wait()
	s.tasks.outcomeRuns.Wait()
	v := ledgerOf(s, todo.ID)
	accepted := 0
	for _, r := range v.Reviews {
		if r.Verdict == reviewAccepted {
			accepted++
		}
	}
	if got := todoNow(s, todo.ID); got.DoneAt == nil || accepted != 1 {
		t.Fatalf("closed %v, accepted reviews %d: %+v", got.DoneAt, accepted, v.Reviews)
	}
	if reviewerErr != nil && !strings.Contains(reviewerErr.Error(), "already") {
		t.Fatalf("the loser was told: %v", reviewerErr)
	}
}
