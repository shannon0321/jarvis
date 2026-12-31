package codex

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestTerminalReceiptSurvivesHostLoss(t *testing.T) {
	t.Parallel()
	cfg := Config{State: filepath.Join(t.TempDir(), "codex.json")}
	r := NewRuntime(cfg)
	s := r.newSession(Profile{Name: "codex"}, "/work")
	s.row.SourceThreadID, s.ready = "thread", true
	r.sessions[s.row.SessionID] = s
	p := &companion{r: r}
	s.process = p
	// No attached host while the app-server completes.
	s.liveTurn = proto.LiveAnchor{Turn: 7, ClientMessageID: "input"}
	s.liveInputTurn = "turn-a"
	p.notificationLocked(s, "turn/started", nativeEvent{Turn: nativeTurn{ID: "turn-a"}})
	p.notificationLocked(s, "turn/completed", nativeEvent{Turn: nativeTurn{ID: "turn-a", Status: "completed"}})
	p.notificationLocked(s, "turn/started", nativeEvent{Turn: nativeTurn{ID: "turn-b"}})
	p.notificationLocked(s, "turn/completed", nativeEvent{Turn: nativeTurn{ID: "turn-b", Status: "completed"}})
	p.notificationLocked(s, "turn/completed", nativeEvent{Turn: nativeTurn{ID: "turn-a", Status: "completed"}})
	next := NewRuntime(cfg).sessions[s.row.SessionID]
	raw, err := json.Marshal(next.listed())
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
	if p := got.TurnReceipts().Pending; len(p) != 2 || p[1].Cursor != 2 || p[0].Cursor != 1 || p[0].NativeID == "" || p[0].At.IsZero() || p[0].Turn != 7 || p[0].ClientMessageID != "input" {
		t.Fatalf("restored terminal receipts = %+v", p)
	}
}
