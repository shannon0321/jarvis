package knowledge

import (
	"context"
	"errors"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/knowledgeindex"
	"github.com/shannon0321/jarvis/server/internal/mcptrace"
)

// Clients give a tool call 180 s. A write keeps its own work, its waiting included, well inside
// that, leaving room for the rollback and index update that outlive a cancelled call.
const (
	writeBudget    = 140 * time.Second
	lockBudget     = 60 * time.Second
	rollbackBudget = 15 * time.Second
)

// ErrBusy is a write that gave up waiting for another one. Nothing was changed.
var ErrBusy = errors.New("knowledge_busy: another knowledge write is still running; retry shortly")

// The locks, in the order a writer takes them:
//
//   - Engine.access and the queue lock admit one writer at a time, in this process and across
//     processes. A writer keeps them for the whole operation, its network calls included. Readers
//     never touch them.
//   - store.lock, shared by writers, keeps the store from being rebound under one.
//   - The write lock covers only local changes to the checkout and the index. Readers try to share
//     it without waiting: while a writer has it they serve the last committed version instead.
//     A writer takes the pending lock first, and readers treat that as the write lock being taken,
//     so that a stream of them cannot keep it out.

// waiter is one operation's allowance for waiting on other writers.
type waiter struct{ left time.Duration }

// wait retries try until it reports done, the context ends or the allowance is spent. A try that
// goes on to work with what it waited for calls got first, so the work is not counted as waiting.
func (w *waiter) wait(ctx context.Context, try func(got func()) (done bool, err error)) error {
	start, counted := time.Now(), false
	got := func() {
		if !counted {
			counted = true
			spent := time.Since(start)
			w.left -= spent
			mcptrace.LockWait(ctx, spent)
		}
	}
	defer got()
	pause := time.Millisecond
	for {
		if err := ctx.Err(); err != nil {
			return waitError(err)
		}
		done, err := try(got)
		if done || err != nil {
			return err
		}
		if time.Since(start) >= w.left {
			return ErrBusy
		}
		select {
		case <-ctx.Done():
		case <-time.After(pause):
		}
		pause = min(pause*2, 25*time.Millisecond)
	}
}

// waitError names a write budget that ran out while waiting as busy; a cancellation stays itself.
func waitError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return ErrBusy
	}
	return err
}

// lock runs f holding the file lock, waiting for its holders.
func (w *waiter) lock(ctx context.Context, path string, exclusive bool, f func() error) error {
	var release func()
	err := w.wait(ctx, func(func()) (held bool, err error) {
		release, held, err = tryLock(path, exclusive)
		return held, err
	})
	if err != nil {
		return err
	}
	defer release()
	return f()
}

// snapshot runs f in the index's writer transaction, waiting for another writer's to end.
func (w *waiter) snapshot(ctx context.Context, idx *knowledgeindex.Index, f func(*knowledgeindex.Tx) error) error {
	var result error
	err := w.wait(ctx, func(got func()) (bool, error) {
		entered := false
		result = idx.Snapshot(ctx, func(tx *knowledgeindex.Tx) error {
			entered = true
			got()
			return f(tx)
		})
		return entered || !knowledgeindex.IsBusy(result), nil
	})
	if err != nil {
		return err
	}
	return result
}
