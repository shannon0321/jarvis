package assistantwire

import "strings"

// Scheduled task direct Agent target modes and busy policies.
// Empty mode (or nil AgentTarget) keeps the existing Assistant conversation execution.
const (
	TargetModeAssistant  = ""
	TargetModeReuseAgent = "reuse_agent"
	TargetModeNewAgent   = "new_agent"

	AgentBusySkip  = "skip"
	AgentBusyQueue = "queue"
)

// AgentTarget binds a scheduled task directly to a coding Agent instead of an Assistant conversation.
//   - reuse_agent: sends every run directly to MachineID/SessionID (auto-resuming if stopped when allowed).
//   - new_agent: starts a new Agent in MachineID/Cwd on first run and reuses its RunSessionID on subsequent runs
//     unless Task.FreshEachRun is true.
type AgentTarget struct {
	Mode      string `json:"mode"`
	MachineID string `json:"machine_id"`
	SessionID string `json:"session_id,omitempty"`
	Cwd       string `json:"cwd,omitempty"`
	Launcher  string `json:"launcher,omitempty"`
	Model     string `json:"model,omitempty"`
	Effort    string `json:"effort,omitempty"`
	Tier      string `json:"tier,omitempty"`
	IfBusy    string `json:"if_busy,omitempty"`

	// View-only display metadata populated by tasksView; never persisted or trusted from client requests.
	MachineName  string `json:"machine_name,omitempty"`
	SessionTitle string `json:"session_title,omitempty"`
	SessionAgent string `json:"session_agent,omitempty"`
	SessionState string `json:"session_state,omitempty"`
}

// Clone returns a shallow copy of t, or nil when t is nil.
func (t *AgentTarget) Clone() *AgentTarget {
	if t == nil {
		return nil
	}
	cp := *t
	return &cp
}

// ConfigOnly returns a copy stripped of view-only fields and with canonical whitespace.
func (t *AgentTarget) ConfigOnly() *AgentTarget {
	if t == nil {
		return nil
	}
	mode := strings.TrimSpace(t.Mode)
	if mode == "" || mode == "assistant" {
		return nil
	}
	ifBusy := strings.TrimSpace(t.IfBusy)
	if ifBusy == "" {
		ifBusy = AgentBusySkip
	}
	out := &AgentTarget{
		Mode:      mode,
		MachineID: strings.TrimSpace(t.MachineID),
		IfBusy:    ifBusy,
	}
	switch mode {
	case TargetModeReuseAgent:
		out.SessionID = strings.TrimSpace(t.SessionID)
	case TargetModeNewAgent:
		out.Cwd = t.Cwd
		out.Launcher = strings.TrimSpace(t.Launcher)
		out.Model = strings.TrimSpace(t.Model)
		out.Effort = strings.TrimSpace(t.Effort)
		out.Tier = strings.TrimSpace(t.Tier)
	default:
		out.SessionID = strings.TrimSpace(t.SessionID)
		out.Cwd = t.Cwd
		out.Launcher = strings.TrimSpace(t.Launcher)
		out.Model = strings.TrimSpace(t.Model)
		out.Effort = strings.TrimSpace(t.Effort)
		out.Tier = strings.TrimSpace(t.Tier)
	}
	return out
}

// BusyPolicy returns the effective busy policy ("skip" by default, or "queue").
func (t *AgentTarget) BusyPolicy() string {
	if t != nil && strings.TrimSpace(t.IfBusy) == AgentBusyQueue {
		return AgentBusyQueue
	}
	return AgentBusySkip
}
