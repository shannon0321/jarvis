package codex

import (
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// A runner's driver (Live) asks the host again on the next connection when the one it asked on ended first: a card
// waiting for the owner survives the host's swap instead of being declined.
func TestLiveDriverAsksTheNextHostAgain(t *testing.T) {
	r := NewRuntime(Config{Dialect: "codex"})
	r.Live(t.Context())
	first, firstHost := net.Pipe()
	gone := rpc.New("gone", first)
	go func() { _ = gone.Serve(t.Context(), first) }()
	r.attach(gone)
	got := make(chan error, 1)
	var out map[string]string
	go func() { got <- r.callHost(t.Context(), "interaction.create", map[string]string{"id": "card-1"}, &out) }()
	time.Sleep(20 * time.Millisecond)
	_ = firstHost.Close() // the host went away with the card unanswered
	second, secondHost := net.Pipe()
	host := rpc.New("host", secondHost)
	host.OnRequest = func(_ context.Context, method string, params json.RawMessage) (any, error) {
		return map[string]string{"answered": method}, nil
	}
	go func() { _ = host.Serve(t.Context(), secondHost) }()
	next := rpc.New("next", second)
	go func() { _ = next.Serve(t.Context(), second) }()
	r.attach(next)
	select {
	case err := <-got:
		if err != nil || out["answered"] != "interaction.create" {
			t.Fatalf("asked again: %v %v", err, out)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the card was not asked again on the next connection")
	}
}

// In the host (no Live) a connection that ends fails the call as before.
func TestHostDriverFailsWithItsConnection(t *testing.T) {
	r := NewRuntime(Config{Dialect: "codex"})
	a, b := net.Pipe()
	p := rpc.New("only", a)
	go func() { _ = p.Serve(t.Context(), a) }()
	r.attach(p)
	_ = b.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := r.callHost(ctx, "interaction.create", nil, nil); err == nil || ctx.Err() != nil {
		t.Fatalf("got %v (ctx %v)", err, ctx.Err())
	}
}
