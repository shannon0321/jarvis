package db

import (
	"errors"
	"testing"
)

// A rule's brick is paused by the breaker or the owner; a new definition starts a breaker-paused one again and leaves an
// owner's pause, and a removal holds only over the definition it was made against.
func TestRuleBricksArePausedListedAndRemoved(t *testing.T) {
	d, ctx := brickDB(t), t.Context()
	for _, id := range []string{"b", "a"} {
		if _, err := d.CommitExtensionBrick(ctx, BrickHook, id, `{"id":"`+id+`"}`, 0); err != nil {
			t.Fatal(err)
		}
	}
	list := func() []ExtensionBrick {
		t.Helper()
		bricks, err := d.ExtensionBricks(ctx, BrickHook)
		if err != nil {
			t.Fatal(err)
		}
		return bricks
	}
	if got := list(); len(got) != 2 || got[0].ID != "a" || got[1].ID != "b" {
		t.Fatalf("%+v", got)
	}
	pause := func(id, by string, revision int64, want bool) {
		t.Helper()
		if ok, err := d.PauseExtensionBrick(ctx, BrickHook, id, by, "why "+by, revision); err != nil || ok != want {
			t.Fatalf("pause %s by %s at %d: %v %v", id, by, revision, ok, err)
		}
	}
	pause("a", "breaker", 2, false) // another definition
	pause("a", "breaker", 1, true)
	pause("a", "breaker", 1, false)
	pause("b", "owner", 1, true)
	pause("b", "breaker", 1, false)
	for _, id := range []string{"a", "b"} {
		if _, err := d.CommitExtensionBrick(ctx, BrickHook, id, `{"id":"`+id+`","priority":1}`, 1); err != nil {
			t.Fatal(err)
		}
	}
	if got := list(); got[0].Paused || got[0].PausedBy != "" || got[0].PausedReason != "" || !got[1].Paused || got[1].PausedBy != "owner" {
		t.Fatalf("after new definitions: %+v", got)
	}
	// A promoted candidate clears a breaker's pause too.
	pause("a", "breaker", 2, true)
	if _, err := d.StageExtensionBrick(ctx, BrickHook, "a", `{"id":"a","priority":2}`, "ix_a", 2); err != nil {
		t.Fatal(err)
	}
	if got, err := d.PromoteExtensionBrick(ctx, BrickHook, "a", "ix_a", BrickDigest(`{"id":"a","priority":2}`), 2); err != nil || got.Paused {
		t.Fatalf("%+v %v", got, err)
	}
	if ok, err := d.ResumeExtensionBrick(ctx, BrickHook, "b", "breaker"); err != nil || ok {
		t.Fatalf("resume another's pause: %v %v", ok, err)
	}
	if ok, err := d.ResumeExtensionBrick(ctx, BrickHook, "b", "owner"); err != nil || !ok {
		t.Fatalf("resume: %v %v", ok, err)
	}
	if err := d.DeleteExtensionBrick(ctx, BrickHook, "a", 2); !errors.Is(err, ErrBrickChanged) {
		t.Fatalf("delete at an old revision: %v", err)
	}
	if err := d.DeleteExtensionBrick(ctx, BrickHook, "a", 3); err != nil {
		t.Fatal(err)
	}
	if got := list(); len(got) != 1 || got[0].ID != "b" || got[0].Paused {
		t.Fatalf("%+v", got)
	}
}
