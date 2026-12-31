package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/acceptance"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

func staleTodo(t *testing.T, change func(*Service, string)) (*Service, Todo) {
	t.Helper()
	s, _, todo := typedService(t, passingHTTP)
	if _, err := declareChecks(s, todo.ID, bothTyped); err != nil {
		t.Fatal(err)
	}
	s.acceptanceFetcher = testHTTPFetch(func(ctx context.Context, url string) (acceptance.Page, error) {
		if strings.HasSuffix(url, "/first") {
			change(s, todo.ID)
		}
		return passingHTTP(ctx, url)
	})
	return s, todo
}

// hubRuns raises the review of id and waits for the hub's run to end.
func hubRuns(t *testing.T, s *Service, id string) Todo {
	t.Helper()
	reviewWaits(t, s, id)
	s.tasks.outcomeRuns.Wait()
	return todoNow(s, id)
}

func TestTheHubDoesNotAcceptOnStateThatChangedDuringItsRun(t *testing.T) {
	ctx := context.Background()
	high := managerstore.PriorityHigh
	for _, tc := range []struct {
		name   string
		change func(s *Service, id string)
		check  func(t *testing.T, got Todo)
	}{
		{"sent back for rework", func(s *Service, id string) {
			_, _, _ = s.updateSupervision(ctx, id, func(v *Supervision) bool {
				v.State, v.Reviews = reviewRework, append(v.Reviews, TaskReview{At: time.Now().UTC(), Verdict: reviewRework, Note: "more"})
				return true
			})
		}, func(t *testing.T, got Todo) {
			if got.Supervision.State != reviewRework || len(got.Supervision.Reviews) != 1 {
				t.Fatalf("the reviewer's rework was overwritten: %+v", got.Supervision)
			}
		}},
		{"parked", func(s *Service, id string) {
			_, _, _ = s.updateSupervision(ctx, id, func(v *Supervision) bool { v.State = reviewParked; return true })
		}, func(t *testing.T, got Todo) {
			if got.Supervision.State != reviewParked {
				t.Fatalf("state %q", got.Supervision.State)
			}
		}},
		{"back to review in a new round", func(s *Service, id string) {
			_, _, _ = s.updateSupervision(ctx, id, func(v *Supervision) bool { v.State = reviewRework; return true })
			_, _, _ = s.updateSupervision(ctx, id, func(v *Supervision) bool { v.State = reviewPending; return true })
		}, func(t *testing.T, got Todo) {}},
		{"the checks were redeclared", func(s *Service, id string) {
			_, _, _ = s.updateSupervision(ctx, id, func(v *Supervision) bool { v.Checks = v.Checks[:1]; return true })
		}, func(t *testing.T, got Todo) {}},
		{"a criterion was reworded", func(s *Service, id string) {
			_, _, _ = s.updateSupervision(ctx, id, func(v *Supervision) bool {
				v.DoneWhen = slices.Clone(v.DoneWhen)
				v.DoneWhen[1] = "screenshots in the PR"
				return true
			})
		}, func(t *testing.T, got Todo) {}},
		{"the priority was raised", func(s *Service, id string) {
			_, _ = s.editTodo(ctx, id, managerstore.TodoEdit{Priority: &high})
		}, func(t *testing.T, got Todo) {}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, todo := staleTodo(t, tc.change)
			got := hubRuns(t, s, todo.ID)
			if got.DoneAt != nil {
				t.Fatalf("closed on stale results: %+v", got.Supervision)
			}
			for _, r := range got.Supervision.Reviews {
				if r.Verdict == reviewAccepted {
					t.Fatalf("an acceptance was recorded: %+v", got.Supervision.Reviews)
				}
			}
			tc.check(t, got)
		})
	}
}

