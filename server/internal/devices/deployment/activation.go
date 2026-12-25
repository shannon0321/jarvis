package deployment

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// Wait keeps a staged deployment pending until the target serves or an
// authoritative failure arrives. The probe owns each transport observation.
func Wait(ctx context.Context, failed <-chan error, probe func() (bool, error)) error {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		done, err := probe()
		if done || err != nil {
			return err
		}
		select {
		case err := <-failed:
			return err
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func ReadStaged(ctx context.Context, peer *rpc.Peer) (proto.NodeUpdateStatus, error) {
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var status proto.NodeUpdateStatus
	err := peer.Call(probe, "node.update.status", nil, &status)
	return status, err
}

// SessionAtWork: the old commit check (nodes before node_update_idle) refuses while s is at work, and a node's reload
// waits on the same (proto.Session.AtWork).
func SessionAtWork(s proto.Session) bool { return s.AtWork() }

func ActiveCount(sessions []proto.Session) *int {
	count := 0
	for _, session := range sessions {
		if SessionAtWork(session) {
			count++
		}
	}
	return &count
}
