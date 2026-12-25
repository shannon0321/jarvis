package follow

import (
	"context"
	"errors"
	"slices"
	"testing"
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
