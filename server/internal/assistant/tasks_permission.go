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
	if !fit.supportsPermissionMode(mode) {
		return i18n.Err("assistant-models.err_permission_mode_unsupported")
	}
	t.Permission = mode
	return nil
}

// setPlanThen records, on the parameters of a start in plan mode, the mode the session goes on in once its plan is
// approved (#3784): what a writable start with no mode of its own would run in. The node applies it
// whichever surface approves the plan (node/planthen.go). Nothing for a start in another mode, one that names it
// already.
func (s *Service) setPlanThen(_ context.Context, _ string, params map[string]any) {
	if mode, _ := params["permission_mode"].(string); mode != "plan" {
		return
	}
	if then, _ := params["plan_then"].(string); then != "" {
		return
	}
	params["plan_then"] = proto.ModeBypass
}
