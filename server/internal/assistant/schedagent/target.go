package schedagent

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

var launcherPattern = lazyre.New(`^[A-Za-z_][A-Za-z0-9_-]*$`)

// ParseTargetJSON decodes an optional agent_target JSON field from a REST request or MCP tool call.
// Omitted returns present=false; explicit null or mode="" / "assistant" returns present=true, target=nil.
// Accepts either "machine_id" or "machine" so both REST clients and MCP tool callers work seamlessly.
func ParseTargetJSON(raw json.RawMessage) (target *assistantwire.AgentTarget, present bool, err error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, false, nil
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return nil, true, nil
	}
	if len(trimmed) > 0 && trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return nil, true, err
		}
		s = strings.TrimSpace(s)
		if s == "" || s == "assistant" {
			return nil, true, nil
		}
		return nil, true, i18n.Err("assistant-schedule.bad_target_mode", i18n.Args{"mode": strconv.Quote(s)})
	}
	var wire struct {
		Mode      string `json:"mode"`
		MachineID string `json:"machine_id"`
		Machine   string `json:"machine"`
		SessionID string `json:"session_id"`
		Cwd       string `json:"cwd"`
		Launcher  string `json:"launcher"`
		Model     string `json:"model"`
		Effort    string `json:"effort"`
		Tier      string `json:"tier"`
		IfBusy    string `json:"if_busy"`
	}
	if err := json.Unmarshal(trimmed, &wire); err != nil {
		return nil, true, err
	}
	mode := strings.TrimSpace(wire.Mode)
	if mode == "" || mode == "assistant" {
		return nil, true, nil
	}
	machineID := strings.TrimSpace(wire.MachineID)
	machineAlias := strings.TrimSpace(wire.Machine)
	if machineID != "" && machineAlias != "" && machineID != machineAlias {
		return nil, true, fmt.Errorf("agent_target: machine (%q) and machine_id (%q) disagree", machineAlias, machineID)
	}
	if machineID == "" {
		machineID = machineAlias
	}
	return &assistantwire.AgentTarget{
		Mode:      mode,
		MachineID: machineID,
		SessionID: strings.TrimSpace(wire.SessionID),
		Cwd:       wire.Cwd,
		Launcher:  strings.TrimSpace(wire.Launcher),
		Model:     strings.TrimSpace(wire.Model),
		Effort:    strings.TrimSpace(wire.Effort),
		Tier:      strings.TrimSpace(wire.Tier),
		IfBusy:    strings.TrimSpace(wire.IfBusy),
	}, true, nil
}

