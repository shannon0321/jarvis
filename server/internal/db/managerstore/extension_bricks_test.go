package managerstore

import (
	"context"
	"errors"
	"fmt"
	"github.com/shannon0321/jarvis/server/internal/db"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/secretkey"
)

func reseal(next []byte, olds ...[]byte) func(string) (string, db.ResealOutcome, error) {
	return func(v string) (string, db.ResealOutcome, error) {
		if _, err := secretkey.OpenWith(next, v); err == nil {
			return v, db.ResealKept, nil
		}
		for _, k := range olds {
			if p, err := secretkey.OpenWith(k, v); err == nil {
				s, err := secretkey.SealWith(next, p)
				return s, db.ResealDone, err
			}
		}
		return v, db.ResealUnreadable, nil
	}
}

func mustSeal(t *testing.T, key []byte, plain string) string {
	t.Helper()
	s, err := secretkey.SealWith(key, plain)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func mustKey(t *testing.T) []byte {
	t.Helper()
	k, err := secretkey.Fresh()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func brickDB(t *testing.T) *Store {
	t.Helper()
	d, err := openSets(t.Context(), migratedDatabase(t, db.ManagerSet), db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	return d
}

// A candidate waiting on a card never changes what is in force, and only the very candidate the card showed, over the
// definition it was compared with, becomes it.
func TestAnActiveBrickSurvivesAPendingOne(t *testing.T) {
	d, ctx := brickDB(t), t.Context()
	const a, b, c = `{"a":1}`, `{"b":2}`, `{"c":3}`
	saved, err := d.CommitExtensionBrick(ctx, BrickPolicy, "roles", a, 0)
	if err != nil || saved.Revision != 1 || !saved.Approved() || saved.Digest != BrickDigest(a) || saved.State(false) != BrickActive {
		t.Fatalf("commit: %+v %v", saved, err)
	}
	staged, err := d.StageExtensionBrick(ctx, BrickPolicy, "roles", b, "ix_b", 1)
	if err != nil || staged.Body != a || staged.PendingBody != b || staged.PendingDigest != BrickDigest(b) || staged.Revision != 1 {
		t.Fatalf("stage: %+v %v", staged, err)
	}
	if !staged.Approved() || staged.State(true) != BrickAwaitingApproval || staged.State(false) != BrickDefinitionChanged {
		t.Fatalf("a pending candidate: approved %v, %s, %s", staged.Approved(), staged.State(true), staged.State(false))
	}
	for name, try := range map[string]struct {
		card, digest string
		revision     int64
	}{
		"another card":    {"ix_x", BrickDigest(b), 1},
		"another digest":  {"ix_b", BrickDigest(c), 1},
		"another base":    {"ix_b", BrickDigest(b), 0},
		"no card at all":  {"", BrickDigest(b), 1},
		"the active body": {"ix_b", BrickDigest(a), 1},
	} {
		if _, err := d.PromoteExtensionBrick(ctx, BrickPolicy, "roles", try.card, try.digest, try.revision); !errors.Is(err, ErrBrickChanged) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	// A candidate whose body was changed under its digest is not the one the card showed.
	if _, err := d.Exec(ctx, `UPDATE extension_bricks SET pending_body = $1`, c); err != nil {
		t.Fatal(err)
	}
	if _, err := d.PromoteExtensionBrick(ctx, BrickPolicy, "roles", "ix_b", BrickDigest(b), 1); !errors.Is(err, ErrBrickChanged) {
		t.Fatalf("a changed candidate: %v", err)
	}
	if _, err := d.StageExtensionBrick(ctx, BrickPolicy, "roles", b, "ix_b2", 1); err != nil {
		t.Fatal(err)
	}
	promoted, err := d.PromoteExtensionBrick(ctx, BrickPolicy, "roles", "ix_b2", BrickDigest(b), 1)
	if err != nil || promoted.Body != b || promoted.Revision != 2 || !promoted.Approved() || promoted.PendingBody != "" || promoted.PendingCardID != "" {
		t.Fatalf("promote: %+v %v", promoted, err)
	}

	// A write made meanwhile drops the candidate: its card can no longer apply.
	if _, err := d.StageExtensionBrick(ctx, BrickPolicy, "roles", c, "ix_c", 2); err != nil {
		t.Fatal(err)
	}
	if _, err := d.CommitExtensionBrick(ctx, BrickPolicy, "roles", a, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := d.PromoteExtensionBrick(ctx, BrickPolicy, "roles", "ix_c", BrickDigest(c), 2); !errors.Is(err, ErrBrickChanged) {
		t.Fatalf("a superseded card: %v", err)
	}
	if _, err := d.CommitExtensionBrick(ctx, BrickPolicy, "roles", b, 2); !errors.Is(err, ErrBrickChanged) {
		t.Fatalf("a write against an old revision: %v", err)
	}

	// A discarded candidate leaves the active body; only its own card's.
	if _, err := d.StageExtensionBrick(ctx, BrickPolicy, "roles", c, "ix_c2", 3); err != nil {
		t.Fatal(err)
	}
	if err := d.DiscardExtensionBrick(ctx, BrickPolicy, "roles", "ix_other"); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := d.ExtensionBrick(ctx, BrickPolicy, "roles"); got.PendingBody != c {
		t.Fatalf("another card's discard: %+v", got)
	}
	if err := d.DiscardExtensionBrick(ctx, BrickPolicy, "roles", "ix_c2"); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := d.ExtensionBrick(ctx, BrickPolicy, "roles"); got.PendingBody != "" || got.Body != a || got.Revision != 3 {
		t.Fatalf("after discard: %+v", got)
	}

	// A brick that never was in force goes with its candidate.
	if _, err := d.StageExtensionBrick(ctx, BrickHook, "demo", b, "ix_h", 0); err != nil {
		t.Fatal(err)
	}
	if err := d.DiscardExtensionBrick(ctx, BrickHook, "demo", "ix_h"); err != nil {
		t.Fatal(err)
	}
	if _, found, err := d.ExtensionBrick(ctx, BrickHook, "demo"); found || err != nil {
		t.Fatalf("a never-approved brick stayed: %v %v", found, err)
	}

	// An active body changed under its digest is not the approved one.
	if _, err := d.Exec(ctx, `UPDATE extension_bricks SET body = $1 WHERE kind = 'policy'`, c); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := d.ExtensionBrick(ctx, BrickPolicy, "roles"); got.Approved() || got.State(false) != BrickDefinitionChanged {
		t.Fatalf("a drifted body: %+v", got)
	}
}

func TestBrickCapsAndSizes(t *testing.T) {
	d, ctx := brickDB(t), t.Context()
	big := `{"x":"` + strings.Repeat("a", MaxBrickBody) + `"}`
	if _, err := d.CommitExtensionBrick(ctx, BrickPolicy, "roles", big, 0); !errors.Is(err, ErrBrickTooLarge) {
		t.Fatalf("an oversized body: %v", err)
	}
	if _, err := d.StageExtensionBrick(ctx, BrickPolicy, "roles", big, "ix_1", 0); !errors.Is(err, ErrBrickTooLarge) {
		t.Fatalf("an oversized candidate: %v", err)
	}
	for kind, limit := range map[string]int{BrickPolicy: 32, BrickSource: 64, BrickHook: 256} {
		for i := range limit {
			if _, err := d.CommitExtensionBrick(ctx, kind, fmt.Sprintf("demo_%03d", i), `{}`, 0); err != nil {
				t.Fatalf("%s %d: %v", kind, i, err)
			}
		}
		if _, err := d.CommitExtensionBrick(ctx, kind, "one_more", `{}`, 0); !errors.Is(err, ErrBrickLimit) {
			t.Fatalf("%s past its cap: %v", kind, err)
		}
		if _, err := d.StageExtensionBrick(ctx, kind, "one_more", `{}`, "ix_2", 0); !errors.Is(err, ErrBrickLimit) {
			t.Fatalf("%s candidate past its cap: %v", kind, err)
		}
		if _, err := d.CommitExtensionBrick(ctx, kind, "demo_000", `{"a":1}`, 1); err != nil {
			t.Fatalf("%s: a change at the cap: %v", kind, err)
		}
	}
	if _, err := d.CommitExtensionBrick(ctx, "roles", "x", `{}`, 0); err == nil {
		t.Fatal("an unknown kind was kept")
	}
}

func TestSourceBrickTombstonesDoNotConsumeQuota(t *testing.T) {
	d, ctx := brickDB(t), t.Context()
	const id = "demo"
	if _, err := d.CommitExtensionBrick(ctx, BrickSource, id, `{}`, 0); err != nil {
		t.Fatal(err)
	}
	if err := d.SaveExtensionSources(ctx, []SourceChange{{ID: id, Revision: 1}}, ""); err != nil {
		t.Fatal(err)
	}
	for i := range brickLimits[BrickSource] {
		if _, err := d.StageExtensionBrick(ctx, BrickSource, fmt.Sprintf("pending%02d", i), `{}`, "ix_demo", 0); err != nil {
			t.Fatalf("tombstone used a source slot: candidate %d: %v", i, err)
		}
	}
	if _, err := d.StageExtensionBrick(ctx, BrickSource, id, `{}`, "ix_restore", 2); !errors.Is(err, ErrBrickLimit) {
		t.Fatalf("restored source exceeded cap: %v", err)
	}
	if err := d.DiscardExtensionBrick(ctx, BrickSource, "pending00", "ix_demo"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.StageExtensionBrick(ctx, BrickSource, id, `{}`, "ix_restore", 1); !errors.Is(err, ErrBrickChanged) {
		t.Fatalf("tombstone revision no longer fenced stale edits: %v", err)
	}
	if got, err := d.StageExtensionBrick(ctx, BrickSource, id, `{}`, "ix_restore", 2); err != nil || got.Revision != 2 || got.PendingCardID != "ix_restore" {
		t.Fatalf("restored source could not reuse freed slot: %+v, %v", got, err)
	}
}

// The key rotation re-seals a brick's sealed environment and headers.
func TestResealExtensionBricks(t *testing.T) {
	d, ctx := brickDB(t), context.Background()
	old, next := mustKey(t), mustKey(t)
	if _, err := d.CommitExtensionBrick(ctx, BrickSource, "demo", `{}`, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(ctx, `UPDATE extension_bricks SET sealed_env = $1, sealed_headers = $2`,
		mustSeal(t, old, `{"DEMO_TOKEN":"one"}`), mustSeal(t, old, `{"X-Demo":"two"}`)); err != nil {
		t.Fatal(err)
	}
	rep, err := d.ResealSecrets(ctx, reseal(next, old), "", &db.SealingKey{Fingerprint: secretkey.Fingerprint(next)})
	if err != nil || rep.Resealed != 2 {
		t.Fatalf("reseal: %+v %v", rep, err)
	}
	brick, _, err := d.ExtensionBrick(ctx, BrickSource, "demo")
	if err != nil {
		t.Fatal(err)
	}
	for sealed, want := range map[string]string{brick.SealedEnv: `{"DEMO_TOKEN":"one"}`, brick.SealedHeaders: `{"X-Demo":"two"}`} {
		if got, err := secretkey.OpenWith(next, sealed); err != nil || got != want {
			t.Fatalf("%q %v, want %q", got, err, want)
		}
	}
	if vals, err := d.SealedValues(ctx); err != nil || len(vals) != 2 {
		t.Fatalf("sealed values %d %v", len(vals), err)
	}
}

// A bundle stages its candidates under one card and becomes active whole: only the changes the card showed, over the
// definitions they were compared with. Declining it leaves nothing.
func TestAnExtensionBundleIsMadeWholeOrNotAtAll(t *testing.T) {
	d, ctx := brickDB(t), t.Context()
	if _, err := d.CommitExtensionBrick(ctx, BrickPolicy, "roles", `{"old":1}`, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := d.CommitExtensionBrick(ctx, BrickHook, "old-hook", `{"h":0}`, 0); err != nil {
		t.Fatal(err)
	}
	changes := []BundleChange{
		{Kind: BrickPolicy, ID: "roles", Body: `{"new":1}`, Revision: 1, Staged: true},
		{Kind: BrickHook, ID: "new-hook", Body: `{"h":1}`, Staged: true},
		{Kind: BrickHook, ID: "old-hook", Revision: 1, Remove: true},
		{Kind: BrickSource, ID: "demo", Body: `{"s":1}`, Staged: true, Catalog: `[]`, SealedEnv: "env", SealedHeaders: "hdr"},
	}
	digest := BundleDigest(changes)
	if digest != BundleDigest([]BundleChange{changes[3], changes[2], changes[1], changes[0]}) {
		t.Fatal("the digest depends on the order")
	}
	stage := func(card string) {
		t.Helper()
		if err := d.StageExtensionBundle(ctx, changes, card); err != nil {
			t.Fatal(err)
		}
	}
	state := func() string {
		t.Helper()
		var out []string
		for _, kind := range []string{BrickPolicy, BrickHook, BrickSource} {
			rows, err := d.ExtensionBricks(ctx, kind)
			if err != nil {
				t.Fatal(err)
			}
			for _, b := range rows {
				out = append(out, fmt.Sprintf("%s/%s=%s@%d pending=%s card=%s", b.Kind, b.ID, b.Body, b.Revision, b.PendingBody, b.PendingCardID))
			}
		}
		return strings.Join(out, "; ")
	}
	before := state()
	stage("ix_1")
	if got := state(); !strings.Contains(got, `policy/roles={"old":1}@1 pending={"new":1} card=ix_1`) {
		t.Fatalf("staged: %s", got)
	}
	// A rejected card leaves no trace, and the definitions in force are as they were.
	if err := d.DiscardExtensionBundle(ctx, "ix_1"); err != nil {
		t.Fatal(err)
	}
	if after := state(); after != before {
		t.Fatalf("residue: %s, was %s", after, before)
	}
	if err := d.PromoteExtensionBundle(ctx, changes, "ix_1", digest); !errors.Is(err, ErrBrickChanged) {
		t.Fatalf("a discarded card: %v", err)
	}
	// Tampered or changed candidates fail the whole bundle.
	stage("ix_2")
	for name, try := range map[string]struct {
		card, digest string
		changes      []BundleChange
	}{
		"another card":      {"ix_x", digest, changes},
		"another digest":    {"ix_2", BundleDigest(changes[:2]), changes},
		"a change left out": {"ix_2", BundleDigest(changes[:3]), changes[:3]},
	} {
		if err := d.PromoteExtensionBundle(ctx, try.changes, try.card, try.digest); !errors.Is(err, ErrBrickChanged) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := d.Exec(ctx, `UPDATE extension_bricks SET pending_body = '{"sneaky":1}' WHERE kind = 'policy'`); err != nil {
		t.Fatal(err)
	}
	if err := d.PromoteExtensionBundle(ctx, changes, "ix_2", digest); !errors.Is(err, ErrBrickChanged) {
		t.Fatalf("a tampered candidate: %v", err)
	}
	if got := state(); strings.Contains(got, "new-hook={") || !strings.Contains(got, `old-hook={"h":0}@1`) {
		t.Fatalf("part of a refused bundle was made: %s", got)
	}
	if err := d.DiscardExtensionBundle(ctx, "ix_2"); err != nil {
		t.Fatal(err)
	}
	stage("ix_3")
	if err := d.PromoteExtensionBundle(ctx, changes, "ix_3", digest); err != nil {
		t.Fatal(err)
	}
	want := `policy/roles={"new":1}@2 pending= card=; hook/new-hook={"h":1}@1 pending= card=; source/demo={"s":1}@1 pending= card=`
	if got := state(); got != want {
		t.Fatalf("made: %s, want %s", got, want)
	}
	source, _, err := d.ExtensionBrick(ctx, BrickSource, "demo")
	if err != nil || !source.Approved() || source.ToolCatalog != `[]` || source.SealedEnv != "env" || source.SealedHeaders != "hdr" {
		t.Fatalf("source: %+v %v", source, err)
	}
	// Without a card only what is already in force may change, and a change against an old revision fails it all.
	direct := []BundleChange{{Kind: BrickPolicy, ID: "roles", Body: `{"narrow":1}`, Revision: 2},
		{Kind: BrickSource, ID: "other", Body: `{"s":2}`}}
	if err := d.PromoteExtensionBundle(ctx, direct, "", ""); !errors.Is(err, ErrBrickChanged) {
		t.Fatalf("a new source without a card: %v", err)
	}
	direct[1] = BundleChange{Kind: BrickHook, ID: "new-hook", Body: `{"h":2}`, Revision: 9}
	if err := d.PromoteExtensionBundle(ctx, direct, "", ""); !errors.Is(err, ErrBrickChanged) {
		t.Fatalf("an old revision: %v", err)
	}
	if got := state(); got != want {
		t.Fatalf("a failed direct bundle wrote: %s", got)
	}
	direct[1].Revision = 1
	if err := d.PromoteExtensionBundle(ctx, direct, "", ""); err != nil {
		t.Fatal(err)
	}
}
