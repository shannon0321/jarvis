package stampcache

import (
	"errors"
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

// files is a fake set of files: how often they were looked at and read, and their stamp.
type files struct {
	looks, reads int
	stamp        string
	value        int
	err          error
	missing      bool
}

func (f *files) look() (string, func() (int, error)) {
	f.looks++
	if f.missing {
		return "", nil
	}
	return f.stamp, func() (int, error) {
		f.reads++
		return f.value, f.err
	}
}

// Within the period every ask is answered without looking at the files: a list of 300 rows rebuilt every second
// asked the same home 300 times a second, and each ask globbed it twice before looking at the cache.
func TestAsksWithinThePeriodDoNotTouchTheFiles(t *testing.T) {
	t.Parallel()
	clock := &fakeClock{now: time.Unix(1000, 0)}
	c := New[int](clock, 5*time.Second)
	f := &files{stamp: "s1", value: 7}
	for range 300 {
		if got := c.Get("home", f.look); got != 7 {
			t.Fatalf("got %d, want 7", got)
		}
	}
	if f.looks != 1 || f.reads != 1 {
		t.Fatalf("300 asks in one period looked %d times and read %d times, want once each", f.looks, f.reads)
	}
}

// Past the period the files are looked at once more, and read again only when their stamp moved.
func TestThePeriodEndingLooksAgainAndReadsOnlyAMovedStamp(t *testing.T) {
	t.Parallel()
	clock := &fakeClock{now: time.Unix(1000, 0)}
	c := New[int](clock, 5*time.Second)
	f := &files{stamp: "s1", value: 1}
	c.Get("home", f.look)
	clock.advance(5 * time.Second)
	if got := c.Get("home", f.look); got != 1 || f.looks != 2 || f.reads != 1 {
		t.Fatalf("an unchanged stamp: got %d after %d looks and %d reads, want 1 after 2 looks and 1 read", got, f.looks, f.reads)
	}
	for range 10 {
		c.Get("home", f.look)
	}
	if f.looks != 2 {
		t.Fatalf("looked %d times, want the look past the period to start a new one", f.looks)
	}
	f.stamp, f.value = "s2", 2
	clock.advance(5 * time.Second)
	if got := c.Get("home", f.look); got != 2 || f.reads != 2 {
		t.Fatalf("a moved stamp: got %d after %d reads, want 2 read again", got, f.reads)
	}
}

// Files that are not there answer the zero value, and are looked for again only once a period.
func TestMissingFilesAreTheZeroValueForAPeriod(t *testing.T) {
	t.Parallel()
	clock := &fakeClock{now: time.Unix(1000, 0)}
	c := New[map[string]int](clock, 5*time.Second)
	f := &files{missing: true}
	look := func() (string, func() (map[string]int, error)) {
		stamp, _ := f.look()
		return stamp, nil
	}
	for range 50 {
		if got := c.Get("home", look); got != nil {
			t.Fatalf("got %v, want nil", got)
		}
	}
	if f.looks != 1 {
		t.Fatalf("missing files looked for %d times in a period, want once", f.looks)
	}
}

// A read that fails keeps the last answer and is tried again a period later.
func TestAFailedReadKeepsTheLastAnswer(t *testing.T) {
	t.Parallel()
	clock := &fakeClock{now: time.Unix(1000, 0)}
	c := New[int](clock, time.Second)
	f := &files{stamp: "s1", value: 1}
	c.Get("home", f.look)
	f.stamp, f.err = "s2", errors.New("locked")
	clock.advance(time.Second)
	if got := c.Get("home", f.look); got != 1 {
		t.Fatalf("got %d, want the last answer 1", got)
	}
	f.err = nil
	f.value = 2
	clock.advance(time.Second)
	if got := c.Get("home", f.look); got != 2 {
		t.Fatalf("got %d, want 2 read once the read works", got)
	}
}

// Forget and Clear make the next ask look at once; Has tells whether a key was asked for.
func TestForgetLooksAgainAtOnce(t *testing.T) {
	t.Parallel()
	clock := &fakeClock{now: time.Unix(1000, 0)}
	c := New[int](clock, time.Hour)
	f := &files{stamp: "s1", value: 1}
	c.Get("home", f.look)
	if !c.Has("home") || c.Has("other") {
		t.Fatal("Has does not tell the asked key from the other")
	}
	f.stamp, f.value = "s2", 2
	c.Forget("home")
	if c.Has("home") {
		t.Fatal("a forgotten key is still there")
	}
	if got := c.Get("home", f.look); got != 2 {
		t.Fatalf("got %d after Forget, want 2", got)
	}
	f.stamp, f.value = "s3", 3
	c.Clear()
	if got := c.Get("home", f.look); got != 3 {
		t.Fatalf("got %d after Clear, want 3", got)
	}
}

// BenchmarkGetWithinThePeriod is the cost of an ask a list row makes: a lock and a map lookup, no file.
func BenchmarkGetWithinThePeriod(b *testing.B) {
	clock := &fakeClock{now: time.Unix(1000, 0)}
	c := New[int](clock, time.Hour)
	f := &files{stamp: "s1", value: 1}
	c.Get("home", f.look)
	b.ReportAllocs()
	for b.Loop() {
		c.Get("home", f.look)
	}
	if f.looks != 1 {
		b.Fatalf("looked %d times", f.looks)
	}
}
