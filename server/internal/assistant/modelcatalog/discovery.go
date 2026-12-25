package modelcatalog

import (
	"context"
	"errors"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// ReadNode keeps a successful empty model list distinct from a failed read.
func ReadNode(ctx context.Context, call func(context.Context, string, string, any, any) error,
	machine string, params map[string]any,
) (proto.LauncherModels, error) {
	var res proto.LauncherModels
	if err := call(ctx, machine, assistantwire.DeviceLaunchersModels, params, &res); err != nil {
		return res, err
	}
	if res.Models == nil {
		res.Models = []proto.AgentModel{}
	}
	return res, nil
}

// LauncherSyncState names why a machine's list did not come: offline, timeout, or error with the reason.
func LauncherSyncState(ctx context.Context, err error) (state, reason string) {
	switch {
	case errors.Is(err, apierr.ErrOffline):
		return "offline", ""
	case errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil:
		return "timeout", ""
	}
	return "error", textfmt.Clip(strings.TrimSpace(err.Error()), 300)
}
