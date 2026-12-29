package nodecmd

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/claude"
	"github.com/shannon0321/jarvis/server/internal/noderunner"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/testhome"
)

// A conversation forked and not yet answered is asked for its transcript while the driver still reads State, before
// there is a driver to ask the host through: the runner of a new build panicked there, on every start.
func TestAClaudeRunnerStartsWithAPendingFork(t *testing.T) {
	dir := testhome.ShortDir(t)
	t.Setenv("HOME", dir)
	t.Setenv("PERSONA_HOME", dir)
	const id = "11111111-2222-4333-8444-555555555555"
	state, err := json.Marshal([]map[string]any{{"session_id": id, "launcher": "claude", "cwd": dir,
		"pending_fork": map[string]any{"source": "66666666-7777-4888-8999-000000000000"},
		"started_at":   time.Now(), "updated_at": time.Now()}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "companions"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "companions", "claude.json"), state, 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := newRunnerDriver(t.Context(), noderunner.Record{Kind: "claude", Gen: "v2", Instance: "instance"}, dir, "personad",
		log.New(io.Discard, "", 0).Printf)
	if err != nil {
		t.Fatal(err)
	}
	if held, _ := d.held(); held != 1 {
		t.Fatalf("the runner holds %d conversations, want the forked one", held)
	}
}

type fakeClaudeProc struct {
	inR  *io.PipeReader
	inW  *io.PipeWriter
	outR *io.PipeReader
	outW *io.PipeWriter
	done chan struct{}
	once sync.Once
}

func newFakeClaudeProc() *fakeClaudeProc {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	p := &fakeClaudeProc{inR: inR, inW: inW, outR: outR, outW: outW, done: make(chan struct{})}
	go func() { // a CLI that is up answers what it is asked
		for lines := bufio.NewScanner(inR); lines.Scan(); {
			var request struct {
				ID string `json:"request_id"`
			}
			if json.Unmarshal(lines.Bytes(), &request) == nil && request.ID != "" {
				_, _ = fmt.Fprintf(outW, `{"type":"control_response","response":{"subtype":"success","request_id":%q}}`+"\n", request.ID)
			}
		}
	}()
	return p
}

func (p *fakeClaudeProc) Input() io.Writer  { return p.inW }
func (p *fakeClaudeProc) Output() io.Reader { return p.outR }
func (p *fakeClaudeProc) Stop() {
	p.once.Do(func() {
		_ = p.inW.Close()
		_ = p.inR.Close()
		_ = p.outW.Close()
		_ = p.outR.Close()
		close(p.done)
	})
}
func (p *fakeClaudeProc) Wait() error { <-p.done; return nil }

type fakeClaudeSpawner struct {
	proc *fakeClaudeProc
}

func (s fakeClaudeSpawner) Spawn(context.Context, claude.LaunchSpec) (claude.Process, error) {
	return s.proc, nil
}

func TestClaudeRunnerLogsUnhandledEvents(t *testing.T) {
	dir := testhome.ShortDir(t)
	var mu sync.Mutex
	var logs bytes.Buffer
	logged := make(chan string, 4)
	logf := func(format string, args ...any) {
		line := fmt.Sprintf(format, args...)
		mu.Lock()
		logs.WriteString(line + "\n")
		mu.Unlock()
		select {
		case logged <- line:
		default:
		}
	}
	cfg := claudeRunnerConfig(t.Context(), noderunner.Record{Kind: "claude", Gen: "v2", Instance: "inst-1"}, dir, "personad",
		func(context.Context, string, any, any) error { return nil }, func() bool { return true }, logf)
	if cfg.OnUnhandledEvent == nil {
		t.Fatal("claude runner config missing OnUnhandledEvent callback")
	}
	proc := newFakeClaudeProc()
	t.Cleanup(proc.Stop)
	cfg.Spawner = fakeClaudeSpawner{proc: proc}
	cfg.Launchers = func(string, string) []claude.LauncherSpec {
		return []claude.LauncherSpec{{Name: "claude", Binary: "claude"}}
	}
	cfg.TicketIssuer = nil

	rt := claude.NewRuntime(cfg)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	rt.Live(ctx)

	a, b := net.Pipe()
	t.Cleanup(func() { _ = a.Close(); _ = b.Close() })
	go func() { _ = rt.Serve(ctx, b) }()

	peer := rpc.New("host", a)
	hello := make(chan struct{}, 1)
	peer.OnRequest = func(_ context.Context, method string, _ json.RawMessage) (any, error) {
		if method == "runtime.hello" {
			select {
			case hello <- struct{}{}:
			default:
			}
		}
		return map[string]any{}, nil
	}
	go func() { _ = peer.Serve(ctx, a) }()
	select {
	case <-hello:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for runtime.hello")
	}

	const sid = "22222222-3333-4444-8555-666666666666"
	if err := peer.Call(ctx, "session.start", map[string]any{"session_id": sid, "cwd": dir, "launcher": "claude"}, nil); err != nil {
		t.Fatalf("session.start: %v", err)
	}
	_, _ = io.WriteString(proc.outW, `{"type":"future_claude_frame","secret":"do-not-log-this"}`+"\n")

	want := "claude: unhandled " + sid + " future_claude_frame: unrecognized_type"
	select {
	case line := <-logged:
		if line != want {
			t.Fatalf("logged %q, want %q", line, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for unhandled event log")
	}
	mu.Lock()
	all := logs.String()
	mu.Unlock()
	if strings.Contains(all, "do-not-log-this") {
		t.Fatalf("unhandled log leaked raw excerpt: %q", all)
	}
}
