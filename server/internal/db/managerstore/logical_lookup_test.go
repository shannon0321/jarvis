package managerstore

import (
	"context"
	"github.com/shannon0321/jarvis/server/internal/db"
	"io/fs"
	"reflect"
	"strings"
	"testing"

	"modernc.org/libc"
	sqlite "modernc.org/sqlite/lib"
)

// Exercise the same reader and change only its first query for comparison.
type previousRootLookup struct{ conversationQuerier }

func (p previousRootLookup) QueryRow(ctx context.Context, query string, args ...any) db.Row {
	if query == logicalRootSQL {
		query = `SELECT c.machine_id,c.session_id,c.epoch,c.history,c.projection_version,c.revision,c.deleted_at IS NOT NULL
 FROM logical_conversations c WHERE (c.machine_id=$1 AND c.session_id=$2) OR EXISTS
 (SELECT 1 FROM conversation_segments s WHERE s.logical_machine=c.machine_id AND s.logical_session=c.session_id AND s.machine_id=$1 AND s.session_id=$2)`
	}
	return p.conversationQuerier.QueryRow(ctx, query, args...)
}

func TestLogicalRootLookupPreservesTheEntireConversation(t *testing.T) {
	ctx := t.Context()
	d, _ := historyDB(t)
	prepareLogicalSwitch(t, d)
	check := func(machine, session string) *LogicalConversation {
		t.Helper()
		want, err := readLogicalConversation(ctx, previousRootLookup{d}, machine, session)
		if err != nil {
			t.Fatal(err)
		}
		got, err := d.LogicalConversation(ctx, machine, session)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s/%s got %+v want %+v err %v", machine, session, got, want, err)
		}
		return got
	}
	root := check("root-machine", "root-chat")
	if root == nil || root.Switch == nil || len(root.Segments) != 2 || !reflect.DeepEqual(root, check("target-machine", "target-chat")) || check("missing", "absent") != nil {
		t.Fatal("incorrect identity")
	}
	// The root also names its first segment. Even the raw query must emit a single row.
	rows, err := d.Query(ctx, logicalRootSQL, "root-machine", "root-chat")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if !rows.Next() || rows.Next() || rows.Err() != nil {
		t.Fatalf("duplicate root: %v", rows.Err())
	}
	if _, err := d.Exec(ctx, `UPDATE logical_conversations SET deleted_at='deleted'`); err != nil {
		t.Fatal(err)
	}
	if !check("root-machine", "root-chat").Deleted || !check("target-machine", "target-chat").Deleted {
		t.Fatal("lost deletion")
	}
	// Old inconsistent data can map a direct key to another root through a segment.
	if _, err := d.Exec(ctx, `INSERT INTO logical_conversations(machine_id,session_id,history) VALUES('target-machine','target-chat','direct')`); err != nil {
		t.Fatal(err)
	}
	got, err := d.LogicalConversation(ctx, "target-machine", "target-chat")
	if err != nil || got == nil || got.History != "direct" || got.Deleted {
		t.Fatalf("collision: %+v %v", got, err)
	}
}

// database/sql hides the statement counters. Use the same embedded engine
// directly on a private in-memory connection with the production table DDL.
func TestLogicalRootLookupUsesIndexedProbes(t *testing.T) {
	tls := libc.NewTLS()
	defer tls.Close()
	slot := libc.Xcalloc(tls, 1, 8)
	defer libc.Xfree(tls, slot)
	cstring := func(s string) uintptr {
		p, err := libc.CString(s)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	name := cstring(":memory:")
	defer libc.Xfree(tls, name)
	if rc := sqlite.Xsqlite3_open(tls, name, slot); rc != sqlite.SQLITE_OK {
		t.Fatalf("open: %d", rc)
	}
	conn := libc.AtomicLoadPUintptr(slot)
	defer sqlite.Xsqlite3_close(tls, conn)
	check := func(rc int32) {
		t.Helper()
		if rc != sqlite.SQLITE_OK {
			t.Fatalf("sqlite %d: %s", rc, libc.GoString(sqlite.Xsqlite3_errmsg(tls, conn)))
		}
	}
	baseline, err := fs.ReadFile(db.Migrations(), "migrations/manager/0001_baseline.sql")
	if err != nil {
		t.Fatal(err)
	}
	var setup strings.Builder
	for _, table := range []string{"logical_conversations", "conversation_segments"} {
		start := "CREATE TABLE " + table + " ("
		_, rest, ok := strings.Cut(string(baseline), start)
		if !ok {
			t.Fatal(table)
		}
		ddl, _, _ := strings.Cut(rest, ";")
		setup.WriteString(start + ddl + ";")
	}
	setup.WriteString(`WITH RECURSIVE x(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM x WHERE i<512)
 INSERT INTO logical_conversations(machine_id,session_id,history) SELECT 'a',printf('s%04d',i),'h' FROM x;
 INSERT INTO conversation_segments(id,logical_machine,logical_session,ordinal,machine_id,session_id,engine,source_history,seq_offset,state)
 SELECT session_id,'a',session_id,1,'b','r'||session_id,'c','h',0,'active' FROM logical_conversations;`)
	ddl := cstring(setup.String())
	defer libc.Xfree(tls, ddl)
	check(sqlite.Xsqlite3_exec(tls, conn, ddl, 0, 0, 0))
	for _, prefix := range []string{"EXPLAIN QUERY PLAN ", ""} {
		sql := cstring(prefix + logicalRootSQL)
		defer libc.Xfree(tls, sql)
		check(sqlite.Xsqlite3_prepare_v2(tls, conn, sql, -1, slot, 0))
		stmt := libc.AtomicLoadPUintptr(slot)
		machine, session := cstring("b"), cstring("rs0512")
		defer libc.Xfree(tls, machine)
		defer libc.Xfree(tls, session)
		defer sqlite.Xsqlite3_finalize(tls, stmt)
		check(sqlite.Xsqlite3_bind_text(tls, stmt, 1, machine, -1, 0))
		check(sqlite.Xsqlite3_bind_text(tls, stmt, 2, session, -1, 0))
		count := 0
		for {
			rc := sqlite.Xsqlite3_step(tls, stmt)
			if rc == sqlite.SQLITE_DONE {
				break
			}
			if rc != sqlite.SQLITE_ROW {
				t.Fatalf("step: %d", rc)
			}
			count++
			if prefix != "" {
				detail := libc.GoString(sqlite.Xsqlite3_column_text(tls, stmt, 3))
				t.Log(detail)
				if strings.HasPrefix(detail, "SCAN c ") || detail == "SCAN c" {
					t.Fatal(detail)
				}
			} else if libc.GoString(sqlite.Xsqlite3_column_text(tls, stmt, 1)) != "s0512" {
				t.Fatal("wrong root")
			}
		}
		if prefix == "" {
			steps := sqlite.Xsqlite3_stmt_status(tls, stmt, sqlite.SQLITE_STMTSTATUS_VM_STEP, 0)
			t.Logf("512 roots: %d VM steps", steps)
			if count != 1 || steps <= 0 || steps >= 100 || sqlite.Xsqlite3_stmt_status(tls, stmt, sqlite.SQLITE_STMTSTATUS_FULLSCAN_STEP, 0) != 0 {
				t.Fatalf("rows=%d steps=%d", count, steps)
			}
		}
	}
}
