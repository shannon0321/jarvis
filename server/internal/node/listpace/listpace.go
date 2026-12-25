// Package listpace runs and paces a node's session-list builds. A build reads every row's transcript and harness
// state, and two loops asked for one: the poller every second, and events (a send, a runtime's sessions, an agy reply
// growing), which in a streamed turn came a dozen a second and kept builds running back to back next to the poller's.
// Asks fold into one build at a time; a build only to publish starts at most once a period; and a poller tick builds
// only when a scheduled build has not just read the same, and what the list reads moved or has not been read for a
// while.
package listpace

import (
	"encoding/binary"
	"hash/fnv"
	"io"
	"os"
	"sync"
	"time"
)

// Clock is the time builds are paced by.
type Clock interface {
	Now() time.Time
	After(time.Duration) <-chan time.Time
}

// Lists runs the builds of one node's list. The zero value folds asks into one build at a time and paces nothing
// (every tick builds), as a node a test makes bare; Pace sets the pacing.
type Lists struct {
	clock Clock
	every time.Duration // a build only to publish starts at most this often, and a tick is skipped within it
	still time.Duration // the longest a tick is skipped while its fingerprint stays the same

	mu         sync.Mutex
	building   bool            // a build runs, or waits for its turn
	again      bool            // asks came that a build after the running one answers
	nextNotify bool            // one of them is a send's: its build does not wait for its turn
	notify     bool            // the running build is a send's
	current    []chan struct{} // closed when the running build has gone out
	next       []chan struct{} // closed when the build after it has
	wake       chan struct{}   // closed by a send's ask to end a waiting build's wait
	started    time.Time       // when the latest build started
	pushed     int
	key        string // what the list read at the last tick that built (Fingerprint)
	keyAt      time.Time
}

// Pace paces the builds by clock (nil: the system clock): a publish-only build at most every, a tick skipped for an
// unchanged fingerprint for at most still. It is called before the first ask.
func (l *Lists) Pace(clock Clock, every, still time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.clock, l.every, l.still = clock, every, still
}

func (l *Lists) now() time.Time {
	if l.clock == nil {
		return time.Now()
	}
	return l.clock.Now()
}

func (l *Lists) after(d time.Duration) <-chan time.Time {
	if l.clock == nil {
		return time.After(d)
	}
	return l.clock.After(d)
}

// Ask asks for a list built after now, and returns a channel closed once one has gone out. build makes and sends the
// list: for a send (notify) with every changed field, else only to publish. Asks that come while a build runs fold into
// one build after it. A publish-only build starts at least every after the one before; a send's starts at once.
func (l *Lists) Ask(notify bool, build func(notify bool)) <-chan struct{} {
	done := make(chan struct{})
	l.mu.Lock()
	defer l.mu.Unlock()
	l.again, l.nextNotify, l.next = true, l.nextNotify || notify, append(l.next, done)
	if l.building {
		if notify && l.wake != nil {
			close(l.wake)
			l.wake = nil
		}
		return done
	}
	l.building = true
	if l.readyLocked() {
		l.takeLocked() // the build starts now: asks from here on fold into the one after it
	}
	go l.run(build)
	return done
}

// readyLocked: the asked build may start now, being a send's or past its turn.
func (l *Lists) readyLocked() bool {
	now := l.now()
	return l.nextNotify || now.Sub(l.started) >= l.every || now.Before(l.started)
}

// takeLocked makes the asks so far the batch of the build starting now.
func (l *Lists) takeLocked() {
	l.notify, l.current = l.nextNotify, l.next
	l.again, l.nextNotify, l.next = false, false, nil
	l.started = l.now()
}

// run builds the batch taken, then the asks that came meanwhile, until none is left. A batch's channels close once
// the build went out and, when it was the last, the builds are over.
func (l *Lists) run(build func(notify bool)) {
	for {
		l.mu.Lock()
		if l.current == nil {
			if !l.readyLocked() {
				wake := make(chan struct{})
				l.wake = wake
				wait := l.every - l.now().Sub(l.started)
				l.mu.Unlock()
				select { // the asks meanwhile join this build
				case <-l.after(wait):
				case <-wake:
				}
				l.mu.Lock()
				l.wake = nil
			}
			l.takeLocked()
		}
		notify := l.notify
		l.mu.Unlock()
		build(notify)
		l.mu.Lock()
		l.pushed++
		finished, idle := l.current, !l.again
		l.current = nil
		if idle {
			l.building = false
		}
		l.mu.Unlock()
		for _, c := range finished {
			close(c)
		}
		if idle {
			return
		}
	}
}

// Tick says whether a poller's tick builds the list, and records the tick when it does. It does not while an asked
// build runs or waits, or started within every: that list read what the tick would. Nor while key, a fingerprint of
// what the list reads that tells of no change of its own (Fingerprint), is the last building tick's, for up to still.
// An empty key always builds: something listed is at work, and its row moves with time.
func (l *Lists) Tick(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if l.building || now.Sub(l.started) < l.every && !now.Before(l.started) {
		return false
	}
	if key != "" && key == l.key && now.Sub(l.keyAt) < l.still && !now.Before(l.keyAt) {
		return false
	}
	l.key, l.keyAt = key, now
	return true
}

// State is whether a build runs or waits, whether another is asked for after it, and how many went out.
func (l *Lists) State() (building, again bool, pushed int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.building, l.again, l.pushed
}

// Fingerprint is a Tick key: each file's size and modification time (a transcript growing), then parts in order. It
// is never empty.
func Fingerprint(files []string, parts ...string) string {
	h := fnv.New128a()
	for _, part := range parts {
		io.WriteString(h, part)
		h.Write([]byte{0})
	}
	var b [16]byte
	for _, file := range files {
		io.WriteString(h, file)
		if info, err := os.Stat(file); err == nil {
			binary.LittleEndian.PutUint64(b[:8], uint64(info.Size()))
			binary.LittleEndian.PutUint64(b[8:], uint64(info.ModTime().UnixNano()))
			h.Write(b[:])
		}
		h.Write([]byte{0})
	}
	return string(h.Sum(nil))
}
