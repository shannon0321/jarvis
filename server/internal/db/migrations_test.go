package db

import (
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
)

func TestMigrationSets(t *testing.T) {
	dirs, err := fs.ReadDir(migrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	var parts []string
	for _, dir := range dirs {
		if !dir.IsDir() {
			t.Fatalf("migration %s has no owner", dir.Name())
		}
		parts = append(parts, dir.Name())
	}
	if !slices.Equal(parts, []string{"hub", "manager"}) {
		t.Fatalf("migration sets: %v", parts)
	}
	for _, part := range parts {
		t.Run(part, func(t *testing.T) {
			files, err := fs.ReadDir(migrations, "migrations/"+part)
			if err != nil {
				t.Fatal(err)
			}
			if len(files) == 0 || files[0].Name() != "0001_baseline.sql" {
				t.Fatal("SQLite v1 baseline is missing")
			}
			var previous int64
			for _, file := range files {
				v, err := migrationVersion(file.Name())
				if err != nil || v <= previous {
					t.Fatalf("invalid migration %s after %d: %v", file.Name(), previous, err)
				}
				previous = v
			}
		})
	}
}

func TestMigrateFreshSets(t *testing.T) {
	for _, part := range []struct {
		name    string
		sets    Sets
		want    string
		exclude string
	}{
		{"hub", HubSet, "device_tokens", "todos"},
		{"manager", ManagerSet, "todos", "device_tokens"},
	} {
		t.Run(part.name, func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), part.name+".sqlite")
			for range 2 {
				store, err := Open(ctx, path, part.sets)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(store.Close)
				table := func(name string) bool {
					t.Helper()
					var exists bool
					if err := store.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM sqlite_schema WHERE type='table' AND name=$1)`, name).Scan(&exists); err != nil {
						t.Fatal(err)
					}
					return exists
				}
				if !table(part.want) || table(part.exclude) || !table("sent_messages") {
					t.Fatal("database does not contain exactly its owner's schema")
				}
				if table("session_archives") != (part.sets == ManagerSet) {
					t.Fatal("session_archives does not belong exclusively to the Manager")
				}
				var applied, name string
				if err := store.QueryRow(ctx, `SELECT part, name FROM schema_migrations WHERE version=1`).Scan(&applied, &name); err != nil || applied != part.name || name != "0001_baseline.sql" {
					t.Fatalf("baseline ledger: %q %q: %v", applied, name, err)
				}
				store.Close()
			}
		})
	}
}

func TestSQLiteBuildSupportsRequiredFeatures(t *testing.T) {
	ctx := t.Context()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "manager.sqlite"), ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.Exec(ctx, `CREATE VIRTUAL TABLE search_probe USING fts5(body);
		INSERT INTO search_probe (body) VALUES ('embedded SQLite')`); err != nil {
		t.Fatal(err)
	}
	var match bool
	var kind string
	if err := store.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM search_probe WHERE search_probe MATCH 'embedded'),
		json_type(jsonb('{"ok":true}'),'$.ok')`).Scan(&match, &kind); err != nil || !match || kind != "true" {
		t.Fatalf("FTS5=%t JSONB=%q: %v", match, kind, err)
	}
}

func TestBaselineRetainsJSONShapeConstraints(t *testing.T) {
	ctx := t.Context()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "manager.sqlite"), ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const insert = `INSERT INTO assistant_views(id,conversation,machine_id,view,created_at,updated_at)
		VALUES('view','conversation','machine',$1,persona_now(),persona_now())`
	for _, invalid := range []string{`unparseable`, `"text"`, `[]`, `null`} {
		if _, err := store.Exec(ctx, insert, invalid); err == nil {
			t.Fatalf("assistant_views accepted %q", invalid)
		}
	}
	if _, err := store.Exec(ctx, insert, `{"title":"Example"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Exec(ctx, `UPDATE assistant_views SET view='{"title":"Updated"}' WHERE id='view'`); err != nil {
		t.Fatal(err)
	}
	var version, revision int
	err = store.QueryRow(ctx, `SELECT version,row_revision FROM assistant_views WHERE id='view'`).Scan(&version, &revision)
	if err != nil || version != 1 || revision != 2 {
		t.Fatalf("version=%d revision=%d: %v", version, revision, err)
	}
}

// A test database starts as a copy of a set migrated once per process. The copy carries the schema and
// ledger of a file migrated on its own, each copy is private, and a copy reopens with its data.
func TestTemplateCopyMatchesAFreshMigration(t *testing.T) {
	if templateEnv != dbtest.TemplateEnv {
		t.Fatalf("db reads %s while dbtest sets %s", templateEnv, dbtest.TemplateEnv)
	}
	t.Setenv(templateEnv, "1")
	ctx := t.Context()
	lines := func(d *DB, query string) []string {
		t.Helper()
		rows, err := d.Query(ctx, query)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var a, b, c, e string
			if err := rows.Scan(&a, &b, &c, &e); err != nil {
				t.Fatal(err)
			}
			out = append(out, strings.Join([]string{a, b, c, e}, "|"))
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	const schema = `SELECT type, name, tbl_name, COALESCE(sql, '') FROM sqlite_schema WHERE name <> 'probe' ORDER BY type, name`
	const ledger = `SELECT part, version, name, applied_at FROM schema_migrations ORDER BY part, version`
	for _, sets := range []Sets{HubSet, ManagerSet, AllSets} {
		direct, err := openFile(ctx, filepath.Join(t.TempDir(), "direct.sqlite"), sets, "rwc")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(direct.Close)
		if err := direct.migrateFrom(ctx, migrations); err != nil {
			t.Fatal(err)
		}
		path := dbtest.Path(t)
		first, err := Open(ctx, path, sets)
		if err != nil {
			t.Fatal(err)
		}
		second, err := Open(ctx, dbtest.Path(t), sets)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(second.Close)
		if !slices.Equal(lines(first, schema), lines(direct, schema)) {
			t.Fatalf("sets %d: the template schema differs from a direct migration", sets)
		}
		if got := lines(first, ledger); len(got) == 0 || !slices.Equal(got, lines(second, ledger)) {
			t.Fatalf("sets %d: two copies do not share the template ledger: %v", sets, got)
		}
		if _, err := first.Exec(ctx, `CREATE TABLE probe (x INTEGER)`); err != nil {
			t.Fatal(err)
		}
		first.Close()
		reopened, err := Open(ctx, path, sets)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(reopened.Close)
		var mine, theirs bool
		const probe = `SELECT EXISTS (SELECT 1 FROM sqlite_schema WHERE name = 'probe')`
		if err := reopened.QueryRow(ctx, probe).Scan(&mine); err != nil || !mine {
			t.Fatalf("sets %d: reopened copy lost its table: %v", sets, err)
		}
		if err := second.QueryRow(ctx, probe).Scan(&theirs); err != nil || theirs {
			t.Fatalf("sets %d: copies share a file: %v", sets, err)
		}
	}
}
