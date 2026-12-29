package wiringstore

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

func TestMain(m *testing.M) { os.Exit(dbtest.Main(m)) }

// open is a manager database and the wiring's store over it.
func open(t *testing.T) (*managerstore.Store, Store, context.Context) {
	t.Helper()
	d, err := managerstore.Open(t.Context(), dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	s, ok := Of(d)
	if !ok {
		t.Fatal("db.DB is no database")
	}
	return d, s, t.Context()
}

func delivery(rule, item, state string, at time.Time) managerstore.InboxDelivery {
	return managerstore.InboxDelivery{RuleID: rule, ItemID: item, Version: "v1", Source: "example", BatchKey: "conn:example:t",
		Trust: "external_untrusted", State: state, NotBefore: at, CreatedAt: at, UpdatedAt: at}
}

// A pause holds a brick back without touching what it holds or what the owner approved, so letting it go never brings an
// unapproved definition into force. A hook with no definition here gets a row that holds only the pause.
func TestPausingABrick(t *testing.T) {
	d, s, ctx := open(t)
	if _, err := s.SetExtensionBrickPaused(ctx, managerstore.BrickSource, "demo", true, "owner", ""); !errors.Is(err, ErrNoBrick) {
		t.Fatalf("a source that does not exist was paused: %v", err)
	}
	// A rule of an extension, and the brake for all of them: rows of their own, gone once let go.
	for _, id := range []string{"demo/confirm", AllHooks} {
		b, err := s.SetExtensionBrickPaused(ctx, managerstore.BrickHook, id, true, "owner", "")
		if err != nil || !b.Paused || b.PausedBy != "owner" || b.Body != "" || b.State(false) != managerstore.BrickInactive {
			t.Fatalf("pause %s: %+v %v", id, b, err)
		}
	}
	if all, err := d.ExtensionBricks(ctx, managerstore.BrickHook); err != nil || len(all) != 2 || all[0].ID != AllHooks {
		t.Fatalf("listed: %+v %v", all, err)
	}
	if held, err := s.PausedHooks(ctx); err != nil || !slices.Equal(held, []string{AllHooks, "demo/confirm"}) {
		t.Fatalf("held: %v %v", held, err)
	}
	for range 2 { // letting go twice is one time
		if b, err := s.SetExtensionBrickPaused(ctx, managerstore.BrickHook, "demo/confirm", false, "owner", ""); err != nil || b.Paused {
			t.Fatalf("resume: %+v %v", b, err)
		}
	}
	if _, found, err := d.ExtensionBrick(ctx, managerstore.BrickHook, "demo/confirm"); err != nil || found {
		t.Fatalf("an overlay outlived its pause: %v %v", found, err)
	}

	// A defined rule keeps its definitions through a pause and a resume, and a candidate the owner never approved
	// stays a candidate.
	const approved = `{"id":"confirm"}`
	const pending = `{"id":"confirm","event":"PreToolCall"}`
	if _, err := d.CommitExtensionBrick(ctx, managerstore.BrickHook, "confirm", approved, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := d.StageExtensionBrick(ctx, managerstore.BrickHook, "confirm", pending, "ix_1", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetExtensionBrickPaused(ctx, managerstore.BrickHook, "confirm", true, "breaker", "failed five times"); err != nil {
		t.Fatal(err)
	}
	b, err := s.SetExtensionBrickPaused(ctx, managerstore.BrickHook, "confirm", false, "owner", "")
	if err != nil || b.Paused || b.PausedBy != "" || b.PausedReason != "" || b.Body != approved || !b.Approved() ||
		b.PendingBody != pending || b.Revision != 1 || b.State(false) != managerstore.BrickDefinitionChanged {
		t.Fatalf("resumed: %+v %v", b, err)
	}
}

// The brake for every hook has room even when the hook definitions fill their limit; another pause does not.
func TestTheBrakeAlwaysFits(t *testing.T) {
	d, s, ctx := open(t)
	for i := range managerstore.BrickLimit(managerstore.BrickHook) {
		id := "r" + strings.Repeat("x", i%3) + string(rune('a'+i%26)) + string(rune('a'+i/26%26))
		if _, err := s.SetExtensionBrickPaused(ctx, managerstore.BrickHook, id, true, "owner", ""); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := d.ExtensionBricks(ctx, managerstore.BrickHook); err != nil || len(n) != managerstore.BrickLimit(managerstore.BrickHook) {
		t.Fatalf("%d %v", len(n), err)
	}
	if _, err := s.SetExtensionBrickPaused(ctx, managerstore.BrickHook, "one-more", true, "owner", ""); !errors.Is(err, managerstore.ErrBrickLimit) {
		t.Fatalf("past the limit: %v", err)
	}
	if b, err := s.SetExtensionBrickPaused(ctx, managerstore.BrickHook, AllHooks, true, "owner", ""); err != nil || !b.Paused {
		t.Fatalf("the brake: %+v %v", b, err)
	}
}

func TestInboxFacts(t *testing.T) {
	d, s, ctx := open(t)
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	rows := []managerstore.InboxDelivery{
		delivery("filter", "a", "skipped", now.Add(-time.Hour)),
		delivery("filter", "b", "skipped", now.Add(-2*time.Hour)),
		delivery("digest", "c", "pending", now.Add(-time.Hour)),
		delivery("digest", "d", "uncertain", now.Add(-40*time.Hour)), // older than the window, still open
		delivery("digest", "e", "failed", now.Add(-time.Hour)),
		delivery("digest", "f", "delivered", now.Add(-30*time.Hour)), // outside the window and settled
	}
	rows[0].Reason, rows[1].Reason = "gate_archived", "gate_archived"
	rows[2].NotBefore = now.Add(5 * time.Minute)
	items := make([]managerstore.InboxRow, len(rows))
	for i, r := range rows {
		items[i] = managerstore.InboxRow{ID: r.ItemID, Data: []byte(`{}`), UpdatedAt: now, Deliveries: []managerstore.InboxDelivery{r}}
	}
	if err := d.PutInboxItems(ctx, items); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(ctx, `INSERT INTO inbox_rule_state (rule_id, paused_at, paused_by, updated_at)
		VALUES ('digest', $1, 'breaker', $1)`, now); err != nil {
		t.Fatal(err)
	}
	got, err := s.InboxWiring(ctx, now.Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	sum := func(rows []InboxRuleCount, rule, state string) (n int) {
		for _, r := range rows {
			if r.RuleID == rule && r.State == state {
				n += r.Count
			}
		}
		return n
	}
	if sum(got.Recent, "filter", "skipped") != 2 || sum(got.Recent, "digest", "pending") != 1 ||
		sum(got.Recent, "digest", "failed") != 1 || sum(got.Recent, "digest", "delivered") != 0 ||
		sum(got.Recent, "digest", "uncertain") != 0 {
		t.Fatalf("recent: %+v", got.Recent)
	}
	if sum(got.Open, "digest", "uncertain") != 1 || sum(got.Open, "digest", "failed") != 1 || len(got.Open) != 2 {
		t.Fatalf("open: %+v", got.Open)
	}
	if !slices.Equal(got.Paused, []InboxPausedRule{{RuleID: "digest", By: "breaker"}}) {
		t.Fatalf("paused: %+v", got.Paused)
	}
	if got.NextFlushAt == nil || !got.NextFlushAt.Equal(now.Add(5*time.Minute)) {
		t.Fatalf("next: %v", got.NextFlushAt)
	}
}

// Settings reads the ledger by index, never by scanning it.
func TestInboxWiringQueriesUseIndexes(t *testing.T) {
	d, _, ctx := open(t)
	for q, args := range map[string][]any{recentRulesSQL: {time.Now()}, openRulesSQL: nil, nextOwedSQL: nil} {
		rows, err := d.Query(ctx, `EXPLAIN QUERY PLAN `+q, args...)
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
		joined := strings.Join(plan, "; ")
		if !strings.Contains(joined, "SEARCH inbox_deliveries USING INDEX inbox_deliveries_") &&
			!strings.Contains(joined, "SEARCH inbox_deliveries USING COVERING INDEX inbox_deliveries_") {
			t.Errorf("%s: %s", q, joined)
		}
	}
}
