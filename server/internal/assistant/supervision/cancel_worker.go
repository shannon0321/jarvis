package supervision

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

type CancellationTarget struct {
	Session                proto.Session
	CloseBusy, ArchiveBusy bool
}

type CancellationWorkers interface {
	ActiveTask(machine, session string) (string, bool)
	Target(context.Context, string, string) (CancellationTarget, error)
	CloseIdle(context.Context, proto.Session) (bool, error)
	Stop(context.Context, string, string) error
	EndCards(task, machine, session string)
	Archive(context.Context, string, proto.Session) error
}

// StopCancelledWorkers detaches cleanup from the review reply. Each terminal
// is stopped in turn and kept until inventory permits archiving its session.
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
	workers := d.cancellation
	short := textfmt.Short(session)
	if other, linked := workers.ActiveTask(machine, session); linked && other != task {
		d.logf("task %s cancelled: agent %s/%s works for %s now, left alone", task, machine, short, other)
		return
	}
	target, err := workers.Target(ctx, machine, session)
	if err != nil {
		workers.EndCards(task, machine, session)
		d.logf("task %s cancelled: agent %s/%s left alone: %v", task, machine, short, err)
		return
	}
	row := target.Session
	machine = row.MachineID
	closed := false
	if !target.CloseBusy {
		closed, err = workers.CloseIdle(ctx, row)
		if err != nil {
			d.logf("task %s cancelled: close agent %s/%s: %v", task, machine, short, err)
		}
	}
	if row.Status != proto.StatusOffline && !closed {
		if err := workers.Stop(ctx, machine, session); err != nil {
			d.logf("task %s cancelled: stop agent %s/%s: %v", task, machine, short, err)
		}
	}
	if other, linked := workers.ActiveTask(machine, session); linked && other != task {
		return
	}
	workers.EndCards(task, machine, session)
	for deadline := d.now().Add(30 * time.Second); ; d.pause(500 * time.Millisecond) {
		target, err := workers.Target(ctx, machine, session)
		if err != nil {
			d.logf("task %s cancelled: archive agent %s/%s: %v", task, machine, short, err)
			return
		}
		if other, linked := workers.ActiveTask(machine, session); linked && other != task {
			return
		}
		if !target.ArchiveBusy {
			if err := workers.Archive(ctx, task, target.Session); err != nil {
				d.logf("task %s cancelled: archive agent %s/%s: %v", task, machine, short, err)
			} else {
				d.logf("task %s cancelled: closed and archived agent %s/%s", task, machine, short)
			}
			return
		}
		if d.now().After(deadline) {
			d.logf("task %s cancelled: agent %s/%s still busy, left unarchived", task, machine, short)
			return
		}
	}
}
