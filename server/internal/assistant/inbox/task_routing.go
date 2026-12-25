package inbox

import (
	"context"
	"sync"
	"sync/atomic"
)

// TaskLinks applies links through the Manager's Inbox and to-do transaction boundary.
type TaskLinks interface {
	LinkTasks(context.Context)
}

type taskPass struct {
	mu    sync.Mutex
	again atomic.Bool
}

func (p *taskPass) schedule(ctx context.Context, run func(context.Context)) {
	p.again.Store(true)
	if !p.mu.TryLock() {
		return
	}
	ctx = context.WithoutCancel(ctx)
	go func() {
		for {
			for p.again.Swap(false) {
				run(ctx)
			}
			p.mu.Unlock()
			// A trigger can arrive while the previous pass releases the lock.
			if !p.again.Load() || !p.mu.TryLock() {
				return
			}
		}
	}()
}

func (d *Domain) ForwardSoon(ctx context.Context) {
	d.earlyForward.schedule(ctx, d.Forward)
}

func (d *Domain) RouteTasks(ctx context.Context) {
	if d.deps.TaskLinks == nil {
		return
	}
	d.routing.schedule(ctx, func(ctx context.Context) {
		d.Forward(ctx)
		d.deps.TaskLinks.LinkTasks(ctx)
	})
}

func (d *Domain) WaitForTaskRouting() {
	unlock := d.LockTaskRouting()
	unlock()
}

// LockTaskRouting lets synchronous book operations exclude background routing.
func (d *Domain) LockTaskRouting() func() {
	d.routing.mu.Lock()
	return d.routing.mu.Unlock
}
