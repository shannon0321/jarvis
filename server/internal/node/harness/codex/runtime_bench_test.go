package codex

import (
	"fmt"
	"io"
	"sync"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// BenchmarkRunnerInventory sends a native status update from every app-server
// concurrently. Each event refreshes its own row in the shared inventory.
func BenchmarkRunnerInventory(b *testing.B) {
	r := NewRuntime(Config{Clock: clockFixture{}})
	r.Live(b.Context())
	r.attach(rpc.New("fixture", io.Discard))
	var apps [100]*companion
	for i := range apps {
		s := r.newSession(Profile{Name: "codex"}, "/work")
		s.row.SessionID = fmt.Sprintf("agent-%03d", i)
		s.row.SourceThreadID, s.ready = "main", true
		r.sessions[s.row.SessionID] = s
		s.process = &companion{r: r, primary: s, threads: map[string]*companionSession{"main": s}}
		apps[i] = s.process
	}
	r.mu.Lock()
	r.publishLocked()
	r.unlockAndSend()
	// Alternate real transitions so each burst still exercises 100 full frames.
	active := Message{Method: "thread/status/changed", Params: []byte(`{"threadId":"main","status":"active"}`)}
	idle := Message{Method: "thread/status/changed", Params: []byte(`{"threadId":"main","status":"idle"}`)}
	b.ReportAllocs()
	var wg sync.WaitGroup
	for b.Loop() {
		for _, app := range apps {
			wg.Go(func() { app.event(active) })
		}
		wg.Wait()
		active, idle = idle, active
	}
}
