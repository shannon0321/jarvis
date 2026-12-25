package assistant

import (
	"cmp"
	"context"
	"errors"
	"github.com/shannon0321/jarvis/server/internal/assistant/agentguard"
	"maps"
	"net/http"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// "Archive and close" (AGENTS/protocol/protocol.md "Agent session archives"): the session is archived, then its agent is
// closed on its computer the way a finished task's agent is (session.retire, node retire.go, tasks_close.go): its tab
// and process go, its transcript and how it was started stay, and the next message to it resumes it (claude --resume,
// codex resume). Restoring it from Archived reopens nothing.
//
// A busy agent is refused before anything changes (409 agent_busy): working, waiting for an answer, background work,
// running subagents or workflows (agentArchiveBusy), and also a /loop, queued messages or a server it runs (closing
// would stop what the user may be using). The archive comes first and is never undone by the close: when the node
// refuses (it cannot bring the agent back: another tool owns it, its engine continues sessions itself, its launcher is
// unknown…), the computer is offline, or the call fails, the session stays archived and still open, and the answer
// says so with the reason. The user can close it from the computer or restore it.

// Outcomes of the close in an "Archive and close" answer (stable: clients branch on them).
const (
	archiveCloseClosed     = "closed"      // its tab and process are gone
	archiveCloseNotRunning = "not_running" // it was not running: nothing to close
	archiveCloseRefused    = "refused"     // the node would not close it (reason, detail)
	archiveCloseOffline    = "offline"     // its computer is not connected
	archiveCloseFailed     = "failed"      // the call failed (detail)
)

// agentArchiveCloseTimeout bounds the node's close (it interrupts the agent, waits and closes the tab).
var agentArchiveCloseTimeout = 20 * time.Second

// agentArchiveCloseResult is what "Archive and close" did beyond the archive: the outcome, an i18n key saying why it
// is still open (empty when closed or not running), and the node's own words when it gave any.
type agentArchiveCloseResult struct {
	Closed    bool
	Outcome   string
	ReasonKey string
	Detail    string
	// Session is the id the archive is kept under (archiveSessionOf): a pane's row's conversation's own id.
	Session string
}

// agentCloseBusy: closing the agent now would cut off work, or something it runs the user may be using.
func agentCloseBusy(s proto.Session) bool {
	return agentArchiveBusy(s) || s.Loop != nil || len(s.Queued) > 0 || len(s.Ports) > 0
}

// archiveAndCloseAgentSession saves the close intent before the node can remove the session.
func (svc *Service) archiveAndCloseAgentSession(ctx context.Context, mid, sid string) (agentArchiveCloseResult, error) {
	look, cancel := context.WithTimeout(ctx, agentArchiveTimeout)
	row, err := svc.agentArchiveTarget(look, mid, sid)
	cancel()
	if err != nil {
		return agentArchiveCloseResult{}, err
	}
	if agentCloseBusy(row) {
		return agentArchiveCloseResult{}, archiveBusyRefusal(row, true)
	}
	changedAt, err := svc.noteAgentArchiveAt(ctx, row, true, time.Now().UTC().Add(agentArchiveCloseTimeout+agentArchiveTimeout))
	if err != nil {
		return agentArchiveCloseResult{}, err
	}
	row.ArchiveChangedAt = archiveChangedAt(changedAt)
	svc.publishList(row.MachineID)
	res := svc.retireArchived(ctx, row)
	res.Session = archiveSessionOf(row)
	var closedAt time.Time
	if res.Closed || res.Outcome == archiveCloseNotRunning {
		closedAt = time.Now().UTC()
	}
	if mark, err := svc.noteAgentArchiveClosed(ctx, row, closedAt, res.Closed); err != nil {
		svc.logf("agent archive %s/%s: note close: %v", row.MachineID, row.SessionID, err)
		if res.Closed {
			svc.retryNativeArchiveClosed(ctx, row)
		}
	} else if mark != 0 && !closedAt.IsZero() {
		svc.releaseFinishedArchiveLinks(ctx, row)
	}
	return res, nil
}

func (svc *Service) archiveCloseRequested(machine, sid string) bool {
	if records := svc.agentArchives.snapshot.Load(); records != nil {
		rec := (*records)[runtimeListID(machine, sid)]
		return rec.Archived && !rec.ClosedAt.IsZero()
	}
	return false
}

func (svc *Service) releaseFinishedArchiveLinks(ctx context.Context, row proto.Session) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), agentArchiveTimeout)
	defer cancel()
	for _, todo := range svc.todosOf(ctx, "*") {
		if todo.DoneAt == nil {
			continue
		}
		for _, agent := range todo.Agents {
			if agent.Active() && agent.MachineID == row.MachineID && (agent.SessionID == row.SessionID || agent.SessionID == archiveSessionOf(row)) {
				if err := svc.releaseStoppedAgents(ctx, todo.ID, []TodoAgent{agent}); err != nil {
					svc.logf("agent archive %s: release completed todo link: %v", short(row.SessionID), err)
				}
			}
		}
	}
}

