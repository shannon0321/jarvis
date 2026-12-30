package follow

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
)

func TestChannelAndExecutionShareOneWatch(t *testing.T) {
	ctx := t.Context()
	key := Key{Machine: "box", Session: "worker"}
	var calls []bool
	d := New(func(_ context.Context, _, _ string, on bool) error {
		calls = append(calls, on)
		return nil
	})
	for _, transition := range []struct {
		who subscriber
		on  bool
	}{{Channel, true}, {Execution, true}, {Channel, false}, {Execution, false}} {
		if err := d.Set(ctx, key, transition.who, transition.on); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(calls, []bool{true, false}) {
		t.Fatalf("transport requests = %v", calls)
	}
}

func TestRetryUnsettledWatch(t *testing.T) {
	key := Key{Machine: "box", Session: "worker"}
	calls := 0
	d := New(func(_ context.Context, _, _ string, _ bool) error {
		calls++
		if calls == 1 {
			return errors.New("not connected")
		}
		return nil
	})
	if err := d.Set(t.Context(), key, Execution, true); err == nil {
		t.Fatal("expected first watch to fail")
	}
	if err := d.Set(t.Context(), key, Channel, true); err != nil || calls != 2 {
		t.Fatalf("combined watch was not retried: %v (%d calls)", err, calls)
	}
}

// synctest fails a test that leaves a goroutine behind, so this also shows that an empty queue has none.
func TestQueueRunsAllWorkInOrderOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var q Queue
		var ran []int
		release := make(chan struct{})
		q.Put(func() {
			<-release
			q.Put(func() { ran = append(ran, 3) })
			ran = append(ran, 1)
		})
		synctest.Wait() // the first is running
		q.Put(func() { ran = append(ran, 2) })
		close(release)
		synctest.Wait()
		q.Put(func() { ran = append(ran, 4) }) // after it ran empty
		synctest.Wait()
		if !slices.Equal(ran, []int{1, 2, 3, 4}) {
			t.Fatalf("ran %v", ran)
		}
	})
}
