package managerstore

import (
	"context"
	"github.com/shannon0321/jarvis/server/internal/db"
	"reflect"
	"testing"
)

type countInventory struct {
	conversationQuerier
	count      int
	afterRoots func()
}

func (c *countInventory) Query(ctx context.Context, q string, args ...any) (db.Rows, error) {
	c.count++
	if c.count == 2 && c.afterRoots != nil {
		c.afterRoots()
	}
	return c.conversationQuerier.Query(ctx, q, args...)
}
func (c *countInventory) QueryRow(ctx context.Context, q string, args ...any) db.Row {
	c.count++
	return c.conversationQuerier.QueryRow(ctx, q, args...)
}

func inventoryFixture(t testing.TB, d *Store, n int) {
	t.Helper()
	ctx := t.Context()
	if _, err := d.Exec(ctx, `WITH RECURSIVE seq(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM seq WHERE i<$1)
 INSERT INTO logical_conversations(machine_id,session_id,history) SELECT 'a',printf('s%04d',i),'history' FROM seq`, n); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(ctx, `INSERT INTO conversation_segments(id,logical_machine,logical_session,ordinal,machine_id,session_id,engine,source_history,seq_offset,state)
 SELECT session_id,machine_id,session_id,1,'b','alias-'||session_id,'sample','source',0,'active' FROM logical_conversations WHERE machine_id='a'`); err != nil {
		t.Fatal(err)
	}
}

func TestLogicalInventoryUsesThreeQueriesFor512Roots(t *testing.T) {
	d, _ := historyDB(t)
	inventoryFixture(t, d, 512)
	ctx := t.Context()
	err := d.ReadTransaction(ctx, func(tx *db.Tx) error {
		q := &countInventory{conversationQuerier: tx}
		rows, err := logicalInventory(ctx, q)
		if err != nil {
			return err
		}
		if q.count != 3 || len(rows) != 512 || rows[511].Segments[0].SessionID != "alias-s0512" {
			t.Fatalf("%d queries, %d roots", q.count, len(rows))
		}
		t.Logf("%d roots: %d -> %d queries", len(rows), 1+3*len(rows), q.count)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestLogicalInventoryKeepsOneSnapshotThroughActivation(t *testing.T) {
	ctx := t.Context()
	d, _ := historyDB(t)
	op := prepareLogicalSwitch(t, d)
	before, err := d.LogicalConversation(ctx, "root-machine", "root-chat")
	if err != nil {
		t.Fatal(err)
	}
	var transition error
	err = d.ReadTransaction(ctx, func(tx *db.Tx) error {
		q := &countInventory{conversationQuerier: tx, afterRoots: func() {
			transition = d.ActivateConversationSegment(ctx, "root-machine", "root-chat", op.OperationID, 1)
		}}
		rows, err := logicalInventory(ctx, q)
		if err != nil {
			return err
		}
		if len(rows) != 1 || !reflect.DeepEqual(&rows[0], before) {
			t.Errorf("mixed snapshot %+v", rows)
		}
		return nil
	})
	if err != nil || transition != nil {
		t.Fatal(err, transition)
	}
	rows, err := d.LogicalConversations(ctx)
	if err != nil || len(rows) != 1 || rows[0].Epoch != 2 || rows[0].Switch.Phase != "active" {
		t.Fatalf("activation %+v %v", rows, err)
	}
	if _, err := d.Exec(ctx, `UPDATE logical_conversations SET deleted_at='gone'`); err != nil {
		t.Fatal(err)
	}
	if rows, err := d.LogicalConversations(ctx); err != nil || len(rows) != 0 {
		t.Fatalf("deleted roots %+v %v", rows, err)
	}
}

func BenchmarkLogicalInventory(b *testing.B) {
	d, _ := historyDB(b)
	inventoryFixture(b, d, 512)
	for b.Loop() {
		rows, err := d.LogicalConversations(b.Context())
		if err != nil || len(rows) != 512 {
			b.Fatal(err)
		}
	}
}
