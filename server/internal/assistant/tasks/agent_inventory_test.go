package tasks

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestTaskAgentInventoryDistinguishesOfflineAndRemoved(t *testing.T) {
	t.Parallel()
	links := []AgentLink{
		{Machine: "worker", Session: "owner-question"},
		{Machine: "worker", Session: "supervisor", Supervisor: true},
		{Machine: "other", Session: "other-agent"},
	}
	reads := map[string]int{}
	read := func(_ context.Context, machine string) ([]proto.Session, error) {
		reads[machine]++
		if machine == "other" {
			return nil, errors.New("test transport failure")
		}
		return []proto.Session{{SessionID: "owner-question", AwaitsReply: true}, {SessionID: "supervisor"}}, nil
	}
	policy := AgentReach{Attempts: 1, Max: time.Minute}
	workers, reached := ReachLinkedSessions(t.Context(), slices.Values(links), policy, read)
	if !maps.Equal(reads, map[string]int{"worker": 1, "other": 1}) || len(workers) != 1 || workers[0].SessionID != "owner-question" {
		t.Fatalf("inventory reads=%v workers=%v", reads, workers)
	}
	if waits, known := NeedsOwner(workers, reached); waits || known {
		t.Fatalf("an unreachable node gives waits=%v known=%v", waits, known)
	}

	workers, reached = ReachLinkedSessions(t.Context(), slices.Values(links), policy, func(ctx context.Context, machine string) ([]proto.Session, error) {
		if machine == "other" {
			return nil, assistantwire.ErrNoDevice
		}
		return read(ctx, machine)
	})
	if waits, known := NeedsOwner(workers, reached); !waits || !known {
		t.Fatalf("a removed node gives waits=%v known=%v", waits, known)
	}
}
