package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The To-dos view on the wire (todo_view_routes.go, #10226): every row of the list carries its view and the list its
// counts, one to-do reads as its row, and the places come with the same counts.

// The manager tells the hub which to-do views it serves.
func TestTodoViewBusHelloCapabilities(t *testing.T) {
	b := NewBusHub(BusOptions{Hub: "http://127.0.0.1:1", Token: "t"})
	p, _ := b.client.HelloParams().(map[string]any)
	caps, _ := p["capabilities"].([]string)
	for _, c := range []string{assistantwire.CapabilityTodoView, assistantwire.CapabilityTodoImages, assistantwire.CapabilityTodosRecent, assistantwire.CapabilityFeedWindow} {
		if !slices.Contains(caps, c) {
			t.Errorf("the manager does not name %s: %v", c, caps)
		}
	}
	if slices.Contains(caps, assistantwire.CapabilityTodoTimeline) {
		t.Errorf("the manager still names %s: %v", assistantwire.CapabilityTodoTimeline, caps)
	}
}

func TestTodoStartProjectionFollowsPrerequisiteAdmission(t *testing.T) {
	todoStores(t, func(t *testing.T, env *todoEnv, _ *managerstore.Store) {
		s := env.s
		root := requestTestSetup(t, env)
		api := requestTestPiece(t, s, root, "Build API")
		ui := requestTestPiece(t, s, root, "Build UI")
		dependent := requestTestPiece(t, s, root, "Run acceptance checks", api.ID, ui.ID)
		plan := requestTestPlan(t, s, dependent)
		requestTestIdle(t, s)
		check := func(want assistantwire.TodoLaunchState, blockers ...string) {
			t.Helper()
			var list todosList
			if err := json.Unmarshal(env.must(http.MethodGet, "/api/v1/todos", "").Body.Bytes(), &list); err != nil {
				t.Fatal(err)
			}
			i := slices.IndexFunc(list.Todos, func(row listedTodo) bool { return row.ID == dependent.ID })
			if i < 0 {
				t.Fatal("dependent is missing from list")
			}
			var item struct{ Todo listedTodo }
			if err := json.Unmarshal(env.must(http.MethodGet, "/api/v1/todos/"+dependent.ID, "").Body.Bytes(), &item); err != nil {
				t.Fatal(err)
			}
			for _, row := range []listedTodo{list.Todos[i], item.Todo} {
				if row.ID != dependent.ID || row.LaunchState != want || !slices.Equal(row.PrerequisiteBlockers, blockers) {
					t.Fatalf("projection = %+v, want %q and blockers %v", row.TodoLaunchProjection, want, blockers)
				}
				if want == assistantwire.TodoLaunchStarting && row.View.NextActor != assistantwire.TodoNextActorSystem {
					t.Errorf("unblocked start: next actor = %q, want system", row.View.NextActor)
				}
			}
		}
		check(assistantwire.TodoLaunchWaiting, api.ID, ui.ID)
		env.must(http.MethodPatch, "/api/v1/todos/"+api.ID, `{"done":true}`)
		// The view can compute fresh blockers before the first wake commits
		// them to the queue. Finish that wake before changing the next one.
		requestTestIdle(t, s)
		requestTestBlockers(t, s, plan.ID, 0, ui.ID)
		check(assistantwire.TodoLaunchWaiting, ui.ID)
		entered, release := make(chan struct{}), make(chan struct{})
		var once sync.Once
		finish := func() { once.Do(func() { close(release) }) }
		defer finish()
		env.f.mu.Lock()
		env.f.failStart = errDiskFull
		env.f.onStart = func(f *fakeHub, _ map[string]any) {
			f.mu.Unlock()
			defer f.mu.Lock()
			close(entered)
			<-release
		}
		env.f.mu.Unlock()
		env.must(http.MethodPatch, "/api/v1/todos/"+ui.ID, `{"done":true}`)
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("start did not reach the launcher after the last prerequisite finished")
		}
		check(assistantwire.TodoLaunchStarting)
		finish()
		requestTestIdle(t, s)
		if failed := env.get(dependent.ID); failed.StartError == "" {
			t.Fatal("launcher failure was not recorded")
		}
		check("")
	})
}

