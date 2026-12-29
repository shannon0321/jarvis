package tasks

import (
	"context"
	"maps"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type SeatStore interface {
	BeginTaskSeatLaunch(context.Context, managerstore.TaskSeatLaunch) error
	TaskSeatLaunch(context.Context, string) (managerstore.TaskSeatLaunch, error)
	TaskSeatLaunches(context.Context) ([]managerstore.TaskSeatLaunch, error)
	EndTaskSeatLaunch(context.Context, managerstore.TaskSeatLaunch) error
}

// SeatSession reports whether c is the session launch brought up: under the ID the launch asked for, or recorded by its
// computer for the launch when the session has an ID of its own.
func SeatSession(launch managerstore.TaskSeatLaunch, c proto.Session) bool {
	created := c.CreationID()
	return c.SessionID == launch.Agent.SessionID ||
		created != "" && (created == launch.Agent.SessionID || created == launch.LaunchID)
}

func (d *Domain) seatLedger() SeatStore {
	if d.seatStore == nil {
		return nil
	}
	return d.seatStore()
}

func (d *Domain) BeginSeatLaunch(ctx context.Context, launch managerstore.TaskSeatLaunch) error {
	if store := d.seatLedger(); store != nil {
		return store.BeginTaskSeatLaunch(ctx, launch)
	}
	d.startsMu.Lock()
	defer d.startsMu.Unlock()
	todo := launch.Agent.TodoID
	if _, exists := d.seatLaunches[todo]; exists {
		return managerstore.ErrBindingChanged
	}
	d.seatLaunches[todo] = launch
	return nil
}

func (d *Domain) SeatLaunch(ctx context.Context, todo string) (managerstore.TaskSeatLaunch, error) {
	if store := d.seatLedger(); store != nil {
		return store.TaskSeatLaunch(ctx, todo)
	}
	d.startsMu.Lock()
	defer d.startsMu.Unlock()
	return d.seatLaunches[todo], nil
}

// SeatLaunches are the reserved launches whose outcome is still open.
func (d *Domain) SeatLaunches(ctx context.Context) ([]managerstore.TaskSeatLaunch, error) {
	if store := d.seatLedger(); store != nil {
		return store.TaskSeatLaunches(ctx)
	}
	d.startsMu.Lock()
	defer d.startsMu.Unlock()
	return slices.Collect(maps.Values(d.seatLaunches)), nil
}

func (d *Domain) EndSeatLaunch(ctx context.Context, launch managerstore.TaskSeatLaunch) error {
	if store := d.seatLedger(); store != nil {
		return store.EndTaskSeatLaunch(ctx, launch)
	}
	d.startsMu.Lock()
	defer d.startsMu.Unlock()
	todo := launch.Agent.TodoID
	if d.seatLaunches[todo].Agent.SessionID == launch.Agent.SessionID {
		delete(d.seatLaunches, todo)
	}
	return nil
}
