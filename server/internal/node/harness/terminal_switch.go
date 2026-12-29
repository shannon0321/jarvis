package harness

import (
	"fmt"

	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// TerminalSwitch describes the moves the native pane driver can carry out.
// A same-engine handoff to a new provider thread is a managed operation only.
type TerminalSwitch struct {
	Agent, LauncherPolicy, HandoffTarget string
	Route                                StartRoute
}

func (a *Native) TerminalSwitch() TerminalSwitch {
	if a == nil {
		return TerminalSwitch{}
	}
	return a.profile.switching
}

func terminalSwitch(e harnesspolicy.Engine, route StartRoute) TerminalSwitch {
	if route == StartRuntime {
		return TerminalSwitch{}
	}
	s := TerminalSwitch{Agent: e.ID, Route: route, HandoffTarget: e.HandoffTarget}
	if e.LauncherSwitch == proto.LauncherSwitchPolicyResume {
		s.LauncherPolicy = e.LauncherSwitch
	}
	return s
}

// CheckPick checks native argument syntax before the node probes the selected launcher's catalog.
func (s TerminalSwitch) CheckPick(pick proto.PendingSwitch) error {
	if pick.Agent == "" || s.Agent == "" {
		return fmt.Errorf("unknown engine %q", pick.Agent)
	}
	if pick.Model != "" && !proto.ValidModelID(pick.Model) {
		return fmt.Errorf("invalid model %q", pick.Model)
	}
	if s.Route == StartCodex && pick.Effort != "" && !proto.ValidModelID(pick.Effort) {
		return fmt.Errorf("unknown effort level %q", pick.Effort)
	}
	return nil
}

// SwitchStart separates the terminal's mode from an effort supplied on the command line.
// Claude takes a reserved ID or --resume. Codex assigns its own ID and resumes a thread directly.
type SwitchStart struct {
	SessionID, Model, Effort, ModelEffort string
}

func (s TerminalSwitch) Start(resume, model, effort string) SwitchStart {
	start := SwitchStart{SessionID: resume, Model: model}
	switch s.Route {
	case StartClaude:
		if resume == "" {
			start.SessionID = identity.NewUUID()
		}
		start.Effort = effort
	case StartCodex:
		if effort != "auto" {
			start.ModelEffort = effort
		}
	}
	return start
}
