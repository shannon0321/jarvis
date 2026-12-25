//go:build darwin || linux

package agy

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

type stepClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *stepClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *stepClock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// A list's presence checks read the presence directory once a round: a lock the TUI takes within the round is seen
// in the next one, a conversation without a lock file is answered from the listing, and a send's own check
// (PresenceHeld) sees the lock at once.
func TestTheListsPresenceIsListedOnceARound(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	if err := os.Mkdir(filepath.Join(data, "presence"), 0o700); err != nil {
		t.Fatal(err)
	}
	clock := &stepClock{now: time.Unix(1000, 0)}
	r := New(Dependencies{Clock: clock})
	if r.PresenceHeld(data, agyTestID) {
		t.Fatal("a conversation without a lock file is held")
	}
	f, err := os.Create(filepath.Join(data, "presence", agyTestID+".lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if !PresenceHeld(data, agyTestID) {
		t.Fatal("a send's check missed the held lock")
	}
	if r.PresenceHeld(data, agyTestID) {
		t.Fatal("the list's check listed the presence directory again within its round")
	}
	clock.advance(presenceEvery)
	if !r.PresenceHeld(data, agyTestID) {
		t.Fatal("the next round missed the held lock")
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	if !r.PresenceHeld(data, agyTestID) {
		t.Fatal("a lock probed in a round was probed again within it")
	}
	clock.advance(presenceEvery)
	if r.PresenceHeld(data, agyTestID) {
		t.Fatal("a lock let go was still held a round later")
	}
}