// Every refresh reads the whole list, and most of it is closed: what a closed to-do once waited for is not worked out
// again. An open one says what it waits for.
func TestTheListReadsNoPlansForClosedTodos(t *testing.T) {
	env := newTodoEnv(t, requestPlanReadStore{todoTestDB(t)})
	root := requestTestSetup(t, env)
	first := requestTestPiece(t, env.s, root, "Build API")
	second := requestTestPiece(t, env.s, root, "Run acceptance checks", first.ID)
	requestTestIdle(t, env.s)
	reads := 0
	ctx := context.WithValue(t.Context(), requestPlanReadHook{}, func() { reads++ })
	row := func() listedTodo {
		t.Helper()
		reads = 0
		list, err := env.s.listedTodos(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		return list[slices.IndexFunc(list, func(row listedTodo) bool { return row.ID == second.ID })]
	}
	if open := row(); !slices.Equal(open.PrerequisiteBlockers, []string{first.ID}) || reads != 1 {
		t.Fatalf("open: blockers %v after %d reads of the plans, want %s after one", open.PrerequisiteBlockers, reads, first.ID)
	}
	for _, id := range []string{first.ID, second.ID} {
		env.must(http.MethodPatch, "/api/v1/todos/"+id, `{"done":true}`)
	}
	requestTestIdle(t, env.s)
	if closed := row(); closed.DoneAt == nil || closed.PrerequisiteBlockers != nil || reads != 0 {
		t.Fatalf("closed: blockers %v after %d reads of the plans, want none", closed.PrerequisiteBlockers, reads)
	}
}

func TestTodoRowsRetainLegacyDetailAndResync(t *testing.T) {
	e := newTodoEnv(t, nil)
	a := e.create("First")
	b := e.create("Second")
	notes := strings.Repeat("detail ", 4096)
	e.must("PATCH", "/api/v1/todos/"+a.ID, `{"notes":"`+notes+`"}`)
	full := e.must("GET", "/api/v1/todos", "").Body.String()
	item := e.must("GET", "/api/v1/todos/"+a.ID, "").Body.Bytes()
	if !strings.Contains(full, notes) || strings.Contains(full, "rows_v1") || !strings.Contains(string(item), notes) {
		t.Fatal("legacy list or detail lost notes")
	}
	var detail map[string]json.RawMessage
	if err := json.Unmarshal(item, &detail); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"rounds", "rounds_total", "recap", "results"} {
		if _, ok := detail[key]; ok {
			t.Errorf("detail carries unannounced field %q", key)
		}
	}
	type answer struct {
		Todos  []listedTodo
		Counts assistantwire.TodoCounts
		Rows   assistantwire.TodoRows `json:"rows_v1"`
	}
	read := func(base string) answer {
		var page answer
		body := e.must("GET", "/api/v1/todos?rows=1&since="+base, "").Body.Bytes()
		if json.Unmarshal(body, &page) != nil || page.Rows.Revision == "" || len(body)*10 >= len(full) {
			t.Fatalf("invalid row page (%d of %d)", len(body), len(full))
		}
		t.Logf("legacy %d, page %d bytes", len(full), len(body))
		return page
	}
	start := read("")
	if len(start.Todos) != 2 || start.Counts.Open != 2 || len(read(start.Rows.Revision).Todos) != 0 {
		t.Fatal("snapshot or unchanged delta")
	}
	e.must("DELETE", "/api/v1/todos/"+b.ID, "")
	e.must("PATCH", "/api/v1/todos/"+a.ID, `{"title":"Edited"}`)
	delta := read(start.Rows.Revision)
	if delta.Rows.Base != start.Rows.Revision || !slices.Equal(delta.Rows.Order, []string{a.ID}) || len(delta.Todos) != 1 || delta.Counts.Open != 1 {
		t.Fatalf("delta %+v", delta)
	}
	if page := read("lost"); page.Rows.Base != "" || len(page.Todos) != 1 {
		t.Fatal("missing base")
	}
	if w := e.doAs(roleExtension, "GET", "/api/v1/todos?rows=1&since="+delta.Rows.Revision, ""); w.Code != 200 || strings.Contains(w.Body.String(), "rows_v1") {
		t.Fatal("shared an owner cursor with an extension")
	}
}

