package managerstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestFeedItem(t *testing.T) {
	d, ctx := open(t), context.Background()
	t0 := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	if err := d.AppendFeed(ctx, FeedRow{ID: "f1", Conversation: "c1", At: t0, Kind: "task", Ref: "todo:1", Body: json.RawMessage(`{"text":"ok"}`)}); err != nil {
		t.Fatal(err)
	}
	if r, err := d.FeedItem(ctx, "f1"); err != nil || r == nil || r.Kind != "task" || !json.Valid(r.Body) {
		t.Fatalf("FeedItem = %+v, %v", r, err)
	}
	if r, err := d.FeedItem(ctx, "nope"); err != nil || r != nil {
		t.Fatalf("FeedItem(nope) = %+v, %v", r, err)
	}
}

// FeedByRef (#10465, a to-do's history): the items of the kinds asked about the ref, in any conversation, newest first
// (equal times by id), at most limit; never message cards, which it refuses.
func TestFeedByRef(t *testing.T) {
	d, ctx := open(t), context.Background()
	if _, err := d.Exec(ctx, `DELETE FROM assistant_feed`); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	add := func(id, conversation, kind, ref string, at time.Time) {
		t.Helper()
		if err := d.AppendFeed(ctx, FeedRow{ID: id, Conversation: conversation, At: at, Kind: kind, Ref: ref,
			Body: json.RawMessage(`{"text":"` + id + `"}`)}); err != nil {
			t.Fatal(err)
		}
	}
	add("r1", "c1", "routed", "todo_1", t0)
	add("p1", "c1", "receipt", "todo_1", t0.Add(time.Minute))
	add("p2", "c2", "receipt", "todo_1", t0.Add(2*time.Minute)) // another conversation's (a supervisor's)
	add("p3", "", "receipt", "todo_1", t0.Add(2*time.Minute))   // equal time: by id, newest first
	add("s1", "c1", "start_remedy", "todo_1", t0.Add(3*time.Minute))
	add("o1", "c1", "receipt", "todo_2", t0.Add(4*time.Minute))
	add("m1", "c1", "message", "todo_1", t0.Add(5*time.Minute))
	ids := func(kinds []string, limit int) string {
		t.Helper()
		rows, err := d.FeedByRef(ctx, "todo_1", kinds, limit)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range rows {
			if r.Ref != "todo_1" || !json.Valid(r.Body) || r.At.IsZero() {
				t.Fatalf("row %+v", r)
			}
			out = append(out, r.ID)
		}
		return strings.Join(out, ",")
	}
	if got := ids([]string{"routed", "receipt"}, 100); got != "p3,p2,p1,r1" {
		t.Fatalf("routed and receipts: %s", got)
	}
	if got := ids([]string{"routed", "receipt"}, 2); got != "p3,p2" {
		t.Fatalf("limit 2: %s", got)
	}
	if got := ids([]string{"start_remedy"}, 100); got != "s1" {
		t.Fatalf("start_remedy: %s", got)
	}
	if got := ids(nil, 100); got != "" {
		t.Fatalf("no kinds: %s", got)
	}
	if rows, err := d.FeedByRef(ctx, "todo_1", []string{"receipt", "message"}, 100); !errors.Is(err, ErrFeedByRefMessage) || rows != nil {
		t.Fatalf("message cards: %+v, %v", rows, err)
	}
}

// FeedByRef reads a to-do's items through assistant_feed_unsent, as MarkFeedSent does (its predicate is the index's):
// no migration, and no scan of the whole feed on a to-do's read. Checked as TestMarkFeedSentUsesUnsentIndex checks
// MarkFeedSent, on a feed shaped like a real one, for the plan a statement starts with and the one it can switch to.
func TestFeedByRefUsesUnsentIndex(t *testing.T) {
	requireIndex(t, open(t), "assistant_feed_unsent", feedByRefSQL, []string{"task", "receipt"}, "todo", 100)
}

