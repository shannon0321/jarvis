// Package nodestate orders and persists a machine's asynchronous state writes.
package nodestate

import (
	"context"
	"errors"
	"sync"
	"time"
)

const MaxPending = 64
const maxBytes = 16 << 20
const retryAfter = time.Second

var ErrPending = errors.New("node state persistence has a pending write error")

type Dependencies[T any] struct {
	Persist  func(context.Context, T) error
	Timeout  time.Duration
	After    func(time.Duration) <-chan time.Time
	Start    func(func()) // runs asynchronously under the manager's worker lifecycle
	Stopping func() bool
}

type entry[T any] struct {
	value T
	bytes int
}

// Writer retains admitted writes for one machine across connections.
type Writer[T any] struct {
	deps    Dependencies[T]
	admit   sync.Mutex
	mu      sync.Mutex
	jobs    []entry[T]
	bytes   int
	done    uint64
	running bool
	failed  bool
	changed chan struct{}
}

func New[T any](deps Dependencies[T]) *Writer[T] { return &Writer[T]{deps: deps} }

func (w *Writer[T]) changeSignal() <-chan struct{} {
	if w.changed == nil {
		w.changed = make(chan struct{})
	}
	return w.changed
}

func (w *Writer[T]) signalChange() {
	if w.changed != nil {
		close(w.changed)
		w.changed = nil
	}
}

// Submit admits one write. At capacity it backpressures the caller in stream
// order until a slot opens or shutdown cancels admission.
func (w *Writer[T]) Submit(ctx context.Context, value T, size int, saturated func()) bool {
	w.admit.Lock()
	defer w.admit.Unlock()
	for {
		w.mu.Lock()
		if ctx.Err() != nil || w.deps.Stopping() {
			w.mu.Unlock()
			return false
		}
		// One large valid record can occupy the queue alone.
		if len(w.jobs) < MaxPending && (len(w.jobs) == 0 || w.bytes+size <= maxBytes) {
			w.jobs = append(w.jobs, entry[T]{value, size})
			w.bytes += size
			if !w.running {
				w.running = true
				w.deps.Start(func() { w.write(ctx) })
			}
			w.mu.Unlock()
			return true
		}
		changed := w.changeSignal()
		w.mu.Unlock()
		if saturated != nil {
			saturated()
			saturated = nil
		}
		select {
		case <-ctx.Done():
		case <-changed:
		}
	}
}

func (w *Writer[T]) write(ctx context.Context) {
	for {
		w.mu.Lock()
		if len(w.jobs) == 0 || ctx.Err() != nil {
			w.running = false
			w.failed = len(w.jobs) > 0
			w.signalChange()
			w.mu.Unlock()
			return
		}
		job := w.jobs[0]
		w.mu.Unlock()
		attempt, cancel := context.WithTimeout(ctx, w.deps.Timeout)
		err := w.deps.Persist(attempt, job.value)
		cancel()
		w.mu.Lock()
		w.failed = err != nil
		if err == nil {
			w.jobs[0] = entry[T]{}
			w.jobs, w.bytes, w.done = w.jobs[1:], w.bytes-job.bytes, w.done+1
		}
		w.signalChange()
		w.mu.Unlock()
		if err != nil {
			select {
			case <-ctx.Done():
			case <-w.deps.After(min(retryAfter, w.deps.Timeout)):
			}
		}
	}
}

// Wait fences the writes admitted when the call arrived. Failed writes remain
// queued. An RPC can report failure immediately, while shutdown can await retry.
func (w *Writer[T]) Wait(ctx context.Context, failOnWriteError bool) error {
	w.mu.Lock()
	through := w.done + uint64(len(w.jobs))
	for w.done < through {
		if w.failed && failOnWriteError {
			w.mu.Unlock()
			return ErrPending
		}
		changed := w.changeSignal()
		w.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
		w.mu.Lock()
	}
	w.mu.Unlock()
	return nil
}
