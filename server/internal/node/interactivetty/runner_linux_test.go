package interactivetty

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"
	"github.com/shannon0321/jarvis/server/internal/ttyexec"
	"mvdan.cc/sh/v3/shell"
)

type ptyHost struct {
	pane       host.Created
	label      string
	master     *os.File
	events     chan struct{}
	readDone   chan struct{}
	closed     chan struct{}
	process    chan error
	mu         sync.Mutex
	transcript strings.Builder
}

func (h *ptyHost) CreateSpace(_ context.Context, _, label string) (*host.Created, error) {
	h.label = label
	return &h.pane, nil
}

func (h *ptyHost) Run(_ context.Context, _ host.PaneRef, line string) error {
	words, err := shell.Fields(line, func(string) string { return "" })
	if err != nil || len(words) != 3 || words[1] != RunnerCommand {
		return fmt.Errorf("unexpected runner command")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestInteractiveTTYRunnerProcess$", "--", words[2])
	cmd.Env = append(os.Environ(), "PERSONA_TEST_TTY_RUNNER=1", "GORACE=atexit_sleep_ms=0")
	master, err := pty.Start(cmd)
	if err != nil {
		return err
	}
	h.master = master
	go func() { h.process <- cmd.Wait() }()
	go func() {
		defer close(h.readDone)
		buffer := make([]byte, 4096)
		for {
			n, err := master.Read(buffer)
			if n > 0 {
				h.mu.Lock()
				h.transcript.Write(buffer[:n])
				h.mu.Unlock()
				select {
				case h.events <- struct{}{}:
				default:
				}
			}
			if err != nil {
				return
			}
		}
	}()
	return nil
}

func (h *ptyHost) Watch(ctx context.Context, _ []host.PaneRef, changed func(bool)) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-h.events:
			changed(true)
		}
	}
}

func (h *ptyHost) Read(context.Context, host.PaneRef, host.ReadOpts) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.transcript.String(), nil
}

