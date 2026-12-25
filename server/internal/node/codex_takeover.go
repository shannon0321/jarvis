package node

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/shellcmd"

	"github.com/shannon0321/jarvis/server/internal/backoff"
	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

const (
	codexTakeoverPrepare = "session.codex.takeover.prepare"
	codexTakeoverCommit  = "session.codex.takeover.commit"
	takeoverPlanTTL      = 2 * time.Minute
)

type codexWriter struct {
	PID   int
	Start string
}

type codexTakeoverPlan struct {
	proto.CodexTakeover
	Token              string `json:"token"`
	Cwd                string `json:"cwd"`
	TranscriptPath     string `json:"transcript_path"`
	ContinuationPrompt string `json:"continuation_prompt"`
	id                 string
	source             codexSource
	writers            []codexWriter
	expires            time.Time
}

type codexTakeovers struct {
	mu     sync.Mutex
	plans  map[string]codexTakeoverPlan
	failed map[string]bool
	// Tests replace the OS boundary, never the confirmation and identity checks.
	writers func(codexSource) ([]codexWriter, error)
	shared  func(context.Context, codexSource) ([]string, error)
	stop    func(context.Context, codexWriter) error
}

// stopCodexWriter would quit a Codex CLI that still writes the thread, in the terminal it runs in. Persona drives no
// terminal it could quit it in safely (its own herdr panes' Agents are no takeover's), so a running writer keeps the
// takeover from going ahead: the user quits it where it runs. Tests stand in a stop of their own.
func (*Node) stopCodexWriter(context.Context, codexWriter) error {
	return takeoverRefusal("unavailable")
}

func takeoverRefusal(key string) error {
	return refusal("codex_takeover_"+key, i18n.Err("codex-takeover."+key).Error(), nil)
}

func (n *Node) takeoverSource(id string) (codexSource, bool) {
	src, ok := n.codexSource(id)
	if !ok || src.path == "" || src.thread != id || n.codexBlocked(id) ||
		n.isAssistantSession(id) || n.ownedAssistantSource(src.thread) {
		return codexSource{}, false
	}
	if _, live := n.agent(id); live {
		return codexSource{}, false
	}
	o := codexOrigins.Read(src.path)
	if !o.CLI || o.Desktop || o.Exec || o.Subagent || o.Parent != "" {
		return codexSource{}, false
	}
	if _, _, err := n.codexOwner(id); !errors.Is(err, errCodexNoOwner) {
		return codexSource{}, false
	}
	return src, true
}

func (n *Node) takeoverHost(ctx context.Context) (context.Context, error) {
	kind := n.startKind(ctx)
	if err := n.checkStartHost(kind); err != nil {
		return ctx, err
	}
	if _, err := hostCapFor[host.Launcher](n, kind); err != nil {
		return ctx, err
	}
	return withStartHost(ctx, kind), nil
}

// The listing is advisory. Preparation and commit both inspect the actual writer again.
func (n *Node) codexTakeoverRow(id string, src codexSource, m quickMeta, running bool) *proto.CodexTakeover {
	o := codexOrigins.Read(src.path)
	if src.thread != id || src.path == "" || !o.CLI || o.Desktop || o.Exec || o.Subagent || o.Parent != "" {
		return nil
	}
	if _, err := n.takeoverHost(context.Background()); err != nil {
		return nil
	}
	state := &proto.CodexTakeover{Running: running, CanResume: true}
	n.takeovers.mu.Lock()
	failed := n.takeovers.failed[id]
	n.takeovers.mu.Unlock()
	switch {
	case failed || encryptedCodexFailure(m.turnErr.code+" "+m.turnErr.text):
		state.CanResume, state.Reason = false, "encrypted_context"
	case running && runtime.GOOS == "windows":
		state.CanResume, state.Reason = false, "unavailable"
	}
	return state
}

func encryptedCodexFailure(text string) bool {
	text = strings.ToLower(text)
	return strings.Contains(text, "invalid_encrypted_content") ||
		strings.Contains(text, "failed to decrypt") ||
		strings.Contains(text, "could not decrypt") ||
		strings.Contains(text, "could not be decrypted") ||
		strings.Contains(text, "unable to decrypt") ||
		strings.Contains(text, "encryption key is no longer available")
}

