package terminal

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// StopObservation is scoped to the original session and pane.
type StopObservation struct {
	Running, Codex bool
}

type StopSession interface {
	Interrupt(context.Context) bool
	Observe(context.Context) (StopObservation, error)
}

// Stop tries the native turn interrupt before quitting the CLI. Follow-up keys
// are sent only while the original Codex still owns the pane, within its exit
// confirmation window.
func (t Terminal) Stop(ctx context.Context, pane, status string, wait time.Duration, session StopSession) (bool, error) {
	interrupted := session.Interrupt(ctx)
	extra := 1
	if !interrupted && (status == proto.StatusWorking || status == proto.StatusBlocked) {
		extra = 2
	}
	_ = t.pane.Keys(ctx, pane, "ctrl+c")
	t.clock.Sleep(200 * time.Millisecond)
	if err := t.pane.Keys(ctx, pane, "ctrl+c"); err != nil {
		return false, err
	}
	var extraAt time.Time
	if wait >= 400*time.Millisecond {
		extraAt = t.clock.Now().Add(250 * time.Millisecond)
	}
	for deadline := t.clock.Now().Add(wait); ; {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		observed, err := session.Observe(ctx)
		if err == nil {
			if !observed.Running {
				return true, nil
			}
			if extra > 0 && !extraAt.IsZero() && !t.clock.Now().Before(extraAt) {
				extra--
				extraAt = t.clock.Now().Add(250 * time.Millisecond)
				if observed.Codex {
					_ = t.pane.Keys(ctx, pane, "ctrl+c")
				}
			}
		}
		if t.clock.Now().After(deadline) {
			return false, nil
		}
		t.clock.Sleep(250 * time.Millisecond)
	}
}
