package db

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
)

// TestMain runs the tests on a database of their own (dbtest, #583): other runs on the same machine do not touch it.
func TestMain(m *testing.M) { os.Exit(dbtest.Main(m)) }

func open(t testing.TB) *DB {
	t.Helper()
	d, err := Open(t.Context(), dbtest.Path(t), AllSets)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	return d
}

func migratedDatabase(t testing.TB, sets Sets) string {
	t.Helper()
	path := dbtest.Path(t)
	d, err := Open(t.Context(), path, sets)
	if err != nil {
		t.Fatal(err)
	}
	d.Close()
	return path
}

func queryPlan(t testing.TB, d *DB, q string, args ...any) []string {
	t.Helper()
	rows, err := d.Query(t.Context(), "EXPLAIN QUERY PLAN "+q, args...)
	if err != nil {
		t.Fatal(err)
	}
	lines, err := CollectRows(rows, func(r Row) (string, error) {
		var id, parent, unused int
		var detail string
		err := r.Scan(&id, &parent, &unused, &detail)
		return detail, err
	})
	if err != nil {
		t.Fatal(err)
	}
	return lines
}

func requireIndex(t testing.TB, d *DB, index, q string, args ...any) {
	t.Helper()
	plan := strings.Join(queryPlan(t, d, q, args...), "\n")
	if !strings.Contains(plan, index) {
		t.Fatalf("index %s missing in plan:\n%s", index, plan)
	}
}

func TestMigrateIsIdempotent(t *testing.T) {
	d := open(t)
	if err := d.migrateFrom(context.Background(), migrations); err != nil {
		t.Fatal(err)
	}
}

func TestSettings(t *testing.T) {
	d, ctx := open(t), context.Background()
	var v struct{ Launcher string }
	if ok, err := d.Setting(ctx, "assistant", &v); ok || err != nil {
		t.Fatalf("unset setting: %v %v", ok, err)
	}
	_ = d.PutSetting(ctx, "assistant", map[string]string{"Launcher": "cc_max"})
	if ok, err := d.Setting(ctx, "assistant", &v); !ok || err != nil || v.Launcher != "cc_max" {
		t.Fatalf("setting = %+v %v %v", v, ok, err)
	}
}

func freshDatabase(t testing.TB) string { return dbtest.Path(t) }

// Keep every reader occupied on a WAL snapshot. A serialized write must
// finish before those readers release, even with more pages queued.
func TestBoundedReadersKeepTheirSnapshotsAcrossWrites(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	d, err := OpenStandalone(ctx, dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Exec(ctx, "CREATE TABLE pages (n INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(ctx, "WITH RECURSIVE seq(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n<64) INSERT INTO pages SELECT n FROM seq"); err != nil {
		t.Fatal(err)
	}
	ready, release := make(chan error, 4), make(chan struct{})
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			announced := false
			err := d.ReadTransaction(ctx, func(tx *Tx) error {
				var count int
				if err := tx.QueryRow(ctx, "SELECT count(*) FROM pages").Scan(&count); err != nil {
					return err
				}
				announced = true
				ready <- nil
				select {
				case <-release:
				case <-ctx.Done():
					return ctx.Err()
				}
				// Nested queries must stay on this transaction's existing connection.
				var latest int
				if err := tx.QueryRow(ctx, "SELECT max(n) FROM pages").Scan(&latest); err != nil {
					return err
				}
				if count != 64 || latest != 64 {
					return fmt.Errorf("changed snapshot: %d %d", count, latest)
				}
				return nil
			})
			if !announced {
				ready <- err
			}
			if err != nil {
				t.Error(err)
			}
		})
	}
	for range 4 {
		if err := <-ready; err != nil {
			close(release)
			wg.Wait()
			t.Fatal(err)
		}
	}
	for i := range 32 {
		wg.Go(func() {
			rows, err := d.Query(ctx, "SELECT n FROM pages ORDER BY n LIMIT 2 OFFSET $1", 2*i)
			if err != nil {
				t.Error(err)
				return
			}
			defer rows.Close()
			count := 0
			for rows.Next() {
				var n int
				count++
				if err := rows.Scan(&n); err != nil || n != 2*i+count {
					t.Errorf("page %d: %d %v", i, n, err)
				}
			}
			if count != 2 || rows.Err() != nil {
				t.Errorf("page %d: %d rows, %v", i, count, rows.Err())
			}
		})
	}
	err = d.Transaction(ctx, func(tx *Tx) error {
		if _, err := tx.Exec(ctx, "INSERT INTO pages VALUES(65)"); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, "SELECT max(n) FROM pages").Scan(&n); err != nil {
			return err
		}
		if n != 65 {
			return fmt.Errorf("write not visible: %d", n)
		}
		return nil
	})
	close(release)
	wg.Wait()
	if err != nil {
		t.Fatal(err)
	}
	stats := d.pool.reader.Stats()
	if stats.MaxOpenConnections != 4 || d.pool.writer.Stats().MaxOpenConnections != 1 {
		t.Fatal("unexpected connection budget")
	}
	if stats.Idle != stats.MaxOpenConnections || stats.MaxIdleClosed != 0 {
		t.Fatalf("readers after burst: idle=%d, closed=%d", stats.Idle, stats.MaxIdleClosed)
	}
}

// A reader may call a writer, whose nested read still sees the committed
// database. The writer's own queries see its update on the same transaction.
func TestNestedReadAndWriteTransactionsUseIndependentWALSnapshots(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	d, err := OpenStandalone(ctx, dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Exec(ctx, "CREATE TABLE sample (n INTEGER)"); err != nil {
		t.Fatal(err)
	}
	check := func(q queryRower, want int) error {
		var got int
		if err := q.QueryRow(ctx, "SELECT count(*) FROM sample").Scan(&got); err != nil {
			return err
		}
		if got != want {
			return fmt.Errorf("read %d rows, want %d", got, want)
		}
		return nil
	}
	err = d.ReadTransaction(ctx, func(outer *Tx) error {
		if err := check(outer, 0); err != nil {
			return err
		}
		if err := d.Transaction(ctx, func(writer *Tx) error {
			if _, err := writer.Exec(ctx, "INSERT INTO sample VALUES(1)"); err != nil {
				return err
			}
			if err := check(writer, 1); err != nil {
				return err
			}
			return d.ReadTransaction(ctx, func(inner *Tx) error { return check(inner, 0) })
		}); err != nil {
			return err
		}
		return check(outer, 0)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := check(d, 1); err != nil {
		t.Fatal(err)
	}
}
