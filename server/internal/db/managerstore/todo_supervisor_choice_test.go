package managerstore

import (
	"github.com/shannon0321/jarvis/server/internal/db"
	"testing"
	"time"
)

// The migration keeps the supervisor Agents at work and those asked for, on the to-do they belong to, and nothing else.
func TestTheSupervisorChoiceStartsFromTheSupervisorsAtWork(t *testing.T) {
	d, ctx := open(t), t.Context()
	at := time.Now().UTC().Truncate(time.Second)
	for _, r := range []TodoRow{{ID: "seated"}, {ID: "seated_part", PartOf: "seated"}, {ID: "left"}, {ID: "closed", DoneAt: &at},
		{ID: "asked"}, {ID: "request"}, {ID: "asked_part", PartOf: "request"}, {ID: "taken_back"}, {ID: "plain"}} {
		r.Title, r.CreatedAt, r.UpdatedAt = r.ID, at, at
		if err := d.CreateTodo(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	for _, todo := range []string{"seated", "left", "closed"} {
		if _, err := d.LinkTodoAgentOfDoneTask(ctx, todo, "box", "lead-"+todo, "", "", "claude", "", "leader", "", at); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.ReleaseTodoAgent(ctx, "left", "box", "lead-left", at); err != nil {
		t.Fatal(err)
	}
	for todo, source := range map[string]string{"asked": "", "asked_part": "", "taken_back": "explicit"} {
		if err := d.PutTodoSupervision(ctx, TodoSupervisionRow{TodoID: todo, Supervisor: "main", SupervisorSource: source, AutoSupervisor: true, UpdatedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{`ALTER TABLE todos DROP COLUMN supervisor_choice`, `DELETE FROM schema_migrations WHERE name LIKE '%todo_supervisor_choice.sql'`} {
		if _, err := d.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.MigrateFrom(ctx, db.Migrations()); err != nil {
		t.Fatal(err)
	}
	rows, err := d.ListTodos(ctx)
	if err != nil || len(rows) != 9 {
		t.Fatalf("%d rows, %v", len(rows), err)
	}
	want := map[string]string{"seated": "agent", "asked": "agent", "request": "agent"}
	for _, r := range rows {
		if r.SupervisorChoice != want[r.ID] {
			t.Errorf("%s: choice %q, want %q", r.ID, r.SupervisorChoice, want[r.ID])
		}
	}
}

// A choice is stored with the to-do, changed and cleared by an edit, and outlives the writes of a build that does not
// know the column.
func TestASupervisorChoiceOutlivesTheWritesOfAnOlderBuild(t *testing.T) {
	d, ctx := open(t), t.Context()
	at := time.Now().UTC().Truncate(time.Second)
	if err := d.CreateTodo(ctx, TodoRow{ID: "request", Title: "Release", CreatedAt: at, UpdatedAt: at, SupervisorChoice: "agent"}); err != nil {
		t.Fatal(err)
	}
	// What the build before this one writes: its columns by name, never this one.
	if _, err := d.Exec(ctx, `UPDATE todos SET title = 'Release 2', notes = '', part_of = '', updated_at = $2 WHERE id = $1`, "request", at); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(ctx, `INSERT INTO todos (id, title, created_at, updated_at) VALUES ('old', 'Made by an older build', $1, $1)`, at); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"request": "agent", "old": ""} {
		if row, err := d.GetTodo(ctx, id); err != nil || row.SupervisorChoice != want {
			t.Fatalf("%s: %+v, %v", id, row, err)
		}
	}
	for _, choice := range []string{"main", ""} {
		if row, err := d.EditTodo(ctx, "request", TodoEdit{SupervisorChoice: &choice}, at); err != nil || row.SupervisorChoice != choice || row.Title != "Release 2" {
			t.Fatalf("set %q: %+v, %v", choice, row, err)
		}
	}
	if row, err := d.EditTodo(ctx, "request", TodoEdit{Title: new("Release 3")}, at); err != nil || row.SupervisorChoice != "" {
		t.Fatalf("another edit: %+v, %v", row, err)
	}
}
