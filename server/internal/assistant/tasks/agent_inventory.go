package tasks

import (
	"context"
	"errors"
	"iter"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// AgentLink is an active task link. Supervisor links count for inventory
// reachability and are hidden from the task's list of workers.
type AgentLink struct {
	Machine, Session string
	Supervisor       bool
}

type SessionReader func(context.Context, string) ([]proto.Session, error)

func LinkedSessions(ctx context.Context, links iter.Seq[AgentLink], list SessionReader) []proto.Session {
	var agents []proto.Session
	for link := range links {
		if link.Supervisor {
			continue
		}
		rows, err := list(ctx, link.Machine)
		if err != nil {
			continue
		}
		if i := slices.IndexFunc(rows, func(row proto.Session) bool { return row.SessionID == link.Session }); i >= 0 {
			agents = append(agents, rows[i])
		}
	}
	return agents
}

// AgentReach sets one budget for reading the inventory of all linked machines.
type AgentReach struct {
	Attempts     int
	Backoff, Max time.Duration
}

// ReachLinkedSessions reports whether all linked machines answered. A
// definitively removed machine answers with an empty list.
func ReachLinkedSessions(ctx context.Context, links iter.Seq[AgentLink], policy AgentReach, list SessionReader) ([]proto.Session, bool) {
	ctx, cancel := context.WithTimeout(ctx, policy.Max)
	defer cancel()
	inventory := make(map[string][]proto.Session)
	reached := true
	for link := range links {
		if _, read := inventory[link.Machine]; read {
			continue
		}
		rows, known := reachSessions(ctx, link.Machine, policy, list)
		inventory[link.Machine] = rows
		reached = reached && known
	}
	return LinkedSessions(ctx, links, func(_ context.Context, machine string) ([]proto.Session, error) {
		return inventory[machine], nil
	}), reached
}

func reachSessions(ctx context.Context, machine string, policy AgentReach, list SessionReader) ([]proto.Session, bool) {
	backoff := policy.Backoff
	for attempt := 0; ; attempt++ {
		rows, err := list(ctx, machine)
		if err == nil {
			return rows, true
		}
		if errors.Is(err, assistantwire.ErrNoDevice) {
			return nil, true
		}
		if attempt+1 >= policy.Attempts || ctx.Err() != nil || !waitFor(ctx, backoff) {
			return nil, false
		}
		backoff *= 2
	}
}

// NeedsOwner returns unknown if any worker machine failed to answer.
func NeedsOwner(agents []proto.Session, reached bool) (waits, known bool) {
	if !reached {
		return false, false
	}
	for _, agent := range agents {
		if agent.State == proto.StateNeedsYou || agent.PendingInteractions > 0 || agent.AwaitsReply {
			return true, true
		}
	}
	return false, true
}
