package db

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
)

func TestStatementCacheReentryEvictionAndDDLInvalidation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d, err := OpenStandalone(ctx, dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	if _, err := d.Exec(ctx, `CREATE TABLE items (id INTEGER PRIMARY KEY, val TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	for i := range 5 {
		if _, err := d.Exec(ctx, `INSERT INTO items (id, val) VALUES ($1, $2)`, i, fmt.Sprintf("v-%d", i)); err != nil {
			t.Fatal(err)
		}
	}

	// Re-entering the exact same SQL query on the same connection while an outer
	// Rows is still open must fall back cleanly instead of clobbering the active cursor.
	const q = `SELECT id, val FROM items WHERE id >= $1 ORDER BY id`
	if err := d.ReadTransaction(ctx, func(tx *Tx) error {
		outer, err := tx.Query(ctx, q, 0)
		if err != nil {
			return err
		}
		defer outer.Close()
		var seen []int
		for outer.Next() {
			var id int
			var val string
			if err := outer.Scan(&id, &val); err != nil {
				return err
			}
			inner, err := tx.Query(ctx, q, id)
			if err != nil {
				return err
			}
			var count int
			for inner.Next() {
				var iid int
				var ival string
				if err := inner.Scan(&iid, &ival); err != nil {
					inner.Close()
					return err
				}
				count++
			}
			if err := inner.Close(); err != nil {
				return err
			}
			if count != 5-id {
				return fmt.Errorf("nested count for id=%d: got %d, want %d", id, count, 5-id)
			}
			seen = append(seen, id)
		}
		if len(seen) != 5 {
			return fmt.Errorf("outer saw %d rows, want 5", len(seen))
		}
		return outer.Err()
	}); err != nil {
		t.Fatal(err)
	}

	// Fill past maxCachedStmts to exercise bounded LRU eviction on both writer and reader.
	for i := range maxCachedStmts + 32 {
		query := fmt.Sprintf(`SELECT id FROM items WHERE id = $1 AND val <> 'p%d'`, i)
		var id int
		if err := d.QueryRow(ctx, query, 1).Scan(&id); err != nil || id != 1 {
			t.Fatalf("eviction read %d: id=%d err=%v", i, id, err)
		}
		upd := fmt.Sprintf(`UPDATE items SET val = $2 WHERE id = $1 AND val <> 'u%d'`, i)
		if _, err := d.Exec(ctx, upd, 1, fmt.Sprintf("v-%d", i)); err != nil {
			t.Fatalf("eviction write %d: %v", i, err)
		}
	}

	// DDL invalidation: dropping and recreating the table with a different schema
	// must not fail due to stale cached statements.
	if _, err := d.Exec(ctx, `DROP TABLE items`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(ctx, `CREATE TABLE items (id INTEGER PRIMARY KEY, val TEXT NOT NULL, extra INTEGER NOT NULL DEFAULT 7)`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(ctx, `INSERT INTO items (id, val) VALUES ($1, $2)`, 42, "fresh"); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := d.QueryRow(ctx, `SELECT val FROM items WHERE id = $1`, 42).Scan(&got); err != nil || got != "fresh" {
		t.Fatalf("post-DDL query: got=%q err=%v", got, err)
	}
}

func TestSettingsPrefixUsesPrimaryKeyRange(t *testing.T) {
	t.Parallel()
	d, ctx := open(t), t.Context()
	for _, k := range []string{"alpha.1", "alpha.2", "alpha/other", "beta.1", "caf\u00e9.a", "caf\u00e9.b"} {
		if err := d.PutSetting(ctx, k, map[string]string{"k": k}); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		prefix string
		want   int
	}{
		{"alpha.", 2},
		{"beta.", 1},
		{"caf\u00e9.", 2},
		{"missing.", 0},
		{"", 6},
	} {
		got, err := d.SettingsPrefix(ctx, tc.prefix)
		if err != nil || len(got) != tc.want {
			t.Fatalf("SettingsPrefix(%q) = %d keys (%v), want %d", tc.prefix, len(got), err, tc.want)
		}
	}
	upper, ok := prefixUpperBound("alpha.")
	if !ok || upper != "alpha/" {
		t.Fatalf("prefixUpperBound(alpha.) = %q, %v", upper, ok)
	}
	plan := strings.Join(queryPlan(t, d, `SELECT key, value FROM settings WHERE key >= $1 AND key < $2 LIMIT $3`, "alpha.", upper, 100), "\n")
	if !strings.Contains(plan, "SEARCH settings USING INDEX sqlite_autoindex_settings_1") &&
		!strings.Contains(plan, "SEARCH settings USING PRIMARY KEY") {
		t.Fatalf("SettingsPrefix range did not use settings primary key:\n%s", plan)
	}
	if _, ok := prefixUpperBound(""); ok {
		t.Fatal("empty prefix should not return upper bound")
	}
	if _, ok := prefixUpperBound("\xff\xff"); ok {
		t.Fatal("all-0xff prefix should not return upper bound")
	}
	if got, ok := prefixUpperBound("a\xff"); !ok || got != "b" {
		t.Fatalf("prefixUpperBound(a\\xff) = %q, %v; want b, true", got, ok)
	}
}

func TestClockTimeFastPathMatchesStdlib(t *testing.T) {
	t.Parallel()
	samples := []time.Time{
		time.Date(2026, 12, 31, 23, 59, 59, 999999999, time.UTC),
		time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(1970, 1, 1, 0, 0, 0, 123000, time.FixedZone("UTC+8", 8*3600)),
		time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC),
	}
	for _, ts := range samples {
		want := ts.UTC().Format(clockLayout)
		if got := formatClockTime(ts); got != want {
			t.Fatalf("formatClockTime(%v) = %q, want %q", ts, got, want)
		}
		parsed, ok := parseClockTime(want)
		if !ok || !parsed.Equal(ts.UTC()) || parsed.Location() != time.UTC {
			t.Fatalf("parseClockTime(%q) = %v, %v; want %v", want, parsed, ok, ts.UTC())
		}
	}
	for _, bad := range []string{"", "2026-02-30T00:00:00.000000000Z", "2026-13-01T00:00:00.000000000Z", "2026-01-01"} {
		if _, ok := parseClockTime(bad); ok {
			t.Fatalf("parseClockTime(%q) unexpectedly succeeded", bad)
		}
	}
}

func TestMigrationNamesMatchesAppliedLedger(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	for _, set := range []Sets{HubSet, ManagerSet} {
		path := filepath.Join(t.TempDir(), "test.sqlite")
		d, err := Open(ctx, path, set)
		if err != nil {
			t.Fatal(err)
		}
		names, err := MigrationNames(set)
		if err != nil || len(names) == 0 {
			d.Close()
			t.Fatalf("MigrationNames(%d) = %v, %v", set, names, err)
		}
		rows, err := d.Query(ctx, `SELECT version, name FROM schema_migrations ORDER BY part, version`)
		if err != nil {
			d.Close()
			t.Fatal(err)
		}
		recorded, err := CollectRows(rows, func(r CollectableRow) (string, error) {
			var v int64
			var n string
			err := r.Scan(&v, &n)
			return fmt.Sprintf("%d %s", v, n), err
		})
		d.Close()
		if err != nil {
			t.Fatal(err)
		}
		if strings.Join(names, "\n") != strings.Join(recorded, "\n") {
			t.Fatalf("MigrationNames mismatch:\ngot:  %v\nwant: %v", names, recorded)
		}
		// Reopen exercises the read-only fast path in migrateFrom.
		reopened, err := Open(ctx, path, set)
		if err != nil {
			t.Fatalf("reopen failed: %v", err)
		}
		reopened.Close()
	}
}
