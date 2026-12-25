// Package reminders schedules Todo notifications and claims each due time once.
package reminders

import (
	"context"
	"slices"
	"time"
)

const idle = time.Minute

type Due struct {
	ID string
	At time.Time
}

type Index interface {
	Ready(context.Context) bool
	Pending(now time.Time) (due []Due, next time.Time)
	Record(ctx context.Context, due Due, notifiedAt time.Time) (Reminder, bool)
}

type Store interface {
	ClaimTodoReminder(ctx context.Context, id string, dueAt, notifiedAt time.Time) (bool, error)
}

type Dependencies struct {
	Index   Index
	Store   func() Store
	Standby func(context.Context) bool
	Notify  func(context.Context, Due, Reminder, time.Time)
	Now     func() time.Time
	Log     func(string, ...any)
}

type Domain struct {
	index   Index
	store   func() Store
	standby func(context.Context) bool
	notify  func(context.Context, Due, Reminder, time.Time)
	now     func() time.Time
	log     func(string, ...any)
	wake    chan struct{}
}

func New(d Dependencies) *Domain {
	return &Domain{index: d.Index, store: d.Store, standby: d.Standby, notify: d.Notify,
		now: d.Now, log: d.Log, wake: make(chan struct{}, 1)}
}

func (d *Domain) Wake() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

func (d *Domain) Run(ctx context.Context) {
	for {
		wait := idle
		if d.index.Ready(ctx) {
			if next := d.DeliverDue(ctx, d.now()); !next.IsZero() {
				wait = min(wait, max(next.Sub(d.now()), 50*time.Millisecond))
			}
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-d.wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// DeliverDue claims and delivers the current reminders in time order. It returns
// the next scheduled time, or zero when there are no pending future reminders.
func (d *Domain) DeliverDue(ctx context.Context, now time.Time) time.Time {
	due, next := d.index.Pending(now)
	if len(due) == 0 || d.standby(ctx) {
		return next
	}
	slices.SortFunc(due, func(a, b Due) int { return a.At.Compare(b.At) })
	for _, item := range due {
		d.deliver(ctx, item, now)
	}
	return next
}

func (d *Domain) deliver(ctx context.Context, due Due, now time.Time) {
	stamp := now.UTC()
	claimed := true
	if st := d.store(); st != nil {
		ok, err := st.ClaimTodoReminder(ctx, due.ID, due.At, stamp)
		if err != nil {
			d.log("todo %s: reminder: %v", due.ID, err)
			return
		}
		claimed = ok
	}
	if reminder, recorded := d.index.Record(ctx, due, stamp); recorded && claimed {
		d.notify(ctx, due, reminder, now)
	}
}
