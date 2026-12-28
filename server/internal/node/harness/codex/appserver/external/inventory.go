package external

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type ThreadReader interface {
	ReadThread(context.Context, string) (appserver.Thread, error)
}

type DeadlineClock interface {
	WithTimeout(context.Context, time.Duration) (context.Context, context.CancelFunc)
}

type ThreadRead struct {
	Thread appserver.Thread
	Err    error
	// Cut indicates that the refresh ended before the read ran or answered.
	Cut, Asked bool
}

// ReadLoaded threads concurrently under the refresh deadline. Each read gets
// its own budget so one slow thread cannot delay every subsequent thread.
func ReadLoaded(ctx context.Context, source ThreadReader, clock DeadlineClock, ids []string, wait time.Duration, workers int) []ThreadRead {
	results := make([]ThreadRead, len(ids))
	for i := range results {
		results[i].Cut = true
	}
	work := make(chan int)
	var wg sync.WaitGroup
	for range min(workers, len(ids)) {
		wg.Go(func() {
			for i := range work {
				if ctx.Err() != nil {
					continue
				}
				rctx, cancel := clock.WithTimeout(ctx, wait)
				thread, err := source.ReadThread(rctx, ids[i])
				cancel()
				results[i] = ThreadRead{Thread: thread, Err: err, Cut: err != nil && ctx.Err() != nil, Asked: true}
			}
		})
	}
dispatch:
	for i := range ids {
		select {
		case work <- i:
		case <-ctx.Done():
			break dispatch
		}
	}
	close(work)
	wg.Wait()
	return results
}

type ReadPriority struct {
	Status    string
	Read, Cut time.Time
}

// OrderReads serves running and blocked threads first, then rotates the
// remaining reads by their last completed read and deadline truncation.
func OrderReads(ids []string, priority func(string) ReadPriority) {
	slices.SortStableFunc(ids, func(a, b string) int {
		x, y := priority(a), priority(b)
		if x, y := busyStatus(x.Status), busyStatus(y.Status); x != y {
			if x {
				return -1
			}
			return 1
		}
		return cmp.Or(x.Read.Compare(y.Read), x.Cut.Compare(y.Cut))
	})
}

func busyStatus(status string) bool {
	return status == proto.StatusWorking || status == proto.StatusBlocked
}

type LoadedThread struct {
	Title                codex.ThreadTitle
	Parent, Status, Turn string
	Active               bool
}

// DescribeLoaded projects app-server metadata before the caller merges it with
// events observed during the read. An ended turn cannot be revived by a snapshot.
func DescribeLoaded(thread appserver.Thread, previousTurn, ended string) LoadedThread {
	out := LoadedThread{
		Title: thread.TitleInput(), Parent: thread.ParentThreadID,
		Status: proto.StatusDone, Active: thread.Status.Type == "active",
	}
	if out.Parent == "" && thread.IsSubagent() {
		out.Parent = "parent-managed"
	}
	if out.Active {
		out.Status = proto.StatusWorking
		out.Turn = previousTurn
	}
	if slices.Contains(thread.Status.ActiveFlags, "waitingOnApproval") || slices.Contains(thread.Status.ActiveFlags, "waitingOnUserInput") {
		out.Status = proto.StatusBlocked
	}
	for _, candidate := range thread.Turns {
		if candidate.Status == "inProgress" && candidate.ID != ended {
			out.Turn = candidate.ID
		}
	}
	return out
}
