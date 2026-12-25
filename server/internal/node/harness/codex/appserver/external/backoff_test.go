package external

import (
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A failing Unix endpoint waits 5, 10, 20, 40, then 60 s between attempts while its socket looks the same; a changed
// socket, another spec or a handshake that went through ends the wait, and WebSocket endpoints never wait.
func TestCodexRetryBackoff(t *testing.T) {
	unix := proto.CodexServer{ID: "s", Home: "/h", Endpoint: "unix:///h/app-server-control/app-server-control.sock"}
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	// fail makes n attempts at spec fail, each as soon as it is due, and returns the waits between them.
	fail := func(r *Backoff, spec proto.CodexServer, print string, at time.Time, n int) ([]time.Duration, time.Time) {
		var waits []time.Duration
		for range n {
			r.Attempted(spec, at, print)
			r.Ended(spec, false)
			next := at
			for !r.Due(spec, next, print) {
				next = next.Add(100 * time.Millisecond)
			}
			waits = append(waits, next.Sub(at)+appserver.RetrySlack)
			at = next
		}
		return waits, at
	}
	sec := func(waits []time.Duration) (out []int) {
		for _, w := range waits {
			out = append(out, int(w/time.Second))
		}
		return out
	}

	r := &Backoff{}
	waits, at := fail(r, unix, "p", t0, 7)
	if got, want := sec(waits), []int{5, 10, 20, 40, 60, 60, 60}; !slices.Equal(got, want) {
		t.Fatalf("waits %v, want %v", got, want)
	}
	r.Attempted(unix, at, "p") // at: when the next was due
	r.Ended(unix, false)
	if r.Due(unix, at.Add(time.Second), "p") {
		t.Fatal("due a second after a failed attempt")
	}
	if !r.Due(unix, at.Add(time.Second), "p2") {
		t.Fatal("a changed socket waited")
	}
	moved := unix
	moved.Endpoint = "unix:///h/other.sock"
	if !r.Due(moved, at.Add(time.Second), "p") {
		t.Fatal("another spec waited")
	}

	// A handshake that went through: the next failure waits 5 s again.
	r.Attempted(unix, at, "p")
	r.Ended(unix, true)
	if !r.Due(unix, at, "p") {
		t.Fatal("waited after a connection")
	}
	if waits, _ := fail(r, unix, "p", at, 2); !slices.Equal(sec(waits), []int{5, 10}) {
		t.Fatalf("after a connection: waits %v", sec(waits))
	}

	// WebSocket endpoints keep the 5 s of runCodex's ticks.
	tcp := proto.CodexServer{ID: "w", Home: "/h", Endpoint: "ws://127.0.0.1:1"}
	if waits, _ := fail(&Backoff{}, tcp, EndpointFingerprint(tcp.Endpoint), t0, 6); !slices.Equal(sec(waits), []int{2, 2, 2, 2, 2, 2}) {
		t.Fatalf("a WebSocket endpoint waited %v (0 s: due at once, shown plus the slack)", sec(waits))
	}
}
