package codex

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// A rollout listed before its first line is written (Codex 0.167 creates it empty and writes session_meta some
// milliseconds later) gets its directory once the line is there: what an empty or half-written line said is not kept.
func TestRolloutsMetaAfterTheFileIsWritten(t *testing.T) {
	t.Parallel()
	index := newTestRolloutIndex()
	codex := filepath.Join(t.TempDir(), ".codex")
	const id = "d1111111-1111-1111-1111-111111111111"
	now := rolloutTestTime()
	dir := filepath.Join(codex, "sessions", now.Format("2006"), now.Format("01"), now.Format("02"))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "rollout-"+now.Format("2006-01-02T15-04-05")+"-"+id+".jsonl")
	whole := []byte(`{"timestamp":"2026-01-01T00:00:00Z","type":"session_meta","payload":{"id":"` + id + `","cwd":"/w"}}` + "\n")
	for _, part := range [][]byte{nil, whole[:len(whole)/2]} {
		if err := os.WriteFile(p, part, 0o644); err != nil {
			t.Fatal(err)
		}
		index.Invalidate(codex, true)
		if got := index.List(codex); len(got) != 1 || got[0].Cwd != "" {
			t.Fatalf("%d bytes written: %+v", len(part), got)
		}
		if m := index.Meta(codex, p); m.Cwd != "" {
			t.Fatalf("%d bytes written: metaOf %+v", len(part), m)
		}
	}
	if err := os.WriteFile(p, whole, 0o644); err != nil {
		t.Fatal(err)
	}
	index.Invalidate(codex, true)
	if got := index.List(codex); len(got) != 1 || got[0].Cwd != "/w" {
		t.Fatalf("written: %+v", got)
	}
	if m := index.Meta(codex, p); m.Cwd != "/w" {
		t.Fatalf("written: metaOf %+v", m)
	}
}

func rolloutMetaCount(index *RolloutIndex, home string) int {
	index.mu.Lock()
	defer index.mu.Unlock()
	return len(index.cacheFor(index.physical(home)).metas)
}

// The session_meta cache keeps only rollouts still on disk: once the older days are listed again, deleted threads
// (recent, or older ones resumed lately) leave it, while a rollout outside the window read on demand stays.
func TestRolloutsMetasPruned(t *testing.T) {
	t.Parallel()
	index := newTestRolloutIndex()
	home := t.TempDir()
	codex := filepath.Join(home, ".codex")
	now := rolloutTestTime()
	older := now.AddDate(0, 0, -40)
	const (
		recentKept    = "a1111111-1111-1111-1111-111111111111"
		recentGone    = "a2222222-2222-2222-2222-222222222222"
		resumedKept   = "b1111111-1111-1111-1111-111111111111"
		resumedGone   = "b2222222-2222-2222-2222-222222222222"
		outsideWindow = "c1111111-1111-1111-1111-111111111111"
	)
	writeRollout(t, home, recentKept, "/w", now, now)
	writeRollout(t, home, recentGone, "/w", now, now)
	writeRollout(t, home, resumedKept, "/w", older, now)
	writeRollout(t, home, resumedGone, "/w", older, now)
	writeRollout(t, home, outsideWindow, "/w", older.AddDate(0, 0, -1), older)

	if got := len(index.List(codex)); got != 4 {
		t.Fatalf("rollouts in the window: %d, want 4", got)
	}
	p := index.Path(codex, outsideWindow)
	if p == "" || index.Meta(codex, p).Cwd != "/w" {
		t.Fatalf("rollout outside the window: %q", p)
	}
	if got := rolloutMetaCount(index, codex); got != 5 {
		t.Fatalf("metas before: %d, want 5", got)
	}

	for _, id := range []string{recentGone, resumedGone} {
		if err := os.Remove(index.Path(codex, id)); err != nil {
			t.Fatal(err)
		}
	}
	index.Invalidate(codex, true)
	got := index.List(codex)
	if len(got) != 2 || got[0].ID == got[1].ID {
		t.Fatalf("rollouts after deleting two: %+v", got)
	}
	for _, r := range got {
		if r.ID != recentKept && r.ID != resumedKept {
			t.Fatalf("unexpected rollout %q", r.ID)
		}
	}
	// The two kept rollouts and the one outside the window, still on disk.
	if n := rolloutMetaCount(index, codex); n != 3 {
		t.Fatalf("metas after the older days are listed again: %d, want 3", n)
	}
}

func TestRolloutPhysicalHomeSharesInventoryAndInvalidation(t *testing.T) {
	t.Parallel()
	index := newTestRolloutIndex()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, alias := filepath.Join(root, ".codex"), filepath.Join(root, "alias")
	const current = "11111111-1111-4111-8111-111111111111"
	const older = "22222222-2222-4222-8222-222222222222"
	now := rolloutTestTime()
	writeRollout(t, root, current, "/work", now, now)
	if err := os.Symlink(home, alias); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "session_index.jsonl"), []byte(`{"id":"`+current+`","thread_name":"Example"}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ageDirs(t, home)
	rows := index.List(alias)
	if len(rows) != 1 || len(index.Segments(home)) != 1 || rows[0].Path != index.Segments(alias)[0].Path {
		t.Fatal("different inventories")
	}
	path := rows[0].Path
	relative, err := filepath.Rel(home, path)
	if err != nil {
		t.Fatal(err)
	}
	var readers sync.WaitGroup
	for _, dir := range []string{alias, home} {
		readers.Go(func() {
			if m := index.Meta(dir, filepath.Join(dir, relative)); m.Cwd != "/work" || m.ThreadID != current {
				t.Errorf("metadata: %+v", m)
			}
			if index.Title(dir, current) != "Example" {
				t.Error("missing title")
			}
		})
	}
	readers.Wait()
	if index.newMissLook(index.Physical(alias, nil)).home != home || !index.relistedSince(home, time.Time{}) {
		t.Error("miss and relist use different keys")
	}
	pass := &RolloutLookup{}
	if index.PathIn(alias, current, pass) != path || index.PathIn(alias, older, pass) != "" || index.PathIn(home, older, pass) != "" {
		t.Fatal("lookup mismatch")
	}
	if len(pass.looks) != 1 || pass.looks[home] == nil {
		t.Error("duplicate per-pass miss look")
	}
	index.mu.Lock()
	c := index.byHome[home]
	epoch := c.epoch
	_, miss := c.misses[older]
	if index.byHome[alias] != nil || len(c.metas) != 1 || !miss {
		t.Error("split rollout cache")
	}
	index.mu.Unlock()
	writeRollout(t, root, older, "/older", now.AddDate(0, 0, -40), now)
	index.Invalidate(alias, true)
	index.mu.Lock()
	t.Logf("home aliases: %d per-pass lookup, epoch %d -> %d", len(pass.looks), epoch, c.epoch)
	if c.epoch != epoch+1 || !c.at.IsZero() || !c.olderAt.IsZero() {
		t.Error("alias did not invalidate physical generation")
	}
	index.mu.Unlock()
	if len(index.List(home)) != 2 || index.PathIn(alias, older, pass) == "" {
		t.Error("relist lost the historical rollout")
	}
	index.mu.Lock()
	defer index.mu.Unlock()
	if _, stale := c.misses[older]; stale || index.byHome[alias] != nil {
		t.Fatal("stale miss or split cache after relist")
	}
}