func TestADeclarationThatWouldKeepMoreThanTwelveChecksIsRefusedWithTheCount(t *testing.T) {
	s, _, todo := typedService(t, passingHTTP)
	http := func(criterion, n int) string {
		var parts []string
		for i := 0; i < n; i++ {
			parts = append(parts, fmt.Sprintf(`{"criterion":%d,"kind":"http","arg":"https://h.test/c%d-%d"}`, criterion, criterion, i))
		}
		return "[" + strings.Join(parts, ",") + "]"
	}
	if _, err := declareChecks(s, todo.ID, http(1, 8)); err != nil {
		t.Fatal(err)
	}
	logged := len(todoBrief(s, todo.ID).Log)
	if _, err := declareChecks(s, todo.ID, http(2, 8)); err == nil || !strings.Contains(err.Error(), "16 checks") || !strings.Contains(err.Error(), "nothing was written") {
		t.Fatalf("declared beyond the most: %v", err)
	}
	if got := ledgerOf(s, todo.ID).Checks; len(got) != 8 || len(todoBrief(s, todo.ID).Log) != logged {
		t.Fatalf("written: %d checks, %d log entries", len(got), len(todoBrief(s, todo.ID).Log))
	}
}

// After a restart nothing is in flight and nothing is pending in memory: the minute pass finds the review waiting and
// the hub runs again; the review reaches its reviewer when a check fails.

// ---- the supervisor Agent's path ----

// leaderTodo is a to-do with a supervisor Agent attached (s2), typed checks declared, the forge as given.
func leaderTodo(t *testing.T, fetch testHTTPFetch) (*Service, *fakeHub, Todo, TodoAgent) {
	t.Helper()
	st := newMemRepoStore()
	s, f, todo := newSupervisedServiceOn(t, st)
	wantSupervisors(t, s)
	bindRepos(st, todo.ID, "o/r")
	answerGit(f, "", "work")
	listAutoAgents(s, f)
	workerReportedDone(t, s, todo.ID)
	reviewWaits(t, s, todo.ID)
	waitFor(t, "the supervisor Agent", func() bool { cur, _ := s.todoNow(todo.ID); return isMemberSupervised(cur) })
	listAutoAgents(s, f)
	s.acceptanceFetcher = fetch

	deliveryOn(t, s)

	if _, err := declareChecks(s, todo.ID, bothTyped); err != nil {
		t.Fatal(err)
	}
	lead, ok := supervisorAgentOf(s, todo.ID)
	if !ok {
		t.Fatal("no supervisor Agent")
	}
	return s, f, todo, lead
}

func leaderAccept(s *Service, lead TodoAgent, id string) (string, error) {
	return s.leaderReview(context.Background(), lead, reviewRequest{TodoID: id, Verdict: reviewAccepted, Outcome: outcomeDone,
		Checks: []ReviewCheck{{Number: 1, Met: true, Evidence: "merged"}, {Number: 2, Met: true, Evidence: "seen"}}})
}

