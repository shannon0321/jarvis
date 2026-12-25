package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/agentguard"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The assistant archiving coding agents' sessions when the user asks (agent_archive, with restore to bring one back): the same
// manager-owned, reversible archive the apps use (setAgentArchive, agent_archives.go), and with close the apps'
// "Archive and close" (archiveAndCloseAgentSession, agent_archive_close.go). Nothing is ever deleted.
//
// Archiving, restoring and closing run directly without a tool approval card; a busy agent is refused before closing.
// The answer says what happened in the words the assistant repeats to the user: archived or not, what the agent's own
// tool did (native archive), and whether the agent was closed, or why it is still open.

func (s *Service) toolAgentArchive(ctx context.Context, machine, self string, args json.RawMessage, archived bool, targetMachine string, inScope func() bool) (string, error) {
	var a struct {
		SessionID string `json:"session_id"`
		Close     bool   `json:"close"`
		Force     bool   `json:"force"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("arguments: %v", err)
	}
	am, c, err := s.findAgent(ctx, targetMachine, a.SessionID)
	if err != nil {
		return "", err
	}
	if c.Assistant {
		return "", fmt.Errorf("that is a Persona conversation, not a coding agent: there is no tool to archive it")
	}
	if a.Force && !archived {
		return "", fmt.Errorf("force is only for archiving a confirmation-blocked Agent")
	}
	who := fmt.Sprintf("%s on %s (session %s)", agentLabel(c), am.Name, c.SessionID)
	if archived && (!c.Archived || a.Force) {
		if err := s.archiveGuard(ctx, machine, self, am.ID, c, who); err != nil {
			return "", err
		}
	}
	if inScope != nil && !inScope() {
		return "", errLeaderScope
	}
	switch {
	case !archived:
		if !c.Archived {
			return fmt.Sprintf("%s is not archived: it is in the Agents list already. Nothing changed.", who), nil
		}
		if _, err := s.setAgentArchive(ctx, am.ID, c.SessionID, false); err != nil {
			return "", archiveToolError(who, err)
		}
		s.logf("agent_archive restore %s on %s (from %s)", short(c.SessionID), am.ID, short(self))
		return fmt.Sprintf("Restored %s to the Agents list. Nothing was reopened on the computer; a message to it (agent_send) resumes it.%s",
			who, nativeArchiveWords(s.nativeArchiveAwaited(ctx, am.ID, archiveSessionOf(c)))), nil
	case a.Force:
		if err := s.forceArchiveConfirmation(ctx, am.ID, c.SessionID); err != nil {
			return "", err
		}
		return fmt.Sprintf("Archived and closed %s. Pending confirmations were rejected or cancelled; nothing was approved. Its transcript was kept; agent_archive with restore restores the session.", who), nil
	case a.Close:
		return s.archiveAndCloseTool(ctx, self, am, c, who)
	case c.Archived:
		return fmt.Sprintf("%s was archived already. Nothing changed.%s", who, nativeArchiveWords(s.nativeArchiveView(am.ID, archiveSessionOf(c)))), nil
	}
	if _, err := s.setAgentArchive(ctx, am.ID, c.SessionID, true); err != nil {
		return "", archiveToolError(who, err)
	}
	s.logf("agent_archive %s on %s (from %s)", short(c.SessionID), am.ID, short(self))
	still := ""
	if c.Status != proto.StatusOffline {
		still = " Its agent was not closed: it is still open on the computer (agent_archive with close closes it)."
	}
	return fmt.Sprintf("Archived %s: it left the Agents list and is under Archived in the app; nothing was deleted, and agent_archive with restore "+
		"brings it back. New activity in it brings it back by itself.%s%s", who, still,
		nativeArchiveWords(s.nativeArchiveAwaited(ctx, am.ID, archiveSessionOf(c)))), nil
}

// archiveGuard refuses what the assistant's own tool may not archive outside a turn the owner's message started: a
// session the owner used in the last day or one linked to an open to-do (agentguard.ArchiveRefusal). The apps' routes and
// the restore are not guarded.
func (s *Service) archiveGuard(ctx context.Context, machine, self, mid string, c proto.Session, who string) error {
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return err
	}
	f := agentguard.ArchiveFacts{Now: time.Now(), LastOwnerInput: s.ownerInputs.LastDirect(s.ownerInputRef(mid, c.SessionID)),
		OwnerTurn: func() bool { return s.mainOwnerInput(ctx, s.ownerInputRef(machine, self)).Seq != 0 }}
	if t, ok := s.openTodoOfAgent(mid, c.SessionID); ok {
		f.OpenTodo = t.ID
	}
	if msg := agentguard.ArchiveRefusal(who, f); msg != "" {
		return errors.New(msg)
	}
	return nil
}

// archiveAndCloseTool is agent_archive with close: refused when busy, then archived and closed directly.
func (s *Service) archiveAndCloseTool(ctx context.Context, self string, am Device, c proto.Session, who string) (string, error) {
	if agentCloseBusy(c) {
		return "", archiveToolError(who, archiveBusyRefusal(c, true))
	}
	res, err := s.archiveAndCloseAgentSession(ctx, am.ID, c.SessionID)
	if err != nil {
		return "", archiveToolError(who, err)
	}
	s.logf("agent_archive close %s on %s (from %s): %s", short(c.SessionID), am.ID, short(self), res.Outcome)
	native := nativeArchiveWords(s.nativeArchiveAwaited(ctx, am.ID, archiveSessionOf(c)))
	switch res.Outcome {
	case archiveCloseClosed:
		return fmt.Sprintf("Archived %s and closed its agent on the computer (close: closed): its tab and process are gone, its transcript "+
			"stays, and a message to it resumes it. agent_archive with restore brings it back to the list.%s", who, native), nil
	case archiveCloseNotRunning:
		return fmt.Sprintf("Archived %s. It was not running on the computer, so there was nothing to close (close: not_running).%s", who, native), nil
	}
	why := i18n.T(i18n.En, res.ReasonKey)
	if res.Detail != "" {
		why += " (" + clip(oneLine(res.Detail), 200) + ")"
	}
	return fmt.Sprintf("Archived %s, but its agent is still open on the computer (close: %s): %s. Tell the user so: they can close it on "+
		"the computer, or restore it with agent_archive restore.%s", who, res.Outcome, why, native), nil
}

// archiveToolError is a refused or failed archive in the assistant's words: nothing changed, and why.
func archiveToolError(who string, err error) error {
	var refusal *agentArchiveError
	if !errors.As(err, &refusal) {
		return fmt.Errorf("the archive of %s could not be saved, nothing changed: %w", who, err)
	}
	if refusal.code != "agent_busy" {
		return refusal.err
	}
	return fmt.Errorf("refused: %s. Nothing changed. %s", who, i18n.Localize(refusal.err, i18n.En))
}

// nativeArchiveWords say what the agent's own tool did with Persona's archive or restore ("" when it was not asked).
func nativeArchiveWords(n *proto.NativeArchive) string {
	if n == nil {
		return ""
	}
	what := "archive"
	if !n.Archived {
		what = "restore"
	}
	switch n.State {
	case nativeArchiveDone:
		return fmt.Sprintf(" Its own tool has the %s too (native: done).", what)
	case nativeArchiveUnsupported:
		return " Its own tool has no archive Persona can drive, so the archive is Persona's alone (native: unsupported)."
	}
	out := fmt.Sprintf(" Its own tool has not followed the %s yet; Persona tries again by itself (native: pending", what)
	if e := strings.TrimSpace(n.Error); e != "" {
		out += ", " + clip(oneLine(e), 200)
	}
	return out + ")."
}
