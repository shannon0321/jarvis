package sessions

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// InventorySources connects the terminal, runtime and saved session inventories to one
// list rebuild. Its lookup snapshots belong to the rebuild, so concurrent lists can coexist.
type InventorySources interface {
	AppendLive(context.Context, []proto.Session, map[string]bool, bool) ([]proto.Session, time.Time)
	AppendPending([]proto.Session, map[string]bool) []proto.Session
	AppendRuntime([]proto.Session, map[string]bool) ([]proto.Session, int)
	AppendNative([]proto.Session, map[string]bool) []proto.Session
	AppendResting(context.Context, []proto.Session, map[string]bool) []proto.Session
	JoinEngineHistory([]proto.Session) map[string]bool
	ObserveRunning(*proto.Session)
	ScopeAllows(cwd string) bool
	ListBlocked(id, cwd string) bool
	ToolLoop(id string) *proto.ToolLoop
	DecorateKeptRow(*proto.Session)
	FinalizeRows(context.Context, []proto.Session, time.Time) []proto.Session
}

// List builds the unified inventory in source priority order.
func (d *Domain) List(ctx context.Context, source InventorySources, refresh bool) []proto.Session {
	// Size one list from the last pass and compact it in place. Source adapters append directly to it.
	size := int(d.listRows.Load())
	out := make([]proto.Session, 0, size+4)
	seen := make(map[string]bool, size)
	out, now := source.AppendLive(ctx, out, seen, refresh)
	out = source.AppendPending(out, seen)
	out, peak := source.AppendRuntime(out, seen)
	out = source.AppendNative(out, seen)
	out = source.AppendResting(ctx, out, seen)
	d.listRows.Store(int32(max(peak, len(out))))

	// A conversation that moved between Claude Code and Codex is one row, the session running it now: the sessions it
	// ran in before are left out (engine_switch.go).
	earlier := source.JoinEngineHistory(out)
	// The rows kept move down over the dropped ones, in order.
	j := 0
	for i := range out {
		s := &out[i]
		if !s.Assistant && s.PaneID != "" && s.Status != proto.StatusOffline && s.Status != proto.StatusInterrupted {
			source.ObserveRunning(s)
		}
		if earlier[s.SessionID] || !source.ScopeAllows(s.Cwd) {
			continue
		}
		if source.ListBlocked(s.SessionID, s.Cwd) {
			continue
		}
		if s.Status == proto.StatusWorking && (s.Agent == "" || s.Agent == "claude" || s.Agent == "codex") {
			s.ToolLoop = source.ToolLoop(s.SessionID)
		}
		source.DecorateKeptRow(s)
		if j != i {
			out[j] = *s
		}
		j++
	}
	clear(out[j:])
	if j == 0 {
		// No row kept is nil, as the list always was: sessions.changed and sessions.list say null, not [], and the manager
		// takes [] from a sessions.list as a list emptied (devices.go), null as none given.
		return nil
	}
	return source.FinalizeRows(ctx, out[:j], now)
}
