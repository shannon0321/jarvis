package db

import (
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func TestTimestampedMigrationsRunOnceAfterBaseline(t *testing.T) {
	ctx := t.Context()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "hub.sqlite"), HubSet)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	plan := fstest.MapFS{
		"migrations/hub/0001_baseline.sql":               {Data: []byte("SELECT * FROM must_not_run")},
		"migrations/hub/20991231234501_create_probe.sql": {Data: []byte("CREATE TABLE migration_probe(value TEXT)")},
		"migrations/hub/20991231234502_insert_probe.sql": {Data: []byte("INSERT INTO migration_probe VALUES ('once')")},
	}
	for range 2 {
		if err := store.migrateFrom(ctx, plan); err != nil {
			t.Fatal(err)
		}
	}
	var rows, versions int
	if err := store.QueryRow(ctx, `SELECT (SELECT count(*) FROM migration_probe),
		(SELECT count(*) FROM schema_migrations WHERE name LIKE '%_probe.sql')`).Scan(&rows, &versions); err != nil || rows != 1 || versions != 2 {
		t.Fatalf("probe rows=%d versions=%d: %v", rows, versions, err)
	}
}

func TestBadMigrationLeavesNeitherDDLNorVersion(t *testing.T) {
	ctx := t.Context()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "hub.sqlite"), HubSet)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	plan := fstest.MapFS{
		"migrations/hub/20991231234501_create_probe.sql": {Data: []byte("CREATE TABLE migration_probe(value TEXT)")},
		"migrations/hub/20991231234502_bad_probe.sql":    {Data: []byte("INSERT INTO missing_table VALUES ('error')")},
	}
	if err := store.migrateFrom(ctx, plan); err == nil || !strings.Contains(err.Error(), "bad_probe.sql") {
		t.Fatalf("bad migration: %v", err)
	}
	var exists bool
	if err := store.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='migration_probe')
		OR EXISTS(SELECT 1 FROM schema_migrations WHERE name LIKE '%_probe.sql')`).Scan(&exists); err != nil || exists {
		t.Fatalf("failed migration changed DDL or ledger: %v: %v", exists, err)
	}
	plan["migrations/hub/20991231234501_duplicate_probe.sql"] = &fstest.MapFile{}
	if err := store.migrateFrom(ctx, plan); err == nil || !strings.Contains(err.Error(), "duplicates version") {
		t.Fatalf("duplicate migration version: %v", err)
	}
}

func TestMigrationVersionAcceptsBaselineAndUTCTimestamps(t *testing.T) {
	for _, test := range []struct {
		name string
		want int64
	}{
		{"0001_baseline.sql", 1},
		{"20991231234502_create_probe.sql", 20991231234502},
		{"0002_create_probe.sql", 0},
		{"20990231234502_create_probe.sql", 0},
		{"20991231234502_create_probe.txt", 0},
	} {
		v, err := migrationVersion(test.name)
		if v != test.want || (err == nil) != (test.want != 0) {
			t.Errorf("migrationVersion(%q) = %d, %v", test.name, v, err)
		}
	}
}

func TestRoomDraftMigrationPreservesPrivateLinesAndQuestions(t *testing.T) {
	ctx := t.Context()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "manager.sqlite"), ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, stmt := range []string{
		`INSERT INTO rooms (id,host) VALUES ('room_a','me')`,
		`INSERT INTO room_lines(id, room_id, kind, side_id, by_assistant, body, held, at) VALUES
		('draft', 'room_a', 'said', 'me', 1, '{}', 'owner', persona_now()),
		('private', 'room_a', 'said', 'me', 0, '{}', 'private', persona_now())`,
		`INSERT INTO external_decisions (id,source,dedupe_key,state_hash,state,dispatch_status) VALUES
		('a','persona.internal','room/room_a/draft','v','pending',''),
		('b','persona.internal','room/room_a/older','v','completed','pending'),
		('c','persona.internal','main/room_a/ask','v','pending','')`,
	} {
		if _, err := store.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	sql, err := migrations.ReadFile("migrations/manager/20261229150924_retire_room_drafts.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.migrateFrom(ctx, fstest.MapFS{"migrations/manager/20991231234501_replay.sql": {Data: sql}}); err != nil {
		t.Fatal(err)
	}
	var ok bool
	err = store.QueryRow(ctx, `SELECT
		(SELECT held FROM room_lines WHERE id='draft')='taken' AND
		(SELECT held FROM room_lines WHERE id='private')='private' AND
		(SELECT state FROM external_decisions WHERE id='a')='withdrawn' AND
		(SELECT dispatch_status FROM external_decisions WHERE id='b')='skipped' AND
		(SELECT state FROM external_decisions WHERE id='c')='pending'`).Scan(&ok)
	if err != nil || !ok {
		t.Fatalf("draft migration: %v %v", ok, err)
	}
}
