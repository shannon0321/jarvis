package listpace

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// fakeClock fires its timers when advanced past them, and tells when someone waits on one.
type fakeClock struct {
	mu      sync.Mutex
	now     time.Time
	timers  []fakeTimer
	waiting chan struct{} // one value per After
}

type fakeTimer struct {
	at time.Time
	c  chan time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Unix(1000, 0), waiting: make(chan struct{}, 16)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	t := fakeTimer{at: c.now.Add(d), c: make(chan time.Time, 1)}
	c.timers = append(c.timers, t)
	c.mu.Unlock()
	c.waiting <- struct{}{}
	return t.c
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	kept := c.timers[:0]
	for _, t := range c.timers {
		if !t.at.After(c.now) {
			t.c <- c.now
		} else {
			kept = append(kept, t)
		}
	}
	c.timers = kept
}

// builder is a build that waits to be let go, and reports each build's start.
type builder struct {
	started chan bool // notify of each build, as it starts
	release chan struct{}
}

func newBuilder() *builder {
	return &builder{started: make(chan bool, 64), release: make(chan struct{}, 64)}
}

func (b *builder) build(notify bool) {
	b.started <- notify
	<-b.release
}

func (b *builder) let() { b.release <- struct{}{} }

// A burst of asks during a build folds into one more build after it, which answers every one of them.
func TestAsksDuringABuildFoldIntoOneMore(t *testing.T) {
	t.Parallel()
	l := paced(newFakeClock())
	b := newBuilder()
	first := l.Ask(true, b.build)
	<-b.started
	var later []<-chan struct{}
	for range 20 {
		later = append(later, l.Ask(true, b.build))
	}
	if building, again, _ := l.State(); !building || !again {
		t.Fatalf("20 asks during a build: building %v, another after it %v; want both", building, again)
	}
	b.let()
	if notify := <-b.started; !notify {
		t.Fatal("the folded build lost the send's ask")
	}
	<-first
	b.let()
	for _, done := range later {
		<-done
	}
	if _, _, pushed := l.State(); pushed != 2 {
		t.Fatalf("%d builds for 21 asks, want 2", pushed)
	}
}

// Publish-only asks, a runtime's pushes in a streamed turn, start a build at most once a period: the next one waits
// for its turn, and every ask meanwhile joins it.
func TestPublishOnlyBuildsStartOncePerPeriod(t *testing.T) {
	t.Parallel()
	clock := newFakeClock()
	l := paced(clock)
	b := newBuilder()
	first := l.Ask(false, b.build)
	<-b.started
	b.let()
	<-first
	var asks []<-chan struct{}
	for range 12 {
		asks = append(asks, l.Ask(false, b.build))
	}
	<-clock.waiting // the build waits for its turn instead of starting
	select {
	case <-b.started:
		t.Fatal("a publish-only build started within the period of the last one")
	default:
	}
	clock.advance(time.Second)
	if notify := <-b.started; notify {
		t.Fatal("a publish-only build ran as a send's")
	}
	b.let()
	for _, done := range asks {
		<-done
	}
	if _, _, pushed := l.State(); pushed != 2 {
		t.Fatalf("%d builds, want 2: the first and one for the 12 asks after it", pushed)
	}
}

// A send's ask does not wait for a publish-only build's turn: it ends the wait and its build starts at once.
func TestASendEndsTheWaitForATurn(t *testing.T) {
	t.Parallel()
	clock := newFakeClock()
	l := paced(clock)
	b := newBuilder()
	first := l.Ask(false, b.build)
	<-b.started
	b.let()
	<-first
	publish := l.Ask(false, b.build)
	<-clock.waiting
	send := l.Ask(true, b.build)
	if notify := <-b.started; !notify {
		t.Fatal("the build a send ended the wait of did not send every changed field")
	}
	b.let()
	<-send
	<-publish
}

// A poller's tick does not build while an asked build runs or started within the period, nor while what the list
// reads is as at the last tick that built, for up to still; an empty key always builds.
func TestTickBuildsOnlyWhatMoved(t *testing.T) {
	t.Parallel()
	clock := newFakeClock()
	l := paced(clock)
	if !l.Tick("k1") {
		t.Fatal("the first tick did not build")
	}
	clock.advance(time.Second)
	if l.Tick("k1") {
		t.Fatal("a tick built with nothing moved")
	}
	if !l.Tick("k2") {
		t.Fatal("a tick did not build what moved")
	}
	clock.advance(time.Second)
	if !l.Tick("") {
		t.Fatal("a tick with something at work did not build")
	}
	if !l.Tick("k2") {
		t.Fatal("a tick after one at work did not build")
	}
	clock.advance(10 * time.Second)
	if !l.Tick("k2") {
		t.Fatal("an unchanged list was not built again after still")
	}

	b := newBuilder()
	asked := l.Ask(true, b.build)
	<-b.started
	if l.Tick("") {
		t.Fatal("a tick built while an asked build ran")
	}
	b.let()
	<-asked
	if l.Tick("") {
		t.Fatal("a tick built right after an asked build")
	}
	clock.advance(time.Second)
	if !l.Tick("") {
		t.Fatal("a tick a period after an asked build did not build")
	}
}

// Fingerprint moves with a file's size or time and with the parts, and is never empty.
func TestFingerprintMovesWithTheFiles(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(file, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := Fingerprint([]string{file}, "agents")
	if before == "" || before != Fingerprint([]string{file}, "agents") {
		t.Fatal("the fingerprint is empty or not stable")
	}
	if Fingerprint([]string{file}, "other") == before {
		t.Fatal("the parts do not count")
	}
	if err := os.WriteFile(file, []byte("{}\n{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if Fingerprint([]string{file}, "agents") == before {
		t.Fatal("a grown file left the fingerprint as it was")
	}
}

// The zero value, a bare test node's, folds asks as before and paces nothing: a publish-only build after another
// starts at once, and every tick builds.
func TestTheZeroValuePacesNothing(t *testing.T) {
	t.Parallel()
	var l Lists
	b := newBuilder()
	first := l.Ask(false, b.build)
	<-b.started
	later := l.Ask(false, b.build)
	if building, again, _ := l.State(); !building || !again {
		t.Fatalf("an ask during a build: building %v, another after it %v; want both", building, again)
	}
	b.let()
	<-first
	<-b.started // the next build starts with no wait for a turn
	b.let()
	<-later
	if !l.Tick("k") || !l.Tick("k") {
		t.Fatal("the zero value skipped a tick")
	}
}

func paced(clock Clock) *Lists {
	l := &Lists{}
	l.Pace(clock, time.Second, 10*time.Second)
	return l
}