func (n *Node) prepareCodexTakeover(ctx context.Context, id string) (*codexTakeoverPlan, error) {
	if src, ok := n.codexSource(id); ok {
		src = withoutGoneRollout(src, nil)
		if codexDesktopContinuationChat(src, nil) {
			cwd, err := n.checkReleasedCodexDesktop(ctx, id, src)
			if err != nil {
				return nil, err
			}
			return n.rememberCodexTakeover(codexTakeoverPlan{
				CodexTakeover: proto.CodexTakeover{CanResume: true, ReleasedDesktop: true},
				Cwd:           cwd, id: id, source: src,
			}), nil
		}
	}
	src, ok := n.takeoverSource(id)
	if !ok {
		return nil, takeoverRefusal("unsupported")
	}
	if _, err := n.takeoverHost(ctx); err != nil {
		return nil, err
	}
	st, err := os.Stat(src.path)
	if err != nil {
		return nil, err
	}
	m := n.meta(src.path, st)
	state := n.codexTakeoverRow(id, src, m, false)
	if state == nil || m.cwd == "" {
		return nil, takeoverRefusal("unsupported")
	}
	writers, err := n.takeoverWriters(src)
	if err != nil {
		state.CanResume, state.Reason = false, "unavailable"
	}
	state.Running = len(writers) > 0
	if state.Running && n.takeovers.stop == nil {
		state.CanResume, state.Reason = false, "unavailable" // stopCodexWriter
	}
	recent, err := codexContinuation(src.path)
	if err != nil {
		return nil, err
	}
	return n.rememberCodexTakeover(codexTakeoverPlan{CodexTakeover: *state, Cwd: m.cwd, TranscriptPath: src.path,
		ContinuationPrompt: prompts.RenderCodexContinuation(prompts.CodexContinuation{Path: src.path, Messages: recent}),
		id:                 id, source: src, writers: writers}), nil
}

func (n *Node) rememberCodexTakeover(p codexTakeoverPlan) *codexTakeoverPlan {
	p.Token, p.expires = identity.NewUUID(), time.Now().Add(takeoverPlanTTL)
	n.takeovers.mu.Lock()
	defer n.takeovers.mu.Unlock()
	if n.takeovers.plans == nil {
		n.takeovers.plans = map[string]codexTakeoverPlan{}
	}
	for token, old := range n.takeovers.plans {
		if time.Now().After(old.expires) || old.id == p.id {
			delete(n.takeovers.plans, token)
		}
	}
	n.takeovers.plans[p.Token] = p
	return &p
}

