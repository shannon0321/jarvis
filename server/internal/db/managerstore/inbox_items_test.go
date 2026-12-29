package managerstore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/shannon0321/jarvis/server/internal/db"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// inboxRows is n inbox items about the size of a Feishu chat's (its JSON with the last messages and the triage).
func inboxRows(n int, now time.Time) []InboxRow {
	rows := make([]InboxRow, n)
	for i := range rows {
		id := "feishu:chat-" + strconv.Itoa(i)
		rows[i] = InboxRow{ID: id, Data: []byte(fmt.Sprintf(`{"id":%q,"title":"示例群","last":"%0400d"}`, id, i)), UpdatedAt: now}
	}
	return rows
}

// inboxData is what InboxItems hands over, each row copied (raw is the driver's buffer, valid only during the call).
func inboxData(d *Store, doneSince time.Time) ([][]byte, error) {
	var out [][]byte
	err := d.InboxItems(context.Background(), doneSince, func(raw []byte) error {
		out = append(out, bytes.Clone(raw))
		return nil
	})
	return out, err
}

// InboxItems stops at an error from each and returns it, and gives its connection back to the pool: with one
// connection, the next query still gets it.
func TestInboxItemsStopsOnError(t *testing.T) {
	d := open(t)
	d.SetMaxOpenReadConns(1)
	if err := d.PutInboxItems(t.Context(), inboxRows(3, time.Now())); err != nil {
		t.Fatal(err)
	}
	stop := errors.New("stop")
	calls := 0
	err := d.InboxItems(t.Context(), time.Now().Add(-time.Hour), func([]byte) error { calls++; return stop })
	if !errors.Is(err, stop) || calls != 1 || d.ReadPoolInUse() != 0 {
		t.Fatalf("closed stream: %v, calls=%d, pool=%+v", err, calls, d.ReaderStats())
	}
}

