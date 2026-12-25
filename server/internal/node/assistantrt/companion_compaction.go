package assistantrt

import (
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// CompanionCompaction tracks the runtime's evidence that an explicit compaction finished.
// The caller serializes state changes with that runtime's session inventory.
type CompanionCompaction struct {
	state     *proto.Compaction
	revision  int64
	turnError string
	sawWork   bool
	settled   chan string
}

func NewCompanionCompaction(row proto.Session, now time.Time) *CompanionCompaction {
	return &CompanionCompaction{
		revision: row.Rev, turnError: row.TurnError, settled: make(chan string, 1),
		state: &proto.Compaction{State: proto.CompactionRunning, StartedAt: now.UTC()},
	}
}

// State returns the current immutable assistant compaction status.
func (c *CompanionCompaction) State() *proto.Compaction { return c.state }

func (c *CompanionCompaction) Running() bool { return c.state.State == proto.CompactionRunning }

func (c *CompanionCompaction) Observe(row proto.Session) {
	if !c.Running() {
		return
	}
	switch row.Status {
	case proto.StatusWorking, proto.StatusBlocked:
		c.sawWork = true
	case proto.StatusIdle, proto.StatusDone:
		if c.sawWork || row.Rev != c.revision || row.TurnError != c.turnError {
			select {
			case c.settled <- row.TurnError:
			default:
			}
		}
	}
}

// Await waits for the session to settle, the owning runtime to leave, or the deadline.
func (c *CompanionCompaction) Await(disconnected <-chan struct{}, timeout time.Duration, lang i18n.Lang) string {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case failure := <-c.settled:
		return failure
	case <-disconnected:
		return i18n.T(lang, "rpc-errors.unreachable")
	case <-timer.C:
		return i18n.T(lang, "rpc-errors.timeout")
	}
}

func (c *CompanionCompaction) Finish(now time.Time, failure string) {
	finished := *c.state
	at := now.UTC()
	finished.FinishedAt = &at
	finished.State = proto.CompactionDone
	if failure != "" {
		finished.State, finished.Error = proto.CompactionFailed, failure
	}
	c.state = &finished
}
