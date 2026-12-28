package claude

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assetrecovery"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/idlereap"
	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/osproc"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
)

type LaunchSpec struct {
	Binary, Cwd string
	Args, Env   []string
	Stderr      io.Writer
}

type Spawner interface {
	Spawn(context.Context, LaunchSpec) (Process, error)
}

// Stop closes the pipes and stops the child. It must be safe to call concurrently with I/O and Wait.
type Process interface {
	Input() io.Writer
	Output() io.Reader
	Stop()
	Wait() error
}

type execSpawner struct{}

func (execSpawner) Spawn(ctx context.Context, spec LaunchSpec) (Process, error) {
	cmd := exec.CommandContext(ctx, spec.Binary, spec.Args...)
	cmd.Dir, cmd.Env = spec.Cwd, append(cmd.Environ(), spec.Env...)
	cmd.Stderr = spec.Stderr
	cmd.WaitDelay = time.Second // a descendant can inherit the stderr pipe
	return harness.StartChild(cmd, len(spec.Args) > 0 && spec.Args[0] == "-ic")
}

type worker struct {
	used              idlereap.Stamp
	wakeAt            time.Time // guarded by the session mutex
	cron              bool      // guarded by the session mutex
	matcher           *assetrecovery.Matcher
	limits            proto.ProviderModel
	proc              Process
	stderr            *osproc.TailBuffer
	ctx               context.Context
	cancel            context.CancelFunc
	forget            func() // drops the worker's record once it exits
	done              chan struct{}
	writeGate         chan struct{}
	mu                sync.Mutex
	next              int
	acks              map[string]chan controlResponse
	cards             map[string]context.CancelFunc // guarded by the session mutex
	firstInputWritten bool                          // guarded by the session mutex
}

type controlResponse struct {
	ID       string          `json:"request_id"`
	Subtype  string          `json:"subtype"`
	Error    string          `json:"error"`
	Response json.RawMessage `json:"response"`
}

func (w *worker) stop() {
	w.cancel()
	w.proc.Stop()
}

func (w *worker) write(ctx context.Context, v any) error {
	select {
	case w.writeGate <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	case <-w.done:
		return io.EOF
	}
	if err := ctx.Err(); err != nil {
		<-w.writeGate
		return err
	}
	written := make(chan error, 1)
	go func() {
		err := json.NewEncoder(w.proc.Input()).Encode(v)
		<-w.writeGate
		written <- err
	}()
	select {
	case err := <-written:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-w.done:
		return io.EOF
	}
}

func (w *worker) control(ctx context.Context, timeout time.Duration, request map[string]any) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	w.mu.Lock()
	w.next++
	id := "persona-" + strconv.Itoa(w.next)
	ack := make(chan controlResponse, 1)
	w.acks[id] = ack
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		delete(w.acks, id)
		w.mu.Unlock()
	}()
	if err := w.write(ctx, map[string]any{"type": "control_request", "request_id": id, "request": request}); err != nil {
		return nil, err
	}
	read := func(response controlResponse) (json.RawMessage, error) {
		if response.Subtype == "success" {
			return response.Response, nil
		}
		return nil, &rpc.Error{Code: "assistant_control_failed", Message: response.Error}
	}
	select {
	case response := <-ack:
		return read(response)
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-w.done:
		select {
		case response := <-ack:
			return read(response)
		default:
			return nil, io.EOF
		}
	}
}

func (w *worker) acknowledge(res controlResponse) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if ack := w.acks[res.ID]; ack != nil {
		delete(w.acks, res.ID)
		ack <- res
	}
}

