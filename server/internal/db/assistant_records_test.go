package db

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func TestNormalizedAssistantTablesBackfillAndLegacySettings(t *testing.T) {
	ctx := t.Context()
	previous := fstest.MapFS{}
	var migration []byte
	if err := fs.WalkDir(migrations, "migrations/manager", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		body, err := fs.ReadFile(migrations, path)
		if strings.HasSuffix(path, "_normalized_assistant_tables.sql") {
			migration = body
		} else {
			previous[path] = &fstest.MapFile{Data: body}
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "manager.sqlite")
	old, err := openFile(ctx, path, ManagerSet, "rwc")
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if err := old.migrateFrom(ctx, previous); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(ctx, `INSERT INTO todos (id, title) VALUES ('demo-open', 'Demo'), ('demo-closed', 'Demo');
		UPDATE todos SET done_at=persona_now() WHERE id='demo-closed'`); err != nil {
		t.Fatal(err)
	}
	type ledger struct {
		table, key, id       string
		initial, replacement json.RawMessage
		read                 func(*DB) (json.RawMessage, error)
		put                  func(*DB, json.RawMessage) error
	}
	tests := []ledger{
		{"agent_names", "agent.naming.v1", archiveSettingID("demo", "demo-session"),
			json.RawMessage(`{"machine":"demo","session":"demo-session","title":"Demo","manual":true}`),
			json.RawMessage(`{"machine":"demo","session":"demo-session","title":"Example"}`),
			func(d *DB) (json.RawMessage, error) { return d.AgentName(ctx, "demo", "demo-session") },
			func(d *DB, r json.RawMessage) error {
				return d.PutAgentName(ctx, "demo", "demo-session", archiveSettingID("demo", "demo-session"), r)
			}},
		{"todo_acceptance", "assistant.acceptance", "demo-open",
			json.RawMessage(`{"asked_at":"2026-01-01T12:00:00Z","no_card":true}`),
			json.RawMessage(`{"asked_at":"2026-01-01T12:00:00Z","accepted_at":"2026-01-01T13:00:00Z"}`),
			func(d *DB) (json.RawMessage, error) { return d.TodoAcceptance(ctx, "demo-open") },
			func(d *DB, r json.RawMessage) error { return d.PutTodoAcceptance(ctx, "demo-open", r, nil) }},
		{"todo_stages", "assistant.todo_stages", "demo-closed",
			json.RawMessage(`{"stage":"review","pr":"https://example.com/demo/pull/1"}`),
			json.RawMessage(`{"stage":"merge"}`),
			func(d *DB) (json.RawMessage, error) { return d.TodoStage(ctx, "demo-closed") },
			func(d *DB, r json.RawMessage) error { return d.PutTodoStage(ctx, "demo-closed", r) }},
	}
	for _, invalid := range []json.RawMessage{
		json.RawMessage(`null`), json.RawMessage(`""`),
		json.RawMessage(`[{"machine":"demo","session":"demo-session","stage":"review"}]`),
		json.RawMessage(`{"":{"stage":"review"}}`),
	} {
		for _, tc := range tests {
			if err := old.PutSetting(ctx, tc.key, invalid); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := old.Exec(ctx, string(migration)); err != nil {
			t.Fatalf("backfill of %s: %v", invalid, err)
		}
		for _, tc := range tests {
			var count int
			if err := old.QueryRow(ctx, `SELECT count(*) FROM `+tc.table).Scan(&count); err != nil || count != 0 {
				t.Fatalf("%s backfill of %s wrote %d rows: %v", tc.table, invalid, count, err)
			}
		}
	}
	for _, tc := range tests {
		if err := old.PutSetting(ctx, tc.key, map[string]json.RawMessage{tc.id: tc.initial}); err != nil {
			t.Fatal(err)
		}
	}
	d, err := Open(ctx, path, ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	if active, err := d.ActiveTodoAcceptance(ctx); err != nil || len(active) != 1 {
		t.Fatalf("active acceptance after migration: %d, %v", len(active), err)
	}
	if stages, err := d.InventoryTodoStages(ctx); err != nil || len(stages) != 1 || stages["demo-closed"] == nil {
		t.Fatalf("inventory must preserve the closed todo's stage: %d, %v", len(stages), err)
	}
	for _, tc := range tests {
		t.Run(tc.table, func(t *testing.T) {
			var strict bool
			if err := d.QueryRow(ctx, `SELECT strict FROM pragma_table_list WHERE name=$1`, tc.table).Scan(&strict); err != nil || !strict {
				t.Fatalf("strict=%v: %v", strict, err)
			}
			check := func(want json.RawMessage) {
				t.Helper()
				got, err := tc.read(d)
				if err != nil || string(got) != string(want) {
					t.Fatalf("normalized record: %s, want %s: %v", got, want, err)
				}
			}
			check(tc.initial)
			before := storedSettingValue(t, old, tc.key)
			if err := tc.put(d, tc.replacement); err != nil {
				t.Fatal(err)
			}
			check(tc.replacement)
			if storedSettingValue(t, old, tc.key) != before {
				t.Fatalf("update changed legacy setting %s", tc.key)
			}
			// Migration replay preserves newer rows even when the legacy value differs.
			if _, err := d.Exec(ctx, string(migration)); err != nil {
				t.Fatal(err)
			}
			check(tc.replacement)
		})
	}
	if active, err := d.ActiveTodoAcceptance(ctx); err != nil || len(active) != 0 {
		t.Fatalf("settled acceptance is active: %d, %v", len(active), err)
	}
	for _, tc := range tests[1:] {
		before := storedSettingValue(t, old, tc.key)
		if err := tc.put(d, nil); err != nil {
			t.Fatal(err)
		}
		if row, err := tc.read(d); err != nil || row != nil {
			t.Fatalf("normalized deletion from %s: %s, %v", tc.table, row, err)
		}
		if storedSettingValue(t, old, tc.key) != before {
			t.Fatalf("deletion changed legacy setting %s", tc.key)
		}
	}
}

func TestTodoAcceptanceAndOutsideDecisionsAreAtomic(t *testing.T) {
	ctx := t.Context()
	d, err := Open(ctx, filepath.Join(t.TempDir(), "manager.sqlite"), ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Exec(ctx, `CREATE TRIGGER reject_outside_decisions BEFORE INSERT ON settings
		WHEN NEW.key = 'assistant.outside_decisions' BEGIN SELECT RAISE(ABORT, 'demo decision rejected'); END`); err != nil {
		t.Fatal(err)
	}
	const id = "demo-todo"
	acceptance := json.RawMessage(`{"asked_at":"2026-01-01T12:00:00Z"}`)
	outside := json.RawMessage(`{"demo":{}}`)
	if err := d.PutTodoAcceptance(ctx, id, acceptance, outside); err == nil || !strings.Contains(err.Error(), "demo decision rejected") {
		t.Fatalf("outside decision failure: %v", err)
	}
	if row, err := d.TodoAcceptance(ctx, id); err != nil || row != nil {
		t.Fatalf("failed outside decision committed acceptance: %s, %v", row, err)
	}
	if _, err := d.Exec(ctx, `DROP TRIGGER reject_outside_decisions`); err != nil {
		t.Fatal(err)
	}
	if err := d.PutTodoAcceptance(ctx, id, acceptance, outside); err != nil {
		t.Fatal(err)
	}
	if row, err := d.TodoAcceptance(ctx, id); err != nil || string(row) != string(acceptance) {
		t.Fatalf("acceptance: %s, %v", row, err)
	}
	if got := storedSettingValue(t, d, "assistant.outside_decisions"); got != string(outside) {
		t.Fatalf("outside decision: %s", got)
	}
}

func TestLegacyScheduleAndWorkspaceSettingsStillSave(t *testing.T) {
	ctx := t.Context()
	schedules := make([]string, 96)
	workspaces := make(map[string]string, 1500)
	for i := range schedules {
		schedules[i] = strings.Repeat("demo", 512)
	}
	for i := range 1500 {
		workspaces[fmt.Sprintf("demo-%d", i)] = strings.Repeat("demo", 32)
	}
	d := open(t)
	if err := d.PutSettings(ctx, map[string]any{"assistant.tasks": schedules}); err != nil {
		t.Fatal(err)
	}
	if err := d.PutSetting(ctx, "assistant.task_workspaces", workspaces); err != nil {
		t.Fatal(err)
	}
	var gotSchedules []string
	if _, err := d.Setting(ctx, "assistant.tasks", &gotSchedules); err != nil || len(gotSchedules) != len(schedules) {
		t.Fatalf("saved %d schedules: %v", len(gotSchedules), err)
	}
	var gotWorkspaces map[string]string
	if _, err := d.Setting(ctx, "assistant.task_workspaces", &gotWorkspaces); err != nil || len(gotWorkspaces) != len(workspaces) {
		t.Fatalf("saved %d workspaces: %v", len(gotWorkspaces), err)
	}
}