func (h *ptyHost) Close(ctx context.Context, pane host.PaneRef, space, slot string) error {
	defer close(h.closed)
	if pane != h.pane.Pane || space != h.pane.SpaceID || slot != h.pane.SlotID {
		return fmt.Errorf("closed a different pane")
	}
	if h.master == nil {
		return nil
	}
	defer h.master.Close()
	select {
	case err := <-h.process:
		if err != nil {
			return err
		}
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-h.readDone:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type ptyClock struct{ nanos atomic.Int64 }

func (c *ptyClock) Now() time.Time                     { return time.Unix(0, c.nanos.Load()).UTC() }
func (*ptyClock) After(time.Duration) <-chan time.Time { return nil }

func withPTY(t *testing.T) (*Domain, *ptyHost, *ptyClock, <-chan *ActiveTerminal, <-chan string) {
	t.Helper()
	h := &ptyHost{
		pane:   host.Created{Pane: host.PaneRef{Kind: host.Herdr, ID: "w9:p4"}, SpaceID: "w9", SlotID: "w9:t1"},
		events: make(chan struct{}, 1), readDone: make(chan struct{}), closed: make(chan struct{}),
		process: make(chan error, 1),
	}
	clock := &ptyClock{}
	state := make(chan *ActiveTerminal, 4)
	logs := make(chan string, 4)
	d := New(Dependencies{
		TerminalHost: h, Clock: clock, Executable: "/example/personad",
		OnStateChanged: func(_ string, active *ActiveTerminal) { state <- active },
		Logf:           func(format string, args ...any) { logs <- fmt.Sprintf(format, args...) },
	})
	return d, h, clock, state, logs
}

func receive[T any](t *testing.T, ctx context.Context, ch <-chan T) T {
	t.Helper()
	select {
	case got := <-ch:
		return got
	case <-ctx.Done():
		t.Fatal("timed out waiting for the interactive terminal")
		var zero T
		return zero
	}
}

func TestInteractiveTTYRunnerProcess(t *testing.T) {
	if os.Getenv("PERSONA_TEST_TTY_RUNNER") != "1" {
		return
	}
	if err := Runner(t.Context(), os.Args[len(os.Args)-1:]); err != nil {
		t.Fatal(err)
	}
}

func TestTTYRunnerWaitsForPasswordAndReturnsOnlyCommandOutput(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	d, h, clock, state, logs := withPTY(t)
	req := Request{
		SessionID: "example-session", Cwd: t.TempDir(), Title: "Sign in", Command: "/bin/sh",
		Env: []string{"TTY_FIXTURE=post-auth"},
		Args: []string{"-c", `
test -t 0 || exit 90
old=$(stty -g < /dev/tty) || exit 91
stty -echo < /dev/tty || exit 92
printf 'Password:' > /dev/tty
IFS= read -r answer < /dev/tty
stty "$old" < /dev/tty
test "$answer" = 'fixture-response' || exit 93
printf '%s stdout\n' "$TTY_FIXTURE"
printf '%s stderr\n' "$TTY_FIXTURE" >&2
`},
	}
	replies := make(chan ttyexec.Reply, 1)
	go func() {
		result, err := d.Run(ctx, req)
		if err != nil {
			replies <- ttyexec.Reply{Error: err.Error()}
			return
		}
		replies <- ttyexec.Reply{Result: &result}
	}()

	active := receive(t, ctx, state)
	if active == nil || active.ID == "" || active.PaneID != "w9:p4" || active.SessionID != req.SessionID ||
		active.PromptHint != "" || active.Title != req.Title || active.Command != req.Command ||
		!active.StartedAt.Equal(clock.Now()) || h.label != "Interactive · Sign in" {
		t.Fatalf("initial terminal = %+v, workspace label = %q", active, h.label)
	}
	prompt := receive(t, ctx, state)
	if prompt == nil || prompt.ID != active.ID || prompt.Prompt != "Password:" || active.Prompt != "" {
		t.Fatalf("first state = %+v, prompt state = %+v", active, prompt)
	}
	select {
	case reply := <-replies:
		t.Fatalf("returned before owner input: %+v", reply)
	default:
	}
	if _, err := d.Run(ctx, req); err == nil || !strings.Contains(err.Error(), "already") {
		t.Fatalf("second command in a waiting session returned %v", err)
	}

	clock.nanos.Store(int64(3 * time.Second))
	if _, err := io.WriteString(h.master, "fixture-response\n"); err != nil {
		t.Fatal(err)
	}
	if cleared := receive(t, ctx, state); cleared != nil {
		if cleared.Prompt != "" || receive(t, ctx, state) != nil {
			t.Fatalf("terminal was not cleared: %+v", cleared)
		}
	}
	receive(t, ctx, h.closed)
	reply := receive(t, ctx, replies)
	if reply.Result == nil || reply.Result.ExitCode != 0 || reply.Result.Duration != 3*time.Second ||
		reply.Result.Output != "post-auth stdout\npost-auth stderr\n" {
		t.Fatalf("reply = %+v, result = %+v", reply, reply.Result)
	}
	screen, _ := h.Read(ctx, h.pane.Pane, host.ReadOpts{})
	if strings.Contains(screen, "fixture-response") {
		t.Fatal("no-echo input appeared on the terminal")
	}
	select {
	case log := <-logs:
		t.Fatalf("unexpected terminal log: %s", log)
	default:
	}
}

func TestTerminatingAnInteractiveTerminalEndsOnlyItsProcessGroup(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	lifetime, closeSession := context.WithCancel(ctx)
	defer closeSession()
	d, h, _, state, logs := withPTY(t)
	payload, err := json.Marshal(Request{
		SessionID: "unverified-session", Cwd: t.TempDir(), Command: "/bin/sh", Args: []string{"-c", `
sleep 30 &
printf 'child=%s\nPassword:' "$!" > /dev/tty
wait
`},
	})
	if err != nil {
		t.Fatal(err)
	}
	client, peer := net.Pipe()
	defer client.Close()
	defer peer.Close()
	replies := make(chan ttyexec.Reply, 1)
	go func() {
		replies <- d.Handle(ctx, peer, nodeclient.Request{Kind: ttyexec.Method, Input: payload}, func(context.Context, net.Conn, nodeclient.Request) (string, context.Context) {
			return "verified-session", lifetime
		})
	}()
	active := receive(t, ctx, state)
	prompt := receive(t, ctx, state)
	if active == nil || active.SessionID != "verified-session" || prompt == nil || prompt.Prompt != "Password:" {
		t.Fatalf("states = %+v, %+v", active, prompt)
	}
	screen, _ := h.Read(ctx, h.pane.Pane, host.ReadOpts{})
	_, after, ok := strings.Cut(screen, "child=")
	pidText, _, _ := strings.Cut(after, "\r")
	pid, err := strconv.Atoi(pidText)
	if !ok || err != nil || pid <= 1 {
		t.Fatal("PTY did not report the child PID")
	}
	defer func() {
		// A failing test must clean up any child still running.
		if p, err := os.FindProcess(pid); err == nil && liveProcess(pid) {
			_ = p.Kill()
		}
	}()

	if err := d.Terminate(ctx, "verified-session", "old-terminal"); !errors.Is(err, ErrTerminalClosed) {
		t.Fatalf("stale termination: %v", err)
	}
	if err := d.Terminate(ctx, "verified-session", active.ID); err != nil || lifetime.Err() != nil {
		t.Fatalf("termination or owning session state: %v / %v", err, lifetime.Err())
	}
	if cleared := receive(t, ctx, state); cleared != nil {
		t.Fatalf("terminal was not cleared: %+v", cleared)
	}
	receive(t, ctx, h.closed)
	reply := receive(t, ctx, replies)
	if reply.Result != nil || reply.Error != ErrTerminated.Error() {
		t.Fatalf("reply = %+v", reply)
	}
	until := time.Now().Add(time.Second)
	for liveProcess(pid) && time.Now().Before(until) {
		runtime.Gosched()
	}
	if liveProcess(pid) {
		t.Fatal("foreground process group survived cancellation")
	}
	select {
	case log := <-logs:
		t.Fatalf("unexpected terminal log: %s", log)
	default:
	}
}

func liveProcess(pid int) bool {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	return !strings.HasPrefix(string(stat[strings.LastIndexByte(string(stat), ')')+2:]), "Z ")
}

func TestTerminalOutputKeepsTheTailAndRemovesTerminalEscapes(t *testing.T) {
	t.Parallel()
	output := &terminalOutput{terminal: io.Discard}
	_, _ = io.WriteString(output, strings.Repeat("x", outputLimit+1))
	_, _ = io.WriteString(output, "\x1b[31mend\x1b[0m\n")
	text := output.text()
	if len(output.tail) != outputLimit || strings.ContainsRune(text, '\x1b') || !strings.HasSuffix(text, "end\n") {
		t.Fatalf("terminal output length = %d, captured length = %d", len(text), len(output.tail))
	}
}
