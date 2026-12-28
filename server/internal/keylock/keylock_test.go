package keylock

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestOneHolderPerKeyAndNothingLeftBehind(t *testing.T) {
	t.Parallel()
	var m Map[string]
	counts := map[string]*int{"a": new(int), "b": new(int)}
	var wg sync.WaitGroup
	for range 50 {
		for key, n := range counts {
			wg.Go(func() {
				defer m.Lock(key)()
				*n++ // the race detector sees two holders of one key
			})
		}
	}
	wg.Wait()
	if *counts["a"] != 50 || *counts["b"] != 50 {
		t.Fatalf("counts = %d, %d", *counts["a"], *counts["b"])
	}
	if len(m.entries) != 0 {
		t.Fatalf("%d entries left with nobody holding them", len(m.entries))
	}
}

func TestTryLockNeitherWaitsNorDropsTheHoldersEntry(t *testing.T) {
	t.Parallel()
	var m Map[[2]string]
	key := [2]string{"machine", "session"}
	unlock := m.Lock(key)
	if _, ok := m.TryLock(key); ok {
		t.Fatal("took a held lock")
	}
	other, ok := m.TryLock([2]string{"machine", "other"})
	if !ok {
		t.Fatal("another key's lock was held")
	}
	other()
	if len(m.entries) != 1 {
		t.Fatalf("%d entries while one is held", len(m.entries))
	}
	unlock()
	again, ok := m.TryLock(key)
	if !ok {
		t.Fatal("a released lock stayed held")
	}
	again()
	if len(m.entries) != 0 {
		t.Fatalf("%d entries left", len(m.entries))
	}
}

func TestWaitingForAKeyHonorsTheContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var locks Map[string]
		release := locks.Lock("agent")
		defer release()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if _, err := locks.LockContext(ctx, "agent"); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("waiting for a busy Agent returned %v", err)
		}
	})
}