func TestLightTodoExcludesNestedReviewAndProgressDetail(t *testing.T) {
	large := strings.Repeat("evidence", 1<<16)
	v := &Supervision{Progress: &TaskProgress{Detail: large}, Reviews: []TaskReview{{Verdict: "accepted", Note: large, Checks: []assistantwire.ReviewCheck{{Evidence: large}}}}}
	row := listedTodo{Todo: Todo{ID: "task", Supervision: v.Clone()}}
	lightTodo(&row)
	b, err := json.Marshal(row)
	if err != nil || len(b) > 4096 || row.Supervision.Reviews[0].Verdict != "accepted" {
		t.Fatalf("light row = %d bytes, err %v", len(b), err)
	}
	if v.Reviews[0].Checks[0].Evidence != large || v.Progress.Detail != large {
		t.Fatal("mutated detail")
	}
	t.Logf("light row %d bytes, nested detail %d bytes", len(b), 3*len(large))
}

// A row's place moves with every other to-do. Neither the pushed rows nor a rows=1 read may send the others again for it.
func TestATaskEnteringDoneSendsItsOwnRowOnly(t *testing.T) {
	e := newTodoEnv(t, nil)
	var ids []string
	for i := range 8 {
		ids = append(ids, e.create(fmt.Sprint("Task ", i)).ID)
	}
	for _, id := range ids[:6] {
		e.must("PATCH", "/api/v1/todos/"+id, `{"done":true}`)
	}
	read := func() map[string]string {
		rows, next, err := e.s.todoRows(t.Context())
		if err != nil || !next.After(time.Now()) {
			t.Fatalf("rows: %v, again at %v", err, next)
		}
		out := map[string]string{}
		for _, r := range rows {
			out[r.ID] = string(r.Row)
		}
		return out
	}
	var page struct {
		Todos []struct{ ID string }
		Rows  assistantwire.TodoRows `json:"rows_v1"`
	}
	list := func(since string) {
		page.Todos = nil
		if err := json.Unmarshal(e.must("GET", "/api/v1/todos?rows=1&since="+since, "").Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
	}
	before := read()
	list("")
	var bodies struct {
		Todos []json.RawMessage `json:"todos"`
	}
	if err := json.Unmarshal(e.must("GET", "/api/v1/todos?rows=1", "").Body.Bytes(), &bodies); err != nil {
		t.Fatal(err)
	}
	for i, body := range bodies.Todos { // what is pushed is what the route lists
		if id := page.Todos[i].ID; before[id] != string(body) {
			t.Fatalf("%s is pushed as %s and listed as %s", id, before[id], body)
		}
	}
	e.must("PATCH", "/api/v1/todos/"+ids[6], `{"done":true}`)
	var changed []string
	for id, row := range read() {
		if row != before[id] {
			changed = append(changed, id)
		}
	}
	if len(before) != 8 || !slices.Equal(changed, ids[6:7]) {
		t.Fatalf("closing one of %d to-dos changed the rows of %v, want %v", len(before), changed, ids[6:7])
	}
	list(page.Rows.Revision)
	if len(page.Todos) != 1 || page.Todos[0].ID != ids[6] {
		t.Fatalf("a rows=1 read sent %v again, want %v", page.Todos, ids[6:7])
	}
}

// viewedTodo is to-do id as GET /api/v1/todos/{id} answers it: its row as the list has it, with its view and its
// brief; false when there is none.
func (s *Service) viewedTodo(ctx context.Context, id string) (listedTodo, bool, error) {
	t, _, found, err := s.viewedTodoRuns(ctx, id)
	return t, found, err
}

func TestTodoRowsWindowKeepsOpenRecentAndGoalTrees(t *testing.T) {
	e := newTodoEnv(t, nil)
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	e.s.tview.now = func() time.Time { return now }
	oldDone := now.Add(-10 * 24 * time.Hour)
	recentDone := now.Add(-24 * time.Hour)

	openSolo := e.create("Open solo")
	recentSolo := e.create("Recent done")
	oldSolo := e.create("Old done")
	openGoal := e.create("Open goal")
	oldStepUnderOpen := e.create("Old step under open goal")
	closedGoal := e.create("Old closed goal")
	oldStepUnderClosed := e.create("Old step under closed goal")
	heldDelivery := e.create("Old closed held PR")
	prereqOld := e.create("Old prerequisite")
	waitingOpen := e.create("Open waiting on prereq")

	ed := e.s.todos.Edit()
	recentSoloT := ed.Item(recentSolo.ID)
	recentSoloT.DoneAt = &recentDone
	oldSoloT := ed.Item(oldSolo.ID)
	oldSoloT.DoneAt = &oldDone
	oldStepT := ed.Item(oldStepUnderOpen.ID)
	oldStepT.PartOf = openGoal.ID
	oldStepT.DoneAt = &oldDone
	closedGoalT := ed.Item(closedGoal.ID)
	closedGoalT.DoneAt = &oldDone
	oldClosedStepT := ed.Item(oldStepUnderClosed.ID)
	oldClosedStepT.PartOf = closedGoal.ID
	oldClosedStepT.DoneAt = &oldDone
	heldT := ed.Item(heldDelivery.ID)
	heldT.DoneAt = &oldDone
	heldT.PRURL = "https://example.test/pr/1"
	heldT.Delivery = &TodoDelivery{State: "pr", At: oldDone}
	prereqT := ed.Item(prereqOld.ID)
	prereqT.DoneAt = &oldDone
	prereqT.CancelledAt = &oldDone
	waitingT := ed.Item(waitingOpen.ID)
	waitingT.After = []string{prereqOld.ID}
	ed.Close()

	rows, _, err := e.s.todoRows(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, r := range rows {
		got[r.ID] = true
	}
	for _, wantIn := range []string{openSolo.ID, recentSolo.ID, openGoal.ID, oldStepUnderOpen.ID, heldDelivery.ID, prereqOld.ID, waitingOpen.ID} {
		if !got[wantIn] {
			t.Errorf("todoRows omitted %s; got=%v", wantIn, got)
		}
	}
	for _, wantOut := range []string{oldSolo.ID, closedGoal.ID, oldStepUnderClosed.ID} {
		if got[wantOut] {
			t.Errorf("todoRows kept >3d standalone/closed-goal todo %s", wantOut)
		}
	}
	// GET /api/v1/todos without ?q= still returns the full set for legacy clients and extensions.
	var full struct {
		Todos []struct{ ID string } `json:"todos"`
	}
	if err := json.Unmarshal(e.must("GET", "/api/v1/todos", "").Body.Bytes(), &full); err != nil {
		t.Fatal(err)
	}
	if len(full.Todos) != 10 {
		t.Fatalf("full GET /api/v1/todos returned %d rows, want 10", len(full.Todos))
	}
}

func TestTodoSearchFindsOlderFinishedTasks(t *testing.T) {
	e := newTodoEnv(t, nil)
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	oldDone := now.Add(-30 * 24 * time.Hour)

	openHit := e.create("Migration rollout checklist")
	oldPrefix := e.create("Migration database backup")
	oldNotes := e.create("Archive logs")
	other := e.create("Unrelated item")
	ed := e.s.todos.Edit()
	t1 := ed.Item(oldPrefix.ID)
	t1.DoneAt = &oldDone
	t2 := ed.Item(oldNotes.ID)
	t2.Notes = "Covers migration audit steps"
	t2.DoneAt = &oldDone
	_ = other
	ed.Close()

	w := e.must("GET", "/api/v1/todos?q=migration&limit=2", "")
	var resp map[string]json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if _, hasCounts := resp["counts"]; hasCounts {
		t.Fatalf("search response should not include counts: %s", w.Body.String())
	}
	var parsed struct {
		Todos []listedTodo `json:"todos"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &parsed); err != nil {
		t.Fatal(err)
	}
	if len(parsed.Todos) != 2 || parsed.Todos[0].ID != openHit.ID || parsed.Todos[1].ID != oldPrefix.ID {
		t.Fatalf("search top 2 = %v, want [%s, %s]", []string{parsed.Todos[0].ID, parsed.Todos[1].ID}, openHit.ID, oldPrefix.ID)
	}
	// Searching by note words finds the 30-day-old closed task too.
	w2 := e.must("GET", "/api/v1/todos?q=migration+audit", "")
	if err := json.Unmarshal(w2.Body.Bytes(), &parsed); err != nil {
		t.Fatal(err)
	}
	if len(parsed.Todos) != 1 || parsed.Todos[0].ID != oldNotes.ID {
		t.Fatalf("notes search = %+v, want [%s]", parsed.Todos, oldNotes.ID)
	}
	if bad := e.do("GET", "/api/v1/todos?q=migration&limit=0", ""); bad.Code != http.StatusBadRequest {
		t.Fatalf("limit=0 status = %d, want 400", bad.Code)
	}
}

func TestViewedTodoRunsMatchesFullProjection(t *testing.T) {
	e := newTodoEnv(t, nil)
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	e.s.tview.now = func() time.Time { return now }
	goal := e.create("Ship wave 2")
	stepDone := e.create("Step done")
	stepOpen := e.create("Step open")
	dep := e.create("Upstream dependency")
	blocked := e.create("Blocked task")
	ed := e.s.todos.Edit()
	doneAt := now.Add(-5 * 24 * time.Hour)
	s1 := ed.Item(stepDone.ID)
	s1.PartOf = goal.ID
	s1.DoneAt = &doneAt
	s2 := ed.Item(stepOpen.ID)
	s2.PartOf = goal.ID
	b := ed.Item(blocked.ID)
	b.After = []string{dep.ID}
	ed.Close()

	fullList, _, err := e.s.todosViewed(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range fullList {
		got, _, found, err := e.s.viewedTodoRuns(t.Context(), want.ID)
		if err != nil || !found {
			t.Fatalf("viewedTodoRuns(%s): found=%v err=%v", want.ID, found, err)
		}
		if got.View == nil || want.View == nil {
			t.Fatalf("%s: view nil got=%v want=%v", want.ID, got.View, want.View)
		}
		gv, wv := *got.View, *want.View
		gv.Rank, wv.Rank = 0, 0
		gb, _ := json.Marshal(gv)
		wb, _ := json.Marshal(wv)
		if string(gb) != string(wb) {
			t.Fatalf("%s view mismatch:\ngot:  %s\nwant: %s", want.ID, gb, wb)
		}
	}
}

func TestTodoRowsPopulatesTodoViewsSeenForLivePushes(t *testing.T) {
	e := newTodoEnv(t, nil)
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	e.s.tview.now = func() time.Time { return now }
	created := e.create("Live status transition")
	ed := e.s.todos.Edit()
	ed.Item(created.ID).Agents = []TodoAgent{{MachineID: "box", SessionID: "s1", LinkedAt: now}}
	ed.Close()
	e.f.setSessions("box", proto.Session{MachineID: "box", SessionID: "s1", Status: proto.StatusWorking})

	// Simulate a prior write that wiped b.told via todoViewPushed, then only todoRows() runs (no GET /todos).
	e.s.todoViewPushed()
	if _, _, err := e.s.todoRows(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.s.tview.mu.Lock()
	toldBefore := len(e.s.tview.told)
	e.s.tview.mu.Unlock()
	if toldBefore == 0 {
		t.Fatal("todoRows did not populate todoViewBook.told")
	}

	// Now the linked session stops working; todoViewsSeen must detect the transition immediately.
	e.f.setSessions("box", proto.Session{MachineID: "box", SessionID: "s1", Status: proto.StatusIdle})
	gen := e.s.todoViewGen()
	p, err := e.s.todoViewsOf(t.Context(), map[string]bool{created.ID: true}, now)
	if err != nil {
		t.Fatal(err)
	}
	if !e.s.todoViewsSeen(gen, p, map[string]bool{created.ID: true}) {
		t.Fatal("todoViewsSeen missed working->idle transition after todoRows()")
	}
}
