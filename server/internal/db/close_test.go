package db

import (
	"errors"
	"testing"
	"time"

	sqlite3 "modernc.org/sqlite/lib"
)

func TestWALReaderDoesNotObserveUncommittedWriter(t *testing.T) {
	d, ctx := open(t), t.Context()
	if _, err := d.Exec(ctx, `CREATE TABLE pool_fixture (value TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	tx, err := d.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `INSERT INTO pool_fixture VALUES ('queued')`); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := d.QueryRow(ctx, `SELECT count(*) FROM pool_fixture`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("read with uncommitted writer: %d %v", count, err)
	}
	if err := d.QueryRow(ctx, `INSERT INTO pool_fixture VALUES ('reader') RETURNING value`).Scan(new(string)); err == nil {
		t.Fatal("read connection accepted a write")
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(ctx, `SELECT count(*) FROM pool_fixture`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("read after commit: %d %v", count, err)
	}
}

func TestCloseContextClosesBothPools(t *testing.T) {
	d := open(t)
	if err := d.CloseContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err := d.QueryRow(ctx, `SELECT 1`).Scan(new(int)); err == nil {
		t.Fatal("reader remains open")
	}
	if _, err := d.Exec(ctx, `SELECT 1`); err == nil {
		t.Fatal("writer remains open")
	}
	if err := d.CloseContext(ctx); err != nil {
		t.Fatal(err)
	}
}

// A close waits for a statement in flight, so the store's directory can go as soon as it returned.
func TestCloseWaitsForTheStatementInFlight(t *testing.T) {
	d, ctx := open(t), t.Context()
	rows, err := d.Query(ctx, `SELECT 1 UNION ALL SELECT 2`)
	if err != nil || !rows.Next() {
		t.Fatalf("no row: %v", err)
	}
	tx, err := d.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan error, 1)
	go func() { closed <- d.CloseContext(ctx) }()
	for step, end := range []func(){func() { rows.Close() }, func() { _ = tx.Rollback(ctx) }} {
		select {
		case <-closed:
			t.Fatalf("closed with a statement in flight (step %d)", step)
		case <-time.After(20 * time.Millisecond):
		}
		end()
	}
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	if open := d.pool.reader.Stats().OpenConnections + d.pool.writer.Stats().OpenConnections; open != 0 {
		t.Fatalf("%d connections open after the close", open)
	}
}

func TestSQLiteClassifiesConstraintViolations(t *testing.T) {
	d, ctx := open(t), t.Context()
	if _, err := d.Exec(ctx, `CREATE TABLE parent (id INTEGER PRIMARY KEY); CREATE TABLE child (parent INTEGER REFERENCES parent(id)); INSERT INTO parent VALUES (1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(ctx, `INSERT INTO parent VALUES (1)`); !IsUniqueViolation(err) {
		t.Fatalf("unique violation classification: %v", err)
	}
	if _, err := d.Exec(ctx, `INSERT INTO child VALUES (2)`); !IsForeignKeyViolation(err) {
		t.Fatalf("foreign key classification: %v", err)
	}
	if err := d.QueryRow(ctx, `SELECT id FROM parent WHERE id=3`).Scan(new(int)); !errors.Is(err, ErrNoRows) {
		t.Fatalf("empty row: %v", err)
	}
}

func IsForeignKeyViolation(err error) bool {
	return sqliteCode(err) == sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY
}
