package db

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

// closeState is everything a close may change, read back from the store.
type closeState struct {
	Todos     []TodoRow
	Ledgers   []TodoSupervisionRow
	Agents    []TodoAgentRow
	Links     []TaskBriefTodoRow
	Decisions []ExternalDecision
}

func readCloseState(t *testing.T, d *DB) closeState {
	t.Helper()
	ctx := t.Context()
	var out closeState
	var err error
	must := func(err error) {
		if err != nil {
			t.Helper()
			t.Fatal(err)
		}
	}
	out.Todos, err = d.ListTodos(ctx)
	must(err)
	out.Ledgers, err = d.ListTodoSupervision(ctx)
	must(err)
	out.Agents, err = d.ListAllTodoAgents(ctx)
	must(err)
	_, out.Links, err = d.ListTaskBriefs(ctx)
	must(err)
	out.Decisions, err = d.ExternalDecisions(ctx, []string{"pending", "withdrawn"}, time.Time{}, 10)
	must(err)
	return out
}

// A close changes the row, the ledger, the Agents, the successor's link, the dependents and the open decisions together:
// a failure at any of its writes leaves all of them as they were.
func TestACloseIsOneWrite(t *testing.T) {
	d, ctx, now := supersedeFixture(t, true)
	at := now.Add(time.Minute)
	ledger := TodoSupervisionRow{TodoID: "todo_old", Supervisor: "main", State: "parked", UpdatedAt: now}
	if err := d.PutTodoSupervision(ctx, ledger); err != nil {
		t.Fatal(err)
	}
	if err := d.CreateTodo(ctx, TodoRow{ID: "todo_dependent", Title: "Waits for it", CreatedAt: now, UpdatedAt: now, After: []string{"todo_old"}}); err != nil {
		t.Fatal(err)
	}
	if err := d.DecisionTransaction(ctx, func(tx *DecisionTx) error {
		return tx.InsertDecision(ExternalDecision{ID: "dec_1", Source: "ci", DedupeKey: "k", State: "pending", Epoch: 1, TodoID: "todo_old",
			Card: json.RawMessage(`{}`), CreatedAt: now, UpdatedAt: now})
	}); err != nil {
		t.Fatal(err)
	}
	ledger.State = ""
	c := Close{By: DoneBySuperseded, Successor: "todo_new", Ledger: &ledger, After: map[string][]string{"todo_dependent": {"todo_new"}},
		Withdraw: func(r *ExternalDecision, at time.Time) bool { r.State, r.ClosedAt = "withdrawn", &at; return true }}
	before := readCloseState(t, d)
	for name, on := range map[string]string{
		"the row":        "UPDATE OF done_at ON todos",
		"the ledger":     "UPDATE ON todo_supervision",
		"its Agents":     "UPDATE ON todo_agents",
		"the brief link": "UPDATE ON task_brief_todos",
		"a dependent":    "UPDATE OF after_ids ON todos",
		"a decision":     "UPDATE ON external_decisions",
	} {
		if _, err := d.pool.Exec(ctx, `CREATE TRIGGER fail_close BEFORE `+on+` BEGIN SELECT RAISE(ABORT, 'synthetic failure'); END`); err != nil {
			t.Fatal(err)
		}
		if _, closed, err := d.CloseTodo(ctx, "todo_old", c, at); err == nil || closed {
			t.Errorf("%s: a failed write closed the to-do (closed %v)", name, closed)
		}
		if after := readCloseState(t, d); !reflect.DeepEqual(after, before) {
			t.Errorf("%s: a failed close left something changed:\n%+v\n%+v", name, before, after)
		}
		if _, err := d.pool.Exec(ctx, `DROP TRIGGER fail_close`); err != nil {
			t.Fatal(err)
		}
	}
	if _, closed, err := d.CloseTodo(ctx, "todo_old", c, at); err != nil || !closed {
		t.Fatalf("close: %v %v", closed, err)
	}
	after := readCloseState(t, d)
	for _, r := range after.Todos {
		if r.ID == "todo_old" && r.DoneBy != DoneBySuperseded || r.ID == "todo_dependent" && !reflect.DeepEqual(r.After, []string{"todo_new"}) {
			t.Errorf("%s = %+v", r.ID, r)
		}
	}
	if after.Ledgers[0].State != "" || after.Agents[0].ReleasedAt == nil || after.Links[0].Continues != "todo_old" || after.Decisions[0].State != "withdrawn" {
		t.Errorf("the close left something behind: %+v", after)
	}
}

// Reopening writes the ledger with the row, or neither.
func TestAReopenIsOneWrite(t *testing.T) {
	d, ctx := open(t), context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := d.CreateTodo(ctx, TodoRow{ID: "t", Title: "Task", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	accepted := TodoSupervisionRow{TodoID: "t", Supervisor: "main", State: "accepted", UpdatedAt: now}
	if _, _, err := d.CloseTodo(ctx, "t", Close{By: DoneByReview, Ledger: &accepted}, now); err != nil {
		t.Fatal(err)
	}
	open, working := false, accepted
	working.State = ""
	edit := TodoEdit{Done: &open, Reopened: &working}
	if _, err := d.pool.Exec(ctx, `CREATE TRIGGER fail_reopen BEFORE UPDATE ON todo_supervision BEGIN SELECT RAISE(ABORT, 'synthetic failure'); END`); err != nil {
		t.Fatal(err)
	}
	before := readCloseState(t, d)
	if _, err := d.EditTodo(ctx, "t", edit, now.Add(time.Minute)); err == nil {
		t.Fatal("the failed write reopened it")
	}
	if after := readCloseState(t, d); !reflect.DeepEqual(after, before) {
		t.Fatalf("a failed reopen left something changed: %+v", after)
	}
	if _, err := d.pool.Exec(ctx, `DROP TRIGGER fail_reopen`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.EditTodo(ctx, "t", edit, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if after := readCloseState(t, d); after.Todos[0].DoneAt != nil || after.Ledgers[0].State != "" {
		t.Fatalf("reopened: %+v", after)
	}
}