func (r *Runtime) launch(ctx context.Context, row launch, persistent bool) (*worker, error) {
	l, err := r.launcher(row.Launcher)
	if err != nil {
		return nil, err
	}
	if row.Isolated && !l.CatalogOnly {
		return nil, refuse("invalid_launcher")
	}
	limits, err := l.selection(row.Model, row.Effort)
	if err != nil {
		return nil, err
	}
	contextLaunch, err := harness.MessagesContext().Bind(row.Binding)
	if err != nil {
		return nil, err
	}
	var matcher *assetrecovery.Matcher
	if persistent && l.CatalogOnly {
		policy, enabled, err := launchpolicy.ReadRestrictedAssetRecovery(r.policyRoot(), l.Name)
		if err != nil {
			return nil, err
		}
		if enabled {
			matcher, err = assetrecovery.Compile(policy)
			if err != nil {
				return nil, err
			}
		}
	}
	stderr := new(osproc.TailBuffer)
	spec := LaunchSpec{Binary: l.Binary, Cwd: row.Cwd, Stderr: stderr}
	spec.Args = append(spec.Args, l.Args...)
	spec.Env = append(spec.Env, l.Env...)
	spec.Env = append(spec.Env, contextLaunch.Env...)
	spec.Args = append(spec.Args, contextLaunch.Argv...)
	spec.Args = append(spec.Args, "-p", "--input-format", "stream-json", "--output-format", "stream-json",
		"--include-partial-messages", "--verbose", "--permission-prompt-tool", "stdio")
	if row.ResumeID != "" {
		spec.Args = append(spec.Args, "--resume", row.ResumeID)
	}
	if row.Fork {
		spec.Args = append(spec.Args, "--fork-session")
	}
	if row.ResumeAt != "" {
		spec.Args = append(spec.Args, "--resume-session-at", row.ResumeAt)
	}
	if row.ResumeID == "" || row.Fork {
		spec.Args = append(spec.Args, "--session-id", cmp.Or(row.NativeID, row.ID))
	}
	spec.Args = append(spec.Args, harnesspolicy.Claude.Args(row.Mode)...)
	spec.Args = append(spec.Args, harnesspolicy.ClaudeTaskWorkerArgs(row.Mode, persistent && row.TaskWorker)...)
	for _, arg := range []struct{ flag, value string }{
		{"--model", cmp.Or(contextLaunch.Model, row.Model)}, {"--effort", row.Effort},
	} {
		if arg.value != "" && !(arg.flag == "--effort" && arg.value == "auto") {
			spec.Args = append(spec.Args, arg.flag, arg.value)
		}
	}
	if !persistent {
		spec.Args = append(spec.Args, "--no-session-persistence")
	}
	if persistent {
		r.reapOrphans() // one a crashed runner left may still be at work on this conversation
		flags, env, err := ProjectInstructions(r.policyRoot(), row.Cwd, ExcludesInstructions(shellcmd.EnvValue(spec.Env, "CLAUDE_CONFIG_DIR"), row.Cwd))
		if err != nil {
			r.cfg.Logf("claude %s: its project's instructions: %v", row.ID, err)
		}
		spec.Args, spec.Env = append(spec.Args, flags...), append(spec.Env, env...)
	}
	if persistent && r.cfg.TicketIssuer != nil {
		ticket, path, err := r.cfg.TicketIssuer(row.ID)
		if err != nil {
			return nil, err
		}
		if path == "" || ticket == "" {
			return nil, errors.New("incomplete Claude session tool credentials")
		}
		spec.Args = append(spec.Args, "--mcp-config", path)
		guide := prompts.RenderInteractiveA2A()
		if i := slices.Index(spec.Args, "--append-system-prompt"); i >= 0 && i+1 < len(spec.Args) {
			spec.Args[i+1] += "\n\n" + guide
		} else {
			spec.Args = append(spec.Args, "--append-system-prompt", guide)
		}
		spec.Env = append(spec.Env, "PERSONA_SESSION_TOOL_TICKET="+ticket, "PERSONA_SESSION_ID="+row.ID)
	}
	processCtx, cancel := context.WithCancel(ctx)
	proc, err := r.cfg.Spawner.Spawn(processCtx, spec)
	if err != nil {
		cancel()
		return nil, err
	}
	w := &worker{matcher: matcher, limits: limits, proc: proc, stderr: stderr, ctx: processCtx, cancel: cancel, forget: r.recordWorker(row.ID, proc), done: make(chan struct{}),
		writeGate: make(chan struct{}, 1), acks: make(map[string]chan controlResponse)}
	w.used.Touch(r.cfg.Clock.Now())
	return w, nil
}

// stderrSummary describes the last diagnostics using fixed phrases. Stderr may
// contain credentials or arbitrary request data, so no source text reaches logs.
func stderrSummary(stderr string) string {
	lines := strings.FieldsFunc(stderr, func(r rune) bool { return r == '\n' || r == '\r' })
	var summary []string
	for i := len(lines) - 1; i >= 0 && len(summary) < 3; i-- {
		line := strings.ToLower(strings.TrimSpace(lines[i]))
		switch {
		case line == "":
			continue
		case strings.Contains(line, "lease") && strings.Contains(line, "expir"):
			summary = append(summary, "lease expired")
		case strings.Contains(line, "lease") && strings.Contains(line, "renew"):
			summary = append(summary, "lease renewal")
		case strings.Contains(line, "unauthorized") || strings.Contains(line, "authentication failed"):
			summary = append(summary, "authentication failure")
		case strings.Contains(line, "permission denied") || strings.Contains(line, "forbidden"):
			summary = append(summary, "permission denied")
		case strings.Contains(line, "rate limit") || strings.Contains(line, "too many requests"):
			summary = append(summary, "rate limited")
		case strings.Contains(line, "timed out") || strings.Contains(line, "deadline exceeded"):
			summary = append(summary, "timed out")
		case strings.Contains(line, "connection refused") || strings.Contains(line, "connection reset") || strings.Contains(line, "broken pipe"):
			summary = append(summary, "connection failed")
		case strings.Contains(line, "command not found") || strings.Contains(line, "no such file or directory"):
			summary = append(summary, "command or file missing")
		default:
			summary = append(summary, "[redacted]")
		}
	}
	slices.Reverse(summary)
	return strings.Join(summary, " | ")
}

// CatalogEffortArg reads the last effort flag before the prompt separator.
func CatalogEffortArg(args []string) string {
	var effort string
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--":
			return effort
		case a == "--effort" && i+1 < len(args):
			i++
			effort = args[i]
		case strings.HasPrefix(a, "--effort="):
			effort = strings.TrimPrefix(a, "--effort=")
		}
	}
	return effort
}
