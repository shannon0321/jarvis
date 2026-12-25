package channels

import (
	"context"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/channel"
)

// RunQueue is the durable collection of turns awaiting delivery. Its caller
// serializes it with the channel binding generation and in-flight answers.
type RunQueue []*channel.Run

func (q *RunQueue) Add(r *channel.Run, answering map[string]bool) []*channel.Run {
	var folded []*channel.Run
	keep := (*q)[:0]
	for _, old := range *q {
		if old.Channel == r.Channel && old.MachineID == r.MachineID && old.SessionID == r.SessionID &&
			!answering[old.ID] && !old.Recalled && old.Ext["chat"] == r.Ext["chat"] &&
			old.Ext["thread"] == r.Ext["thread"] && old.Ext["clarify"] == "" && r.Ext["clarify"] == "" {
			folded = append(folded, old)
			r.Fold(old)
		} else {
			keep = append(keep, old)
		}
	}
	*q = append(keep, r)
	return folded
}

func (q RunQueue) Find(id string) *channel.Run {
	for _, r := range q {
		if r.ID == id {
			return r
		}
	}
	return nil
}

func (q RunQueue) Snapshot(id string) []channel.Run {
	var out []channel.Run
	for _, r := range q {
		if id == "" || r.Channel == id {
			out = append(out, *r)
		}
	}
	return out
}

func (q *RunQueue) RemoveChannel(id string) {
	*q = slices.DeleteFunc(*q, func(r *channel.Run) bool { return r.Channel == id })
}

func (q RunQueue) Waiting(id string, asks []*channel.Ask) channel.Waiting {
	var w channel.Waiting
	for _, r := range q {
		if r.Channel == id {
			w.Answers++
		}
	}
	for _, a := range asks {
		if a.Channel == id {
			w.Asks++
		}
	}
	return w
}

// Runs commits bindings and attaches the Manager's transcript watcher.
type Runs interface {
	InstallRun(*channel.Run, *uint64) (RunActivation, []*channel.Run)
	UnwatchedRuns() []*channel.Run
	RunSinkReady(context.Context, string) bool
	WatchRun(*channel.Run)
	TrackRun(*channel.Run)
	HeldRuns(machineID, sessionID string) []string
	FinishUnrelatedRun(string)
}

// RunActivation updates the progress sink for an installed run.
type RunActivation interface {
	Connect(context.Context)
	Folded(context.Context, *channel.Run)
	Typing(context.Context)
}

func (d *Domain) StartRun(r *channel.Run, generation *uint64) {
	if r.MachineID == "" || r.SessionID == "" {
		d.incoming.Logf("channels: %s: no conversation to follow", r.ID)
		return
	}
	activation, folded := d.runs.InstallRun(r, generation)
	if activation == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	activation.Connect(ctx)
	for _, old := range folded {
		activation.Folded(ctx, old)
	}
	d.runs.TrackRun(r)
	activation.Typing(ctx)
	go d.runs.WatchRun(r)
}

// ResumeRuns restores watchers for durable runs when their delivery channel is ready.
func (d *Domain) ResumeRuns() {
	lost := d.runs.UnwatchedRuns()
	if len(lost) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for _, r := range lost {
		if d.runs.RunSinkReady(ctx, r.Channel) {
			go d.runs.WatchRun(r)
		}
	}
}

func (d *Domain) EndHeldRuns(machine, session string) {
	for _, id := range d.runs.HeldRuns(machine, session) {
		d.runs.FinishUnrelatedRun(id)
	}
}