// InboxItems hands each row over from the driver's buffer, copying none: streams each row with a bounded allocation budget.
func TestInboxItemsAllocationBudget(t *testing.T) {
	d, ctx := open(t), context.Background()
	now := time.Now()
	if err := d.PutInboxItems(ctx, inboxRows(200, now)); err != nil {
		t.Fatal(err)
	}
	var rows int
	read := func() {
		rows = 0
		if err := d.InboxItems(ctx, now.Add(-time.Hour), func([]byte) error { rows++; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	read() // the statement is prepared and cached on the first read
	if n := testing.AllocsPerRun(20, read); n > 850 || rows != 200 {
		t.Fatalf("a read of %d rows allocates %v times, want at most 850", rows, n)
	}
}

// PutInboxItems stores new items and updates those it has, as PutInboxItem does, and stores none when one fails.
func TestPutInboxItems(t *testing.T) {
	d, ctx := open(t), context.Background()
	now := time.Now()
	if err := d.PutInboxItem(ctx, "feishu:chat-1", []byte(`{"id":"feishu:chat-1"}`), now, nil); err != nil {
		t.Fatal(err)
	}
	rows := inboxRows(3, now)
	rows[1].Data, rows[1].DoneAt = []byte(`{"id":"feishu:chat-1","count":2}`), &now
	if err := d.PutInboxItems(ctx, rows); err != nil {
		t.Fatal(err)
	}
	got, err := inboxData(d, now.Add(-time.Hour))
	if err != nil || len(got) != 3 {
		t.Fatalf("rows = %d, %v", len(got), err)
	}
	var done int
	if err := d.QueryRow(ctx, `SELECT count(*) FROM inbox_items WHERE done_at IS NOT NULL AND data->>'count' = 2`).Scan(&done); err != nil || done != 1 {
		t.Fatalf("updated row: %d, %v", done, err)
	}
	bad := inboxRows(2, now)
	bad[0].ID, bad[1].ID, bad[1].Data = "x:1", "x:2", []byte(`not json`)
	if err := d.PutInboxItems(ctx, bad); err == nil {
		t.Fatal("a row that is not JSON was stored")
	}
	if got, _ := inboxData(d, now.Add(-time.Hour)); len(got) != 3 {
		t.Fatalf("rows after a failed batch = %d, want the batch stored whole or not at all", len(got))
	}
	if err := d.PutInboxItems(ctx, nil); err != nil {
		t.Fatal(err)
	}
}

// An item with \u0000 in a string (json.Marshal writes a NUL so) is refused, as jsonb refused it, and nothing is
// stored. json alone would take it; computing source parses the whole document and refuses it (0471). Stored, such a
// row would make the done page's data->'connector' fail for as long as it is kept.
func TestInboxItemWithNULRefused(t *testing.T) {
	d, ctx := open(t), context.Background()
	for name, data := range map[string]string{
		"a string before source":       `{"id":"nul","title":"a\u0000b","source":"mail"}`,
		"a nested string after source": `{"id":"nul","source":"mail","chain":[{"text":"a\u0000b"}]}`,
		"a key":                        `{"id":"nul","source":"mail","a\u0000b":1}`,
	} {
		err := d.PutInboxItem(ctx, "nul", []byte(data), time.Now(), nil)
		if err == nil || !strings.Contains(err.Error(), "NUL") {
			t.Fatalf("%s: %v, want NUL rejection", name, err)
		}
	}
	var n int
	if err := d.QueryRow(ctx, `SELECT count(*) FROM inbox_items`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d rows stored (%v), want none", n, err)
	}
}

// Done items stay stored past the days the manager loads them (history), until they are purged; open ones never are.
func TestInboxHistoryKeptThenPurged(t *testing.T) {
	d, ctx := open(t), context.Background()
	now := time.Now()
	day := 24 * time.Hour
	for id, done := range map[string]time.Duration{"d1": day, "d10": 10 * day, "d89": 89 * day, "d91": 91 * day} {
		at := now.Add(-done)
		if err := d.PutInboxItem(ctx, id, []byte(`{"id":"`+id+`"}`), at, &at); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.PutInboxItem(ctx, "open", []byte(`{"id":"open"}`), now.Add(-200*day), nil); err != nil {
		t.Fatal(err)
	}
	// The open ones and those done since, in no particular order.
	rows, err := inboxData(d, now.Add(-8*day))
	slices.SortFunc(rows, bytes.Compare)
	if err != nil || len(rows) != 2 || string(rows[0]) != `{"id":"d1"}` || string(rows[1]) != `{"id":"open"}` {
		t.Fatalf("loaded %q (%v), want the open one and the one done a day ago", rows, err)
	}
	count := func() (n int) {
		if err := d.QueryRow(ctx, `SELECT count(*) FROM inbox_items`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(); n != 5 {
		t.Fatalf("%d rows stored after the load, want all 5: loading deletes nothing", n)
	}
	// One not loaded is still read by its id (a detail, a reopen); an open one or none is not. The bytes come back as
	// written (json, 0471).
	if got, err := d.DoneInboxItemsByID(ctx, []string{"d10", "open", "none"}); err != nil || len(got) != 1 || string(got[0]) != `{"id":"d10"}` {
		t.Fatalf("done items by id: %q %v", got, err)
	}
	if n, err := d.PurgeInboxItems(ctx, now.Add(-90*day)); err != nil || n != 1 {
		t.Fatalf("purged %d (%v), want the one done 91 days ago", n, err)
	}
	var ids []string
	r, _ := d.Query(ctx, `SELECT id FROM inbox_items ORDER BY id`)
	ids, err = db.CollectRows(r, db.RowTo[string])
	if err != nil || strings.Join(ids, ",") != "d1,d10,d89,open" {
		t.Fatalf("left after the purge: %v %v", ids, err)
	}
}

// The history's pages read inbox_items_open, (done_at, id) since 0471, from the cursor down in the pages' order, with no
// sort; deleting a source's rows reads inbox_items_source, not every document. No index reads data or updated_at,
// which every upsert changes, so an upsert of an open item can be HOT.
func TestDoneInboxItemsIndexed(t *testing.T) {
	d := open(t)
	requireIndex(t, d, "inbox_items_open", doneInboxItemsSQL, false, 50)
	requireIndex(t, d, "inbox_items_open", doneInboxItemsBeforeSQL, false, 50, time.Now(), "x")
	requireIndex(t, d, "inbox_items_source", deleteInboxSourceSQL, []string{"x"}, "example")
}

// by the query of a build from before it (going back a version) and by today's.

// GetInboxHTTPIngest returns the persisted ingest record for (source, external_id), if any.
func (d *Store) GetInboxHTTPIngest(ctx context.Context, source, externalID string) (*InboxHTTPIngest, error) {
	rec, found, err := scanInboxHTTPIngest(d.QueryRow(ctx, selectInboxHTTPIngestSQL, source, externalID))
	if err != nil || !found {
		return nil, err
	}
	return &rec, nil
}
