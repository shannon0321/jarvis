package agentguard

import (
	"fmt"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// OwnerInputWindow is how long after the owner last used a session themselves the assistant leaves it unarchived.
const OwnerInputWindow = 24 * time.Hour

// ArchiveFacts are what the archive guard needs to know about one session.
type ArchiveFacts struct {
	Now time.Time
	// LastOwnerInput: when the owner last typed in the session or answered a card of it (zero: not seen).
	LastOwnerInput time.Time
	// OpenTodo: the id of the open to-do the session is actively linked to ("": none).
	OpenTodo string
	// OwnerTurn tells whether this call is in a turn the owner's own message started; asked only when a refusal would
	// otherwise apply.
	OwnerTurn func() bool
}

// ArchiveRefusal is why the assistant's agent_archive may not archive the session called label on its own, "" when
// it may. The owner's own turn is allowed to archive anything; restoring is never refused (not asked here).
func ArchiveRefusal(label string, f ArchiveFacts) string {
	recent := !f.LastOwnerInput.IsZero() && f.Now.Sub(f.LastOwnerInput) < OwnerInputWindow
	if !recent && f.OpenTodo == "" || f.OwnerTurn != nil && f.OwnerTurn() {
		return ""
	}
	var why string
	switch {
	case recent && f.OpenTodo != "":
		why = fmt.Sprintf("the owner gave it input in the last 24 hours and it is linked to open to-do %s", f.OpenTodo)
	case recent:
		why = "the owner gave it input in the last 24 hours (they may still be using it)"
	default:
		why = fmt.Sprintf("it is linked to open to-do %s", f.OpenTodo)
	}
	return fmt.Sprintf("refused: %s: %s. Archiving such a session needs the owner to ask for it in their own message. Nothing changed.", label, why)
}

// ArchiveSnapshot contains identity and display metadata, not stale runtime
// controls. The source transcript remains on its computer and is read by ID.
func ArchiveSnapshot(s proto.Session) proto.Session {
	preview := []rune(s.LastText)
	if len(preview) > 180 {
		preview = preview[:180]
	}
	caps := &proto.SessionCapabilities{Read: true}
	if s.Capabilities != nil {
		caps.StopCause = s.Capabilities.StopCause
		caps.Terminal = s.Capabilities.Terminal
	}
	out := proto.Session{
		MachineID: s.MachineID, SessionID: s.SessionID, Title: s.Title,
		Cwd: s.Cwd, WorkspaceCwd: s.WorkspaceCwd, RepoRoot: s.RepoRoot, Worktree: s.Worktree, Branch: s.Branch,
		Agent: s.Agent, AgentLabel: s.AgentLabel, AgentName: s.AgentName, StartedByPersona: s.StartedByPersona,
		SourceKind: s.SourceKind, SourceThreadID: s.SourceThreadID, SourceInstanceID: s.SourceInstanceID,
		ParentThreadID: s.ParentThreadID, ParentSessionID: s.ParentSessionID, RootSessionID: s.RootSessionID, IsSubagent: s.IsSubagent,
		UpdatedAt: s.UpdatedAt, LastText: string(preview),
		Status: proto.StatusOffline, State: proto.StateOffline,
		AgentSurface: s.AgentSurface, Launcher: s.Launcher, Model: s.Model, Effort: s.Effort,
		Capabilities: caps,
	}
	if aliases := s.Aliases(); len(aliases) > 0 {
		out.SetAliases(aliases)
	}
	return out
}

// ArchiveBusy reports whether s is still actively working or waiting on live state
// and should not be archived without forcing.
func ArchiveBusy(s proto.Session) bool {
	for _, child := range s.Subagents {
		if child.Running {
			return true
		}
	}
	for _, workflow := range s.Workflows {
		if workflow.Running {
			return true
		}
	}
	return s.Starting || s.Status == proto.StatusWorking || s.Status == proto.StatusBlocked ||
		s.State == proto.StateWorking || s.State == proto.StateNeedsYou || s.BackgroundWorking ||
		s.BackgroundWaiting || s.PendingInteractions > 0 || len(s.Background) > 0
}

// ArchiveRetireRefusalKey says in the user's words why a node would not close an agent (node retire.go's refusals).
func ArchiveRetireRefusalKey(why string) string {
	switch {
	case strings.HasPrefix(why, "the agent is"), strings.HasPrefix(why, "still starting"):
		return "hub-agent_archives.close_busy"
	case strings.Contains(why, "another tool"), strings.Contains(why, "engine"):
		return "hub-agent_archives.close_engine"
	case strings.Contains(why, "transcript"), strings.Contains(why, "launcher"), strings.HasPrefix(why, "cannot resume"):
		return "hub-agent_archives.close_not_resumable"
	}
	return "hub-agent_archives.close_refused"
}
