package node

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/mcpwait"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestLCUElicitationRPC(t *testing.T) {
	const callID = "12121212-1212-4212-8212-121212121212"
	const form = `{"mode":"form","message":"Allow Calculator?"}`
	type request struct {
		Conversation string          `json:"conversation"`
		Params       json.RawMessage `json:"params"`
		CallID       *string         `json:"call_id"`
	}
	for _, tc := range []struct {
		name, callID, action string
		managerError         bool
	}{
		{name: "correlated", callID: callID, action: "decline"},
		{name: "legacy", action: "decline"},
		{name: "invalid correlator", callID: "not-a-uuid", action: "decline"},
		{name: "manager error", callID: callID, action: "cancel", managerError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			nodeRead, hubWrite := io.Pipe()
			hubRead, nodeWrite := io.Pipe()
			defer nodeWrite.Close()
			defer hubWrite.Close()
			n := &Node{peer: rpc.New("node", nodeWrite)}
			hub := rpc.New("hub", hubWrite)
			requests := make(chan request, 1)
			hub.OnRequest = func(_ context.Context, method string, params json.RawMessage) (any, error) {
				if method != "computer.elicit" {
					return nil, errors.New("unexpected RPC method")
				}
				var req request
				if err := json.Unmarshal(params, &req); err != nil {
					return nil, err
				}
				requests <- req
				if tc.managerError {
					return nil, errors.New("elicitation unavailable")
				}
				return map[string]string{"action": "decline"}, nil
			}
			go func() { _ = n.peer.Serve(ctx, nodeRead) }()
			go func() { _ = hub.Serve(ctx, hubRead) }()
			answer, err := n.elicitLCU(mcpwait.WithCall(ctx, tc.callID), "conv-1", json.RawMessage(form))
			if err != nil || answer["action"] != tc.action {
				t.Fatalf("answer = %v, error = %v, want %q", answer, err, tc.action)
			}
			select {
			case req := <-requests:
				if req.Conversation != "conv-1" || string(req.Params) != form {
					t.Fatalf("conversation = %q, params = %s", req.Conversation, req.Params)
				}
				if tc.callID == callID {
					if req.CallID == nil || *req.CallID != callID {
						t.Fatalf("missing call ID %q", callID)
					}
				} else if req.CallID != nil {
					t.Fatalf("unexpected call ID %q", *req.CallID)
				}
			default:
				t.Fatal("elicitation never reached the Manager")
			}
		})
	}
}
