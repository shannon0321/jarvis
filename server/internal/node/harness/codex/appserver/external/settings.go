package external

import (
	"context"
	"errors"
	"fmt"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver"
)

func (t Turns) SetSpeed(ctx context.Context, thread, tier string) error {
	err := t.wire.Call(ctx, "thread/settings/update", map[string]any{"threadId": thread, "serviceTier": tier}, nil)
	if err != nil {
		return fmt.Errorf("couldn't change Codex speed: %w", err)
	}
	return nil
}

// SettingsUpdate retains the native failure for diagnostics when the message
// for the caller needs a different disposition or localized wording.
type SettingsUpdate struct {
	Deferred bool
	Cause    error
}

// UpdateSettings defers a choice to the next turn on app-servers that lack
// thread/settings/update. Other errors retain their delivery classification.
func (t Turns) UpdateSettings(ctx context.Context, thread string, choice Settings) (SettingsUpdate, error) {
	params := map[string]any{"threadId": thread}
	what := "思考强度"
	if choice.Model != "" {
		what = "模型"
		params["model"] = choice.Model
	}
	if choice.Effort != "" {
		params["effort"] = choice.Effort
	}
	err := t.wire.Call(ctx, "thread/settings/update", params, nil)
	var native *appserver.RPCError
	isNative := errors.As(err, &native)
	switch {
	case err == nil:
		return SettingsUpdate{}, nil
	case isNative && native.Code == -32601:
		return SettingsUpdate{Deferred: true, Cause: err}, nil
	case isNative && native.Code == -32602:
		return SettingsUpdate{Cause: err}, t.delivery.Refuse("codex_refused", "Codex 没有接受这个"+what+"："+native.Message, nil)
	case isNative:
		return SettingsUpdate{Cause: err}, t.delivery.Refuse("codex_refused", what+"没有改成：Codex 回复「"+native.Message+"」", nil)
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return SettingsUpdate{Cause: err}, fmt.Errorf("%s可能没有改成：Codex app-server 没有及时回应，会话里显示的是它现在的设置", what)
	default:
		return SettingsUpdate{Cause: err}, fmt.Errorf("%s没有改成：和这个会话的 Codex app-server 断开了，稍后再试", what)
	}
}
