package external

import (
	"context"
	"errors"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"
)

const (
	RefreshWait = 20 * time.Second
	ReadWait    = 5 * time.Second
	readWorkers = 4
)

// LoadedInventory tracks read order and backoff for a single app-server connection.
// Its owner serializes refreshes. The zero value can read its first inventory.
type LoadedInventory struct {
	seen map[string]loadedReadState
}

type loadedReadState struct {
	ephemeral           bool
	read, cut, timedOut time.Time
	failures            int
}

type LoadedPlan struct {
	Loaded         []string
	reads, waiting []string
	ephemeral      int
	at             time.Time
}

type LoadedSnapshot struct {
	Threads                                          []appserver.Thread
	Retained                                         []string
	Failed, Reads, TimedOut, Cut, Waiting, Ephemeral int
	FirstError                                       error
}

// Plan skips already identified background jobs and defers reads still in backoff.
func (i *LoadedInventory) Plan(ids []string, now time.Time, status func(string) string) LoadedPlan {
	plan := LoadedPlan{at: now}
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if _, duplicate := seen[id]; duplicate || !nodeclient.ValidSessionID(id) {
			continue
		}
		seen[id] = struct{}{}
		plan.Loaded = append(plan.Loaded, id)
		state := i.seen[id]
		switch {
		case state.ephemeral:
			plan.ephemeral++
		case state.failures > 0 && now.Sub(state.timedOut) < appserver.RetryWait(state.failures)-appserver.RetrySlack:
			plan.waiting = append(plan.waiting, id)
		default:
			plan.reads = append(plan.reads, id)
		}
	}
	OrderReads(plan.reads, func(id string) ReadPriority {
		state := i.seen[id]
		return ReadPriority{Status: status(id), Read: state.read, Cut: state.cut}
	})
	return plan
}

type InventoryClock interface {
	DeadlineClock
	Now() time.Time
}

// Read keeps the last row for an interrupted read and forgets threads absent
// from the loaded list. An interrupted refresh does not reset retry history.
func (i *LoadedInventory) Read(ctx context.Context, source ThreadReader, clock InventoryClock, plan LoadedPlan, wait time.Duration) LoadedSnapshot {
	results := ReadLoaded(ctx, source, clock, plan.reads, wait, readWorkers)
	ended := clock.Now()
	snapshot := LoadedSnapshot{Reads: len(plan.reads), Waiting: len(plan.waiting), Ephemeral: plan.ephemeral, Retained: plan.waiting}
	next := make(map[string]loadedReadState, len(plan.Loaded))
	for _, id := range plan.Loaded {
		next[id] = i.seen[id]
	}
	for n, id := range plan.reads {
		state, result := next[id], results[n]
		if result.Asked && result.Cut && state.cut.Before(plan.at) {
			state.cut = plan.at
		}
		if result.Asked && !result.Cut && state.read.Before(plan.at) {
			state.read = plan.at
		}
		if result.Cut || result.Err != nil {
			snapshot.Retained = append(snapshot.Retained, id)
			if result.Cut {
				snapshot.Cut++
			} else {
				if snapshot.Failed == 0 {
					snapshot.FirstError = result.Err
				}
				snapshot.Failed++
				if errors.Is(result.Err, context.DeadlineExceeded) {
					snapshot.TimedOut++
					state.timedOut, state.failures = ended, state.failures+1
				} else {
					state.timedOut, state.failures = time.Time{}, 0
				}
			}
		} else {
			state.timedOut, state.failures = time.Time{}, 0
			thread := result.Thread
			if thread.ID == id {
				state.ephemeral = thread.Ephemeral
				if !thread.Ephemeral && thread.Status.Type != "notLoaded" {
					snapshot.Threads = append(snapshot.Threads, thread)
				}
			}
		}
		next[id] = state
	}
	i.seen = next
	return snapshot
}
