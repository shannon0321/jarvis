package node

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestModelRetryIgnoresUnattestedProviderFailures(t *testing.T) {
	n := &Node{}
	p := &assistantProc{id: "retry-session", launcher: "claude"}
	for _, text := range []string{"API Error: 503 unavailable", "429 throttled", "connection lost", "408 timeout", "401 upstream 503", "403 timeout", "model_not_found"} {
		if n.recoverAssistantResult(p, true, text) {
			t.Fatalf("node started an immediate recovery for %q", text)
		}
	}
}

func TestModelRetryRestoredReceipt(t *testing.T) {
	n := &Node{}
	id, msg := "session", "model-retry:session:1:1"
	n.restoreEchoes([]echoRecord{{SessionID: id, ClientMsgID: msg, Line: "user-1", SentAt: time.Now(), In: echoInTranscript}})
	sent := 0
	for i := 0; i < 3; i++ {
		if err := n.sendEchoed(id, msg, "Continue", 0, echoAfter{}, func() error { sent++; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if sent != 0 {
		t.Fatal("a completed continuation was replayed after receipt restoration")
	}
}

func TestModelRetryRPCRejectsLegacyContinuation(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	params, err := json.Marshal(map[string]any{
		"session_id": id, "text": "Continue", "client_msg_id": "model-retry:" + id + ":1:1",
		"agent_send_settings": true, "model": "never-apply",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"assistant.send", "session.send"} {
		for _, cause := range []proto.StopCause{proto.StopUnknown, proto.StopUser, proto.StopExit} {
			t.Run(method+"/"+cause.String(), func(t *testing.T) {
				n := assistantNode(t)
				n.state.Put(id, sessions.Record{StopCause: cause})
				_, err := n.handle(t.Context(), method, params)
				if !errors.Is(err, rpc.ErrNotSent) || !errors.Is(err, errAssistantRecoveryCancelled) {
					t.Fatalf("legacy continuation refusal for %s: %v", cause, err)
				}
			})
		}
	}
}