// FeedConversations (#10941): the conversations each ref's items of the kinds asked are in, each once and in order,
// however many items; a ref with none left out; never message cards, which it refuses.
func TestFeedConversations(t *testing.T) {
	d, ctx := open(t), context.Background()
	if _, err := d.Exec(ctx, `DELETE FROM assistant_feed`); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	for i, f := range []struct{ conversation, kind, ref string }{
		{"c2", "routed", "todo_1"}, {"c1", "receipt", "todo_1"}, {"c1", "routed", "todo_1"}, {"", "receipt", "todo_1"},
		{"c3", "start_remedy", "todo_1"}, {"c4", "message", "todo_1"}, {"c1", "receipt", "todo_2"}, {"c5", "receipt", "todo_3"},
	} {
		if err := d.AppendFeed(ctx, FeedRow{ID: fmt.Sprint("f", i), Conversation: f.conversation, At: t0.Add(time.Duration(i) * time.Minute),
			Kind: f.kind, Ref: f.ref, Body: json.RawMessage(`{}`)}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := d.FeedConversations(ctx, []string{"todo_1", "todo_2", "todo_9"}, []string{"routed", "receipt"})
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string][]string{"todo_1": {"", "c1", "c2"}, "todo_2": {"c1"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("conversations %v, want %v", got, want)
	}
	if got, err := d.FeedConversations(ctx, nil, []string{"routed"}); err != nil || len(got) != 0 {
		t.Fatalf("no refs: %v, %v", got, err)
	}
	if got, err := d.FeedConversations(ctx, []string{"todo_1"}, []string{"receipt", "message"}); !errors.Is(err, ErrFeedByRefMessage) || got != nil {
		t.Fatalf("message cards: %v, %v", got, err)
	}
}

// FeedConversations reads through assistant_feed_unsent as FeedByRef does, for the to-dos of a list read.
func TestFeedConversationsUsesUnsentIndex(t *testing.T) {
	requireIndex(t, open(t), "assistant_feed_unsent", feedConversationsSQL, []string{"task", "receipt"}, []string{"todo"})
}

// feedIDs is the ids Feed lists for c1 since since, at most limit.
func feedIDs(t *testing.T, d *Store, since time.Time, limit int) []string {
	t.Helper()
	list, err := d.Feed(context.Background(), "c1", since, limit)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range list {
		ids = append(ids, r.ID)
	}
	return ids
}

// The cards sent after since and the items put in after it come in one list by time, each once, cut at limit; a card
// put in with sent_at already in its body counts as sent too.
func TestFeedSentAndNewInOrder(t *testing.T) {
	d, ctx := open(t), context.Background()
	if _, err := d.Exec(ctx, `DELETE FROM assistant_feed`); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	add := func(id, kind string, at time.Time, body string) {
		t.Helper()
		if err := d.AppendFeed(ctx, FeedRow{ID: id, Conversation: "c1", At: at, Kind: kind, Ref: "inbox:" + id, Body: json.RawMessage(body)}); err != nil {
			t.Fatal(err)
		}
	}
	sentAt := func(at time.Time) string { return `{"sent_at":"` + at.Format(time.RFC3339Nano) + `"}` }
	since := t0.Add(10 * time.Minute)
	add("a", "message", t0, sentAt(since.Add(5*time.Minute)))
	add("b", "message", t0.Add(time.Minute), sentAt(since.Add(time.Minute)))  // put in already sent, after since
	add("c", "message", t0.Add(2*time.Minute), sentAt(t0.Add(3*time.Minute))) // sent before since
	add("d", "task", t0.Add(3*time.Minute), sentAt(since.Add(time.Minute)))   // not a card
	add("e", "task", since.Add(time.Minute), `{}`)
	add("f", "message", since.Add(2*time.Minute), sentAt(since.Add(6*time.Minute)))
	add("g", "task", since.Add(3*time.Minute), `{}`)
	if got := strings.Join(feedIDs(t, d, since, 100), ","); got != "a,b,e,f,g" {
		t.Fatalf("since: %s", got)
	}
	if got := strings.Join(feedIDs(t, d, since, 3), ","); got != "a,b,e" {
		t.Fatalf("since, limit 3: %s", got)
	}
	if got := strings.Join(feedIDs(t, d, time.Time{}, 4), ","); got != "a,b,c,d" {
		t.Fatalf("from the start, limit 4: %s", got)
	}
}

// A database from before 0390 keeps sent_at only in the bodies: the migration copies it to the column, so its sent
// cards are still listed.

// TaskPlansByID reads several plans in one query: no ids ask nothing (a Store without a pool would panic on a query), an
// unknown id is left out and a repeated one gives one row.
func TestTaskPlansByID(t *testing.T) {
	ctx := context.Background()
	if rows, err := (&Store{}).TaskPlansByID(ctx, nil); err != nil || rows != nil {
		t.Fatalf("no ids: %+v, %v", rows, err)
	}
	d := open(t)
	prefix := fmt.Sprintf("plan_byid_%d", time.Now().UnixNano()) // task_plans is not truncated between tests
	at := time.Now().UTC().Truncate(time.Microsecond)
	want := map[string]TaskPlanRow{}
	for i := range 3 {
		p := TaskPlanRow{ID: fmt.Sprintf("%s_%d", prefix, i), Conversation: prefix, Tasks: json.RawMessage(fmt.Sprintf(`[{"title": "Task %d"}]`, i)),
			State: "open", CreatedAt: at, UpdatedAt: at.Add(time.Duration(i) * time.Second)}
		if err := d.CreateTaskPlan(ctx, p); err != nil {
			t.Fatal(err)
		}
		want[p.ID] = p
	}
	ids := []string{prefix + "_2", prefix + "_nope", prefix + "_0", prefix + "_2"}
	rows, err := d.TaskPlansByID(ctx, ids)
	if err != nil || len(rows) != 2 {
		t.Fatalf("TaskPlansByID = %+v, %v", rows, err)
	}
	for _, r := range rows {
		w, ok := want[r.ID]
		one, err := d.TaskPlan(ctx, r.ID)
		if !ok || r.ID == prefix+"_1" || err != nil || r.Conversation != w.Conversation || string(r.Tasks) != string(w.Tasks) ||
			r.State != w.State || !r.CreatedAt.Equal(w.CreatedAt) || !r.UpdatedAt.Equal(w.UpdatedAt) ||
			string(one.Tasks) != string(r.Tasks) || !one.UpdatedAt.Equal(r.UpdatedAt) {
			t.Fatalf("row %+v, want %+v (TaskPlan %+v, %v)", r, w, one, err)
		}
	}
	if rows[0].ID == rows[1].ID {
		t.Fatalf("a repeated id read twice: %+v", rows)
	}
	if rows, err := d.TaskPlansByID(ctx, []string{prefix + "_nope"}); err != nil || len(rows) != 0 {
		t.Fatalf("unknown ids: %+v, %v", rows, err)
	}
}

// TaskPlansMadeSince is the plans made inside the window that were started or dismissed, oldest first; an open plan
// is no answer yet.
func TestTaskPlansMadeSince(t *testing.T) {
	ctx := context.Background()
	d := open(t)
	prefix := fmt.Sprintf("plan_since_%d", time.Now().UnixNano()) // task_plans is not truncated between tests
	// Far ahead of every other test's plans, so only these are in the window.
	base := time.Now().UTC().Truncate(time.Microsecond).Add(24 * time.Hour)
	for i, state := range []string{"started", "started", "open", "dismissed", "started"} {
		at := base.Add(time.Duration(i-1) * time.Minute) // the first is a minute before the window
		p := TaskPlanRow{ID: fmt.Sprintf("%s_%d", prefix, i), Conversation: prefix, State: state, CreatedAt: at, UpdatedAt: at.Add(time.Hour),
			Tasks: json.RawMessage(fmt.Sprintf(`[{"title": "Task %d", "owner_started": true}]`, i))}
		if err := d.CreateTaskPlan(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := d.TaskPlansMadeSince(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range rows {
		if r.Conversation == prefix {
			got = append(got, strings.TrimPrefix(r.ID, prefix+"_")+":"+r.State)
		}
	}
	if strings.Join(got, ",") != "1:started,3:dismissed,4:started" {
		t.Fatalf("since = %v", got)
	}
	for _, r := range rows {
		if r.ID == prefix+"_1" && (!r.CreatedAt.Equal(base) || !strings.Contains(string(r.Tasks), `"owner_started"`)) {
			t.Fatalf("row = %+v", r)
		}
	}

	// The queue uses the update window plus durable queue records: the first plan was created before base but updated
	// inside it. A stale serialized queue survives a long outage; a stale plan without one stays excluded. The open plan
	// is still excluded, and MadeSince above retains its independent creation-window result.
	for _, suffix := range []string{"stale_queued", "stale_plain"} {
		tasks := json.RawMessage(`[{"title": "Stale"}]`)
		if suffix == "stale_queued" {
			tasks = json.RawMessage(`[{"title": "Stale", "queue": {}}]`)
		}
		p := TaskPlanRow{ID: prefix + "_" + suffix, Conversation: prefix, State: "started", CreatedAt: base.Add(-2 * time.Hour),
			UpdatedAt: base.Add(-2 * time.Hour), Tasks: tasks}
		if err := d.CreateTaskPlan(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	rows, err = d.TaskPlansQueued(ctx, base.Add(30*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	got = nil
	for _, r := range rows {
		if r.Conversation == prefix {
			got = append(got, strings.TrimPrefix(r.ID, prefix+"_")+":"+r.State)
		}
	}
	if strings.Join(got, ",") != "stale_queued:started,0:started,1:started,3:dismissed,4:started" {
		t.Fatalf("queue candidates = %v", got)
	}
}

// A start that had no queue is queued once: the comparison takes a missing queue as none.
func TestCompareTaskQueueStartsFromNone(t *testing.T) {
	d, ctx := open(t), t.Context()
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := d.CreateTaskPlan(ctx, TaskPlanRow{ID: "plan", Conversation: "main", State: "started", Tasks: json.RawMessage(`[{"todo_id":"task"}]`), CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	none, first := json.RawMessage(`null`), json.RawMessage(`{"reason":"waits"}`)
	for _, step := range []struct {
		before, after json.RawMessage
		want          bool
	}{{first, none, false}, {none, first, true}, {none, first, false}, {first, none, true}, {none, first, true}} {
		if ok, err := d.CompareTaskQueue(ctx, "plan", 0, "task", step.before, step.after, now); err != nil || ok != step.want {
			t.Fatalf("%s to %s: %v %v", step.before, step.after, ok, err)
		}
	}
}

func TestTaskPlanTreeRollsBackWhenLastChildFails(t *testing.T) {
	d, ctx := open(t), t.Context()
	now := time.Now().UTC()
	p := TaskPlanRow{ID: "plan", Conversation: "chat", State: "started", Tasks: json.RawMessage("[]"), CreatedAt: now, UpdatedAt: now}
	tree := TaskPlanTree{}
	for _, link := range [][2]string{{"goal", ""}, {"topic", "goal"}, {"first", "topic"}, {"second", "topic"}} {
		tree.Rows = append(tree.Rows, TodoRow{ID: link[0], Title: link[0], PartOf: link[1], CreatedAt: now, UpdatedAt: now})
	}
	last := &tree.Rows[3]
	last.ID = "first"
	if err := d.CreateTaskPlanWithTodos(ctx, p, tree); err == nil {
		t.Fatal("duplicate last child was accepted")
	}
	if _, err := d.TaskPlan(ctx, p.ID); !errors.Is(err, ErrTaskPlanNotFound) {
		t.Fatalf("partially committed plan: %v", err)
	}
	if rows, err := d.ListTodos(ctx); err != nil || len(rows) != 0 {
		t.Fatalf("partially committed tree: %v, %v", rows, err)
	}
	last.ID = "second"
	tree.Moves = []TaskPlanMove{{ID: "missing", PartOf: "topic"}}
	if err := d.CreateTaskPlanWithTodos(ctx, p, tree); !errors.Is(err, ErrTodoChanged) {
		t.Fatalf("missing reused child: %v", err)
	}
	tree.Moves = nil
	if err := d.CreateTaskPlanWithTodos(ctx, p, tree); err != nil {
		t.Fatal(err)
	}
	if rows, err := d.ListTodos(ctx); err != nil || len(rows) != 4 {
		t.Fatalf("committed tree: %v, %v", rows, err)
	}
}
