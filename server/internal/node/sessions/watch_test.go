package sessions

import (
	"context"
	"sync"
	"testing"
	"time"
)

type watchTestClock struct{ ticks chan time.Time }

func (c watchTestClock) After(time.Duration) <-chan time.Time { return nil }

func (c watchTestClock) Ticker(time.Duration) (<-chan time.Time, func()) {
	return c.ticks, func() {}
}

type watchTestFeed struct {
	ticked chan int
	ended  chan struct{}
}

func (f *watchTestFeed) Tick(tick int) { f.ticked <- tick }
func (f *watchTestFeed) End()          { close(f.ended) }

func TestUnwatchCancelsOnlyItsRegistration(t *testing.T) {
	t.Parallel()
	ticks := make(chan time.Time)
	d := New(Dependencies{NodeLock: &sync.Mutex{}, WatchClock: watchTestClock{ticks}, EvictFiles: func() {}})
	open := func() (*Watch, *watchTestFeed) {
		t.Helper()
		feed := &watchTestFeed{ticked: make(chan int, 1), ended: make(chan struct{})}
		w, err := d.OpenWatch(t.Context(), "session", false, func(context.Context) WatchFeed { return feed })
		if w == nil || err != nil {
			t.Fatalf("open watch: %v", err)
		}
		return w, feed
	}
	_, first := open()
	duplicate, err := d.OpenWatch(t.Context(), "session", false, func(context.Context) WatchFeed {
		t.Fatal("duplicate watch called setup")
		return nil
	})
	if duplicate != nil || err != nil {
		t.Fatalf("duplicate watch: %v, %v", duplicate, err)
	}
	d.Unwatch("session")
	w, second := open()
	defer func() {
		d.Unwatch("session")
		ticks <- time.Time{} // let the pump observe that its last watch was removed
	}()
	<-first.ended
	if !d.Watched("session") {
		t.Fatal("the old watch ended the replacement")
	}
	w.Arm()
	ticks <- time.Time{}
	if tick := <-second.ticked; tick != 1 {
		t.Fatalf("first tick of rewatch = %d", tick)
	}
}
