package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// Call preserves a runtime's coded refusals and labels transport failures.
func Call(ctx context.Context, peer interface {
	Call(context.Context, string, any, any) error
}, timeout time.Duration, label, method string, params any) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var out json.RawMessage
	err := peer.Call(ctx, method, params, &out)
	if err != nil && !IsRPCError(err) {
		err = fmt.Errorf("%s: %w", label, err)
	}
	return out, err
}

func ValidBackgroundTaskStop(p proto.BackgroundTaskStopParams) bool {
	return len(p.SessionID) > 0 && len(p.SessionID) <= 256 && len(p.TaskID) > 0 && len(p.TaskID) <= 256
}

func IsRPCError(err error) bool {
	var coded *rpc.Error
	return errors.As(err, &coded)
}

// WithFlag carries an explicit acknowledgement into the node's ok result.
func WithFlag(res any, answer json.RawMessage, flag string) any {
	m, ok := res.(map[string]any)
	var fields map[string]json.RawMessage
	if ok && json.Unmarshal(answer, &fields) == nil && string(fields[flag]) == "true" {
		m[flag] = true
	}
	return res
}

// Interrupt forwards queue cancellation only to a runtime that implements it.
// Never acknowledge a stop when an older runtime still has pending input.
func Interrupt(call func(string, any) (json.RawMessage, error), id string, clear, supported, queued bool) (any, error, bool) {
	args := map[string]any{"session_id": id}
	if clear && supported {
		args["cancel_queued"] = true
	}
	if clear && !supported && queued {
		return nil, &rpc.Error{Code: "queue_not_cleared"}, true
	}
	out, err := call("session.interrupt", args)
	if err != nil {
		return nil, err, true
	}
	receipt := map[string]any{"ok": true}
	if clear && supported {
		var ack struct {
			Cancelled int `json:"cancelled_queued"`
		}
		if err := json.Unmarshal(out, &ack); err != nil {
			return nil, err, true
		}
		receipt["cancelled_queued"] = ack.Cancelled
	}
	return WithFlag(receipt, out, "settled"), nil, true
}

// ErrorCode is empty for transport failures without a structured RPC error.
func ErrorCode(err error) string {
	var e *rpc.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}