func (n *Node) commitCodexTakeover(ctx context.Context, id, token string, confirm bool) (session *proto.Session, err error) {
	defer n.typing.lock(id)()
	defer func() {
		if err != nil && encryptedCodexFailure(err.Error()) {
			n.takeovers.mu.Lock()
			if n.takeovers.failed == nil {
				n.takeovers.failed = map[string]bool{}
			}
			n.takeovers.failed[id] = true
			n.takeovers.mu.Unlock()
			err = takeoverRefusal("continue_only")
		}
	}()
	n.takeovers.mu.Lock()
	p, ok := n.takeovers.plans[token]
	if ok {
		delete(n.takeovers.plans, token) // A confirmation authorizes at most one attempt.
	}
	n.takeovers.mu.Unlock()
	if !ok || p.id != id || time.Now().After(p.expires) {
		return nil, takeoverRefusal("expired")
	}
	if p.ReleasedDesktop {
		return n.continueReleasedCodexDesktop(ctx, id, p)
	}
	if !p.CanResume {
		return nil, takeoverRefusal("continue_only")
	}
	if p.Running && !confirm {
		return nil, takeoverRefusal("confirmation_required")
	}
	src, ok := n.takeoverSource(id)
	if !ok || src != p.source {
		return nil, takeoverRefusal("changed")
	}
	ctx, err = n.takeoverHost(ctx)
	if err != nil {
		return nil, err
	}
	current, err := n.takeoverWriters(src)
	if err != nil || !slices.Equal(current, p.writers) {
		return nil, takeoverRefusal("changed")
	}
	// Prove that a shared entry can be used before interrupting the old terminal.
	shared := n.takeovers.shared
	if shared == nil {
		shared = n.sharedTakeoverCodex
	}
	argv, err := shared(ctx, src)
	if err != nil {
		return nil, err
	}
	// Daemon startup may take a while. Never signal a replacement writer with an old confirmation.
	if current, err = n.takeoverWriters(src); err != nil || !slices.Equal(current, p.writers) {
		return nil, takeoverRefusal("changed")
	}
	stop := n.takeovers.stop
	if stop == nil {
		stop = n.stopCodexWriter
	}
	for _, writer := range current {
		if !confirm {
			return nil, takeoverRefusal("confirmation_required")
		}
		if err := stop(ctx, writer); err != nil {
			return nil, err
		}
	}
	if current, err = n.takeoverWriters(src); err != nil || len(current) != 0 {
		return nil, takeoverRefusal("writer_busy")
	}
	if err := settledCodexRollout(ctx, src.path); err != nil {
		return nil, err
	}
	if current, err = n.takeoverWriters(src); err != nil || len(current) != 0 {
		return nil, takeoverRefusal("writer_busy")
	}
	launch, err := n.launcherFor(n.startKind(ctx))
	if err != nil {
		return nil, err
	}
	ws, err := n.workspaceFor(ctx, launch, p.Cwd)
	if err != nil {
		return nil, err
	}
	// A new tab is intentional: do not adopt or type into the source terminal.
	st := sessions.Record{Launcher: "codex", Cwd: p.Cwd}
	err = n.resumeCodex(ctx, launch, id, st, argv, "", ws, n.resumeTabName(id))
	if err != nil {
		return nil, err
	}
	a, ok := n.agent(id)
	if !ok {
		return nil, takeoverRefusal("writer_busy")
	}
	// A running TUI is not yet a usable resumed thread: the requested folder may
	// still need its trust dialog answered before the remote app-server loads it.
	if err := n.waitCodexTakeover(ctx, id, a.PaneID); err != nil {
		return nil, err
	}
	st.Pane = a.PaneID
	n.state.Put(id, st)
	return n.sessionFor(id, a), nil
}

// Takeover has its own budget for joining an existing thread on the shared server.
const codexTakeoverWait = 60 * time.Second

func (n *Node) waitCodexTakeover(ctx context.Context, id, pane string) error {
	wait, cancel := context.WithTimeout(ctx, codexTakeoverWait)
	defer cancel()
	for {
		if err := n.waitCodexBox(wait, pane, codexTakeoverWait); err != nil {
			if wait.Err() != nil {
				return takeoverRefusal("not_ready")
			}
			return err
		}
		// The TUI can briefly draw an empty composer before its trust dialog.
		// Only the original thread loaded and joined on the shared server proves readiness.
		if c, thread, err := n.codexOwner(id); err == nil {
			if !thread.joined {
				if err := c.join(wait, id, false); err != nil {
					return err
				}
			}
			if route, _ := n.codexRoute(id); route == codexRouteAppServer {
				return nil
			}
		} else if !errors.Is(err, errCodexNoOwner) {
			return err
		}
		if !backoff.Sleep(wait, codexStartPoll) {
			return takeoverRefusal("not_ready")
		}
	}
}

func (n *Node) takeoverWriters(src codexSource) ([]codexWriter, error) {
	if n.takeovers.writers != nil {
		return n.takeovers.writers(src)
	}
	// Discovery's shared process snapshot lasts ten seconds, which is unsafe at a writer handoff.
	procSnapshot.Lock()
	procSnapshot.at = time.Time{}
	procSnapshot.Unlock()
	n.codices.mu.Lock()
	scan := n.codices.checked
	n.codices.mu.Unlock()
	if scan == nil {
		scan = scanCodexProcessesChecked
	}
	procs, complete := scan()
	files, read := scanOpenRollouts(procs)
	if !complete || !read {
		return nil, takeoverRefusal("unavailable")
	}
	var writers []codexWriter
	for _, p := range procs {
		for _, path := range files[p.pid] {
			if !pathWithin(path, src.home) || codexRolloutIndex.ThreadID(src.home, path) != src.thread {
				continue
			}
			// A shared/stdio app-server may own many other threads. Never stop it.
			if p.endpoint != "" {
				return nil, takeoverRefusal("unsupported")
			}
			mark := procStartMark(p.pid)
			if mark == "" {
				return nil, takeoverRefusal("unavailable")
			}
			writers = append(writers, codexWriter{p.pid, mark})
			break
		}
	}
	if len(writers) > 1 {
		return nil, takeoverRefusal("writer_busy")
	}
	return writers, nil
}

