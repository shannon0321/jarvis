package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
	"github.com/shannon0321/jarvis/server/internal/assistant/planwire"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// seedFeedPlans puts n plan cards, each naming its own plan, into a new conversation of st and returns the conversation
// and the plan ids in order. task_plans and assistant_feed are not truncated between tests, so the names are fresh.
func seedFeedPlans(tb testing.TB, s *Service, n int) (string, []string) {
	tb.Helper()
	ctx := context.Background()
	conversation := "feedplans_" + randomHex(6)
	prompt := strings.Repeat("Fix the crash on the login page and add a test. ", 30)
	now := time.Now().UTC().Truncate(time.Microsecond)
	var ids []string
	for i := range n {
		p := &TaskPlan{ID: "plan_" + randomHex(6), Conversation: conversation, State: planOpen, CreatedAt: now, UpdatedAt: now,
			Tasks: []PlanTask{{Title: fmt.Sprintf("Task %d", i), Prompt: prompt, Machine: "box", Cwd: "/code/app"}}}
		if err := s.savePlan(ctx, p); err != nil {
			tb.Fatal(err)
		}
		if _, err := s.appendFeedAt(ctx, conversation, feedPlan, p.ID, map[string]any{"plan": p}, now.Add(time.Duration(i)*time.Millisecond)); err != nil {
			tb.Fatal(err)
		}
		ids = append(ids, p.ID)
	}
	return conversation, ids
}

// BenchmarkFeedPlans reads a feed of 100 plan cards with their plans from SQLite.
func BenchmarkFeedPlans(b *testing.B) {
	url := dbtest.Path(b)
	ctx := context.Background()
	database, err := managerstore.Open(ctx, url)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(database.Close)
	s := New(Options{Hub: newFakeHub(), Store: func() Store { return database }, Logf: func(string, ...any) {}})
	conversation, ids := seedFeedPlans(b, s, 100)
	b.ReportAllocs()
	for b.Loop() {
		items, plans, err := s.feed(ctx, conversation, time.Time{})
		if err != nil || len(items) != len(ids) || len(plans) != len(ids) {
			b.Fatalf("feed: %d items, %d plans, %v", len(items), len(plans), err)
		}
	}
}

// countingPlans counts the plan reads that reach the database; with failBatch set, the batch read fails.
type countingPlans struct {
	*managerstore.Store
	one, batch, history atomic.Int64
	failBatch           atomic.Bool
}

func (c *countingPlans) TaskPlansMadeSince(ctx context.Context, since time.Time) ([]managerstore.TaskPlanRow, error) {
	c.history.Add(1)
	return c.Store.TaskPlansMadeSince(ctx, since)
}

func (c *countingPlans) TaskPlan(ctx context.Context, id string) (*managerstore.TaskPlanRow, error) {
	c.one.Add(1)
	return c.Store.TaskPlan(ctx, id)
}

func (c *countingPlans) TaskPlansByID(ctx context.Context, ids []string) ([]managerstore.TaskPlanRow, error) {
	c.batch.Add(1)
	if c.failBatch.Load() {
		return nil, errors.New("connection reset")
	}
	return c.Store.TaskPlansByID(ctx, ids)
}

