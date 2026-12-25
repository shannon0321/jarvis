package claude

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The list holds every session the owner ever kept. Pushing it for each line a worker writes made the turn's end
// wait behind them, for close to an hour on a busy computer.
func TestAWorkersOutputDoesNotWaitForTheSessionList(t *testing.T) {
	t.Parallel()
	state := filepath.Join(t.TempDir(), "claude.json")
	var rows []stored
	for i := range 100 {
		rows = append(rows, stored{Session: fmt.Sprintf("b%07d-1234-4234-8234-123456789abc", i), Launcher: "wrapped", Cwd: "/tmp", LastStatus: proto.StatusIdle,
			StartedAt: time.Unix(100, 0).UTC(), UpdatedAt: time.Unix(120, 0).UTC()})
	}
	raw, _ := json.Marshal(rows)
	if err := os.WriteFile(state, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	f := connect(t, func(c *Config) { c.State = state })
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "First", nil)
	_ = take(t, f.ctx, p.received)
	const events = 400
	go func() {
		for range events {
			_, _ = fmt.Fprintln(p.stdout, `{"type":"system","subtype":"thinking_tokens"}`)
		}
		_, _ = fmt.Fprintln(p.stdout, `{"type":"result","subtype":"success","is_error":false,"result":"Done","uuid":"r1"}`)
	}()
	lists := 0
	for {
		e := take(t, f.ctx, f.events)
		if e.kind != "runtime.sessions" {
			continue
		}
		lists++
		var list struct{ Sessions []proto.Session }
		if err := json.Unmarshal(e.raw, &list); err != nil {
			t.Fatal(err)
		}
		done := false
		for _, s := range list.Sessions {
			done = done || s.SessionID == sid && s.Status == proto.StatusIdle && lists > 1 && s.Rev > events
		}
		if done {
			break
		}
	}
	if lists > events/4 {
		t.Fatalf("%d list pushes for %d worker events", lists, events)
	}
}

// A stop may not depend on the worker answering: one that does not is ended.
func TestStoppingAWorkerThatDoesNotAnswerEndsIt(t *testing.T) {
	t.Parallel()
	f := connect(t, func(c *Config) { c.ControlTimeout = 120 * time.Millisecond })
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "First", nil)
	_ = take(t, f.ctx, p.received)
	f.call(t, "session.send", map[string]any{"session_id": sid, "client_msg_id": "next", "text": "Next"}, nil)
	_ = take(t, f.ctx, p.received)
	var receipt struct {
		Settled   bool
		Cancelled int `json:"cancelled_queued"`
	}
	f.call(t, "session.interrupt", map[string]any{"session_id": sid, "cancel_queued": true}, &receipt)
	if !receipt.Settled || receipt.Cancelled != 1 {
		t.Fatalf("receipt = %+v", receipt)
	}
	if _, err := fmt.Fprintln(p.stdout); err != io.ErrClosedPipe {
		t.Fatalf("unresponsive worker's output remains open: %v", err)
	}
	f.next(t, "runtime.sessions", func(raw json.RawMessage) bool {
		var list struct{ Sessions []proto.Session }
		return json.Unmarshal(raw, &list) == nil && len(list.Sessions) == 1 && list.Sessions[0].Status == proto.StatusIdle && len(list.Sessions[0].Queued) == 0
	})
}
