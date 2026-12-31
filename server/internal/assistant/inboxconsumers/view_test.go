package inboxconsumers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

type fixedClock struct{ at time.Time }

func (c fixedClock) Now() time.Time                       { return c.at }
func (c fixedClock) After(time.Duration) <-chan time.Time { return nil }

type fakeBook struct {
	arrivals map[string]string
	since    time.Time
	err      error
}

func (b *fakeBook) RecentArrivals(_ context.Context, since time.Time) (map[string]string, error) {
	b.since = since
	return b.arrivals, b.err
}

func (b *fakeBook) Event(context.Context, string, string) (assistantwire.InboxEvent, bool, error) {
	return assistantwire.InboxEvent{}, false, b.err
}

func (b *fakeBook) BoundItems(context.Context, ...string) ([]assistantwire.InboxBoundItem, []string, error) {
	return nil, nil, b.err
}

func (b *fakeBook) Sent(context.Context, string, assistantwire.InboxTodoForward) bool { return false }

// fakeLedger serves the flow's reads; the runner's tests use a database.
type fakeLedger struct {
	Store
	rows   []managerstore.InboxDelivery
	paused int
}

func (s fakeLedger) InboxPausedRules(context.Context) (int, error) { return s.paused, nil }

func (s fakeLedger) InboxDeliveriesOf(_ context.Context, ids []string) ([]managerstore.InboxDelivery, error) {
	var out []managerstore.InboxDelivery
	for _, r := range s.rows {
		if slices.Contains(ids, r.ItemID) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (s fakeLedger) InboxRuleDeliveries(_ context.Context, rule string, limit int) ([]managerstore.InboxDelivery, error) {
	var out []managerstore.InboxDelivery
	for _, r := range s.rows {
		if r.RuleID == rule && len(out) < limit {
			out = append(out, r)
		}
	}
	return out, nil
}

var now = time.Date(2026, 12, 8, 5, 0, 0, 0, time.UTC)

func row(rule, item, state, reason string) managerstore.InboxDelivery {
	return managerstore.InboxDelivery{RuleID: rule, ItemID: item, Version: "v1", State: state, Reason: reason, NotBefore: now, CreatedAt: now}
}

// Every arrival is in exactly one bucket, by precedence across all the rules that took it: received is their sum.
func TestFlowCountsEachItemOnce(t *testing.T) {
	book := &fakeBook{arrivals: map[string]string{}}
	ledger := fakeLedger{paused: 2}
	add := func(item string, rows ...managerstore.InboxDelivery) {
		book.arrivals[item] = "v1"
		ledger.rows = append(ledger.rows, rows...)
	}
	add("failed", row("a", "failed", "delivered", ""), row("b", "failed", "failed", ""), row("c", "failed", "running", ""))
	add("uncertain", row("a", "uncertain", "uncertain", ""), row("b", "uncertain", "skipped", "filed"))
	add("waiting", row("a", "waiting", "pending", ""), row("b", "waiting", "delivered", ""))
	add("running", row("a", "running", "running", ""))
	add("muted", row("a", "muted", "delivered", "gate_archived"), row("b", "muted", "delivered", ""))
	add("delivered", row("a", "delivered", "delivered", ""), row("b", "delivered", "skipped", "superseded"))
	add("retiered", row("a", "retiered", "delivered", "gate_retiered"))
	add("skipped", row("a", "skipped", "skipped", "quota"))
	add("none")
	add("newer", row("a", "newer", "failed", ""))
	book.arrivals["newer"] = "v2" // its failure was for what it held before
	ledger.rows = append(ledger.rows, row("a", "gone", "failed", ""))

	d := New(Dependencies{Store: func() Store { return ledger }, Book: book, Clock: fixedClock{now}})
	got, err := d.Flow(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := assistantwire.InboxFlowSnapshot{Since: now.Add(-24 * time.Hour), Received: 10, Muted: 1, Waiting: 2, Delivered: 1, Attention: 2, Unrouted: 4, PausedRules: 2}
	if got != want || book.since != want.Since {
		t.Fatalf("%+v, since %v", got, book.since)
	}
	if got.Muted+got.Waiting+got.Delivered+got.Attention+got.Unrouted != got.Received {
		t.Fatalf("the buckets do not add up: %+v", got)
	}

	// Without a ledger every arrival is unrouted.
	got, err = New(Dependencies{Book: book, Clock: fixedClock{now}}).Flow(context.Background())
	if err != nil || got.Received != 10 || got.Unrouted != 10 {
		t.Fatalf("no ledger: %+v %v", got, err)
	}
}

func TestFlowRoutesAreTheOwners(t *testing.T) {
	book := &fakeBook{arrivals: map[string]string{}}
	ledger := fakeLedger{rows: []managerstore.InboxDelivery{{RuleID: assistantwire.InboxRuleDeliverToMain, ItemID: "http:1", Version: "v1",
		State: "delivered", OutcomeRef: "session:m/s", RunID: "once", NotBefore: now, CreatedAt: now}}}
	d := New(Dependencies{Store: func() Store { return ledger }, Book: book, Clock: fixedClock{now}})
	mux := http.NewServeMux()
	d.RegisterRoutes(func(pattern string, fn http.HandlerFunc) { mux.HandleFunc(pattern, fn) })
	get := func(path, role string) (int, string) {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if role != "" {
			req.Header.Set(assistantwire.RoleHeader, role)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}
	const runs = "/api/v1/inbox/flow/runs?rule_id=builtin/deliver-to-main"
	for _, role := range []string{"scoped", "extension", "answer"} {
		for _, path := range []string{"/api/v1/inbox/flow", runs} {
			if code, body := get(path, role); code != http.StatusForbidden {
				t.Errorf("%s %s: %d %s", role, path, code, body)
			}
		}
	}
	for _, path := range []string{"/api/v1/inbox/flow/runs", runs + "&limit=0", runs + "&limit=51", runs + "&limit=x"} {
		if code, body := get(path, "full"); code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", path, code, body)
		}
	}
	code, body := get(runs, "")
	var got assistantwire.InboxFlowRuns
	if code != http.StatusOK || json.Unmarshal([]byte(body), &got) != nil || len(got.Runs) != 1 || got.Runs[0].Ref != "session:m/s" || got.Runs[0].RunID != "once" {
		t.Fatalf("%d %s", code, body)
	}
	if code, body := get("/api/v1/inbox/flow/runs?rule_id=unknown", "full"); code != http.StatusOK || body != `{"runs":[]}`+"\n" {
		t.Fatalf("unknown rule: %d %s", code, body)
	}
	book.err = errors.New("unreadable")
	if code, body := get("/api/v1/inbox/flow", "full"); code != http.StatusServiceUnavailable {
		t.Fatalf("unreadable inbox: %d %s", code, body)
	}
}
