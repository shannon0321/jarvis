package db

import (
	"testing"
)

func TestWorkspaceNamingReopenKeepsDurablePlans(t *testing.T) {
	ctx := t.Context()
	url := freshDatabase(t)
	d, err := Open(ctx, url, ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for _, q := range []string{
		`INSERT INTO todos(id,title) VALUES('naming-upgrade','Original task')`,
		`INSERT INTO todo_workspace_rules(todo_id,revision,rules) VALUES('naming-upgrade',7,'{"branch_template":"custom/{task-id}"}')`,
		`INSERT INTO workspace_naming_plans(operation_id,todo_id,plan) VALUES('saved-operation','naming-upgrade','{"source":{"title":"Original task","ref":{"kind":"ref","value":"refs/pull/7/head"}},"digest":"saved"}')`,
	} {
		if _, err := d.pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	const saved = `SELECT json_object('revision',r.revision,'rules',json(r.rules),'operation',p.operation_id,'plan',json(p.plan))
				FROM todo_workspace_rules r JOIN workspace_naming_plans p USING(todo_id) WHERE r.todo_id='naming-upgrade'`
	var before string
	if err := d.pool.QueryRow(ctx, saved).Scan(&before); err != nil {
		t.Fatal(err)
	}
	d.Close()
	d, err = Open(ctx, url, ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var after string
	if err := d.pool.QueryRow(ctx, saved).Scan(&after); err != nil || after != before {
		t.Fatalf("saved naming state changed: %s, want %s: %v", after, before, err)
	}
}
