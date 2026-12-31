package agyruntime

import (
	"context"
	"errors"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// branch forks a conversation into a new session. The CLI copies the whole
// conversation, so a fork starts from its latest reply. It cannot rewind.
func (r *Runtime) branch(ctx context.Context, s row, method string, p parameters) (any, error) {
	if method == "session.rewind" {
		return nil, &rpc.Error{Code: "rewind_unsupported", Message: "Antigravity cannot rewind a conversation"}
	}
	r.mu.Lock()
	pending := r.pending[s.SessionID] != nil
	r.mu.Unlock()
	if running(s) || pending {
		return nil, &rpc.Error{Code: "fork_turn_running"}
	}
	current, input, flight, err := r.lockTurnRPC(ctx, s.SessionID)
	if err != nil {
		return nil, err
	}
	defer r.finishTurnRPC(s.SessionID, flight)
	s, ctx = current, input
	if running(s) {
		return nil, &rpc.Error{Code: "fork_turn_running"}
	}
	if !s.forkable() {
		return nil, &rpc.Error{Code: "fork_unsupported"}
	}
	if s.ForkHistory == forkInvokedSubagents {
		return nil, &rpc.Error{Code: "fork_subagents"}
	}
	history, err := r.cfg.History(s.Conversation)
	if err != nil {
		return nil, err
	}
	items := history.Items()
	switch historyForkState(items) {
	case forkInvokedSubagents:
		r.blockFork(s)
		return nil, &rpc.Error{Code: "fork_subagents"}
	case forkEmpty:
		return nil, &rpc.Error{Code: "fork_mismatch"}
	}
	index, err := branchStep(items, p)
	if err != nil {
		return nil, err
	}
	if !latestTurn(items, index) {
		return nil, &rpc.Error{Code: "fork_unsupported", Message: "Antigravity can fork a conversation only from its latest reply"}
	}
	n, err := r.attach(ctx, s, r.profileFor(s), matchProfile)
	if err != nil {
		return nil, err
	}
	id, err := n.fork(ctx, s.Cwd)
	if err != nil {
		return nil, err
	}
	if !isUUID(id) || id == s.Conversation {
		return nil, errors.New("Antigravity returned an invalid fork")
	}
	// The fork runs in a server of its own once it is sent a message.
	if err := n.conn.Call(ctx, acp.MethodSessionClose, acp.SessionID{SessionID: id}, nil); err != nil {
		r.cfg.Logf("agy: release forked conversation: %v", err)
	}
	now := time.Now().UTC()
	fork := row{nativeRow: nativeRow{Conversation: id, Window: s.Window, ForkHistory: forkHasReply}, sessionRow: sessionRow{
		SessionID: "agy-" + id, Cwd: s.Cwd, Agent: s.Agent, Launcher: s.Launcher, WorkspaceID: s.WorkspaceID,
		Title: s.Title, TitleSource: s.TitleSource, Status: proto.StatusIdle, UpdatedAt: now, StartedByPersona: true,
		Model: s.Model, Effort: s.Effort, PermissionMode: s.PermissionMode,
	}}
	fork.SetStartedAt(now)
	if err := r.update(fork); err != nil {
		return nil, err
	}
	return map[string]any{"session_id": fork.SessionID, "session": r.listRow(fork)}, nil
}

type forkHistory uint8

const (
	forkUnknown forkHistory = iota
	forkEmpty
	forkHasReply
	forkInvokedSubagents
)

func historyForkState(items []proto.Item) forkHistory {
	state := forkEmpty
	for _, item := range items {
		if item.Facets != nil && (item.Facets.Native != nil && item.Facets.Native.Name == "invoke_subagent" ||
			item.Facets.Subagent != nil && item.Facets.Subagent.Relation == proto.SubagentRelationSpawn) {
			return forkInvokedSubagents
		}
		if item.Role == "assistant" && item.Kind == proto.KindText {
			state = forkHasReply
		}
	}
	return state
}

func (r *Runtime) loadForkHistory(ctx context.Context) {
	if r.cfg.History == nil {
		return
	}
	r.mu.Lock()
	var cold []row
	for _, s := range r.sessions {
		if s.StartedByPersona && !s.Main && !s.IsSubagent && s.ForkHistory == forkUnknown {
			cold = append(cold, s)
		}
	}
	r.mu.Unlock()
	known := make(map[string]forkHistory, len(cold))
	for _, s := range cold {
		if ctx.Err() != nil {
			break
		}
		history, err := r.cfg.History(s.Conversation)
		if err == nil {
			known[s.SessionID] = historyForkState(history.Items())
		}
	}
	r.mu.Lock()
	for id, state := range known {
		if s, ok := r.sessions[id]; ok && s.ForkHistory == forkUnknown {
			s.ForkHistory = state
			r.sessions[id] = s
		}
	}
	if len(known) > 0 {
		if err := r.saveInventoryLocked(); err != nil {
			r.cfg.Logf("agy: save fork capabilities: %v", err)
		}
	}
	r.mu.Unlock()
	r.publish()
}

func (r *Runtime) blockFork(s row) {
	r.mu.Lock()
	row, ok := r.sessions[s.SessionID]
	if ok && row.Conversation == s.Conversation && row.ForkHistory != forkInvokedSubagents {
		row.ForkHistory = forkInvokedSubagents
		if err := r.persistLocked(row); err != nil {
			r.sessions[s.SessionID] = row
			r.cfg.Logf("agy: save fork capability: %v", err)
		}
	}
	r.mu.Unlock()
	r.publish()
}

// branchStep is the native step of the reply a fork starts from; -1 forks
// the whole conversation.
func branchStep(items []proto.Item, p parameters) (int, error) {
	if p.At == "" {
		return -1, nil
	}
	for _, item := range items {
		if item.ID == p.At && item.Seq > 0 && item.Role == "assistant" && item.Kind == proto.KindText {
			return item.Seq - 1, nil
		}
	}
	return -1, &rpc.Error{Code: "fork_mismatch"}
}

// latestTurn reports a step no later user input follows: a fork of the whole
// conversation keeps nothing after it but its own turn's work.
func latestTurn(items []proto.Item, index int) bool {
	if index < 0 {
		return true
	}
	for _, item := range items {
		if item.Seq-1 > index && item.Role == "user" && item.Kind == proto.KindText {
			return false
		}
	}
	return true
}
