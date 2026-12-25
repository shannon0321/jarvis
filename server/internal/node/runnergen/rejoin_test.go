package runnergen

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/noderunner"
)

// starting is a host that starts beside the runners registered in dir: it hears them one by one.
type starting struct {
	mu    sync.Mutex
	heard map[string]bool
	said  []string
	ready chan struct{} // closed once the host serves
	at    time.Time     // when it did
}

func startHost(ctx context.Context, dir string) *starting {
	h := &starting{heard: map[string]bool{}, ready: make(chan struct{})}
	go func() {
		Rejoin(ctx, dir, func(instance string) bool {
			h.mu.Lock()
			defer h.mu.Unlock()
			return h.heard[instance]
		}, func(f string, a ...any) { h.said = append(h.said, fmt.Sprintf(f, a...)) })
		h.at = time.Now()
		close(h.ready)
	}()
	return h
}

func (h *starting) hear(instance string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.heard[instance] = true
}

func (h *starting) serves() bool {
	time.Sleep(rejoinEvery) // sleep-ok: virtual
	synctest.Wait()
	select {
	case <-h.ready:
		return true
	default:
		return false
	}
}

func register(t *testing.T, dir, kind, gen string) *noderunner.Lease {
	t.Helper()
	lease, err := noderunner.Register(dir, noderunner.Record{Kind: kind, Gen: gen, Instance: kind + gen})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lease.Close)
	return lease
}

// A host that starts serves once the last runner that outlived the one before it has said what it runs: both
// generations of a kind, for either may have a turn under way. One that ends meanwhile has nothing more to say, and a
// kind that runs in the host itself is no runner's.
func TestAHostThatStartsHearsEveryLiveRunnerFirst(t *testing.T) {
	t.Setenv(noderunner.Env, "claude,agy")
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		register(t, dir, "claude", "v1")
		register(t, dir, "claude", "v2")
		register(t, dir, "codex", "v1")
		ending := register(t, dir, "agy", "v1")
		h := startHost(t.Context(), dir)
		if h.serves() {
			t.Fatal("it serves with no runner heard")
		}
		h.hear("claudev2")
		ending.Close()
		if h.serves() {
			t.Fatal("it serves while the older generation, which has the turns, is not heard")
		}
		h.hear("claudev1")
		if !h.serves() {
			t.Fatal("it still waits with every runner heard")
		}
		if len(h.said) != 1 || !strings.Contains(h.said[0], "agy v1, claude v1, claude v2") {
			t.Fatalf("said %q", h.said)
		}
		if alone := startHost(t.Context(), t.TempDir()); !alone.serves() || len(alone.said) != 0 {
			t.Fatalf("a host with no runner waited, or said %q", alone.said)
		}
	})
}

// A runner that lives and never speaks holds the computer back for RejoinWait and no longer.
func TestAHostServesWithoutARunnerThatNeverSpeaks(t *testing.T) {
	t.Setenv(noderunner.Env, "claude")
	synctest.Test(t, func(t *testing.T) {
		dir, began := t.TempDir(), time.Now()
		register(t, dir, "claude", "v1")
		h := startHost(t.Context(), dir)
		<-h.ready
		if waited := h.at.Sub(began); waited != RejoinWait {
			t.Fatalf("waited %s", waited)
		}
		if len(h.said) != 2 || !strings.Contains(h.said[1], "without these runners") || !strings.Contains(h.said[1], "claude v1") {
			t.Fatalf("said %q", h.said)
		}
		ctx, stop := context.WithCancel(t.Context())
		stopped := startHost(ctx, dir)
		if stopped.serves() {
			t.Fatal("it serves with no runner heard")
		}
		stop()
		if <-stopped.ready; len(stopped.said) != 1 {
			t.Fatalf("a host told to stop said that it serves: %q", stopped.said)
		}
	})
}
