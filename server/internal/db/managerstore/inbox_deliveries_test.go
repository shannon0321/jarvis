package managerstore

import (
	"context"
	"github.com/shannon0321/jarvis/server/internal/db"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
)

func delivery(rule, item, state string, at time.Time) InboxDelivery {
	return InboxDelivery{RuleID: rule, ItemID: item, Version: "v1", Source: "example", BatchKey: "conn:example:t",
		Trust: "external_untrusted", State: state, NotBefore: at, CreatedAt: at, UpdatedAt: at}
}

func count(t *testing.T, d *Store, query string) int {
	t.Helper()
	var n int
	if err := d.QueryRow(context.Background(), query).Scan(&n); err != nil {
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

// The claim takes the oldest due row of the rules asked for, at most perRule of a rule running, under a run_id the
// row keeps; a row past its lease is uncertain, and only the owner's retry puts a failed or uncertain run back.
func TestInboxDeliveryClaimLeaseAndRetry(t *testing.T) {
	d, ctx := open(t), context.Background()
	now := time.Date(2026, 12, 8, 5, 0, 0, 0, time.UTC)
	var rows []InboxDelivery
	for i, item := range []string{"c", "a", "b"} {
		rows = append(rows, delivery("r", item, "pending", now.Add(time.Duration(i-3)*time.Second)))
	}
	later, other := delivery("r", "later", "pending", now.Add(time.Hour)), delivery("x", "x", "pending", now.Add(-time.Hour))
	if err := d.PutInboxItems(ctx, []InboxRow{{ID: "a", Data: []byte(`{}`), UpdatedAt: now, Deliveries: append(rows, later, other)}}); err != nil {
		t.Fatal(err)
	}
	claim := func(at time.Time, runID string) (InboxDelivery, bool) {
		t.Helper()
		claimed, err := d.ClaimInboxBatch(ctx, []InboxBatchRule{{ID: "r", Concurrent: 2, MaxBatch: 1}}, 4, at, at.Add(time.Minute), runID)
		if err != nil {
			t.Fatal(err)
		}
		if len(claimed) == 0 {
			return InboxDelivery{}, false
		}
		return claimed[0], true
	}
	first, ok := claim(now, "run-1")
	if !ok || first.ItemID != "c" || first.State != "running" || first.RunID != "run-1" || first.Attempts != 1 ||
		first.LeaseUntil == nil || !first.LeaseUntil.Equal(now.Add(time.Minute)) || first.StartedAt == nil {
		t.Fatalf("first claim: %+v %v", first, ok)
	}
	if second, ok := claim(now, "run-2"); !ok || second.ItemID != "a" {
		t.Fatalf("second claim: %+v %v", second, ok)
	}
	if third, ok := claim(now, "run-3"); ok {
		t.Fatalf("a third of the rule ran: %+v", third)
	}
	if n, ok, err := d.NextInboxDelivery(ctx); err != nil || !ok || !n.Equal(now.Add(-time.Hour)) {
		t.Fatalf("next: %v %v %v", n, ok, err)
	}

	// A settle lands on its own attempt only; a row put back to pending meanwhile keeps what it says.
	done := first
	finished := now.Add(time.Second)
	done.State, done.Error, done.FinishedAt = "failed", "offline", &finished
	stale := done
	stale.Attempts, stale.State = 7, "delivered"
	for _, r := range []InboxDelivery{stale, done} {
		if err := d.SettleInboxDelivery(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	if third, ok := claim(now, "run-3"); !ok || third.ItemID != "b" {
		t.Fatalf("room after a settle: %+v %v", third, ok)
	}
	retried, err := d.RetryInboxRun(ctx, "run-1", now.Add(2*time.Second))
	if err != nil || len(retried) != 1 || retried[0].State != "pending" || retried[0].RunID != "run-1" || retried[0].Error != "" ||
		retried[0].FinishedAt != nil || retried[0].Attempts != 1 || !retried[0].NotBefore.Equal(now.Add(2*time.Second)) {
		t.Fatalf("retry: %+v %v", retried, err)
	}
	late := first
	late.State, late.FinishedAt = "delivered", &finished
	if err := d.SettleInboxDelivery(ctx, late); err != nil {
		t.Fatal(err)
	}
	if got, err := d.RetryInboxRun(ctx, "run-1", now); err != nil || got[0].State != "pending" {
		t.Fatalf("a late settle overwrote a retry: %+v %v", got, err)
	}
	if got, err := d.RetryInboxRun(ctx, "run-2", now); err != nil || len(got) != 1 || got[0].State != "running" {
		t.Fatalf("a running run is left as it is: %+v %v", got, err)
	}
	for _, id := range []string{"", "nothing"} {
		if got, err := d.RetryInboxRun(ctx, id, now); err != nil || len(got) != 0 {
			t.Fatalf("retry %q: %+v %v", id, got, err)
		}
	}

	// A running row past its lease is uncertain, and no claim takes it.
	if n, err := d.ExpireInboxDeliveries(ctx, now.Add(time.Minute), 5); err != nil || n != 0 {
		t.Fatalf("within the lease: %d %v", n, err)
	}
	if n, err := d.ExpireInboxDeliveries(ctx, now.Add(time.Minute+time.Nanosecond), 5); err != nil || n != 2 {
		t.Fatalf("past the lease: %d %v", n, err)
	}
	got, err := d.InboxRuleDeliveries(ctx, "r", 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range got {
		if r.RunID == "run-2" && (r.State != "uncertain" || r.LeaseUntil != nil || r.FinishedAt == nil) {
			t.Fatalf("expired: %+v", r)
		}
	}
	// A late answer settles an uncertain attempt as what it was.
	answered := got[0]
	for _, r := range got {
		if r.RunID == "run-2" {
			answered = r
		}
	}
	answered.State, answered.FinishedAt = "delivered", &finished
	if err := d.SettleInboxDelivery(ctx, answered); err != nil {
		t.Fatal(err)
	}
	if after, err := d.RetryInboxRun(ctx, "run-2", now); err != nil || after[0].State != "delivered" {
		t.Fatalf("a delivered run is not retried: %+v %v", after, err)
	}
	if n, err := d.InboxPausedRules(ctx); err != nil || n != 0 {
		t.Fatalf("paused: %d %v", n, err)
	}
}

// Two managers on one database never claim one row twice.
func TestInboxDeliveryClaimAcrossHandles(t *testing.T) {
	path := dbtest.Path(t)
	ctx, now := context.Background(), time.Now()
	handles := make([]*Store, 2)
	for i := range handles {
		h, err := openSets(ctx, path, db.ManagerSet)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(h.Close)
		handles[i] = h
	}
	var rows []InboxDelivery
	for i := range 40 {
		rows = append(rows, delivery("r", "i"+strconv.Itoa(i), "pending", now.Add(-time.Second)))
	}
	if err := handles[0].PutInboxItems(ctx, []InboxRow{{ID: "a", Data: []byte(`{}`), UpdatedAt: now, Deliveries: rows}}); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	claimed := map[string]int{}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; ; j++ {
				run := strconv.Itoa(i) + "-" + strconv.Itoa(j)
				batch, err := handles[i%2].ClaimInboxBatch(ctx, []InboxBatchRule{{ID: "r", Concurrent: 100, MaxBatch: 1}},
					100, now, now.Add(time.Minute), run)
				if err != nil {
					t.Error(err)
					return
				}
				if len(batch) == 0 {
					return
				}
				mu.Lock()
				claimed[batch[0].ItemID]++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if len(claimed) != len(rows) {
		t.Fatalf("claimed %d of %d", len(claimed), len(rows))
	}
	for id, n := range claimed {
		if n != 1 {
			t.Fatalf("%s claimed %d times", id, n)
		}
	}
}

// A forgotten source's ledger rows go with its items: those of the items deleted, and those under its name whose item
// the history no longer holds. Others stay.
func TestDeleteInboxSourceDeletesItsDeliveries(t *testing.T) {
	d, ctx := open(t), context.Background()
	now := time.Now()
	row := func(id, source string) InboxRow {
		r := delivery("r", id, "failed", now)
		r.Source = source
		return InboxRow{ID: id, Data: []byte(`{"id":"` + id + `","source":"` + source + `"}`), UpdatedAt: now, Deliveries: []InboxDelivery{r}}
	}
	if err := d.PutInboxItems(ctx, []InboxRow{row("a", "gone"), row("b", "stays"), row("held", "gone")}); err != nil {
		t.Fatal(err)
	}
	purged := delivery("r", "purged", "delivered", now)
	purged.Source = "gone"
	own := delivery("o", "held", "pending", now)
	own.Source = "other-name"
	for _, r := range []InboxDelivery{purged, own} {
		if _, err := d.AddInboxDelivery(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	deleted, err := d.DeleteInboxSource(ctx, "gone", []string{"held"})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(deleted)
	if !slices.Equal(deleted, []string{"a", "held"}) {
		t.Fatalf("deleted %v", deleted)
	}
	left, err := d.InboxDeliveriesOf(ctx, []string{"a", "b", "held", "purged"})
	if err != nil || len(left) != 1 || left[0].ItemID != "b" {
		t.Fatalf("left %+v %v", left, err)
	}
	if again, err := d.DeleteInboxSource(ctx, "gone", nil); err != nil || len(again) != 0 {
		t.Fatalf("a repeat: %v %v", again, err)
	}
	// Pushes' items are of source "http", their rows name the push's own source, also once the item is purged.
	push := delivery("r", "pushed", "uncertain", now)
	push.Source = "http:ci"
	if _, err := d.AddInboxDelivery(ctx, push); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DeleteInboxSource(ctx, "http", nil); err != nil {
		t.Fatal(err)
	}
	if left, err := d.InboxDeliveriesOf(ctx, []string{"b", "pushed"}); err != nil || len(left) != 1 || left[0].ItemID != "b" {
		t.Fatalf("after forgetting pushes: %+v %v", left, err)
	}
}

// A row the version already has is answered as it is.
func TestAddInboxDeliveryKeepsTheRowThere(t *testing.T) {
	d, ctx := open(t), context.Background()
	now := time.Now()
	first, err := d.AddInboxDelivery(ctx, delivery("r", "a", "pending", now))
	if err != nil || first.State != "pending" {
		t.Fatalf("%+v %v", first, err)
	}
	again := delivery("r", "a", "failed", now.Add(time.Hour))
	got, err := d.AddInboxDelivery(ctx, again)
	if err != nil || got.State != "pending" || !got.NotBefore.Equal(first.NotBefore) {
		t.Fatalf("%+v %v", got, err)
	}
}

// The flow's reads, the runner's and the purge find their rows by index, never by scanning the ledger.
func TestInboxDeliveryQueriesUseIndexes(t *testing.T) {
	d, ctx := open(t), context.Background()
	for _, q := range []string{
		`SELECT rule_id FROM inbox_deliveries WHERE item_id IN (SELECT value FROM json_each('["a"]'))`,
		`SELECT rule_id FROM inbox_deliveries WHERE rule_id = 'r' ORDER BY created_at DESC LIMIT 5`,
		`DELETE FROM inbox_deliveries WHERE created_at < '2026' AND (state IN ('delivered', 'skipped') OR state IN ('failed', 'uncertain') AND created_at < '2025')`,
		`UPDATE inbox_deliveries SET state = 'uncertain' WHERE state = 'running' AND lease_until < '2026'`,
		`SELECT min(not_before) FROM inbox_deliveries WHERE state = 'pending'`,
		`SELECT rule_id FROM inbox_deliveries WHERE run_id = 'x' AND run_id <> ''`,
		strings.NewReplacer("$1", `'[{"ID":"r","Digest":"","MaxBatch":1,"Concurrent":2}]'`, "$2", "'2026'", "$3", "4").Replace(nextInboxBatchSQL),
	} {
		rows, err := d.Query(ctx, `EXPLAIN QUERY PLAN `+q)
		if err != nil {
			t.Fatal(err)
		}
		plan, err := db.CollectRows(rows, func(row db.CollectableRow) (string, error) {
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
