package dirmemo

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// projects is a projects directory with two project directories, as Claude Code keeps its transcripts.
func projects(t *testing.T) (string, func() []string, *int) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "projects")
	for _, p := range []string{"-a", "-b"} {
		if err := os.MkdirAll(filepath.Join(root, p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	asked := new(int)
	return root, func() []string { *asked++; return []string{root} }, asked
}

// settledClock is a clock far enough past the fixture's directories that they count as settled.
func settledClock() *fakeClock { return &fakeClock{now: time.Now().Add(2 * settle)} }

// A lookup that found nothing holds while the directories stay as they were: every row of a list rebuilt each second
// asks, and one look a period serves them all.
func TestALookupHoldsWhileTheDirectoriesStayAsTheyWere(t *testing.T) {
	t.Parallel()
	_, dirs, asked := projects(t)
	clock := settledClock()
	m := New(clock, 30*time.Second, time.Second)
	fresh, look := m.Fresh("id", dirs)
	if fresh {
		t.Fatal("a key never looked up is fresh")
	}
	m.Looked("id", look)
	for range 300 {
		if fresh, _ := m.Fresh("id", dirs); !fresh {
			t.Fatal("the lookup did not hold with nothing changed")
		}
	}
	clock.advance(time.Second)
	if fresh, _ := m.Fresh("id", dirs); !fresh {
		t.Fatal("the lookup did not hold over a new look at unchanged directories")
	}
	if *asked != 2 {
		t.Fatalf("the directories were named %d times for two periods, want twice", *asked)
	}
}

// A file created in a project directory, or a new project directory, ends every lookup made before it.
func TestANewFileOrDirectoryEndsTheLookups(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(root string) error{
		"file":      func(root string) error { return os.WriteFile(filepath.Join(root, "-a", "id.jsonl"), nil, 0o600) },
		"directory": func(root string) error { return os.Mkdir(filepath.Join(root, "-c"), 0o755) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root, dirs, _ := projects(t)
			// Separate the initial directory stamp from the write even on filesystems
			// that timestamp both operations in the same tick.
			stamp := time.Unix(1, 0)
			if err := os.Chtimes(filepath.Join(root, "-a"), stamp, stamp); err != nil {
				t.Fatal(err)
			}
			clock := settledClock()
			m := New(clock, 30*time.Second, time.Second)
			_, look := m.Fresh("id", dirs)
			m.Looked("id", look)
			if err := change(root); err != nil {
				t.Fatal(err)
			}
			clock.advance(2 * settle)
			if fresh, _ := m.Fresh("id", dirs); fresh {
				t.Fatal("the lookup held after the directories changed")
			}
		})
	}
}

// A lookup is trusted for ttl at most, however still the directories are.
func TestALookupEndsAfterTTL(t *testing.T) {
	t.Parallel()
	_, dirs, _ := projects(t)
	clock := settledClock()
	m := New(clock, 30*time.Second, time.Second)
	_, look := m.Fresh("id", dirs)
	m.Looked("id", look)
	clock.advance(30 * time.Second)
	if fresh, _ := m.Fresh("id", dirs); fresh {
		t.Fatal("the lookup held past ttl")
	}
}

// Nothing is kept from directories that moved within settle of the look: a change right after may not move them.
func TestNothingIsKeptWhileTheDirectoriesMove(t *testing.T) {
	t.Parallel()
	_, dirs, _ := projects(t)
	clock := &fakeClock{now: time.Now()} // the fixture was just made
	m := New(clock, 30*time.Second, time.Second)
	_, look := m.Fresh("id", dirs)
	m.Looked("id", look)
	if fresh, _ := m.Fresh("id", dirs); fresh {
		t.Fatal("a lookup in directories that just moved was kept")
	}
}

// A lookup recorded under a look that a newer look with another stamp replaced is not kept.
func TestALookupUnderAReplacedLookIsNotKept(t *testing.T) {
	t.Parallel()
	root, dirs, _ := projects(t)
	// Creation and the first file write can share a filesystem tick.
	stamp := time.Unix(1, 0)
	if err := os.Chtimes(filepath.Join(root, "-b"), stamp, stamp); err != nil {
		t.Fatal(err)
	}
	clock := settledClock()
	m := New(clock, 30*time.Second, time.Second)
	_, look := m.Fresh("id", dirs)
	if err := os.WriteFile(filepath.Join(root, "-b", "id.jsonl"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	clock.advance(2 * settle)
	m.Fresh("other", dirs) // a new look, with the new file's directory
	m.Looked("id", look)
	if fresh, _ := m.Fresh("id", dirs); fresh {
		t.Fatal("a lookup made before the change was kept under the look after it")
	}
}

// The stamp moves with the directories and a nil memo remembers nothing.
func TestStampAndANilMemo(t *testing.T) {
	t.Parallel()
	root, dirs, _ := projects(t)
	clock := settledClock()
	m := New(clock, 30*time.Second, time.Second)
	before := m.Stamp(dirs)
	if err := os.Mkdir(filepath.Join(root, "-c"), 0o755); err != nil {
		t.Fatal(err)
	}
	clock.advance(time.Second)
	if m.Stamp(dirs) == before {
		t.Fatal("the stamp did not move with a new directory")
	}
	var none *Memo
	if fresh, look := none.Fresh("id", dirs); fresh {
		t.Fatal("a nil memo remembered a lookup")
	} else {
		none.Looked("id", look)
	}
	if none.Stamp(dirs) != "" {
		t.Fatal("a nil memo has a stamp")
	}
}

// BenchmarkFreshWithinAPeriod is a list row's lookup once the directories were looked at: no system call.
func BenchmarkFreshWithinAPeriod(b *testing.B) {
	root := filepath.Join(b.TempDir(), "projects")
	for i := range 40 {
		if err := os.MkdirAll(filepath.Join(root, "-p"+string(rune('a'+i))), 0o755); err != nil {
			b.Fatal(err)
		}
	}
	dirs := func() []string { return []string{root} }
	m := New(settledClock(), 30*time.Second, time.Hour)
	_, look := m.Fresh("id", dirs)
	m.Looked("id", look)
	b.ReportAllocs()
	for b.Loop() {
		if fresh, _ := m.Fresh("id", dirs); !fresh {
			b.Fatal("not fresh")
		}
	}
}
