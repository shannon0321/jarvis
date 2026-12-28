package supervision

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

type CancellationWorkers interface {
	Cancel(context.Context, string, string) error
}

// StopCancelledWorkers detaches turn and card cleanup from the review reply.
func (d *Domain) StopCancelledWorkers(ctx context.Context, task string, workers []LeaderTarget) {
	if len(workers) == 0 {
		return
	}
	ctx = context.WithoutCancel(ctx)
	go func() {
		for _, w := range workers {
			d.StopCancelledWorker(ctx, task, w.Machine, w.Session)
		}
	}()
}

func (d *Domain) StopCancelledWorker(ctx context.Context, task, machine, session string) {
	if err := d.cancellation.Cancel(ctx, machine, session); err != nil {
		d.logf("task %s cancelled: interrupt agent %s/%s: %v", task, machine, textfmt.Short(session), err)
	}
}
