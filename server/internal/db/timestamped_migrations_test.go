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
