package node

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/assistantrt"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The user compacting an assistant conversation: /compact to claude, the way an idle
// one is compacted, or thread/compact/start to Codex. Where it is at goes in the session state
// (session.compaction): the apps show it, and one that a node restart cut off is not left running.

const assistantCompactTimeout = 10 * time.Minute

// assistantCompact starts compacting conversation id, resuming its process when it is not running; with onlyRunning
// (the hub compacting a meeting's room, #8253) it refuses not_running instead: a process that exited since the hub saw it
// running is never started only to be compacted.
func (n *Node) assistantCompact(ctx context.Context, id string, onlyRunning bool) (compactErr error) {
	if n.runtimeAssistant(id) {
		return n.assistantCompactRuntime(ctx, id, onlyRunning)
	}
	if !validID(id) {
		return errors.New("invalid session id")
	}
	if saved, ok := n.state.Get(id); ok && proto.IsExternalLauncher(saved.Launcher) {
		var finish func()
		ctx, finish = n.beginExternalStartup(ctx, id)
		defer finish()
	}
	defer n.assistantLife.lock(id)() // not while a send or a restore has this conversation's process (model_restore.go)
	// As in assistantSend, a start after pruning the only, refused turn counts as starting only while it can still come up.
	drop := func() {}
	defer func() {
		if compactErr != nil {
			drop()
		}
	}()
	n.mu.Lock()
	p := n.procs[id]
	n.mu.Unlock()
	if p != nil && p.alive() {
		if err := assistantCanCompact(p); err != nil {
			return err
		}
	} else {
		if onlyRunning {
			return refusal("not_running", "这个对话的进程没有在运行，不为压缩启动它", nil)
		}
		if n.transcriptPath(id) == "" {
			return refusal("gone", "这个对话的记录已经不在了", nil)
		}
		st, _ := n.state.Get(id)
		launcher, cwd := launcherOr("", st.Launcher), st.Cwd
		if launcher == "" {
			launcher = "claude"
		}
		if cwd == "" {
			cwd = identity.AssistantDir(n.home)
		}
		var agentKind string
		if !proto.IsExternalLauncher(launcher) {
			var err error
			agentKind, err = n.assistantAgent(ctx, launcher)
			if err != nil {
				return err
			}
			n.cancelAssistantRecovery(id)
			if held := n.takeAssistant(id); held != nil {
				stopAndWait([]*assistantProc{held})
			}
		}
		var err error
		// A guest (a meeting's room too) starts as on any resume: spawnClaude reads its tools and kind from its record
		// (no built-in tools, strict MCP config, project setting sources, its own settings and profile), and
		// spawnAssistant refuses one whose launcher runs another agent by now.
		execution := modelExecution{ContextBinding: st.ContextBinding, Source: st.ModelSource, Model: st.Model, Effort: st.ModelEffort, UseEffort: st.ModelFingerprint != "", Fingerprint: st.ModelFingerprint, IsMain: st.IsMain, MainCompactWindow: st.MainCompactWindow, ConfigDir: st.ConfigDir, Origin: st.Origin, OriginKnown: st.OriginKnown}
		resolved, current, _ := n.assistantModelDecision(ctx, id)
		if current.OriginKnown {
			execution.Origin, execution.OriginKnown = current.Origin, true
		}
		if st.Guest == nil && !execution.OriginKnown {
			// Cold compaction spawns directly rather than passing through assistantSend. Apply the same fail-closed
			// boundary: a successful empty model answer and an older hub are not ordinary-origin attestations.
			return errAssistantOriginUnknown
		}
		if proto.IsExternalLauncher(launcher) {
			if resolved != launcher || current.External == nil {
				return externalRefusal(ctx, "adapter_scope_required")
			}
			// Refresh execution authority, not the conversation's saved profile or unresolved policy.
			execution.Model, execution.Effort = current.Model, current.Effort
			execution.UseEffort, execution.Fingerprint = current.UseEffort, current.Fingerprint
			execution.Runtime, execution.IsMain, execution.External = current.Runtime, current.IsMain, current.External
			execution.MainCompactWindow = n.mainWindowOn(launcher, current.IsMain, current.MainCompactWindow)
			if err := n.checkExternalAssistant(ctx, id, launcher, execution); err != nil {
				return err
			}
			agentKind, err = n.assistantAgent(ctx, launcher)
			if err != nil {
				return err
			}
			n.cancelAssistantRecovery(id)
			if held := n.takeAssistant(id); held != nil {
				stopAndWait([]*assistantProc{held})
			}
		}
		if proto.IsExternalLauncher(launcher) {
			execution.StartupContext = ctx
		}
		if st.Origin != execution.Origin || st.OriginKnown != execution.OriginKnown {
			// Tool selection reads session state during spawn. Record the explicit decision before the process can start.
			st.Origin, st.OriginKnown = execution.Origin, execution.OriginKnown
			n.state.Put(id, st)
		}
		// A trailing refused turn is no context the compaction would summarize: it is cut, and a session left with no
		// file by that starts under the id rather than resuming nothing.
		if agentKind == "claude" {
			if pruned, clean := n.healClaudeRefusalTranscript(id); pruned && !clean {
				drop = n.startsBegun.begin(id, n.startWait()) // started again right below: an empty chat meanwhile
			}
		}
		if p, err = n.spawnAssistant(id, cwd, launcher, n.transcriptPath(id) != "", execution); err != nil {
			return err
		}
	}
	if proto.IsExternalLauncher(p.launcher) && ctx.Err() != nil {
		return externalAdapterError(ctx, ctx.Err())
	}
	if err := n.compactAssistantProc(ctx, p); err != nil {
		return err
	}
	return finishExternalStartup(ctx)
}

