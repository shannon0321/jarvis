package db

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

func delivery(rule, item, state string, at time.Time) InboxDelivery {
	return InboxDelivery{RuleID: rule, ItemID: item, Version: "v1", Source: "example", BatchKey: "conn:example:t",
		Trust: "external_untrusted", State: state, NotBefore: at, CreatedAt: at, UpdatedAt: at}
}

func count(t *testing.T, d *DB, query string) int {
	t.Helper()
	var n int
	if err := d.pool.QueryRow(context.Background(), query).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A row and its ledger rows are stored in one transaction: a ledger row that cannot be stored keeps the item out too,
// for one row as for many, and a version already planned stays as it is.
func TestInboxDeliveriesCommitWithTheirItem(t *testing.T) {
	d, ctx := open(t), context.Background()
	now := time.Now()
	bad := InboxRow{ID: "a", Data: []byte(`{"id":"a"}`), UpdatedAt: now, Deliveries: []InboxDelivery{delivery("r", "a", "lost", now)}}
	if err := d.PutInboxItems(ctx, []InboxRow{bad}); err == nil {
		t.Fatal("a ledger row in no state was stored")
	}
	good := InboxRow{ID: "b", Data: []byte(`{"id":"b"}`), UpdatedAt: now, Deliveries: []InboxDelivery{delivery("r", "b", "pending", now)}}
	if err := d.PutInboxItems(ctx, []InboxRow{good, bad}); err == nil {
		t.Fatal("a batch with a bad ledger row was stored")
	}
	if items, rows := count(t, d, `SELECT count(*) FROM inbox_items`), count(t, d, `SELECT count(*) FROM inbox_deliveries`); items != 0 || rows != 0 {
		t.Fatalf("after failed writes: %d items, %d ledger rows", items, rows)
	}
	if err := d.PutInboxItems(ctx, []InboxRow{good}); err != nil {
		t.Fatal(err)
	}
	good.Deliveries = []InboxDelivery{delivery("r", "b", "failed", now)}
	if err := d.PutInboxItems(ctx, []InboxRow{good}); err != nil {
		t.Fatal(err)
	}
	if rows, err := d.InboxDeliveriesOf(ctx, []string{"b"}); err != nil || len(rows) != 1 || rows[0].State != "pending" {
		t.Fatalf("planned once: %+v %v", rows, err)
	}

	// The HTTP claim: item, ingest record and ledger rows, or none of them; a repeat adds nothing.
	rec := InboxHTTPIngest{Source: "ci", ExternalID: "1", ItemID: "http:1", CreatedAt: now, UpdatedAt: now}
	item := InboxRow{ID: "http:1", Data: []byte(`{"id":"http:1"}`), UpdatedAt: now, Deliveries: []InboxDelivery{delivery("r", "http:1", "lost", now)}}
	if _, _, err := d.ClaimInboxHTTPIngest(ctx, rec, item); err == nil {
		t.Fatal("claimed with a bad ledger row")
	}
	if n := count(t, d, `SELECT (SELECT count(*) FROM inbox_http_ingests) + (SELECT count(*) FROM inbox_items WHERE id = 'http:1')`); n != 0 {
		t.Fatalf("a failed claim left %d rows", n)
	}
	item.Deliveries = []InboxDelivery{delivery("r", "http:1", "running", now)}
	for _, want := range []bool{true, false} {
		if _, created, err := d.ClaimInboxHTTPIngest(ctx, rec, item); err != nil || created != want {
			t.Fatalf("created=%v %v", created, err)
		}
	}
	if rows, err := d.InboxDeliveriesOf(ctx, []string{"http:1"}); err != nil || len(rows) != 1 {
		t.Fatalf("claimed rows: %+v %v", rows, err)
	}
}

// A settled row reads back as it ended; a rule's rows read newest first.
func TestInboxDeliveriesSettleAndRead(t *testing.T) {
	d, ctx := open(t), context.Background()
	at := time.Date(2026, 12, 8, 5, 0, 0, 0, time.UTC)
	lease := at.Add(time.Minute)
	first := delivery("r", "a", "running", at)
	first.RunID, first.LeaseUntil, first.StartedAt, first.Attempts = "once-1", &lease, &at, 1
	second := delivery("r", "b", "pending", at.Add(time.Second))
	for _, r := range []InboxDelivery{first, second} {
		if err := d.PutInboxItems(ctx, []InboxRow{{ID: r.ItemID, Data: []byte(`{}`), UpdatedAt: at, Deliveries: []InboxDelivery{r}}}); err != nil {
			t.Fatal(err)
		}
	}
	done := first
	finished := at.Add(2 * time.Second)
	done.State, done.OutcomeRef, done.FinishedAt = "delivered", "session:m/s", &finished
	if err := d.SettleInboxDelivery(ctx, done); err != nil {
		t.Fatal(err)
	}
	rows, err := d.InboxRuleDeliveries(ctx, "r", 5)
	if err != nil || len(rows) != 2 || rows[0].ItemID != "b" {
		t.Fatalf("newest first: %+v %v", rows, err)
	}
	got := rows[1]
	if got.State != "delivered" || got.OutcomeRef != "session:m/s" || got.RunID != "once-1" || got.Attempts != 1 || got.LeaseUntil != nil ||
		got.FinishedAt == nil || !got.FinishedAt.Equal(finished) || !got.UpdatedAt.Equal(finished) || !got.StartedAt.Equal(at) || !got.CreatedAt.Equal(at) {
		t.Fatalf("settled: %+v", got)
	}
	if rows, err := d.InboxRuleDeliveries(ctx, "r", 1); err != nil || len(rows) != 1 {
		t.Fatalf("limit: %+v %v", rows, err)
	}
	if rows, err := d.InboxDeliveriesOf(ctx, nil); err != nil || len(rows) != 0 { // a day with no arrivals
		t.Fatalf("no items: %+v %v", rows, err)
	}
}

// Delivered and skipped rows go after their days, failed and uncertain ones after theirs; rows still owed stay.
func TestPurgeInboxDeliveries(t *testing.T) {
	d, ctx := open(t), context.Background()
	now := time.Now()
	day := 24 * time.Hour
	var rows []InboxDelivery
	for name, age := range map[string]time.Duration{"delivered-29": 29 * day, "delivered-31": 31 * day, "skipped-31": 31 * day,
		"failed-89": 89 * day, "failed-91": 91 * day, "uncertain-31": 31 * day, "uncertain-91": 91 * day, "pending-200": 200 * day,
		"running-200": 200 * day} {
		state, _, _ := strings.Cut(name, "-")
		rows = append(rows, delivery("r", name, state, now.Add(-age)))
	}
	if err := d.PutInboxItems(ctx, []InboxRow{{ID: "a", Data: []byte(`{}`), UpdatedAt: now, Deliveries: rows}}); err != nil {
		t.Fatal(err)
	}
	if n, err := d.PurgeInboxDeliveries(ctx, now.Add(-30*day), now.Add(-90*day)); err != nil || n != 4 {
		t.Fatalf("purged %d %v", n, err)
	}
	left, err := d.InboxRuleDeliveries(ctx, "r", 100)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range left {
		names = append(names, r.ItemID)
	}
	slices.Sort(names)
	if want := []string{"delivered-29", "failed-89", "pending-200", "running-200", "uncertain-31"}; !slices.Equal(names, want) {
		t.Fatalf("left %v", names)
	}
}

// The flow's reads and the purge find their rows by index, never by scanning the ledger.
func TestInboxDeliveryQueriesUseIndexes(t *testing.T) {
	d, ctx := open(t), context.Background()
	for _, q := range []string{
		`SELECT rule_id FROM inbox_deliveries WHERE item_id IN (SELECT value FROM json_each('["a"]'))`,
		`SELECT rule_id FROM inbox_deliveries WHERE rule_id = 'r' ORDER BY created_at DESC LIMIT 5`,
		`DELETE FROM inbox_deliveries WHERE created_at < '2026' AND (state IN ('delivered', 'skipped') OR state IN ('failed', 'uncertain') AND created_at < '2025')`,
	} {
		rows, err := d.pool.Query(ctx, `EXPLAIN QUERY PLAN `+q)
		if err != nil {
			t.Fatal(err)
		}
		plan, err := CollectRows(rows, func(row CollectableRow) (string, error) {
			var id, parent, unused int
			var detail string
			return detail, row.Scan(&id, &parent, &unused, &detail)
		})
		if err != nil {
			t.Fatal(err)
		}
		if joined := strings.Join(plan, "; "); !strings.Contains(joined, "USING INDEX inbox_deliveries_") && !strings.Contains(joined, "USING COVERING INDEX inbox_deliveries_") {
			t.Errorf("%s: %s", q, joined)
		}
	}
}
