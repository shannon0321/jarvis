package noderunner

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func droppedHost(context.Context, string, string) (net.Conn, error) {
	client, host := net.Pipe()
	_ = host.Close()
	return client, nil
}

func TestRunnerRedialsAndStepsAside(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		o := Options{Dir: t.TempDir(), Record: Record{Kind: "codex", Gen: "g1", Instance: "i1"}}
		var served atomic.Int32
		var idle, draining atomic.Bool
		o.Serve = func(ctx context.Context, c net.Conn) error {
			served.Add(1)
			_, err := c.Read(make([]byte, 1))
			return err
		}
		o.Idle = idle.Load
		o.Held = func() (int, bool) { return 0, draining.Load() }
		done := make(chan error, 1)
		go func() { done <- run(t.Context(), o, droppedHost) }()
		<-time.After(500 * time.Millisecond)
		synctest.Wait()
		if served.Load() != 3 || Find(o.Dir, "codex", "i1") == nil {
			t.Fatalf("want a registered runner with drops at 0, 100 and 300 ms, got %d attempts", served.Load())
		}
		draining.Store(true)
		<-time.After(time.Second)
		synctest.Wait()
		select {
		case <-done:
			t.Fatal("a busy runner stepped aside")
		default:
		}
		idle.Store(true)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if Find(o.Dir, "codex", "i1") != nil {
			t.Fatal("a drained runner left its record")
		}
	})
}

// The driver gives its last session up before it has stopped the session's server, and answers the host only then. The
// runner is still there for that answer, and for a session that comes back.
func TestADrainedRunnerIsThereForItsLastAnswer(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		o := Options{Dir: t.TempDir(), Record: Record{Kind: "agy", Gen: "g1", Instance: "i1"}, Idle: func() bool { return true }}
		var held atomic.Int32
		o.Held = func() (int, bool) { return int(held.Load()), true }
		o.Serve = func(ctx context.Context, c net.Conn) error { <-ctx.Done(); return ctx.Err() }
		done := make(chan error, 1)
		go func() { done <- run(t.Context(), o, droppedHost) }()
		there := func(after time.Duration) bool {
			<-time.After(after)
			synctest.Wait()
			return Find(o.Dir, "agy", "i1") != nil
		}
		if !there(6 * time.Second) {
			t.Fatal("it went while a release may still be answered")
		}
		held.Store(1)
		if !there(2 * time.Second) {
			t.Fatal("it went with a session that came back")
		}
		held.Store(0)
		if !there(6*time.Second) || there(6*time.Second) {
			t.Fatal("want it gone about ten seconds after the last session, not before")
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}

func TestRunnerBacksOffRefusedHellosUntilHostReplacement(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		o := Options{Dir: dir, Socket: filepath.Join(dir, "runtime.sock"), Record: Record{Kind: "codex", Gen: "g2", Instance: "i2"}}
		if err := os.WriteFile(o.Socket, []byte("host"), 0600); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		start := time.Now()
		var attempts []time.Duration
		o.Serve = func(context.Context, net.Conn) error {
			attempts = append(attempts, time.Since(start))
			if len(attempts) == 9 {
				<-time.After(3 * time.Second)
				return io.EOF
			}
			return fmt.Errorf("hello: %w", &rpc.Error{Code: "runtime_conflict", Message: "runtime ID reserved for the node companion"})
		}
		done := make(chan error, 1)
		go func() { done <- run(ctx, o, droppedHost) }()
		<-time.After(130 * time.Second)
		synctest.Wait()
		if Find(dir, "codex", "i2") == nil {
			t.Fatal("runner gave up its lease while refused")
		}
		if err := os.WriteFile(o.Socket, []byte("replacement"), 0600); err != nil {
			t.Fatal(err)
		}
		<-time.After(5 * time.Second)
		synctest.Wait()
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		want := []time.Duration{0, 1, 3, 7, 15, 31, 63, 123}
		for i := range want {
			want[i] *= time.Second
		}
		if len(attempts) != 10 || !slices.Equal(attempts[:8], want) {
			t.Fatalf("want capped refusal probes, got %v", attempts)
		}
		if attempts[8] > 131*time.Second || attempts[9]-attempts[8] != 3*time.Second+minWait {
			t.Fatalf("host replacement or healthy disconnect kept the refusal delay: %v", attempts)
		}
	})
}

func TestGenAndEnabled(t *testing.T) {
	if Gen("V1.2.3+Build 7") != "v1.2.3-build-7" || Gen("") != "dev" {
		t.Fatalf("Gen: %q %q", Gen("V1.2.3+Build 7"), Gen(""))
	}
	t.Setenv(Env, " codex , assistant,claude,codex")
	if got := Enabled(); len(got) != 2 || got[0] != "codex" || got[1] != "claude" {
		t.Fatalf("Enabled = %v (the headless assistant still runs in the host)", got)
	}
	t.Setenv(Env, "all")
	if got := Enabled(); len(got) != 3 || !Runs("claude") || !Runs("agy") || Runs("assistant") {
		t.Fatalf("all = %v", got)
	}
	for _, off := range []string{"", "off"} {
		t.Setenv(Env, off)
		if Enabled() != nil {
			t.Fatalf("%q put drivers in runners", off)
		}
	}
	// The service turns them on when nothing says otherwise, and leaves "off" alone.
	t.Setenv(Env, "off")
	DefaultOn()
	if Enabled() != nil {
		t.Fatal("DefaultOn overrode off")
	}
	t.Setenv(Env, "")
	_ = os.Unsetenv(Env)
	DefaultOn()
	if !Runs("codex") || !Runs("agy") {
		t.Fatalf("unset, the service runs %v", Enabled())
	}
}