// ValidateTarget checks and normalizes an AgentTarget.
// resolveMachine is optional; when provided it resolves by machine ID or name and canonicalizes MachineID.
// resolveSession is optional; when provided and the session is found, reuse_agent rejects Assistant or view-only sessions.
func ValidateTarget(
	t *assistantwire.AgentTarget,
	freshEachRun bool,
	resolveMachine func(string) (MachineInfo, bool),
	resolveSession func(machineID, sessionID string) (proto.Session, bool),
) (*assistantwire.AgentTarget, error) {
	if t == nil {
		return nil, nil
	}
	mode := strings.TrimSpace(t.Mode)
	if mode == "" || mode == "assistant" {
		return nil, nil
	}
	if mode != assistantwire.TargetModeReuseAgent && mode != assistantwire.TargetModeNewAgent {
		return nil, i18n.Err("assistant-schedule.bad_target_mode", i18n.Args{"mode": strconv.Quote(mode)})
	}
	ifBusy := strings.TrimSpace(t.IfBusy)
	if ifBusy == "" {
		ifBusy = assistantwire.AgentBusySkip
	}
	if ifBusy != assistantwire.AgentBusySkip && ifBusy != assistantwire.AgentBusyQueue {
		return nil, i18n.Err("assistant-schedule.bad_if_busy", i18n.Args{"policy": strconv.Quote(ifBusy)})
	}
	machineID := strings.TrimSpace(t.MachineID)
	if machineID == "" {
		return nil, i18n.Err("assistant-schedule.target_machine_required")
	}
	if strings.ContainsAny(machineID, "\x00\r\n") {
		return nil, i18n.Err("assistant-schedule.target_machine_unknown", i18n.Args{"machine": strconv.Quote(machineID)})
	}
	if resolveMachine != nil {
		m, ok := resolveMachine(machineID)
		if !ok {
			return nil, i18n.Err("assistant-schedule.target_machine_unknown", i18n.Args{"machine": strconv.Quote(machineID)})
		}
		machineID = m.ID
	}
	out := &assistantwire.AgentTarget{
		Mode:      mode,
		MachineID: machineID,
		IfBusy:    ifBusy,
	}
	switch mode {
	case assistantwire.TargetModeReuseAgent:
		if freshEachRun {
			return nil, i18n.Err("assistant-schedule.target_reuse_no_fresh")
		}
		sid := strings.TrimSpace(t.SessionID)
		if sid == "" || strings.ContainsAny(sid, "\x00\r\n") {
			return nil, i18n.Err("assistant-schedule.target_session_required")
		}
		if resolveSession != nil {
			if sess, ok := resolveSession(machineID, sid); ok {
				if sess.Assistant {
					return nil, i18n.Err("assistant-schedule.target_must_be_agent")
				}
				if sess.SourceKind != "" && (sess.Capabilities == nil || !sess.Capabilities.Send) && !IsStoppedAgent(sess) {
					return nil, i18n.Err("assistant-schedule.target_agent_readonly")
				}
			}
		}
		out.SessionID = sid
	case assistantwire.TargetModeNewAgent:
		if strings.TrimSpace(t.Cwd) == "" {
			return nil, i18n.Err("assistant-schedule.target_cwd_required")
		}
		if strings.TrimSpace(t.Cwd) != t.Cwd {
			return nil, i18n.Err("assistant-schedule.execution_directory_whitespace")
		}
		if strings.ContainsAny(t.Cwd, "\x00\r\n") {
			return nil, i18n.Err("assistant-schedule.execution_directory", i18n.Args{"error": "invalid characters in directory"})
		}
		launcher := strings.TrimSpace(t.Launcher)
		if launcher != "" && !launcherPattern.MatchString(launcher) {
			return nil, i18n.Err("assistant-schedule.bad_launcher", i18n.Args{"launcher": strconv.Quote(launcher)})
		}
		model := strings.TrimSpace(t.Model)
		if model != "" && !proto.ValidModelID(model) {
			return nil, i18n.Err("assistant-models.err_model_invalid")
		}
		effort := strings.TrimSpace(t.Effort)
		if !modelcatalog.LevelWord(effort) { // the launcher is asked where its computer is known (resolveAgentTarget)
			return nil, i18n.Err("assistant-schedule.bad_effort", i18n.Args{"effort": strconv.Quote(effort)})
		}
		tier := strings.TrimSpace(t.Tier)
		if strings.ContainsAny(tier, "\x00\r\n") {
			return nil, i18n.Err("assistant-models.err_field_invalid")
		}
		out.Cwd = t.Cwd
		out.Launcher = launcher
		out.Model = model
		out.Effort = effort
		out.Tier = tier
	}
	return out, nil
}

// SpecFingerprint returns a stable digest of a new_agent target's creation parameters (excluding if_busy).
// A changed fingerprint tells the scheduler to launch a fresh Agent instead of reusing the prior one.
func SpecFingerprint(t *assistantwire.AgentTarget, permissionMode string) string {
	if t == nil {
		return ""
	}
	cfg := t.ConfigOnly()
	if cfg == nil {
		return ""
	}
	raw, _ := json.Marshal(struct {
		Mode           string `json:"mode"`
		MachineID      string `json:"machine_id"`
		SessionID      string `json:"session_id,omitempty"`
		Cwd            string `json:"cwd,omitempty"`
		Launcher       string `json:"launcher,omitempty"`
		Model          string `json:"model,omitempty"`
		Effort         string `json:"effort,omitempty"`
		Tier           string `json:"tier,omitempty"`
		PermissionMode string `json:"permission_mode,omitempty"`
	}{
		Mode:           cfg.Mode,
		MachineID:      cfg.MachineID,
		SessionID:      cfg.SessionID,
		Cwd:            cfg.Cwd,
		Launcher:       cfg.Launcher,
		Model:          cfg.Model,
		Effort:         cfg.Effort,
		Tier:           cfg.Tier,
		PermissionMode: strings.TrimSpace(permissionMode),
	})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:16])
}

