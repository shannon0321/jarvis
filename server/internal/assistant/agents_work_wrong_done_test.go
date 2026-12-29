package assistant

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// recentStoredWorkEvents reads the last hour after background writes settle.
func recentStoredWorkEvents(t *testing.T, s *Service) []managerstore.WorkEvent {
	t.Helper()
	s.waitWorkEvents()
	events, err := s.workDB().WorkEvents(t.Context(), time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	return events
}

// storedEvents are the events st took; testEvents those a service without a database kept.
func storedEvents(st *workMemStore) []managerstore.WorkEvent {
	st.wmu.Lock()
	defer st.wmu.Unlock()
	return append([]managerstore.WorkEvent(nil), st.events...)
}

func testEvents(s *Service) []managerstore.WorkEvent {
	s.work.mu.Lock()
	defer s.work.mu.Unlock()
	return append([]managerstore.WorkEvent(nil), s.work.testEvents...)
}

// eventsOf are the details of events of kind, by to-do.
func eventsOf(events []managerstore.WorkEvent, kind string) map[string][]map[string]any {
	out := map[string][]map[string]any{}
	for _, e := range events {
		if e.Kind == kind {
			id, _ := e.Detail["todo"].(string)
			out[id] = append(out[id], e.Detail)
		}
	}
	return out
}

// Every way a done to-do reopens records it, with who had closed it and how long ago: the hub's judge on its own, the
// judge for a supervised task's supervisor (judgeClose), a supervisor's acceptance, and the user.
func TestReopeningRecordsWhoClosedTheTodo(t *testing.T) {
	st := &workMemStore{}
	s, _ := newTaskServiceOn(t, st)
	ctx := context.Background()
	now := time.Now().UTC()
	hourAgo, dayAgo := now.Add(-time.Hour), now.Add(-wrongDoneWithin-time.Minute)
	accepted := func(by string) *Supervision {
		return &Supervision{Supervisor: "conv1", State: reviewAccepted, Reviews: []TaskReview{{At: hourAgo, Verdict: reviewAccepted, By: by}}}
	}
	task := func(id, doneBy string, doneAt time.Time, v *Supervision) {
		putTodo(s, Todo{ID: id, Title: id, Origin: "conv1", CreatedAt: doneAt.Add(-time.Hour), UpdatedAt: doneAt,
			DoneAt: &doneAt, DoneBy: doneBy, DoneReason: "做完了", Supervision: v})
	}
	task("todo_auto", managerstore.DoneByAuto, hourAgo, nil)
	task("todo_late", managerstore.DoneByAuto, dayAgo, nil)
	task("todo_judge", managerstore.DoneByReview, hourAgo, accepted(reviewerJudge))
	task("todo_accepted", managerstore.DoneByReview, hourAgo, accepted(""))
	putTodo(s, Todo{ID: "todo_user", Title: "买牛奶", CreatedAt: hourAgo, UpdatedAt: hourAgo})
	if w := serve(s, "PATCH", "/api/v1/todos/todo_user", `{"done":true}`); w.Code != 200 {
		t.Fatalf("done by hand: %d %s", w.Code, w.Body)
	}

	for _, id := range []string{"todo_auto", "todo_late", "todo_accepted", "todo_user"} {
		if w := serve(s, "PATCH", "/api/v1/todos/"+id, `{"done":false}`); w.Code != 200 {
			t.Fatalf("reopen %s: %d %s", id, w.Code, w.Body)
		}
	}
	// A change asked for on its "Please verify" card, or its agent set to work again, reopens it this way.
	if err := s.reopenTodo(ctx, "todo_judge"); err != nil {
		t.Fatal(err)
	}
	// An open to-do marked open again is no reopen.
	if w := serve(s, "PATCH", "/api/v1/todos/todo_auto", `{"done":false}`); w.Code != 200 {
		t.Fatalf("open again: %d %s", w.Code, w.Body)
	}

	s.waitWorkEvents() // a stored event is written on its own goroutine (workEvent)
	got := eventsOf(storedEvents(st), todoReopenedEvent)
	for id, want := range map[string]struct {
		doneBy string
		judge  bool
		after  time.Duration
	}{
		"todo_auto":     {managerstore.DoneByAuto, true, time.Hour},
		"todo_late":     {managerstore.DoneByAuto, true, wrongDoneWithin + time.Minute},
		"todo_judge":    {managerstore.DoneByReview, true, time.Hour},
		"todo_accepted": {managerstore.DoneByReview, false, time.Hour},
		"todo_user":     {"", false, 0},
	} {
		if len(got[id]) != 1 {
			t.Errorf("%s: %d events %v", id, len(got[id]), got[id])
			continue
		}
		d := got[id][0]
		after, _ := d["after"].(float64)
		if d["done_by"] != want.doneBy || d["judge"] != want.judge || after < want.after.Seconds() || after > (want.after+time.Minute).Seconds() {
			t.Errorf("%s: %v, want done_by %q judge %v after ~%v", id, d, want.doneBy, want.judge, want.after)
		}
	}
}

// task_review sending back a supervised task that waited for review because the judge found it done counts; one
// sent back while it was not waiting for review (the agent was told more before it stopped again) does not, nor does
// an acceptance, nor a request that goes up as a question.
func TestReworkRecordsIfTheJudgeFoundTheTaskDone(t *testing.T) {
	s, f, todo := newSupervisedServiceOn(t, todoTestDB(t))
	holdDigests(s)
	ctx := t.Context()

	waitsForReview(t, s, f, todo.ID, "做完了，PR 已合并")
	reviewTask(t, s, todo.ID, reworkVerb("截图只有浅色，补深色"))
	reviewTask(t, s, todo.ID, reworkVerb("顺便补一个单测")) // not waiting for review
	if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool { v.Round = 10; return true }); err != nil {
		t.Fatal(err)
	}
	waitsForReview(t, s, f, todo.ID, "深色截图和单测都补上了")
	if result := reviewTask(t, s, todo.ID, reworkVerb("还是不对")); !strings.Contains(result, "Needs you") {
		t.Fatalf("a rework past the last round: %q", result)
	}

	var judged []bool
	for _, d := range eventsOf(recentStoredWorkEvents(t, s), reviewReworkEvent)[todo.ID] {
		b, _ := d["judged_done"].(bool)
		judged = append(judged, b)
	}
	if len(judged) != 2 || !judged[0] || judged[1] {
		t.Fatalf("judged_done %v, want [true false]", judged)
	}

	// An acceptance after the judge's done is no rework.
	s2, f2, other := newSupervisedService(t)
	waitsForReview(t, s2, f2, other.ID, "做完了，PR 已合并")
	reviewTask(t, s2, other.ID, acceptEveryCriterion(todoNow(s2, other.ID)))
	if n := len(eventsOf(testEvents(s2), reviewReworkEvent)); n != 0 {
		t.Fatalf("an acceptance recorded %d reworks", n)
	}

}
