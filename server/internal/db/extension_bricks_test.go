package db

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/secretkey"
)

func brickDB(t *testing.T) *DB {
	t.Helper()
	d, err := Open(t.Context(), migratedDatabase(t, ManagerSet), ManagerSet)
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
	rep, err := d.ResealSecrets(ctx, reseal(next, old), "", &SealingKey{Fingerprint: secretkey.Fingerprint(next)})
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
