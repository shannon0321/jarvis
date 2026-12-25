package backoff

import (
	"context"
	"testing"
	"time"
)

func TestTheWaitDoublesAndASteadyRunResetsIt(t *testing.T) {
	t.Parallel()
	b := Backoff{First: time.Second, Max: 5 * time.Second, Steady: time.Minute}
	for i, step := range []struct{ ran, want time.Duration }{
		{0, time.Second}, {time.Second, 2 * time.Second}, {59 * time.Second, 4 * time.Second}, {0, 5 * time.Second},
		{0, 5 * time.Second}, {time.Minute, time.Second}, {0, 2 * time.Second},
	} {
		if got := b.After(step.ran); got != step.want {
			t.Errorf("step %d: %s after a run of %s, want %s", i, got, step.ran, step.want)
		}
	}
}

func TestASpreadWaitStaysWithinItsHalf(t *testing.T) {
	t.Parallel()
	b := Backoff{First: time.Second, Max: 4 * time.Second, Spread: true}
	for _, full := range []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 4 * time.Second} {
		if got := b.After(0); got < full/2 || got > full {
			t.Errorf("%s, want between %s and %s", got, full/2, full)
		}
	}
	if b.Reset(); b.After(0) > time.Second {
		t.Error("the wait did not start over")
	}
}

func TestSleepEndsWithItsContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	if !Sleep(ctx, time.Nanosecond) {
		t.Error("a sleep that ran out said its context ended")
	}
	cancel()
	if Sleep(ctx, time.Hour) {
		t.Error("a sleep outlived its context")
	}
}
