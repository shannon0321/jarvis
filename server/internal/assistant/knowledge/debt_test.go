package knowledge

import (
	"sync"
	"testing"
)

func TestSessionDebtNudgeLifecycle(t *testing.T) {
	t.Parallel()
	d := New(Dependencies{})
	ctx := t.Context()

	// Healthy reads and searches produce zero tokens.
	d.NoteRead(ctx, "box", "s-healthy", "knowledge/entities/runbooks/ok.md@abc", false)
	if got := d.DebtNudge("box", "s-healthy"); got != "" {
		t.Fatalf("healthy read got nudge: %q", got)
	}

	// Reading a stale/disputed page without fixing it triggers a one-line nudge at most once.
	d.NoteRead(ctx, "box", "s-stale", "knowledge/entities/runbooks/old.md@abc", true)
	first := d.DebtNudge("box", "s-stale")
	if first == "" {
		t.Fatal("expected nudge for unfixed stale read")
	}
	if second := d.DebtNudge("box", "s-stale"); second != "" {
		t.Fatalf("nudge repeated: %q", second)
	}

	// Fixing (patching or disputing) the page clears the debt -> zero tokens.
	d.NoteRead(ctx, "box", "s-fixed", "knowledge/entities/runbooks/old.md@abc", true)
	d.NoteFixed("box", "s-fixed", "knowledge/entities/runbooks/old.md@def")
	if got := d.DebtNudge("box", "s-fixed"); got != "" {
		t.Fatalf("fixed page still nudged: %q", got)
	}

	// Empty search triggers once unless followed by knowledge_create.
	d.NoteEmptySearch("box", "s-empty")
	if got := d.DebtNudge("box", "s-empty"); got == "" {
		t.Fatal("expected nudge for empty search")
	}
	if got := d.DebtNudge("box", "s-empty"); got != "" {
		t.Fatalf("empty search nudge repeated: %q", got)
	}

	d.NoteEmptySearch("box", "s-created")
	d.NoteCreated("box", "s-created")
	if got := d.DebtNudge("box", "s-created"); got != "" {
		t.Fatalf("created page still nudged: %q", got)
	}

	// Concurrent reads/fixes/nudges stay race-free.
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d.NoteRead(ctx, "box", "s-race", "knowledge/a.md@1", true)
			d.NoteEmptySearch("box", "s-race")
			_ = d.DebtNudge("box", "s-race")
			d.NoteFixed("box", "s-race", "knowledge/a.md@2")
			d.NoteCreated("box", "s-race")
		}()
	}
	wg.Wait()
}
