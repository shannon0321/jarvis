package extmgr

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/connector"
)

// slowWriter's first write fails after a while; it notes how many writes ran at once.
type slowWriter struct {
	calls, now, most atomic.Int32
	entered          chan struct{}
	release          chan struct{}
}

func (w *slowWriter) GroupAppend(context.Context, connector.GroupAppend) (connector.InboxThing, error) {
	n := w.now.Add(1)
	defer w.now.Add(-1)
	for most := w.most.Load(); n > most && !w.most.CompareAndSwap(most, n); most = w.most.Load() {
	}
	if w.calls.Add(1) == 1 {
		w.entered <- struct{}{}
		<-w.release
		return connector.InboxThing{}, errors.New("the write failed")
	}
	time.Sleep(20 * time.Millisecond) // long enough for a caller with a lock of its own to come in beside this one
	return connector.InboxThing{}, nil
}

// Every caller of one append id shares one lock, also one that comes after a failed write while another still waits:
// the event is written once.
func TestOneAppendIDIsWrittenByOneCallerAtATime(t *testing.T) {
	h := &Manager{}
	w := &slowWriter{entered: make(chan struct{}, 1), release: make(chan struct{})}
	var done sync.WaitGroup
	call := func() {
		done.Go(func() { _, _ = h.groupAppendOnce(context.Background(), w, "append-1", connector.GroupAppend{}) })
	}
	call()
	<-w.entered
	call()                            // waits for the first
	time.Sleep(10 * time.Millisecond) // and is in the queue by now
	close(w.release)
	for w.calls.Load() < 2 {
		time.Sleep(time.Millisecond)
	}
	call() // the first is gone, the second is writing
	done.Wait()
	if w.most.Load() != 1 || w.calls.Load() != 2 {
		t.Fatalf("%d writes, %d of them at once; want the failed one and one more, one at a time", w.calls.Load(), w.most.Load())
	}
}