func TestTheSupervisorAgentsAcceptanceTakesTheReviewsLock(t *testing.T) {
	s, _, todo, lead := leaderTodo(t, passingHTTP)
	s.tasks.reviews.acquire(todo.ID)
	done := make(chan error, 1)
	go func() { _, err := leaderAccept(s, lead, todo.ID); done <- err }()
	waiting := func() bool {
		s.tasks.reviews.mu.Lock()
		defer s.tasks.reviews.mu.Unlock()
		l := s.tasks.reviews.m[todo.ID]
		return l != nil && l.n >= 2
	}
	for !waiting() {
		select {
		case err := <-done:
			s.tasks.reviews.release(todo.ID)
			t.Fatalf("the acceptance did not wait for the lock: %v", err)
		default:
			runtime.Gosched()
		}
	}
	s.tasks.reviews.release(todo.ID)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestTheHubDoesNotAcceptOnTheSupervisorAgentsPathOnStateThatChanged(t *testing.T) {
	s, _, todo, _ := leaderTodo(t, passingHTTP)
	s.acceptanceFetcher = testHTTPFetch(func(ctx context.Context, url string) (acceptance.Page, error) {
		_, _, _ = s.updateSupervision(context.Background(), todo.ID, func(v *Supervision) bool {
			v.State, v.Reviews = reviewRework, append(v.Reviews, TaskReview{At: time.Now().UTC(), Verdict: reviewRework, Note: "more"})
			return true
		})
		return passingHTTP(ctx, url)
	})
	reviewWaits(t, s, todo.ID)
	s.tasks.outcomeRuns.Wait()
	if got := todoNow(s, todo.ID); got.DoneAt != nil || got.Supervision.State != reviewRework {
		t.Fatalf("overwritten: %v %+v", got.DoneAt, got.Supervision)
	}
}

// Main hears when the hub verifies a supervised piece.
func TestMainIsToldWhenTheHubVerifiesASupervisedPiece(t *testing.T) {
	st := newMemRepoStore()
	s, f := newQuietServiceOn(t, st)
	ctx := context.Background()
	startTaskLeader(t, s, f)
	piece := planWorker(t, s, f, nil)
	bindRepos(st, piece.ID, "o/r")
	answerGit(f, "", "work")
	s.acceptanceFetcher = testHTTPFetch(passingHTTP)

	deliveryOn(t, s)

	if _, err := declareChecks(s, piece.ID, bothTyped); err != nil {
		t.Fatal(err)
	}
	quickDigest(s, time.Minute)
	workerReportedDone(t, s, piece.ID)
	before := len(f.notices())
	reviewWaits(t, s, piece.ID)
	s.tasks.outcomeRuns.Wait()
	if got := todoNow(s, piece.ID); !got.AwaitingMain() || got.Supervision.Reviews[len(got.Supervision.Reviews)-1].By != "hub" {
		t.Fatalf("the hub did not submit the piece: %+v", got.Supervision)
	}
	waitFor(t, "Main hears of it", func() bool {
		s.sendDigest(ctx)
		sent := f.notices()
		return len(sent) > before && strings.Contains(strings.Join(sent[before:], "\n"), piece.ID)
	})
}

// ---- who accepted ----

// feedRecorder keeps the feed entries written to it.
type feedRecorder struct {
	*memRepoStore
	rows []managerstore.FeedRow
}

func (r *feedRecorder) AppendFeed(_ context.Context, row managerstore.FeedRow) error {
	r.rows = append(r.rows, row)
	return nil
}

func TestAHubAcceptanceIsRecordedAsTheHubsAndNotAsTheSupervisors(t *testing.T) {
	rec := &feedRecorder{memRepoStore: newMemRepoStore()}
	s, _, todo := newSupervisedServiceOn(t, rec)
	s.acceptanceFetcher = testHTTPFetch(passingHTTP)
	if _, err := declareChecks(s, todo.ID, bothTyped); err != nil {
		t.Fatal(err)
	}
	workerReportedDone(t, s, todo.ID)
	got := hubRuns(t, s, todo.ID)
	if !got.AwaitingMain() {
		t.Fatalf("not submitted: %+v", got.Supervision)
	}
	if note := got.Supervision.Reviews[0].Note; strings.Contains(note, "accepted by the hub:") || note == "" {
		t.Fatalf("the note is not catalog text: %q", note)
	}
	s.work.mu.Lock()
	events := slices.Clone(s.work.testEvents)
	s.work.mu.Unlock()
	found := false
	for _, e := range events {
		if e.Kind == taskReviewedEvent && e.Detail["todo"] == todo.ID {
			found = true
			if e.Detail["role"] != "hub" || e.Detail["conversation"] != "hub" {
				t.Fatalf("the work event names the supervisor: %+v", e.Detail)
			}
		}
	}
	if !found {
		t.Fatal("no work event")
	}
	var body reviewFeedBody
	for _, row := range rec.rows {
		if row.Kind == feedReview {
			_ = json.Unmarshal(row.Body, &body)
		}
	}
	if body.By != "hub" || body.Verdict != sigMainCloseout {
		t.Fatalf("the feed entry: %+v", body)
	}
}
