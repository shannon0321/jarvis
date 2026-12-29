package assistant

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// guardTaskMode applies the same owner policy to the plan preview and every worker start.
// Only the room that caused the work can grant access. A public task label alone grants none.
func (s *Service) guardTaskMode(ctx context.Context, t *PlanTask, fit startAgent) error {
	if !t.Guarded {
		return nil
	}
	mode := proto.ModeDefault
	if room := s.roomAgent.Words("", t.Causal); room != "" && room == t.RoomID {
		var err error
		mode, err = s.rooms.PermissionMode(ctx, room)
		if err != nil {
			return err
		}
	}
	// Only an explicit grant in this room can waive a command prompt.
	if mode != proto.ModePlan && mode != proto.ModeBypass {
		mode = proto.ModeDefault
	}
	if !fit.supportsPermissionMode(mode) {
		return i18n.Err("assistant-models.err_permission_mode_unsupported")
	}
	t.Permission = mode
	return nil
}

// Approval ends planning. A guarded check still asks before each command.
func setPlanThen(params map[string]any, guarded bool) {
	if mode, _ := params["permission_mode"].(string); mode != "plan" {
		return
	}
	if then, _ := params["plan_then"].(string); then != "" {
		return
	}
	if guarded {
		params["plan_then"] = proto.ModeDefault
	} else {
		params["plan_then"] = proto.ModeBypass
	}
}

// A running worker keeps its current policy. A room can only reuse a worker
// that still asks, or one the room owner explicitly granted full access.
func (s *Service) roomAllowsWorker(ctx context.Context, room string, c proto.Session) bool {
	if c.PermissionMode == proto.ModeDefault {
		return true
	}
	mode, err := s.rooms.PermissionMode(ctx, room)
	return err == nil && mode == proto.ModeBypass
}
