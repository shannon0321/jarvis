package machine

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/shannon0321/jarvis/server/internal/nodeupdate"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// UpdateStager stages and confirms an update using the resident's storage.
type UpdateStager interface {
	Capability() (bool, string)
	StagedVersion() string
	Begin(proto.NodeUpdateBeginParams) (proto.NodeUpdateBeginResult, error)
	Chunk(proto.NodeUpdateChunkParams) (proto.NodeUpdateChunkResult, error)
	Commit(context.Context, string, func() error) (proto.NodeUpdateCommitResult, error)
	Abort(string) error
	Confirm(string) error
}

const updateCommitMethod = "node.update.commit"

// UpdateRPC stages an update and records the requested grace only after commit succeeds.
func UpdateRPC(ctx context.Context, stager UpdateStager, residentHandover bool, busy func() bool, setGrace func(time.Duration), method string, params json.RawMessage) (any, error) {
	if ok, reason := stager.Capability(); !ok {
		return nil, fmt.Errorf("node update unavailable: %s", reason)
	}
	switch method {
	case "node.update.status":
		return proto.NodeUpdateStatus{StagedVersion: stager.StagedVersion()}, nil
	case "node.update.begin":
		var p proto.NodeUpdateBeginParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return stager.Begin(p)
	case "node.update.chunk":
		// Bound the base64 payload before decoding an untrusted allocation.
		if len(params) > 2*nodeupdate.MaxChunk+1024 {
			return nil, fmt.Errorf("node chunk exceeds limit")
		}
		var p proto.NodeUpdateChunkParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return stager.Chunk(p)
	case updateCommitMethod:
		var p proto.NodeUpdateCommitParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		if p.HandoffGraceSeconds != nil && (*p.HandoffGraceSeconds < 0 || *p.HandoffGraceSeconds > proto.MaxNodeUpdateHandoffGraceSeconds) {
			return nil, fmt.Errorf("handoff_grace_seconds must be between 0 and %d", proto.MaxNodeUpdateHandoffGraceSeconds)
		}
		var idle func() error
		if !residentHandover || !p.StageWhileBusy {
			idle = func() error {
				if busy() {
					return &rpc.Error{Code: proto.CodeNodeUpdateBusy, Message: proto.CodeNodeUpdateBusy}
				}
				return nil
			}
		}
		result, err := stager.Commit(ctx, p.ID, idle)
		if err == nil && p.HandoffGraceSeconds != nil {
			setGrace(time.Duration(*p.HandoffGraceSeconds) * time.Second)
		}
		return result, err
	case "node.update.abort":
		var p proto.NodeUpdateAbortParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, stager.Abort(p.ID)
	case "node.update.confirm":
		var p proto.NodeUpdateConfirmParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, stager.Confirm(p.Version)
	default:
		return nil, fmt.Errorf("unknown node update method %q", method)
	}
}

// UpdateResponseWritten signals the resident only after the transport has
// written the successful reply to this update's commit request.
func UpdateResponseWritten(responseWritten func(string)) func(string, any) {
	return func(method string, result any) {
		commit, ok := result.(proto.NodeUpdateCommitResult)
		if method == updateCommitMethod && ok && commit.Accepted && commit.ID != "" {
			responseWritten(commit.ID)
		}
	}
}
