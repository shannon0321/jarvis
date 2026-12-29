package managerstore

import (
	"errors"
	"slices"
	"testing"
)

// A rule's brick is paused by the breaker or the owner, and a new definition starts a breaker-paused one again while an
// owner's pause stays. A write of several happens whole or not at all, against the definitions it was made from.
func TestRuleBricksArePausedAndWrittenWhole(t *testing.T) {
	d, ctx := brickDB(t), t.Context()
	body := func(id, priority string) string { return `{"id":"` + id + `","priority":` + priority + `}` }
	apply := func(changes ...BrickChange) error { return d.ApplyExtensionBricks(ctx, BrickHook, changes) }
	if err := apply(BrickChange{ID: "b", Body: body("b", "0")}, BrickChange{ID: "a", Body: body("a", "0")}); err != nil {
		t.Fatal(err)
	}
	list := func() []ExtensionBrick {
		t.Helper()
		bricks, err := d.ExtensionBricks(ctx, BrickHook)
		if err != nil {
			t.Fatal(err)
		}
		return bricks
	}
	if got := list(); len(got) != 2 || got[0].ID != "a" || got[1].ID != "b" || !got[0].Approved() || got[0].Revision != 1 {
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
	if err := apply(BrickChange{ID: "a", Body: body("a", "1"), Revision: 1}, BrickChange{ID: "b", Body: body("b", "1"), Revision: 1}); err != nil {
		t.Fatal(err)
	}
	if got := list(); got[0].Paused || got[0].PausedBy != "" || got[0].PausedReason != "" || !got[1].Paused || got[1].PausedBy != "owner" {
		t.Fatalf("after new definitions: %+v", got)
	}

	// One change made against another definition, or another card's candidate, fails them all.
	if _, err := d.StageExtensionBrick(ctx, BrickHook, "a", body("a", "2"), "ix_a", 2); err != nil {
		t.Fatal(err)
	}
	before := list()
	for name, changes := range map[string][]BrickChange{
		"an old revision": {{ID: "a", Body: body("a", "2"), Card: "ix_a", Revision: 2}, {ID: "b", Body: body("b", "2"), Revision: 1}},
		"another card":    {{ID: "c", Body: body("c", "0")}, {ID: "a", Body: body("a", "2"), Card: "ix_b", Revision: 2}},
		"another body":    {{ID: "b", Remove: true, Revision: 2}, {ID: "a", Body: body("a", "3"), Card: "ix_a", Revision: 2}},
		"an old removal":  {{ID: "a", Body: body("a", "2"), Card: "ix_a", Revision: 2}, {ID: "b", Remove: true, Revision: 1}},
		"a missing brick": {{ID: "a", Body: body("a", "2"), Card: "ix_a", Revision: 2}, {ID: "z", Remove: true, Revision: 1}},
	} {
		if err := apply(changes...); !errors.Is(err, ErrBrickChanged) {
			t.Fatalf("%s: %v", name, err)
		}
		if after := list(); !slices.Equal(after, before) {
			t.Fatalf("%s wrote part of it: %+v", name, after)
		}
	}
	if err := apply(BrickChange{ID: "a", Body: body("a", "2"), Card: "ix_a", Revision: 2}, BrickChange{ID: "b", Remove: true, Revision: 2}); err != nil {
		t.Fatal(err)
	}
	if got := list(); len(got) != 1 || got[0].Body != body("a", "2") || got[0].PendingBody != "" || got[0].Revision != 3 {
		t.Fatalf("%+v", got)
	}
}