func assistantCanCompact(p *assistantProc) error {
	p.mu.Lock()
	busy, compacting := p.busy, p.compacting
	p.mu.Unlock()
	switch {
	case compacting:
		return refusal("compacting", "正在压缩", nil)
	case busy:
		return refusal("busy", "正在回答，等这一轮结束再压缩", nil)
	}
	return nil
}

// compactAssistantProc starts an in-place compaction while assistantLife is held.
func (n *Node) compactAssistantProc(ctx context.Context, p *assistantProc) error {
	id := p.id
	p.mu.Lock()
	p.compacting, p.manual = true, true
	p.lastActive = time.Now()
	p.mu.Unlock()
	n.setCompaction(id, &proto.Compaction{State: proto.CompactionRunning, StartedAt: time.Now().UTC()})
	var err error
	if !n.nativeHarness(p.agent).CompactionHook() {
		n.observeCompaction(id, p.agent, n.sessionCwd(id), "manual")
	}
	if p.agent == "codex" {
		err = p.cx.compact(ctx)
	} else {
		line, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": n.assistantCompactCommand(id)}})
		err = p.write(line)
	}
	if err != nil {
		p.mu.Lock()
		p.compacting, p.manual = false, false
		p.mu.Unlock()
		n.compactionEnded(id, "没能开始压缩："+err.Error())
		return err
	}
	n.logger.Printf("assistant %s: compacting in place", short(id))
	return nil
}

// setCompaction records where the user's compaction is at and pushes the session list.
func (n *Node) setCompaction(id string, c *proto.Compaction) {
	st, _ := n.state.Get(id)
	st.Compaction = c
	n.state.Put(id, st)
	n.notifySessions()
}

// compactionEnded ends a running compaction: done with no failure, else failed with it.
func (n *Node) compactionEnded(id, failure string) {
	st, ok := n.state.Get(id)
	if !ok || st.Compaction == nil || st.Compaction.State != proto.CompactionRunning {
		return
	}
	c := *st.Compaction
	now := time.Now().UTC()
	c.FinishedAt = &now
	c.State, c.Error = proto.CompactionDone, ""
	if failure != "" {
		c.State, c.Error = proto.CompactionFailed, failure
		n.logger.Printf("assistant %s: compaction failed: %s", short(id), failure)
	}
	n.setCompaction(id, &c)
}

// sweepCompactions fails the compactions whose process is gone: it exited, or the node restarted under them.
func (n *Node) sweepCompactions() {
	var lost []string

	for id, st := range n.state.Records {
		if st.Compaction != nil && st.Compaction.State == proto.CompactionRunning {
			lost = append(lost, id)
		}
	}

	for _, id := range lost {
		n.mu.Lock()
		p := n.procs[id]
		n.mu.Unlock()
		if p == nil || !p.alive() {
			n.compactionEnded(id, "压缩时进程退出了，没有压完")
		}
	}
}

// compactFailure is what a /compact that ended without a boundary is shown as: claude's own words when it gave any.
func compactFailure(isError bool, result string) string {
	result = strings.TrimSpace(result)
	if result == "" {
		if isError {
			return "压缩出错了"
		}
		return "没有压缩：对话太短，或者 Claude Code 没有执行 /compact"
	}
	return snippet(result)
}

// ---- what a new main conversation is told about the old one ----

// HandoffTurn is one recent message of a conversation handed off: role user or assistant.
type HandoffTurn struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

// Handoff is what assistant.handoff reads from a conversation: its latest compaction summary ("" when it was never
// compacted) and the messages after it, the newest last.
type Handoff struct {
	Summary string        `json:"summary"`
	Recent  []HandoffTurn `json:"recent"`
}

func handoffResult(snapshot assistantrt.Handoff) Handoff {
	recent := make([]HandoffTurn, len(snapshot.Recent))
	for i, turn := range snapshot.Recent {
		recent[i] = HandoffTurn(turn)
	}
	return Handoff{Summary: snapshot.Summary, Recent: recent}
}

// assistantHandoff reads what a new main conversation should know of conversation id (docs/assistant/assistant.md
// "New main chat").
func (n *Node) assistantHandoff(ctx context.Context, id string) (Handoff, error) {
	if n.runtimeAssistant(id) {
		return n.assistantHandoffRuntime(ctx, id)
	}
	if !validID(id) {
		return Handoff{}, errors.New("invalid session id")
	}
	path := n.transcriptPath(id)
	if path == "" {
		return Handoff{}, refusal("gone", "这个对话的记录已经不在了", nil)
	}
	r, err := os.Open(path)
	if err != nil {
		return Handoff{}, err
	}
	summary, at := assistantrt.LastCompactSummary(r)
	r.Close()
	f, err := n.file(id)
	if err != nil {
		return Handoff{}, err
	}
	n.refresh(id, f)
	page, _, _ := f.Page(0, assistantrt.HandoffPageLimit)
	return handoffResult(assistantrt.ProjectHandoff(summary, page, at)), nil
}

// assistantCompactCommand supplies configured instructions for explicit and idle Claude compactions. Automatic
// compaction reads the same instructions from the manager-generated CLAUDE.md.
func (n *Node) assistantCompactCommand(id string) string {
	instructions := n.assistantCompactInstructions(id)
	if instructions == "" {
		return "/compact"
	}
	return "/compact " + instructions
}
func (n *Node) assistantCompactInstructions(id string) string {
	if n.peer != nil {
		if instructions := n.assistantContext(id).CompactInstructions; instructions != "" {
			return instructions
		}
	}
	st, _ := n.state.Get(id)
	return st.CompactInstructions
}
