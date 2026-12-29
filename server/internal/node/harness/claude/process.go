package claude

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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
	catalogErr error

	commands  []proto.SlashCommand // guarded by the session mutex
	used      idlereap.Stamp
	wakeAt    time.Time // guarded by the session mutex
	cron      bool      // guarded by the session mutex
	matcher   *assetrecovery.Matcher
	limits    proto.ProviderModel
	proc      Process
	stderr    *osproc.TailBuffer
	ctx       context.Context
	cancel    context.CancelFunc
	forget    func() // drops the worker's record once it exits
	born      time.Time
	done      chan struct{}
	exit      error       // how the process ended, set before done closes
	heard     atomic.Bool // its CLI gave a frame
	writeGate chan struct{}
	mu        sync.Mutex
	next      int
	acks      map[string]chan controlResponse
	cards     map[string]context.CancelFunc // guarded by the session mutex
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
	w.mu.Unlock()
	return w.ask(ctx, id, request)
}

func (w *worker) ask(ctx context.Context, id string, request map[string]any) (json.RawMessage, error) {
	ack := make(chan controlResponse, 1)
	w.mu.Lock()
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
	var workspace string
	if persistent && !row.Isolated {
		workspace = row.Cwd
	}
	l, err := r.launcherFor(row.Launcher, workspace)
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
	plugin, pluginErr := userSkillPlugin(r.policyRoot(), l.SkillFiles)
	if pluginErr != nil {
		r.cfg.Logf("claude: user skill catalog: %v", pluginErr)
	}
	if plugin != "" {
		spec.Args = append(spec.Args, "--plugin-dir", plugin)
	}
	processCtx, cancel := context.WithCancel(ctx)
	proc, err := r.cfg.Spawner.Spawn(processCtx, spec)
	if err != nil {
		cancel()
		if plugin != "" {
			_ = os.RemoveAll(plugin)
		}
		return nil, err
	}
	forget := r.recordWorker(row.ID, proc)
	w := &worker{
		catalogErr: pluginErr, matcher: matcher, limits: limits, proc: proc, stderr: stderr, ctx: processCtx, cancel: cancel,
		forget: func() {
			forget()
			if plugin != "" {
				_ = os.RemoveAll(plugin)
			}
		},
		born: r.cfg.Clock.Now(), done: make(chan struct{}), writeGate: make(chan struct{}, 1), acks: make(map[string]chan controlResponse),
	}
	w.used.Touch(r.cfg.Clock.Now())
	return w, nil
}

// stderrLines are what a process printed last, in fixed phrases, the latest
// first; "" for a line that none of them fits. Stderr may contain credentials
// or arbitrary request data, so no source text leaves this function.
func stderrLines(stderr string) []string {
	var phrases []string
	for line := range strings.FieldsFuncSeq(strings.ToLower(stderr), func(r rune) bool { return r == '\n' || r == '\r' }) {
		has := func(words ...string) bool {
			return slices.ContainsFunc(words, func(word string) bool { return strings.Contains(line, word) })
		}
		phrase := ""
		switch {
		case strings.TrimSpace(line) == "":
			continue
		case has("lease") && has("expir"):
			phrase = "lease expired"
		case has("lease") && has("renew"):
			phrase = "lease renewal"
		case has("unauthorized", "authentication failed"):
			phrase = "authentication failure"
		case has("permission denied", "forbidden"):
			phrase = "permission denied"
		case has("rate limit", "too many requests"):
			phrase = "rate limited"
		case has("timed out", "deadline exceeded"):
			phrase = "timed out"
		case has("connection refused", "connection reset", "broken pipe"):
			phrase = "connection failed"
		case has("command not found", "no such file or directory"):
			phrase = "command or file missing"
		case has("network", "proxy") && has("fail", "refus", "error", "unavailable", "unreachable"):
			phrase = "network check failed"
		case has("refused"):
			phrase = "refused by the launcher"
		}
		phrases = append(phrases, phrase)
	}
	slices.Reverse(phrases)
	return phrases
}

// stderrSummary describes the last three diagnostics for the log.
func stderrSummary(stderr string) string {
	lines := stderrLines(stderr)
	lines = lines[:min(len(lines), 3)]
	for i, phrase := range lines {
		lines[i] = cmp.Or(phrase, "[redacted]")
	}
	slices.Reverse(lines)
	return strings.Join(lines, " | ")
}

func (w *worker) status() string {
	if w.exit != nil {
		return w.exit.Error()
	}
	return "exit status 0"
}

// ending says how the process ended, how long it ran until now, and what it
// last named as the reason.
func (w *worker) ending(now time.Time) string {
	text := w.status() + " after " + now.Sub(w.born).Round(100*time.Millisecond).String()
	lines := stderrLines(w.stderr.String())
	if i := slices.IndexFunc(lines, func(phrase string) bool { return phrase != "" }); i >= 0 {
		text += ": " + lines[i]
	}
	return text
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