// A feed's plans come from one read however many plan cards it has (one read per card was a round trip each), and
// they are the plans loadPlan reads; a card whose plan is gone has none, and when the read fails the cards still come.
func TestFeedReadsPlansInOneQuery(t *testing.T) {
	st := &countingPlans{Store: todoTestDB(t)}
	s := newServiceOn(t, newFakeHub(), st)
	ctx := context.Background()
	conversation, ids := seedFeedPlans(t, s, 20)
	// The first plan's card once more, and a card whose plan is gone.
	for _, ref := range []string{ids[0], "plan_gone"} {
		if _, err := s.appendFeed(ctx, conversation, feedPlan, ref, nil); err != nil {
			t.Fatal(err)
		}
	}

	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/assistant/conversations/"+conversation+"/feed", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("feed: %d %s", w.Code, w.Body.String())
	}
	var out struct {
		Items []FeedItem           `json:"items"`
		Plans map[string]*TaskPlan `json:"plans"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if one, batch := st.one.Load(), st.batch.Load(); one != 0 || batch != 1 {
		t.Fatalf("%d TaskPlan and %d TaskPlansByID calls, want one TaskPlansByID", one, batch)
	}
	if len(out.Items) != len(ids)+2 || len(out.Plans) != len(ids) {
		t.Fatalf("%d items and %d plans, want %d and %d", len(out.Items), len(out.Plans), len(ids)+2, len(ids))
	}

	_, plans, err := s.feed(ctx, conversation, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		want, err := s.loadPlan(ctx, id)
		if err != nil || out.Plans[id] == nil || !reflect.DeepEqual(plans[id], want) {
			t.Fatalf("plan %s: %+v, loadPlan %+v (%v)", id, plans[id], want, err)
		}
	}
	if _, ok := plans["plan_gone"]; ok {
		t.Fatal("a plan that is gone is in the map")
	}

	st.failBatch.Store(true)
	items, plans, err := s.feed(ctx, conversation, time.Time{})
	if err != nil || len(items) != len(ids)+2 || len(plans) != 0 {
		t.Fatalf("failed plan read: %d items, %d plans, %v", len(items), len(plans), err)
	}
}

func TestPlanExecutionHistoryCachesUntilPlanChanges(t *testing.T) {
	st := &countingPlans{Store: todoTestDB(t)}
	s := newServiceOn(t, newFakeHub(), st)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	p1 := &TaskPlan{ID: "plan_cache_1", Conversation: "conv1", State: planStarted, CreatedAt: now, UpdatedAt: now,
		Tasks: []PlanTask{{Title: "First", Prompt: "do 1", Machine: "box", Cwd: "/code/app"}}}
	if err := s.savePlan(ctx, p1); err != nil {
		t.Fatal(err)
	}
	read := func() ([]*TaskPlan, error) {
		history, err := s.planExecutionHistory(ctx)
		if err != nil {
			return nil, err
		}
		return slices.Collect(history.Plans), nil
	}
	got1, err := read()
	if err != nil || len(got1) != 1 || st.history.Load() != 1 {
		t.Fatalf("first read: len=%d queries=%d err=%v", len(got1), st.history.Load(), err)
	}
	// Mutating the caller's returned slice must not poison the cached copy.
	got1[0].Tasks[0].Title = "mutated"
	got2, err := read()
	if err != nil || len(got2) != 1 || got2[0].Tasks[0].Title != "First" || st.history.Load() != 1 {
		t.Fatalf("second read must hit cache with isolated copy: len=%d title=%q queries=%d err=%v", len(got2), got2[0].Tasks[0].Title, st.history.Load(), err)
	}
	// Saving a new plan invalidates the cache and reloads.
	p2 := &TaskPlan{ID: "plan_cache_2", Conversation: "conv1", State: planStarted, CreatedAt: now.Add(time.Second), UpdatedAt: now.Add(time.Second),
		Tasks: []PlanTask{{Title: "Second", Prompt: "do 2", Machine: "box", Cwd: "/code/app"}}}
	if err := s.savePlan(ctx, p2); err != nil {
		t.Fatal(err)
	}
	got3, err := read()
	if err != nil || len(got3) != 2 || st.history.Load() != 2 {
		t.Fatalf("post-save read: len=%d queries=%d err=%v", len(got3), st.history.Load(), err)
	}
	// Patching a started task also invalidates the cache.
	if err := s.patchPlanTask(ctx, p2.ID, 0, func(pt *PlanTask) { pt.Title = "Second updated" }); err != nil {
		t.Fatal(err)
	}
	got4, err := read()
	if err != nil || len(got4) != 2 || got4[1].Tasks[0].Title != "Second updated" || st.history.Load() != 3 {
		t.Fatalf("post-patch read: len=%d title=%q queries=%d err=%v", len(got4), got4[1].Tasks[0].Title, st.history.Load(), err)
	}
}

// Independent selections must share no exported pointer, slice or map with the source or one another.
func TestClonePlanHistorySharesNoMutableState(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	win, compact := 200000, 150000
	ultra := true
	orig := []*TaskPlan{{
		ID: "plan_deep", Conversation: "conv1", State: planStarted, CreatedAt: now, UpdatedAt: now,
		Tasks: []PlanTask{{
			TodoID: "work", Title: "Deep", Prompt: "Check", Machine: "box", Cwd: "/code/app",
			ContextPolicy:     &proto.ContextPolicy{ContextWindowTokens: &win, AutoCompactTokens: &compact},
			Resources:         []assistantwire.ResourceRequest{{Key: "port:8080", Mode: "exclusive"}},
			Workspace:         &TaskWorkspace{Mode: workspaceNone},
			WorkspaceResolved: &TaskWorkspaceResolved{Machine: "box", Path: "/code/app"},
			RelatedTo:         []string{"todo_1"},
			Ultracode:         &ultra,
			Effects:           []string{"push"},
			Unenforced:        []string{"deploy"},
			Reroute:           &PlanReroute{FromMachine: "box", ToMachine: "alt", Reason: "busy"},
			DoneWhen:          []string{"green"},
			StartedAgents:     []agents.Ref{{Machine: "box", Session: "s1"}},
			Workers: []planwire.Worker{{
				Title: "W1", Prompt: "work",
				ContextPolicy: &proto.ContextPolicy{ContextWindowTokens: &win, AutoCompactTokens: &compact},
				DoneWhen:      []string{"w1"},
			}},
			EstimateEvidence: &TaskEstimateEvidence{Minutes: 10, SampleCount: 3, Cohort: "fast"},
			Brief: &TaskBrief{
				BriefRecord: briefRecord{
					ID: "br_1", CreatedAt: now,
					Request:          &BriefRequest{Text: "go", At: now, Via: []string{"main"}},
					DoneWhen:         []string{"done"},
					EstimateEvidence: &TaskEstimateEvidence{Minutes: 10, SampleCount: 3, Cohort: "fast"},
				},
				Log: []BriefEvent{{
					At: now, Kind: briefEventScope, DoneWhen: []string{"done"},
					EstimateEvidence: &TaskEstimateEvidence{Minutes: 12, SampleCount: 4, Cohort: "fast"},
					Added:            []string{"a"}, Dropped: []string{"b"}, Effects: []string{"push"},
					Approval: &BriefRequest{Text: "ok", At: now, Via: []string{"main"}},
				}},
				Result: &BriefResult{
					At: now, Verdict: "accepted", AlsoDone: []string{"extra"},
					Criteria: []BriefCriterion{{Criterion: "done", State: "met", ChangedAt: &now}},
				},
				Criteria:            []string{"done"},
				EstimateEvidenceNow: &TaskEstimateEvidence{Minutes: 12, SampleCount: 4, Cohort: "fast"},
				EstimateDueToldAt:   &now,
				CompletionReported:  &now,
				Overdue:             &now,
			},
			Agent:         &agents.Ref{Machine: "box", Session: "s1"},
			After:         []string{"todo_0"},
			Attachments:   []string{"a.png"},
			Mentioned:     []string{"a.png"},
			ErrorArgs:     map[string]string{"launcher": "claude"},
			RetryWith:     []string{"codex"},
			Start:         &StartRemedy{State: remedying, Machine: "box", At: now},
			Queue:         &supervision.TaskQueue{Reason: "busy", Blockers: []string{"todo_0"}, Gateway: &supervision.GatewayWait{Launcher: "claude"}},
			StandingRepos: []string{"repo_1"},
			Rules:         []string{"rule_1"},
			Catalog:       []string{"cat_1"},
		}},
	}}

	st := newHistoryStore()
	s := newServiceOn(t, newFakeHub(), st)
	ctx := t.Context()
	if err := s.savePlan(ctx, orig[0]); err != nil {
		t.Fatal(err)
	}
	selectPlan := func() *TaskPlan {
		t.Helper()
		plan, slot, err := s.currentPlanAssignment(ctx, Todo{ID: "work"})
		if err != nil || slot != 0 || !reflect.DeepEqual(plan, orig[0]) {
			t.Fatalf("selected plan differs from original: slot %d error %v, plan %+v", slot, err, plan)
		}
		return plan
	}
	first, second := selectPlan(), selectPlan()

	var assertDisjoint func(path string, a, b reflect.Value)
	assertDisjoint = func(path string, a, b reflect.Value) {
		switch a.Kind() {
		case reflect.Pointer:
			if a.IsNil() || b.IsNil() {
				return
			}
			if a.Pointer() == b.Pointer() {
				t.Errorf("%s shares pointer %#x", path, a.Pointer())
				return
			}
			assertDisjoint("*"+path, a.Elem(), b.Elem())
		case reflect.Slice:
			if a.IsNil() || b.IsNil() {
				return
			}
			if a.Len() > 0 && a.Pointer() == b.Pointer() {
				t.Errorf("%s shares slice backing array %#x", path, a.Pointer())
			}
			for i := 0; i < a.Len(); i++ {
				assertDisjoint(fmt.Sprintf("%s[%d]", path, i), a.Index(i), b.Index(i))
			}
		case reflect.Map:
			if a.IsNil() || b.IsNil() {
				return
			}
			if a.Pointer() == b.Pointer() {
				t.Errorf("%s shares map %#x", path, a.Pointer())
			}
		case reflect.Struct:
			typ := a.Type()
			for i := 0; i < a.NumField(); i++ {
				f := typ.Field(i)
				if !f.IsExported() {
					continue
				}
				assertDisjoint(path+"."+f.Name, a.Field(i), b.Field(i))
			}
		}
	}
	assertDisjoint("source", reflect.ValueOf(orig[0]), reflect.ValueOf(first))
	assertDisjoint("plan", reflect.ValueOf(first), reflect.ValueOf(second))

	task := &second.Tasks[0]
	task.Brief.Log[0].Approval.Via[0] = "other"
	*task.Workers[0].ContextPolicy.ContextWindowTokens = 1
	task.ErrorArgs["launcher"] = "other"
	task.Queue.Blockers[0] = "other"
	if !reflect.DeepEqual(first, selectPlan()) || st.reads != 1 {
		t.Fatalf("mutation escaped the selected plan or reloaded history: reads %d", st.reads)
	}
}