func (n *Node) sharedTakeoverCodex(ctx context.Context, src codexSource) ([]string, error) {
	socket := filepath.Join(src.home, "app-server-control", "app-server-control.sock")
	if _, _, err := n.codexClient().Endpoint("unix://" + socket); err != nil {
		// A missing control socket is normal before the first shared launch. Refuse
		// unknown socket aliases instead of invoking the daemon against them.
		resolved, pathErr := appserver.SocketPath(socket)
		if pathErr != nil {
			return nil, takeoverRefusal("shared_unavailable")
		}
		if _, statErr := os.Lstat(resolved); !errors.Is(statErr, os.ErrNotExist) {
			return nil, takeoverRefusal("shared_unavailable")
		}
		start, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		cmd, err := n.codexCmd(start, "codex", "app-server", "daemon", "start")
		if err != nil {
			return nil, err
		}
		cmd.Env = append(shellcmd.WithoutEnv(os.Environ(), []string{"CODEX_HOME"}), "CODEX_HOME="+src.home)
		// Output may contain local account/configuration details; it must not reach the API.
		if err := cmd.Run(); err != nil {
			return nil, takeoverRefusal("shared_unavailable")
		}
	}
	if _, _, err := n.codexClient().Endpoint("unix://" + socket); err != nil {
		return nil, takeoverRefusal("shared_unavailable")
	}
	n.discoverCodex()
	return []string{"codex", "--remote", "unix://" + socket}, nil
}

func settledCodexRollout(ctx context.Context, path string) error {
	first, err := os.Stat(path)
	if err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(300 * time.Millisecond):
	}
	second, err := os.Stat(path)
	if err != nil {
		return err
	}
	if first.Size() != second.Size() || !first.ModTime().Equal(second.ModTime()) {
		return takeoverRefusal("writer_busy")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if second.Size() > 0 {
		var last [1]byte
		if _, err := f.ReadAt(last[:], second.Size()-1); err != nil || last[0] != '\n' {
			return takeoverRefusal("writer_busy")
		}
	}
	return nil
}

// Only bounded plain conversation excerpts cross into the new Agent. Tool arguments,
// system instructions, and encrypted compacted input are not copied into its prompt.
func codexContinuation(path string) ([]prompts.CodexContinuationMessage, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	const tailBytes = 2 << 20
	offset := max(int64(0), st.Size()-tailBytes)
	r := bufio.NewReader(io.NewSectionReader(f, offset, tailBytes))
	if offset > 0 {
		_, _ = r.ReadBytes('\n')
	}
	var recent []prompts.CodexContinuationMessage
	var meta transcript.Meta
	for seq := 0; ; seq++ {
		line, readErr := r.ReadBytes('\n')
		if len(line) > 0 {
			for _, item := range transcript.ParseLine(seq, line, &meta) {
				if item.Kind != "text" || (item.Role != "user" && item.Role != "assistant") || strings.TrimSpace(item.Text) == "" {
					continue
				}
				text := []rune(item.Text)
				if len(text) > 2000 {
					text = append(text[:2000], []rune(" [excerpt truncated]")...)
				}
				recent = append(recent, prompts.CodexContinuationMessage{Role: item.Role, Text: string(text)})
				if len(recent) > 6 {
					recent = recent[1:]
				}
			}
		}
		if readErr == io.EOF {
			return recent, nil
		}
		if readErr != nil {
			return nil, readErr
		}
	}
}

func (n *Node) codexTakeoverCall(ctx context.Context, method string, params json.RawMessage) (any, error) {
	var p struct {
		SessionID   string `json:"session_id"`
		Token       string `json:"token"`
		ConfirmStop bool   `json:"confirm_stop"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	if method == codexTakeoverPrepare {
		return n.prepareCodexTakeover(ctx, p.SessionID)
	}
	s, err := n.commitCodexTakeover(ctx, p.SessionID, p.Token, p.ConfirmStop)
	return map[string]any{"session": s}, err
}
