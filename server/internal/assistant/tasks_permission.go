package assistant

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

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