// SameConfig compares two AgentTargets ignoring view-only display metadata.
func SameConfig(a, b *assistantwire.AgentTarget) bool {
	ca, cb := a.ConfigOnly(), b.ConfigOnly()
	if ca == nil || cb == nil {
		return ca == cb
	}
	return *ca == *cb
}

// DescribeTarget formats a concise English summary for list_followups and MCP tool replies.
func DescribeTarget(t *assistantwire.AgentTarget, runMachine, runSession string, freshEachRun bool, machineName, sessionTitle string) string {
	if t == nil {
		return ""
	}
	machine := t.MachineID
	if machineName != "" && machineName != t.MachineID {
		machine = machineName + " (" + t.MachineID + ")"
	}
	busy := t.BusyPolicy()
	switch t.Mode {
	case assistantwire.TargetModeReuseAgent:
		label := shortID(t.SessionID)
		if sessionTitle != "" {
			label = shortID(t.SessionID) + " (" + sessionTitle + ")"
		}
		return fmt.Sprintf("reuses Agent %s/%s, if_busy %s", machine, label, busy)
	case assistantwire.TargetModeNewAgent:
		where := machine
		if t.Cwd != "" {
			where += " " + t.Cwd
		}
		var opts []string
		if t.Launcher != "" {
			opts = append(opts, "launcher "+t.Launcher)
		}
		if t.Model != "" {
			opts = append(opts, "model "+t.Model)
		}
		if t.Effort != "" {
			opts = append(opts, "effort "+t.Effort)
		}
		if t.Tier != "" {
			opts = append(opts, "tier "+t.Tier)
		}
		opts = append(opts, "if_busy "+busy)
		suffix := strings.Join(opts, ", ")
		if freshEachRun {
			return fmt.Sprintf("new Agent each run on %s, %s", where, suffix)
		}
		if runSession != "" && (runMachine == "" || runMachine == t.MachineID) {
			label := shortID(runSession)
			if sessionTitle != "" {
				label = shortID(runSession) + " (" + sessionTitle + ")"
			}
			return fmt.Sprintf("new Agent on %s (reusing %s), %s", where, label, suffix)
		}
		return fmt.Sprintf("new Agent on %s (creates on first run, then reuses), %s", where, suffix)
	}
	return ""
}

// IsStoppedAgent reports whether sess is a stopped terminal Agent that must be resumed via session.start.
func IsStoppedAgent(c proto.Session) bool {
	if c.SourceKind == "codex_history" {
		return c.Capabilities != nil && !c.Capabilities.Send && c.Capabilities.Read && c.Capabilities.Terminal && !c.IsSubagent
	}
	if c.Status != proto.StatusOffline && c.Status != proto.StatusInterrupted {
		return false
	}
	if c.SourceKind == "" {
		return c.Capabilities == nil || !c.Capabilities.Send
	}
	return false
}

// IsExitedTerminal reports whether sess is a Persona terminal Agent that exited without an owner's Stop.
func IsExitedTerminal(c proto.Session) bool {
	if c.Assistant || c.SourceKind != "" || c.IsSubagent || c.Capabilities == nil || !c.Capabilities.Send || !c.Capabilities.Terminal {
		return false
	}
	if c.Status != proto.StatusOffline && c.Status != proto.StatusInterrupted {
		return false
	}
	return c.Capabilities.StopCause == proto.StopUnknown || c.Capabilities.StopCause == proto.StopExit
}

func shortID(id string) string {
	return id[:min(len(id), max(12, len(textfmt.Short(id))))]
}

func agentDisplayName(s proto.Session) string {
	if title := strings.TrimSpace(s.Title); title != "" {
		return title
	}
	if cwd := strings.TrimRight(strings.TrimSpace(s.Cwd), "/"); cwd != "" {
		if i := strings.LastIndexByte(cwd, '/'); i >= 0 && i+1 < len(cwd) {
			return cwd[i+1:]
		}
		return cwd
	}
	return shortID(s.SessionID)
}
