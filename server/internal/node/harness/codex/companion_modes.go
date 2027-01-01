package codex

import (
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// stageModel keeps a change visible until the next accepted turn/start. A steer has no native settings fields.
func (r *Runtime) stageModel(s *companionSession, p runtimeParams) (any, error) {
	model, effort := strings.TrimSpace(p.Model), strings.TrimSpace(p.Effort)
	if p.Mode != "" && (!r.engine.AppServer.TurnPolicy || !supportedMode(p.Mode)) || model != "" && !proto.ValidModelID(model) ||
		effort != "" && !proto.ValidModelID(effort) {
		return nil, &rpc.Error{Code: proto.CodeModesUnsupported}
	}
	r.mu.Lock()
	defer r.unlockAndSend()
	if s.row.Archived || s.row.Status == proto.StatusOffline || !canChangePermission(s.row.PermissionMode, p.Mode) {
		return nil, &rpc.Error{Code: proto.CodeModesUnsupported}
	}
	beforeMode, beforePick := s.row.PermissionMode, s.row.PendingSwitch
	if p.Mode != "" {
		s.row.PermissionMode = p.Mode
	}
	if p.Mode == "" || model != "" || effort != "" {
		s.row.PendingSwitch = nextModelPick(s.row, model, effort, r.cfg.Clock.Now().UTC())
	}
	if err := r.saveLocked(); err != nil {
		s.row.PermissionMode, s.row.PendingSwitch = beforeMode, beforePick
		return nil, err
	}
	r.publishLocked()
	return map[string]any{"ok": true, "pending_switch": s.row.PendingSwitch}, nil
}

func nextModelPick(row proto.Session, model, effort string, at time.Time) *proto.PendingSwitch {
	if model == "" && effort != "" && row.PendingSwitch != nil {
		model = row.PendingSwitch.Model
	}
	if model == row.Model {
		model = ""
	}
	if model == "" && effort == row.Effort {
		effort = ""
	}
	if model == "" && effort == "" {
		return nil
	}
	return &proto.PendingSwitch{Launcher: row.Launcher, Model: model, Effort: effort, At: at}
}

// A specialist can change model or effort, but cannot switch to a writable
// launcher or permission mode on a later turn.
func (s *companionSession) initialPermission(mode string) {
	s.row.PermissionMode = mode
	if mode == harnesspolicy.ModeReadOnly {
		h := s.row.Capabilities.Harness
		h.LivePermissionSwitch = proto.Bool(false)
		h.SupportedPermissionModes = nil
		h.LauncherSwitchPolicy, h.EngineHandoffTarget = "", ""
	}
}

// Unattended execution belongs to the session for its entire lifetime.
func canChangePermission(current, next string) bool {
	return next == "" || next == current || current != harnesspolicy.ModeReadOnly && next != harnesspolicy.ModeReadOnly
}

func supportedMode(mode string) bool {
	_, ok := harnesspolicy.Codex.Modes[mode]
	return mode == "" || ok
}

func setTurnPolicy(params map[string]any, mode string) {
	binding := harnesspolicy.Codex.Modes[mode]
	params["approvalPolicy"] = binding.ApprovalPolicy
	params["sandboxPolicy"] = map[string]string{"type": binding.TurnSandbox}
}