// retireArchived closes the archived session's agent through its node. A runtime with a declared close capability
// uses session.close; a terminal agent uses session.retire, and the result says how that went.
func (svc *Service) retireArchived(ctx context.Context, row proto.Session) agentArchiveCloseResult {
	if row.Status == proto.StatusOffline {
		return agentArchiveCloseResult{Outcome: archiveCloseNotRunning}
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), agentArchiveCloseTimeout)
	defer cancel()
	var out struct {
		Closed bool `json:"closed"`
	}
	method := deviceSessionRetire
	runtimeClose := row.Capabilities != nil && row.Capabilities.Close != nil && *row.Capabilities.Close
	if runtimeClose {
		method = "session.close"
	}
	// close_terminal: the user asked to close it (a node before #4754 closes it anyway).
	params := map[string]any{"session_id": row.SessionID}
	if !runtimeClose {
		params["close_terminal"] = true
	}
	err := svc.call(ctx, row.MachineID, method, params, &out)
	var re *rpc.Error
	switch {
	case err == nil && (runtimeClose || out.Closed):
		svc.logf("agent archive %s/%s: closed its agent", row.MachineID, row.SessionID)
		return agentArchiveCloseResult{Closed: true, Outcome: archiveCloseClosed}
	case err == nil:
		return agentArchiveCloseResult{Outcome: archiveCloseNotRunning}
	case errors.As(err, &re) && re.Code == "not_retirable":
		why := strings.TrimSpace(re.Message)
		return agentArchiveCloseResult{Outcome: archiveCloseRefused, ReasonKey: agentguard.ArchiveRetireRefusalKey(why), Detail: why}
	case errors.Is(err, ErrNoDevice) || apierr.NodeCode(err) == "node_unreachable":
		return agentArchiveCloseResult{Outcome: archiveCloseOffline, ReasonKey: "hub-agent_archives.close_offline"}
	case errors.As(err, &re) && strings.Contains(re.Message, "session.retire"):
		// a node from before session.retire ("unknown method"): it cannot close it this way
		return agentArchiveCloseResult{Outcome: archiveCloseRefused, ReasonKey: "hub-agent_archives.close_node_old", Detail: re.Message}
	default:
		svc.logf("agent archive %s/%s: close: %v", row.MachineID, row.SessionID, err)
		return agentArchiveCloseResult{Outcome: archiveCloseFailed, ReasonKey: "hub-agent_archives.close_failed", Detail: err.Error()}
	}
}

// noteAgentArchiveClosed marks the generation that started a close closed at `at`. It returns the archive read marker
// for the completion's publish, or zero when a restore/re-archive won and there is nothing to publish. When
// retryNative is set, the native retry is emitted under the archive gate only after this generation's close metadata
// is saved.
func (svc *Service) noteAgentArchiveClosed(ctx context.Context, s proto.Session, at time.Time, retryNative bool) (uint64, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), agentArchiveTimeout)
	defer cancel()
	b := &svc.agentArchives
	if err := b.lock(ctx); err != nil {
		return 0, err
	}
	defer b.unlock()
	if err := svc.loadAgentArchivesLocked(ctx); err != nil {
		return 0, err
	}
	sid := archiveSessionOf(s) // where noteAgentArchiveAt kept it
	key := runtimeListID(s.MachineID, sid)
	rec, ok := b.records[key]
	if !ok || !rec.Archived || s.ArchiveChangedAt == nil || !rec.ChangedAt.Equal(*s.ArchiveChangedAt) {
		return 0, nil
	}
	rec.ClosedAt = at
	next := maps.Clone(b.records)
	next[key] = rec
	if err := svc.saveAgentArchivesLocked(ctx, next); err != nil {
		return 0, err
	}
	if retryNative {
		svc.nativeArchiveWanted(proto.Session{MachineID: s.MachineID, SessionID: sid}, true) // its terminal is gone: the tool's archive goes through now
	}
	return b.writes.Load(), nil
}

// retryNativeArchiveClosed preserves the immediate retry after a close metadata error only if the close's generation
// is still current. In particular, a read failure after a newer restore must not put back the old native archive wish.
func (svc *Service) retryNativeArchiveClosed(ctx context.Context, s proto.Session) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), agentArchiveTimeout)
	defer cancel()
	b := &svc.agentArchives
	if err := b.lock(ctx); err != nil {
		return
	}
	defer b.unlock()
	if err := svc.loadAgentArchivesLocked(ctx); err != nil {
		return
	}
	sid := archiveSessionOf(s)
	rec, ok := b.records[runtimeListID(s.MachineID, sid)]
	if !ok || !rec.Archived || s.ArchiveChangedAt == nil || !rec.ChangedAt.Equal(*s.ArchiveChangedAt) {
		return
	}
	svc.nativeArchiveWanted(proto.Session{MachineID: s.MachineID, SessionID: sid}, true)
}

// archiveAndCloseHTTP is POST /api/v1/sessions/{mid}/{sid}/archive?close=1: 200 once archived, with what the close
// did; refusals and storage failures are answered as a plain archive answers them.
func (svc *Service) archiveAndCloseHTTP(w http.ResponseWriter, r *http.Request, mid string) {
	res, err := svc.archiveAndCloseAgentSession(r.Context(), mid, r.PathValue("sid"))
	if err != nil {
		svc.writeAgentArchiveError(w, err)
		return
	}
	closeBody := map[string]any{"closed": res.Closed, "outcome": res.Outcome}
	if res.ReasonKey != "" {
		closeBody["reason"] = i18n.T(i18n.OfWriter(w), res.ReasonKey)
	}
	if res.Detail != "" {
		closeBody["detail"] = res.Detail
	}
	if m, ok := svc.fleetMachine(mid); ok {
		mid = m.ID
	}
	apierr.WriteJSON(w, map[string]any{"ok": true, "archived": true, "close": closeBody,
		"native": svc.nativeArchiveAwaited(r.Context(), mid, cmp.Or(res.Session, r.PathValue("sid")))})
}
