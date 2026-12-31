package claude

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestTerminalReceiptSurvivesHostLoss(t *testing.T) {
	t.Parallel()
	cfg := Config{State: filepath.Join(t.TempDir(), "claude.json")}
	r := NewRuntime(cfg)
	c := r.newConnection(t.Context())
	s := r.newSession(launch{ID: sid, Launcher: "claude"})
	c.recordInput(s, &input{id: "native", client: "input", text: "Hello"})
	c.finishTurn(s, proto.StatusDone)
	next := NewRuntime(cfg).sessions[sid]
	raw, err := json.Marshal(next.snapshot())
	if err != nil {
		t.Fatal(err)
	}
	var got proto.Session
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.TurnReceipts() == nil {
		t.Fatal("restored session lost its terminal channel")
	}
	if p := got.TurnReceipts().Pending; len(p) != 1 || p[0].Cursor != 1 || p[0].NativeID == "" || p[0].At.IsZero() || p[0].Turn != 1 || p[0].ClientMessageID != "input" {
		t.Fatalf("restored terminal receipts = %+v", p)
	}
}
