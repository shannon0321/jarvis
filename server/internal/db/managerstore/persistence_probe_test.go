package managerstore

import (
	"fmt"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestPersistenceReadsUseScopedIndexes(t *testing.T) {
	d := open(t)
	at := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		index string
		query string
		args  []any
	}{
		{
			index: "sent_messages_machine_echo_created",
			query: `SELECT echo FROM sent_messages
				WHERE machine_id=$1 AND echo IS NOT NULL AND created_at>$2 ORDER BY created_at`,
			args: []any{"example-machine", at},
		},
		{
			index: "todo_agents_machine_session_linked",
			query: `SELECT todo_id FROM todo_agents
				WHERE machine_id=$1 AND session_id=$2 AND linked_at<=$3
				  AND (released_at IS NULL OR released_at>$3) AND (dismissed_at IS NULL OR dismissed_at>$3)
				ORDER BY linked_at DESC LIMIT 1`,
			args: []any{"example-machine", "example-session", at},
		},
	}
	for _, tc := range cases {
		t.Run(tc.index, func(t *testing.T) {
			requireIndex(t, d, tc.index, tc.query, tc.args...)
		})
	}
}

func TestRepeatedConversationPageDoesNotRewriteItems(t *testing.T) {
	d, ctx := open(t), t.Context()
	if _, err := d.Exec(ctx, `CREATE TABLE test_item_rewrites (item TEXT);
		CREATE TRIGGER test_record_item_rewrite AFTER UPDATE ON conversation_items
		BEGIN INSERT INTO test_item_rewrites VALUES (new.item_id); END;`); err != nil {
		t.Fatal(err)
	}
	page := ConversationPage{
		MachineID: "example-machine", SessionID: "example-session", History: "example-history",
		Revision: 1, Tail: true, ThroughSeq: 3,
	}
	for i := 1; i <= page.ThroughSeq; i++ {
		page.Items = append(page.Items, proto.Item{
			ID: fmt.Sprintf("example-item-%d", i), Seq: i, Role: "user", Kind: proto.KindText, Text: "Example text",
		})
	}
	if err := d.PutConversationPage(ctx, page); err != nil {
		t.Fatal(err)
	}
	page.ExpectedHistory = page.History
	if err := d.PutConversationPage(ctx, page); err != nil {
		t.Fatal(err)
	}
	var saved, rewritten int
	if err := d.QueryRow(ctx, `SELECT (SELECT count(*) FROM conversation_items),
		(SELECT count(*) FROM test_item_rewrites)`).Scan(&saved, &rewritten); err != nil {
		t.Fatal(err)
	}
	if saved != len(page.Items) || rewritten != 0 {
		t.Fatalf("identical page saved %d items and rewrote %d", saved, rewritten)
	}
}
