package files

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func waitExit(t *testing.T, w *fsWatcher) {
	t.Helper()
	w.mu.Lock()
	exited := w.exited
	w.mu.Unlock()
	if exited == nil {
		t.Fatal("no run to wait for")
	}
	select {
	case <-exited:
	case <-time.After(2 * time.Second):
		t.Fatal("the run's goroutine did not return")
	}
}

// writeWhole writes data to path whole: written beside it (in dir, which nobody watches), then renamed into place. A plain
// os.WriteFile creates the file empty and then writes it, and a poll between the two sees two real changes.
func writeWhole(t *testing.T, dir, path string, data []byte) {
	t.Helper()
	tmp := filepath.Join(dir, ".put-"+filepath.Base(path))
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

func TestFsWatchReportsChangesInWatchedFoldersOnly(t *testing.T) {
	dir := t.TempDir()
	watched, other := filepath.Join(dir, "watched"), filepath.Join(dir, "other")
	for _, d := range []string{watched, other} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	n := New(Config{Home: dir})
	var changes []WatchChange
	// Drive polls directly so a snapshot cannot overlap the rename of the watched folder.
	n.fsw.start(nil, func(ch WatchChange) { changes = append(changes, ch) })
	checkPoll := func(want int) {
		t.Helper()
		changes = changes[:0]
		n.fsw.poll(n, context.Background(), nil, fsWatchEvery, gitWatchEvery)
		if len(changes) != want {
			t.Fatalf("got %d changes, want %d: %+v", len(changes), want, changes)
		}
		if want == 1 {
			c := changes[0]
			if len(c.Dirs) != 1 || c.Dirs[0] != watched || len(c.Git) != 0 {
				t.Fatalf("unexpected change: %+v", c)
			}
		}
	}

	n.fsw.set(n, fsWatchParams{Dirs: []fsWatchDir{{Path: watched, Cwd: dir}}})
	checkPoll(0) // the baseline is not a change

	if err := os.WriteFile(filepath.Join(other, "x.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	checkPoll(0) // a folder nobody has open is not looked at

	writeWhole(t, dir, filepath.Join(watched, "a.txt"), []byte("a"))
	checkPoll(1)
	checkPoll(0) // reported once, not on every poll

	// A rewrite that changes the size shows in the listing, so it is a change too.
	writeWhole(t, dir, filepath.Join(watched, "a.txt"), []byte("longer"))
	checkPoll(1)
	checkPoll(0)

	// Gone in one step (RemoveAll empties it first: a poll in between sees two real changes), then removed.
	if err := os.Rename(watched, filepath.Join(dir, "gone")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(dir, "gone")); err != nil {
		t.Fatal(err)
	}
	checkPoll(1)
	checkPoll(0) // staying away is not a change
}

// A folder that stays in the set keeps its signature across set calls, so re-sending the same set is silent.
func TestFsWatchSetKeepsWhatStays(t *testing.T) {
	dir := t.TempDir()
	n := New(Config{Home: dir})
	var changes []WatchChange
	ctx := context.Background()
	n.fsw.start(nil, func(ch WatchChange) { changes = append(changes, ch) })
	d := fsWatchDir{Path: dir, Cwd: dir}
	n.fsw.set(n, fsWatchParams{Dirs: []fsWatchDir{d}})
	n.fsw.set(n, fsWatchParams{Dirs: []fsWatchDir{d}})
	n.fsw.poll(n, ctx, nil, fsWatchEvery, gitWatchEvery)
	if len(changes) != 0 {
		t.Fatalf("repeated set emitted: %+v", changes)
	}
	if err := os.WriteFile(filepath.Join(dir, "a"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	n.fsw.poll(n, ctx, nil, fsWatchEvery, gitWatchEvery)
	if len(changes) != 1 || len(changes[0].Dirs) != 1 || changes[0].Dirs[0] != dir {
		t.Fatalf("changes after edit: %+v", changes)
	}
}

// The lifecycle: an empty set ends the goroutine, a new set starts one, the connection ending ends it, and the
// watcher never runs without a set.
func TestFsWatchLifecycleLeavesNothingRunning(t *testing.T) {
	dir := t.TempDir()
	n := New(Config{Home: dir})
	before := runtime.NumGoroutine()

	ctx, cancel := context.WithCancel(context.Background())
	n.fsw.start(ctx, func(WatchChange) {})
	d := fsWatchParams{Dirs: []fsWatchDir{{Path: dir, Cwd: dir}}}

	n.fsw.set(n, d)
	waitRunning(t, &n.fsw, true)
	first := n.fsw.exited
	n.fsw.set(n, fsWatchParams{}) // the last panel closed
	waitExit(t, &n.fsw)
	waitRunning(t, &n.fsw, false)

	n.fsw.set(n, d) // opened again: a fresh run
	waitRunning(t, &n.fsw, true)
	if n.fsw.exited == first {
		t.Fatal("a second run reused the finished one")
	}
	cancel() // the hub connection ends with the panel still open
	waitExit(t, &n.fsw)
	waitRunning(t, &n.fsw, false)

	n.fsw.set(n, d) // a set after the connection ended starts nothing
	waitRunning(t, &n.fsw, false)
	n.fsw.close()

	// Only the run itself is allowed to come and go: nothing is left over once they are all over.
	if got := runtime.NumGoroutine(); got > before {
		t.Fatalf("goroutines: %d before, %d after", before, got)
	}
}

func waitRunning(t *testing.T, w *fsWatcher, want bool) {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.running != want {
		t.Fatalf("running=%v, want %v", w.running, want)
	}
}

// Limits: a browser sending more than the cap is cut to it, not refused.
func TestFsWatchCapsTheSet(t *testing.T) {
	dir := t.TempDir()
	n := New(Config{Home: dir, GitSignature: func(context.Context, string) string { return "git" }})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	n.fsw.start(ctx, func(WatchChange) {})
	defer n.fsw.close()
	var p fsWatchParams
	for i := 0; i < maxFsWatchDirs+10; i++ {
		p.Dirs = append(p.Dirs, fsWatchDir{Path: filepath.Join(dir, string(rune('a'+i%26)), string(rune('a'+i/26))), Cwd: dir})
	}
	for i := 0; i < maxFsWatchGit+5; i++ {
		p.Git = append(p.Git, filepath.Join(dir, string(rune('a'+i))))
	}
	n.fsw.set(n, p)
	n.fsw.mu.Lock()
	defer n.fsw.mu.Unlock()
	if len(n.fsw.dirs) != maxFsWatchDirs || len(n.fsw.git) != maxFsWatchGit {
		t.Fatalf("watching %d folders and %d git dirs", len(n.fsw.dirs), len(n.fsw.git))
	}
}

// A folder over the cap is watched as the tree shows it (the first MaxDirEntries in treeOrder), not as os.ReadDir lists
// it: an edit or rename of a shown entry that sorts past the cap in byte order is a change, and an edit of an entry the
// tree leaves out is not.
func TestFsWatchSignatureFollowsTheTreeOrderPastTheCap(t *testing.T) {
	n, home := testFileService(t)
	dir := filepath.Join(home, "big")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := range MaxDirEntries {
		writeEmpty(t, dir, fmt.Sprintf("B%05d", i))
	}
	writeEmpty(t, dir, "a-first")
	if err := os.Mkdir(filepath.Join(dir, "zz-sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	w := fsWatchDir{Path: dir}
	sig := n.dirSignature(w)
	changed := func(what string) {
		t.Helper()
		now := n.dirSignature(w)
		if now == sig {
			t.Fatalf("%s: signature unchanged", what)
		}
		sig = now
	}

	// Shown second (after zz-sub) but past the 2000th name in byte order.
	writeWhole(t, home, filepath.Join(dir, "a-first"), []byte("edited"))
	changed("edit of a-first")
	if err := os.Rename(filepath.Join(dir, "a-first"), filepath.Join(dir, "a-second")); err != nil {
		t.Fatal(err)
	}
	changed("rename of a-first")
	// A file added inside the subfolder changes its time, which the tree shows.
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(dir, "zz-sub"), later, later); err != nil {
		t.Fatal(err)
	}
	changed("new time of zz-sub")

	// B01998 and B01999 are past the cap in the tree's order: the listing does not show them.
	writeWhole(t, home, filepath.Join(dir, fmt.Sprintf("B%05d", MaxDirEntries-1)), []byte("hidden"))
	if now := n.dirSignature(w); now != sig {
		t.Fatal("an edit of an entry the tree does not show changed the signature")
	}
}

// A folder outside what the path guard allows is never read by the poll: its signature is the error's.
func TestFsWatchRefusesGuardedFolders(t *testing.T) {
	n := New(Config{Home: t.TempDir()})
	if got := n.dirSignature(fsWatchDir{Path: "/Users/x/Library/Mobile Documents/com~apple~CloudDocs/a"}); got != "err" {
		t.Fatalf("signature = %q", got)
	}
}

func TestFsWatchGenerationRejectsLateOlderSet(t *testing.T) {
	n, dir := testFileService(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	n.fsw.start(ctx, func(WatchChange) {})
	defer n.fsw.close()
	old, fresh := filepath.Join(dir, "old"), filepath.Join(dir, "new")

	entered, release := make(chan struct{}), make(chan struct{})
	n.fsw.beforeSet = func() {
		select {
		case <-entered:
			// The newer set has no reason to wait for the older one.
		default:
			close(entered)
			<-release
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		n.fsw.set(n, fsWatchParams{Dirs: []fsWatchDir{{Path: old, Cwd: dir}}, Generation: 1})
	}()
	<-entered
	n.fsw.set(n, fsWatchParams{Dirs: []fsWatchDir{{Path: fresh, Cwd: dir}}, Generation: 2})
	close(release)
	<-done
	current := func() string {
		n.fsw.mu.Lock()
		defer n.fsw.mu.Unlock()
		if len(n.fsw.dirs) != 1 {
			return fmt.Sprintf("%v", n.fsw.dirs)
		}
		for d := range n.fsw.dirs {
			return d.Path
		}
		return ""
	}
	if got := current(); got != fresh {
		t.Fatalf("a late generation-1 set replaced generation 2: %q", got)
	}
	n.fsw.set(n, fsWatchParams{Dirs: []fsWatchDir{{Path: old, Cwd: dir}}, Generation: 1})
	if got := current(); got != fresh {
		t.Fatalf("an older generation accepted later: %q", got)
	}
}
