package node

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantskills"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/assistantrt"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	claudecontext "github.com/shannon0321/jarvis/server/internal/node/harness/claude"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/speed"
	"github.com/shannon0321/jarvis/server/internal/node/harnesscaps"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/node/supervisioninput"
	"github.com/shannon0321/jarvis/server/internal/promptcontent"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
	"github.com/shannon0321/jarvis/server/internal/transcript"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

// The assistant (the app's "Chat" tab) runs Claude Code headless — `<launcher> -p --input-format stream-json
// --output-format stream-json --include-partial-messages` — instead of in a herdr tab: nothing appears in herdr,
// tokens stream as they are generated, and switching the launcher (model) just restarts the process with --resume.
// A launcher that runs Codex gets `codex app-server` instead (assistant_codex.go).

// A long conversation is compacted: every restart after the prompt cache expired (an hour)
// writes the whole context again, half a million tokens for an assistant conversation that had never been compacted.
// Claude Code compacts on its own once the context nears the auto-compact window, also under -p (tested on 2.1.314), by
// default the model's own window. Every conversation follows what the launcher declares (#3066:
// CLAUDE_CODE_AUTO_COMPACT_WINDOW, CLAUDE_CODE_MAX_CONTEXT_TOKENS, a managed launcher's CompactWindow / MaxContext /
// model window), else the model; only the main conversation on a managed launcher is held to the manager's
// assistant.main_compact_window when that is smaller (#7314, assistant_compaction_policy.go). Codex alike with
// model_auto_compact_token_limit.

// assistantAllowedTools run without asking outside Plan mode: Persona's own tools (the hub asks the phone itself before the ones that
// send something on the user's behalf — phone writes; Feishu writes through an extension's gated command pass larkgate.go).
// Plan rejects MCP before consulting this list. The allowlist lets a scheduled follow-up use Persona tools unattended.
const assistantAllowedTools = "mcp__persona"

// assistantBuiltinTools keeps the headless assistant's file, shell, web, skill and sub-agent capabilities without
// the software-development, notebook, worktree, LSP, workflow and Claude-specific scheduling surfaces. Persona MCP
// tools handle scheduling. The runtime's built-in AskUserQuestion uses the node's question bridge.
// ToolSearch is in the list because --tools filters it too: without it, the tools of every MCP server other than
// Persona's (deferred since #5838: the user's own servers, claude.ai connectors) are listed but can never be loaded
// (#5839).
const assistantBuiltinTools = "Bash,Read,Write,Edit,Monitor,Skill,Agent,ListAgents,SendMessage,TaskStop,WebFetch,WebSearch,ToolSearch,AskUserQuestion"

// The retired Inbox origin remains readable in stored session state.
const originInbox = "inbox"

var errAssistantOriginUnknown = errors.New("manager origin attestation unavailable; resume refused")

type assistantProc struct {
	id       string
	agent    string // "claude" (stream-json) or "codex" (app-server, assistant_codex.go)
	cx       *codexConn
	launcher string
	cwd      string
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	exited   chan struct{}
	born     time.Time
	// personaMCPOnly is fixed at a Claude or Codex process start. The selection must match
	// the hub's current capability before it becomes a new conversation.
	personaMCPOnly bool
	// origin is set before the process can make its first model tool call, including while Codex still has a proc-* id.
	origin     string
	startupLog assistantrt.StartupLog
	// stderrDone closes when its stderr ends (watchAssistantStderr has read all of it): what a failed start printed
	// is complete only then. nil for Codex.
	stderrDone chan struct{}
	// ready closes at its first JSON line on stdout (claude): it started. nil for Codex.
	ready        chan struct{}
	readyOnce    sync.Once
	shellReadyAt time.Time // guarded by mu; shell init completed, before invoking the launcher

	wmu            sync.Mutex // one writer on stdin at a time (messages and control requests)
	controlChannel assistantrt.ControlChannel

	settingsMu sync.Mutex // serializes settings until their control responses arrive

	mu                 sync.Mutex
	commands           []proto.SlashCommand
	mode               string // permission mode / effort level acknowledged by Claude (modes.go)
	effort             string
	model              modelExecution
	fingerprint        string
	processFingerprint string // immutable spawn-time process-level fingerprint (codexProcessFingerprint)
	// turnRecovery belongs to the turn currently answering on this process. A newer request may cancel the
	// conversation-map entry, but must not rewrite this older turn's retry budget before its result arrives.
	turnRecovery *assistantTurnRecovery
	ownerTurn    bool // the current input was verified as the owner's direct message
	// instructions is the digest of the instructions files in cwd when it started (CLAUDE.md or AGENTS.md,
	// instructionsDigest): the agent reads them only at start, so once the hub rewrites them (new prompts,
	// assistant.prepare) the next idle message resumes the conversation in a fresh process (instructionsStale).
	instructions string
	canBypass    bool // started with --permission-mode bypassPermissions: only then can it switch there (needsRestartFor)
	busy         bool
	// pendingRestart: a change this process cannot take waits for its turn's end (proto.Session.PendingRestart).
	pendingRestart bool
	lastActive     time.Time

	// Updated by Main deliveries without restarting the process.
	idleReleaseMinutes int

	partial       strings.Builder // text of the assistant message or thinking being generated
	partialPhase  string          // "" for answer, proto.TurnPhaseThinking for thinking
	lastDelta     time.Time
	deltaSent     string // the partial text last sent (partialGrewLocked, flushPartial)
	deltaPhase    string // the phase last sent
	deltaArmed    bool   // a trailing send of the partial text is on its way (flushPartial)
	inventory     assistantrt.TaskInventory
	liveContext   *proto.SessionFacets
	loaded        []string // the instruction files Claude Code says it loaded; nil for an engine that never says
	counted       bool     // the reply under way brought its own usage (ContextUsage)
	context       int      // tokens in the conversation's context at its last request (claude), or after a compaction
	compacting    bool     // an explicit compaction is running
	manual        bool     // an explicit /compact: its end is reported
	claudeVersion string   // the Claude Code its system/init named (claude_code_version), "" before it

	// declaredWindow: the window the launcher declares (assistantCompaction.declared), 0 for none; replyModel: the
	// model of the conversation's last reply.
	declaredWindow int
	replyModel     string
	// toolSearch: what its start did about Claude Code's tool search, and endpoint where its requests go, "" Anthropic's
	// own API (assistant_tool_search.go). Set at the start, never changed.
	toolSearch toolSearchStart
	endpoint   string
	// repliedAt: when replyModel last answered (assistant_recovery.go: a transient "model does not exist" on it).
	repliedAt time.Time

	// usageChecked: how far the transcript was checked for an impossible usage at the end of its turns
	// (assistant_usage.go); 0: from the start.
	usageChecked int64

	turnError     string // the latest turn failed on the model service, as Codex's app-server said it (#2571)
	turnErrorKind string // proto.TurnErrorTransient, User or UsageLimit

	queue assistantrt.InputQueue

	// owner: the Node that took it over from an earlier connection of a resident node (assistant_keep.go); nil: the
	// one that started it.
	owner atomic.Pointer[Node]

	// initSeen: it printed its system/init. Claude Code prints one as each turn starts (measured on 2.1.322): the first
	// starts the turn of the message that started the process, already busy, and every later one starts a turn the
	// node may not have asked for (readAssistant).
	initSeen bool
}

func (p *assistantProc) write(line []byte) error {
	p.wmu.Lock()
	defer p.wmu.Unlock()
	_, err := p.stdin.Write(append(line, '\n'))
	return err
}

// started marks the process as having started: its first JSON line came out (a round's: its init, readAssistant).
func (p *assistantProc) started() {
	if p.ready != nil {
		p.readyOnce.Do(func() { close(p.ready) })
	}
}

// hasStarted says started was called (or there is nothing to wait for).
func (p *assistantProc) hasStarted() bool {
	if p.ready == nil {
		return true
	}
	select {
	case <-p.ready:
		return true
	default:
		return false
	}
}

func (p *assistantProc) alive() bool {
	select {
	case <-p.exited:
		return false
	default:
		return true
	}
}

// isAssistantSession tells assistant conversations (headless) apart from herdr sessions.
func (n *Node) isAssistantSession(id string) bool { return n.isAssistantSessionIn(id, nil) }

// recordedInbox protects an existing process during a rolling upgrade.
func (n *Node) recordedInbox(id string) bool {
	if n.state != nil {
		if st, ok := n.state.Get(id); ok && st.Origin == originInbox {
			return true
		}
	}
	n.mu.Lock()
	p := n.procs[id]
	if p == nil {
		p = n.akeys[id]
	}
	n.mu.Unlock()
	if p == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.origin == originInbox
}

// isAssistantSessionIn is isAssistantSession with the assistant's project name and a Codex rollout's stat taken once
// per list pass (listPass).
func (n *Node) isAssistantSessionIn(id string, pass *listPass) bool {
	if assistant, known := n.assistantSessionState(id); known {
		return assistant
	}
	if n.assistantTranscript(n.transcriptPathIn(id, pass), pass) {
		return true
	}
	// A conversation an agent runtime runs, listed before this node kept its state.
	s, _, ok := n.runtimes.rowOf(id)
	return ok && identity.IsAssistantDir(s.Cwd)
}

func (n *Node) assistantSessionState(id string) (assistant, known bool) {
	n.mu.Lock()
	_, ok := n.procs[id]
	a := n.agents[id]
	n.mu.Unlock()
	if ok || n.externalStarts.has(id) {
		return true, true
	}
	// A real host pane is stronger evidence than a working directory: users may resume a terminal session there.
	// Keep owned headless processes above this check, even if a stale host snapshot still mentions the session.
	if a.PaneID != "" {
		return false, true
	}
	if st, ok := n.state.Get(id); ok && (identity.IsAssistantDir(st.Cwd) || n.roomState(st)) {
		return true, true
	}
	return false, false
}

func (n *Node) assistantTranscript(path string, pass *listPass) bool {
	if path == "" {
		return false
	}
	project := filepath.Base(filepath.Dir(path))
	return compat.IsAssistantTranscript(project) || isAssistantProject(project, pass.assistantProject(n))
}

// assistantResumable: conversation id can be continued, its process is running or its transcript is still on disk.
// A scheduled task's own conversation is sent with resume_only, so one that is gone (cleaned up after 30 days, or
// never written) starts a new conversation at the hub instead of a blank one under the old id (docs/assistant/assistant.md
// "Scheduled tasks").
func (n *Node) assistantResumable(id string) bool {
	if _, _, known := n.runtimes.belongs(id); known { // runtime ownership is independent of local state or id shape
		return true
	}
	if id == "" || !validID(id) {
		return false
	}
	n.mu.Lock()
	p := n.procs[id]
	n.mu.Unlock()
	return (p != nil && p.alive()) || n.transcriptPath(id) != ""
}

type sendTraceKey struct{}

type assistantSendTiming struct {
	node  *Node
	id    string
	start time.Time
}

func (s assistantSendTiming) mark(phase string, ok bool) {
	s.node.logf("send_timing trace=%s phase=%s elapsed_ms=%d ok=%t", s.id, phase, time.Since(s.start).Milliseconds(), ok)
}

func serviceTierRefusal(ctx context.Context, code string) error {
	return refusal(code, i18n.T(i18n.From(ctx), "rpc-errors."+code), nil)
}

// assistantInputOrigin resolves an existing conversation's origin for both content checks and sends.
func assistantInputOrigin(st sessions.Record, requested modelExecution, resume bool) (origin string, known bool) {
	origin, known = requested.Origin, requested.OriginKnown || st.OriginKnown || !resume
	if resume && !requested.OriginKnown && (st.OriginKnown || st.Origin != "" || origin == "") {
		// A persisted decision, including a legacy non-empty Inbox origin, wins over an unattested caller value.
		origin = st.Origin
	}
	return origin, known
}

// assistantSend delivers a user message, starting or restarting the headless claude when needed.
// id == "" starts a new conversation and returns its id.
func (n *Node) assistantSend(ctx context.Context, id, cwd, launcher, text string, images []proto.Image, mode, effort string, options ...modelExecution) (_ string, sendErr error) {
	// Set once a runtime or Codex is given the input: what it answers says what became of it. Claude's path fails only
	// when no input ran (assistantrt.DeliverClaude).
	handedOver := false
	defer func() {
		if !handedOver {
			sendErr = undelivered(sendErr)
		}
	}()
	clientID, _ := ctx.Value(sendTraceKey{}).(string)
	timing := assistantSendTiming{node: n, id: proto.SendTraceID(clientID), start: time.Now()}
	timing.mark("assistant_received", true)
	if launcher != "" && !shellcmd.NameRe.MatchString(launcher) {
		return "", fmt.Errorf("invalid launcher %q", launcher)
	}
	strictRuntime := n.strictRuntimeSession(id, executionOption(options).Strict)
	if id != "" && !validID(id) && !n.runtimeAssistant(id) && !strictRuntime {
		return "", fmt.Errorf("invalid session id %q", id)
	}
	externalLauncher := launcher
	if externalLauncher == "" && id != "" {
		if saved, ok := n.state.Get(id); ok {
			externalLauncher = saved.Launcher
		}
	}
	if key := cmp.Or(id, newIDFrom(ctx)); key != "" {
		var finish func()
		ctx, finish = n.beginAssistantDelivery(ctx, key, proto.IsExternalLauncher(externalLauncher))
		defer finish()
	}
	if id != "" {
		defer n.typing.lock(id)()
	}
	if state, ok := n.state.Get(id); ok && state.SegmentRetired {
		return "", refusal("conversation_retired", i18n.T(i18n.From(ctx), "rpc-errors.conversation_retired"), nil)
	}
	if ctx.Err() != nil {
		return "", externalAdapterError(ctx, ctx.Err())
	}
	timing.mark("typing_locked", true)
	recovery, restart := assistantRecoveryOf(ctx)
	if recovery != nil {
		n.mu.Lock()
		p := n.procs[id]
		valid := !n.recoveryClosed && n.recoveries[id] == recovery && p != nil && p == recovery.proc && p.launcher == launcher && p.alive()
		n.mu.Unlock()
		if !valid {
			return "", errAssistantRecoveryCancelled
		}
		if restart {
			// A reported empty list is the only proof that restarting kills no background work.
			p.syncClaudeTasks(ctx)
			p.mu.Lock()
			safe := p.inventory.ConfirmedEmpty()
			p.mu.Unlock()
			if !safe {
				return "", errAssistantRecoveryTasks
			}
			// The old process stops below, once the new start is checked: one refused here keeps the conversation (#3495).
		}
	} else {
		n.cancelAssistantRecovery(id)
	}
	restartForRecovery := recovery != nil && restart
	resume := id != ""
	st, _ := n.state.Get(id)
	if executionOption(options).Strict {
		if err := n.checkTaskDirectory(id, cwd, launcher); err != nil {
			return "", err
		}
		_, _, strictRuntime = n.runtimes.belongs(id)
	}
	// External authority and the raw runtime must be checked before guest/resume normalization can replace options.
	requested := executionOption(options)
	if resume && requested.ContextBinding != nil && !contextpolicy.Equal(requested.ContextBinding, st.ContextBinding) {
		return "", contextpolicy.Refuse(contextpolicy.RequiresRebind)
	}
	if st.ContextBinding != nil && launcher != "" && launcher != st.ContextBinding.Launcher {
		return "", contextpolicy.Refuse(contextpolicy.RequiresRebind)
	}
	public := requested.Public // audience belongs to this input, even when launcher normalization replaces execution
	requestedLauncher := launcherOr(launcher, st.Launcher)
	if proto.IsExternalLauncher(requestedLauncher) || requested.External != nil {
		bindingID := id
		if bindingID == "" {
			bindingID = newIDFrom(ctx)
		}
		if err := n.checkExternalAssistant(ctx, bindingID, requestedLauncher, requested); err != nil {
			return "", err
		}
	}
	// Read and consume the one-shot choice before guest or launcher normalization can replace options. A resumed send
	// must never lose an explicit tier and quietly continue on the thread's current speed.
	if !proto.ValidSpeed(requested.Speed) {
		return "", serviceTierRefusal(ctx, "assistant_service_tier_unsupported")
	}
	startTier := cmp.Or(requested.ServiceTier, speed.Tier(requested.Speed))
	if startTier != "" {
		options = slices.Clone(options)
		for i := range options {
			options[i].ServiceTier, options[i].Speed = "", ""
		}
		if resume {
			return "", serviceTierRefusal(ctx, "assistant_service_tier_start_only")
		}
	}
	if err := n.validAssistantModes(ctx, launcherOr(launcher, st.Launcher), mode, effort); err != nil {
		return "", err
	}
	isMain, mainWindow := requested.IsMain, requested.MainCompactWindow
	interject := executionOption(options).Interject // this message, not the conversation (assistant_interject.go)
	if len(options) == 0 {
		isMain, mainWindow = st.IsMain, st.MainCompactWindow
	}
	// A guest conversation (assistant_guest.go): a new one asked for, or one that is.
	guest, guestKind := st.Guest, st.GuestKind
	if !resume {
		guest, guestKind = guestFrom(ctx), guestKindFrom(ctx)
	} else if n.roomState(st) {
		// A meeting's room: never resumed without its tools (its record lost them: refused), nor without its kind
		// (lost by a manager that did not keep it: its directory says, and the record has it again).
		if guest == nil {
			return "", errRoomRecord
		}
		if guestKind != guestMeeting {
			guestKind, st.GuestKind = guestMeeting, guestMeeting
			n.state.Put(id, st)
		}
	}
	origin, originKnown := assistantInputOrigin(st, requested, resume)
	if resume && requested.OriginDecisionRequired && !originKnown && guest == nil {
		// A pre-upgrade record has no ordinary-origin decision. Neither an older manager's send nor a non-empty caller
		// origin proves one; wait for the new manager's explicit origin_known instead of starting ordinary built-ins.
		return "", errAssistantOriginUnknown
	}
	if mode == "" && guest == nil {
		mode = st.AppMode
		if mode == "" {
			mode = n.assistantModeOf(id)
		}
		if mode == "" {
			mode = proto.ModeBypass
		}
	}
	if err := checkFileReferenceAudience(ctx, text, origin, guest != nil, public); err != nil {
		return "", err
	}
	if st.Origin == originInbox || origin == originInbox {
		return "", refusal(proto.CodeReadOnly, i18n.T(i18n.From(ctx), "rpc-errors.retired_inbox"), nil)
	}
	if guest != nil {
		if refs, err := assistantskills.References(text); err != nil || len(refs) != 0 {
			return "", skillSelectionError(assistantskills.ErrReference)
		}
		if resume {
			launcher, options = "", nil // it keeps what it started on (the hub sends none either)
		}
	}
	if own, switched := n.assistantResumeLauncher(ctx, id, launcher, st); switched && !strictRuntime {
		if executionOption(options).Strict {
			return "", errors.New("task execution context differs from this conversation; start a new conversation")
		}
		n.logger.Printf("assistant %s: resumes on %s, the kind of agent it was started on, not on %s", short(id), launcherOr(own, st.Launcher), launcher)
		launcher, options = own, nil // the model picked for the other launcher is not this one's
	}
	execution := executionOption(options)
	execution.ContextBinding = cmp.Or(execution.ContextBinding, st.ContextBinding)
	execution.Public = public
	execution.Origin = origin
	// A new conversation has no legacy origin to recover. A resumed one gets here only with the manager's explicit
	// decision or a previously persisted one; internal sends retain the decision already in session state.
	execution.OriginKnown = originKnown
	if execution.Source.Role == "" {
		execution.Source = st.ModelSource
	}
	// An agent runtime's launcher, or a conversation one runs (assistant_runtime.go): it keeps its model; the node
	// keeps the conversation's state, mode, memory and one-off context.
	rl := launcherOr(launcher, st.Launcher)
	if proto.IsExternalLauncher(rl) {
		execution.IsMain = isMain && guest == nil
		bindingID := id
		if bindingID == "" {
			bindingID = newIDFrom(ctx)
		}
		if err := n.checkExternalAssistant(ctx, bindingID, rl, execution); err != nil {
			return "", err
		}
	}
	if onRuntime, runs := n.assistantRuntimeRoute(id, rl, strictRuntime); guest != nil && (onRuntime != nil || runs) {
		return "", errGuestAgent
	} else if onRuntime != nil || runs {
		if refs, err := promptcontent.Files(text); err != nil || len(refs) > 0 {
			return "", fileRuntimeUnsupported(ctx)
		}
		if startTier != "" {
			return "", serviceTierRefusal(ctx, "assistant_service_tier_unsupported")
		}
		if execution.ConfigDir != "" {
			return "", errors.New(assistantwire.ConfigDirClaudeOnly)
		}
		if id != "" && (onRuntime == nil || !runs) && !(runs && launcher == "") { // another kind of agent than its own
			return "", errors.New("换到另一种 Agent 需要新建对话")
		}
		skillCwd := n.runtimeAssistantCwd(id, cwd, st)
		selected, err := n.selectedSkills(ctx, id, skillCwd, rl, text, execution)
		if err != nil {
			return "", err
		}
		eff := effort
		if eff == "" {
			eff = execution.Effort
		}
		execution.IsMain = isMain && guest == nil
		execution.MainCompactWindow = n.mainWindowOn(rl, execution.IsMain, mainWindow)
		if execution.IsMain && (onRuntime != nil && onRuntime.agent() == agyAgent || n.runtimes.agyOf(id).Conversation != "") {
			execution.MainCompactWindow = max(mainWindow, 0) // the runtime bounds it by the model's window
		}
		handedOver = true // it says itself what failed before
		choice := assistantrt.CompanionModel{Model: execution.Model, Effort: eff, Main: execution.IsMain, MainWindow: execution.MainCompactWindow, ReleaseMinutes: requested.idleReleaseMinutes}
		return n.assistantSendRuntime(ctx, onRuntime, id, cwd, rl, text, images, mode, execution.Public, execution.Strict, choice, selected, execution.ContextBinding, interject)
	}
	if len(options) == 0 || (execution.Fingerprint == "" && execution.Model == "") {
		if launcher == "" || launcher == st.Launcher {
			execution = modelExecution{ContextBinding: execution.ContextBinding, Source: execution.Source, Strict: execution.Strict, Model: st.Model, Effort: st.ModelEffort, UseEffort: st.ModelFingerprint != "", Fingerprint: st.ModelFingerprint, Origin: origin, FollowsSetting: execution.FollowsSetting || st.FollowsSetting}
		}
	}
	if launcher != "" && st.Launcher != "" && launcher != st.Launcher && execution.Fingerprint == "" {
		execution.UseEffort = true
		execution.Fingerprint = "launcher-default"
	}
	execution.Public = public
	if effort != "" {
		execution.Effort = effort
	}
	if binding := execution.ContextBinding; binding != nil {
		execution.Model, execution.Effort, execution.UseEffort = binding.Model, binding.Effort, true
		effort = binding.Effort
	}
	if err := execution.checkModel(); err != nil {
		return "", err
	}
	if err := n.validAssistantModes(ctx, rl, "", execution.Effort); err != nil {
		return "", err
	}
	if launcher == "" && id != "" {
		launcher = st.Launcher
	}
	if launcher == "" {
		launcher = "claude"
	}
	if err := n.ensureManaged(ctx, launcher); err != nil { // the conversation's own provider (managed.go)
		return "", err
	}
	execution.IsMain = isMain && guest == nil
	protected := execution.ContextBinding != nil || strictProtectedExecution(execution) || n.recoveryProtected(id)
	if recovery == nil && id != "" && protected {
		// Discard a pre-upgrade fallback hold/marker. The manager's current model choice is authoritative,
		// even while that model is still quota-limited; do not probe or substitute another execution.
		n.mu.Lock()
		legacyHold := n.fallbacks[id] != nil
		n.mu.Unlock()
		if legacyHold || n.modelRecovery(id) != nil {
			n.releaseModelRecovery(id, execution.Model)
		}
	}
	if recovery == nil && id != "" && !protected && !execution.Strict && !proto.IsExternalLauncher(launcher) {
		execution = n.heldFallback(id, launcher, execution)
	}
	// Only a managed launcher's start applies the main conversation's window (capMain): on another one it would only
	// change the fingerprint and restart the main conversation for nothing.
	execution.MainCompactWindow = n.mainWindowOn(launcher, execution.IsMain, mainWindow)
	var existing *assistantProc
	if proto.IsExternalLauncher(launcher) {
		n.mu.Lock()
		existing = n.procs[id]
		n.mu.Unlock()
	}
	if execution.Model != "" && !sameExternalProcessModel(existing, launcher, execution.Model) {
		if _, err := n.launcherModelCheck(ctx, launcher, execution.Model); err != nil {
			return "", err
		}
	}
	execution.IsMain = isMain && guest == nil
	agent, err := n.assistantAgent(ctx, launcher)
	if err != nil {
		return "", err
	}
	if startTier != "" && agent != "codex" {
		return "", serviceTierRefusal(ctx, "assistant_service_tier_unsupported")
	}
	if guest != nil && agent != "claude" {
		return "", errGuestAgent
	}
	var asked string
	var profileLaunch bool
	if agent == "claude" {
		profileLaunch = true
		asked = n.startProfile(executionOption(options).ConfigDir, guestKind, resume)
		execution.ConfigDir, err = n.assistantProfileSelection(ctx, id, launcher, asked, resume)
		if err != nil {
			return "", err
		}
	} else if executionOption(options).ConfigDir != "" {
		return "", errors.New(assistantwire.ConfigDirClaudeOnly)
	}
	if recovery != nil || proto.IsExternalLauncher(launcher) {
		execution.StartupContext = ctx
	}
	// Validate the file scope before persisting a conversation.
	fileCwd := cwd
	if fileCwd == "" {
		fileCwd = n.storedCwd(st.Cwd)
	}
	files, err := n.selectedFiles(ctx, text, fileCwd, launcher, execution.Runtime)
	if err != nil {
		return "", err
	}
	if len(files) > 0 {
		// Use the directory that was checked.
		cwd = fileCwd
	}
	var p *assistantProc
	if id == "" && guest != nil {
		// Under the id the hub asked for when it gave one (a meeting's room: made once, also across a restart).
		id = cmp.Or(newIDFrom(ctx), identity.NewUUID())
		n.state.Put(id, sessions.Record{Launcher: launcher, Cwd: cwd, Guest: guest, GuestKind: guestKind})
	} else if id == "" && profileLaunch {
		id = cmp.Or(newIDFrom(ctx), identity.NewUUID())
	}
	if id != "" && (origin != "" || resume && originKnown) {
		// A Claude process can discover MCP as soon as it starts. Persist the origin before spawning it so even that
		// first request is classified as this conversation, not as an ordinary Agent with the same session id. An
		// explicitly ordinary resumed decision must also clear a persisted Inbox origin before tool selection and spawn.
		st.Origin, st.OriginKnown = origin, originKnown
		if origin != "" {
			st.Launcher = launcher
			// Recovery sends an empty cwd to mean the persisted directory. Do not clear it before storedCwd below reads it.
			st.Cwd = cmp.Or(cwd, st.Cwd)
		}
		n.state.Put(id, st)
	}
	if profileLaunch && !resume {
		if err := n.assistantNewProfileAuth(ctx, launcher, asked, execution.ConfigDir); err != nil {
			return "", err
		}
	}
	timing.mark("preflight_done", true)
	if cwd == "" {
		cwd = fileCwd
	}
	selectionSession := id
	if !resume {
		selectionSession = "" // a newly allocated Claude id has no resumable profile yet
	}
	selected, err := n.selectedSkills(ctx, selectionSession, cwd, launcher, text, execution)
	if err != nil {
		return "", err
	}
	selectedLauncher, selectedExecution := launcher, execution
	// Ask for notices and recovery while the process starts. A new Codex thread has no id yet.
	hasInput := strings.TrimSpace(text) != "" || len(images) > 0
	contextReady := make(chan contextAnswer, 1)
	if recovery != nil || guest != nil || !hasInput || execution.Public {
		contextReady <- contextAnswer{} // guests, public mentions and empty starts leave owner context unconsumed
	} else {
		supervision := supervisioninput.Is(ctx)
		go func(id string) { contextReady <- n.assistantContext(id, supervision) }(id)
	}
	if id == "" { // a new Codex conversation: the thread's id is Codex's to pick
		execution.ServiceTier = startTier
		execution.FirstInputDeferred = !hasInput
		if p, err = n.spawnCodexWithMode("", cwd, launcher, false, mode, execution); err != nil {
			return "", err
		}
		id = p.id
	}

	// One at a time with restoreModel and compactions on this conversation's process (model_restore.go): a restore
	// either sees the process this send made busy, or this send starts a new one after the restore closed it.
	defer n.assistantLife.lock(id)()
	timing.mark("lifecycle_locked", true)
	n.mu.Lock()
	p = n.procs[id]
	n.mu.Unlock()
	// A trailing refused turn stays in the transcript and, since Claude Code rebuilds the messages of a resume from the
	// newest chain, would be merged into the next ordinary prompt. Stop the idle process that holds the refused turn in
	// memory (and its sessions/<pid>.json lock file) first, then prune the refused tail so the next spawn resumes cold
	// on clean history. Skip during immediate model-switch recovery (recovery != nil): sendAssistantRecovery sends only
	// prompts.RenderModelRetry(), which relies on the interrupted request still being in the transcript for the
	// fallback model to answer.
	if agent == "claude" && id != "" && recovery == nil && (hasInput || resume) {
		canHeal := p == nil || !p.alive()
		if !canHeal {
			p.mu.Lock()
			canHeal = !p.workingLocked() && !p.inventory.HasTasks()
			p.mu.Unlock()
		}
		if canHeal && n.transcriptHasTrailingClaudeRefusal(id) {
			if p != nil {
				if held := n.takeAssistant(id); held != nil {
					stopAndWait([]*assistantProc{held})
				}
				n.rememberTasks(id, nil)
				p = nil
			}
			if pruned, clean := n.healClaudeRefusalTranscript(id); pruned {
				if !clean { // its file went with its only turn: started again below, an empty chat meanwhile
					drop := n.startsBegun.begin(id, n.startWait())
					defer func() {
						if sendErr != nil {
							drop()
						}
					}()
				}
			}
		}
	}
	// Claude takes bypassPermissions only at start; Codex gets the policy with every turn (codexPolicy).
	if p != nil && p.alive() && p.agent != agent {
		return "", errors.New("换到另一种 Agent 需要新建对话")
	}
	// The mode this message runs in: its own, or the one the app set (persisted, it outlives the node).
	want := mode
	if want == "" && p != nil {
		want, _ = n.modesOf(id)
	}
	currentExecution := execution
	// Pin only a process this send can actually retain. A restart for tools, permissions, instructions or recovery must
	// use the manager's current revision, never the old process's binding in a new process.
	if proto.IsExternalLauncher(launcher) && p != nil && p.alive() && !restartForRecovery && !p.needsRestartFor(want) && !p.instructionsStale() {
		execution = pinExternalExecution(p, launcher, execution)
	}
	executionChanged := p != nil && (p.launcher != launcher || p.fingerprint != n.executionFingerprint(launcher, execution))
	if p != nil && executionChanged && !p.instructionsStale() && n.codexCanUpdateInPlace(p, launcher, execution) {
		p.mu.Lock()
		active := p.busy || p.inventory.HasTasks()
		if !active {
			p.model = execution
			p.fingerprint = n.executionFingerprint(launcher, execution)
			p.pendingRestart = false
			executionChanged = false
		}
		p.mu.Unlock()
	}
	if p != nil && (!p.alive() || executionChanged || p.needsRestartFor(want) || p.instructionsStale() || n.toolSearchStale(p)) {
		p.mu.Lock()
		active := p.busy || p.inventory.HasTasks()
		if proto.IsExternalLauncher(p.launcher) || proto.IsExternalLauncher(launcher) {
			active = p.workingLocked() // compactions and accepted/unacknowledged queued input also belong to this process
		}
		p.mu.Unlock()
		if active && p.alive() && !restartForRecovery { // a recovery's busy is its own hold on the failed turn
			if proto.IsExternalLauncher(p.launcher) || proto.IsExternalLauncher(launcher) {
				return "", externalRefusal(ctx, "adapter_busy")
			}
			if execution.Strict && executionChanged {
				return "", errors.New("task execution context differs from this conversation; start a new conversation")
			}
			// Answering, or running background tasks a new process would kill: the message goes to this process on
			// what it runs, and the switch waits for the first message after it is idle. Refusing it left the user
			// unable to send while the conversation kept starting tasks (#1554).
			p.mu.Lock()
			launcher, execution = p.launcher, p.model
			if p.needsRestartForLocked(mode) {
				mode = "" // start-only: noted as applied, it would never get its new process
			}
			p.pendingRestart = true
			p.mu.Unlock()
		} else {
			n.stopAssistantProcess(id) // model switch, dead process, bypassPermissions (start-only), new instructions or tools: resume in a fresh one
			n.rememberTasks(id, nil)
			p = nil
			if proto.IsExternalLauncher(launcher) {
				execution = currentExecution
			}
		}
	}
	// Model recovery or adoption of an existing process may have replaced execution above. Carry the manager's origin
	// decision through that replacement before tool selection and persistence, including an explicitly ordinary empty origin.
	execution.Origin = origin
	execution.OriginKnown = originKnown || execution.OriginKnown
	if startTier == "" {
		n.noteModes(id, mode, effort)
	}
	fresh := p == nil
	if p == nil {
		if p, err = n.spawnAssistant(id, cwd, launcher, resume && n.transcriptPath(id) != "", execution); err != nil {
			return "", err
		}
	}
	if startTier != "" {
		n.noteModes(id, mode, effort)
	}
	if st, known := n.state.Get(id); !known || st.Launcher != launcher || st.Cwd != cwd || !contextpolicy.Equal(st.ContextBinding, execution.ContextBinding) || st.Model != execution.Model || st.ModelFingerprint != execution.Fingerprint || st.ModelEffort != execution.Effort || st.Origin != origin || st.OriginKnown != execution.OriginKnown || st.ModelSource != execution.Source || st.IsMain != execution.IsMain || st.MainCompactWindow != execution.MainCompactWindow || st.ConfigDir != execution.ConfigDir || st.FollowsSetting != execution.FollowsSetting || hasInput && st.TaskExecution != execution.Strict || !resume && !hasInput {
		started := st.StartedAt
		if started.IsZero() {
			started = time.Now().UTC()
		}
		st.Launcher, st.Cwd, st.StartedAt = launcher, cwd, started
		st.Model, st.ModelFingerprint, st.ModelEffort = execution.Model, execution.Fingerprint, execution.Effort
		st.ContextBinding = execution.ContextBinding
		st.Origin = origin
		st.OriginKnown = execution.OriginKnown
		st.ModelSource = execution.Source
		st.IsMain, st.MainCompactWindow = execution.IsMain, execution.MainCompactWindow
		st.FollowsSetting = execution.FollowsSetting
		st.ConfigDir = execution.ConfigDir
		if hasInput {
			st.TaskExecution = execution.Strict
		}
		if !resume && !hasInput {
			st.AwaitingFirstMessage = true
		}
		n.state.Put(id, st)
	}

	if execution.IsMain {
		p.mu.Lock()
		p.idleReleaseMinutes = requested.idleReleaseMinutes
		p.mu.Unlock()
	}
	n.persistModes(id, mode, effort) // after saving state, including defaults filled on resume
	if hasInput && supervisioninput.Is(ctx) {
		p.mu.Lock()
		busy := p.busy && supervisioninput.WaitsForIdle(ctx, harnesscaps.AssistantMidTurn(p.agent)) || p.compacting || p.manual || p.queue.HoldsInput(time.Now())
		p.mu.Unlock()
		if busy {
			return "", refusal(assistantwire.CodeConversationBusy, "", nil)
		}
	}
	n.noteAssistantRecoveryProcess(ctx, p)
	if !hasInput && p.agent == "codex" {
		// Codex has no startup settings controls; do not allocate a turn for an empty start.
		err := n.syncAssistantModes(ctx, p)
		awaitList(n.notifySessionsSoon())
		if err != nil {
			return "", err
		}
		if err := finishExternalStartup(ctx); err != nil {
			return "", err
		}
		return id, nil
	}
	if hasInput && (launcher != selectedLauncher || execution != selectedExecution || len(selected) > 0 && p.agent == "claude") {
		// A new native conversation uses the file scope checked before startup. A resumed one can retain an
		// existing process's launcher and runtime while a switch waits.
		if resume && len(files) > 0 {
			files, err = n.selectedFiles(ctx, text, cwd, launcher, execution.Runtime)
			if err != nil {
				return "", err
			}
		}
		// An active process may retain its old environment while a switch waits. Never send selections to that
		// different environment simply because the display names match. Claude startup can also
		// reveal a managed-policy cache; recheck before handing exact-file instructions to it.
		selected, err = n.selectedSkills(ctx, id, cwd, launcher, text, execution)
		if err != nil {
			return "", err
		}
	}
	if len(files) > 0 {
		text += "\n\n" + prompts.RenderAssistantSelectedFiles(files, agentPromptLanguage(ctx))
	}
	retryMode, retryEffort := n.modesOf(id) // retain the request before an unconfirmed control can roll it back
	// Sync controls while the context request is pending and join both before writing any input.
	// Busy state and context receipts still change only at the delivery boundary.
	var modec chan error
	if p.agent == "claude" {
		modec = make(chan error, 1)
		go func() { modec <- n.syncAssistantModes(ctx, p) }()
	}
	var turnPrefix string
	commit := func() {}
	if hasInput {
		turnPrefix, commit = n.turnContext(id, <-contextReady)
	}
	if p.agent == "codex" {
		if execution.IsMain && len(selected) == 0 && codexCompactCommand(text, images) {
			if err := assistantCanCompact(p); err != nil {
				return "", err
			}
			handedOver = true
			return id, n.compactAssistantProc(ctx, p)
		}
		p.mu.Lock()
		wasBusy := p.busy
		p.busy = true
		p.turnError = ""
		p.turnErrorKind = ""
		p.lastActive = time.Now()
		p.model.NewModelChoice = execution.NewModelChoice
		if recovery != nil || !wasBusy {
			p.turnRecovery = recovery
		}
		if recovery == nil && !wasBusy {
			p.ownerTurn = ownerDeliveryOf(ctx) != nil
		}
		p.mu.Unlock()
		handedOver = true
		if err := p.cx.deliver(ctx, turnPrefix, text, images, selected...); err != nil {
			p.mu.Lock()
			p.busy = p.cx.turn() != ""
			if !p.busy {
				p.ownerTurn = false
			}
			p.mu.Unlock()
			return "", fmt.Errorf("send to codex: %w", err)
		}
		n.commitModelChoice(id, execution)
		commit()
		awaitList(n.notifySessionsSoon())
		return id, nil
	}

	// A model recovery's resend continues the failed turn its busy flag holds: no message of the owner's, so no
	// interjection (#10178).
	interject = interject && recovery == nil && !fresh && p.interjects()
	midTurn := recovery == nil && !fresh && p.midTurn()
	input := assistantrt.ClaudeInput(turnPrefix, text, images, selected, midTurn, interject)
	if op, ok := segmentOperation(ctx); ok && hasInput {
		// The write only enters the CLI queue. Its command lifecycle names
		// the exact write that reached a turn, even after a reconnect.
		input.Outcome = func(cancelled bool) { n.segmentOutcome(op, cancelled) }
		markSendQueued(ctx)
	}
	delivery := &claudeAssistantDelivery{
		node: n, process: p, timing: timing, id: id, cwd: cwd, launcher: launcher,
		execution: execution, recovery: recovery, resume: resume,
		retryMode: retryMode, retryEffort: retryEffort, initialModes: modec,
	}
	err = assistantrt.DeliverClaude(ctx, delivery, assistantrt.DeliveryOptions{
		Fresh: fresh, HasInput: hasInput, Interject: interject,
		StartWait: assistantStartWait, Retries: assistantStartRetries, RetryDelay: assistantStartRetryDelay,
		Now: time.Now, After: time.After,
	}, input)
	if err != nil {
		return "", err
	}
	if err := finishExternalStartup(ctx); err != nil {
		return "", err
	}
	commit()
	awaitList(n.notifySessionsSoon())
	return id, nil
}

// storedCwd is where a conversation resumed without a folder runs: the folder it ran in before (the node's state, kept
// in the hub's database), else the assistant directory. A stored folder that is gone (the data directory moved,
// docs/protocol/rolling-upgrade-compatibility.md) is the folder of the same name in the data directory when there is one (the assistant
// directory, a guest's, another manager's), else the assistant directory: it is never made again where it was,
// which would start the conversation in an empty folder without its instructions and memory (#6299).
func (n *Node) storedCwd(stored string) string {
	if stored != "" {
		if dirExists(stored) {
			return stored
		}
		if name := filepath.Base(stored); name != "." && name != string(filepath.Separator) {
			if moved := filepath.Join(identity.DataDir(n.home), name); dirExists(moved) {
				return moved
			}
		}
	}
	return identity.AssistantDir(n.home)
}

// readAssistant delivers live output to the Node currently hosting the conversation.
func (n *Node) readAssistant(p *assistantProc, r io.Reader) {
	err := assistantrt.ReadClaudeOutput(r, assistantShellReady, claudeAssistantOutput{startedBy: n, process: p})
	stopUnreadAssistant(p.ownerOr(n).logger, p, short(p.id), err)
}

type claudeAssistantOutput struct {
	startedBy *Node
	process   *assistantProc
}

func (o claudeAssistantOutput) Started()          { o.process.started() }
func (o claudeAssistantOutput) InvalidInventory() { o.process.invalidateUpdateTasks() }
func (o claudeAssistantOutput) Control(response assistantrt.ControlResponse) {
	n, p := o.process.ownerOr(o.startedBy), o.process
	if !claudecontext.IsContextAnswer(response.RequestID) {
		p.controlResponse(response)
		return
	}
	usage, ok := claudecontext.DecodeContextUsage(response.Response)
	if !ok {
		return
	}
	loaded := usage.InstructionFiles(n.dir)
	p.mu.Lock()
	if p.counted {
		usage.Used = nil
	}
	row := proto.Session{Facets: p.liveContext}
	changed := usage.Observe(&row)
	p.liveContext = row.Facets
	if loaded != nil && !slices.Equal(loaded, p.loaded) {
		p.loaded, changed = loaded, true
	}
	p.mu.Unlock()
	if changed {
		n.notifySessionsSoon()
	}
}

func (o claudeAssistantOutput) ShellReady() {
	n, p := o.process.ownerOr(o.startedBy), o.process
	p.mu.Lock()
	p.shellReadyAt = time.Now()
	p.mu.Unlock()
	n.logf("assistant %s: shell initialization completed elapsed_ms=%d", short(p.id), time.Since(p.born).Milliseconds())
}

func (o claudeAssistantOutput) Init(version string, tools, commands []string) {
	n, p := o.process.ownerOr(o.startedBy), o.process
	// Claude Code prints its init as each turn starts (measured on 2.1.322), before the model is asked: the
	// first one in the turn of the message that started the process, which made it busy already. A later one
	// starts a turn the node may not have asked for: the one it takes a finished background task's
	// notification up in, right after it emptied its task list. Busy from here, not from the model's first
	// token seconds later: a restart in between would kill the turn. A compaction's init comes right before its
	// end (the compaction is work of its own: workingLocked).
	p.mu.Lock()
	if commands != nil {
		p.commands = claudecontext.CommandMenu{Names: commands}.Rows()
	}
	if version != "" {
		p.claudeVersion = version
		if !claudecontext.HasContextUsage(version) {
			p.loaded = nil
		}
	}
	resumed := p.initSeen && !p.busy && !p.compacting
	p.initSeen = true
	if resumed {
		p.busy, p.lastActive = true, time.Now()
	}
	p.mu.Unlock()
	p.askClaudeContext()
	if version != "" {
		n.claudeV.set(version)
	}
	if tools != nil {
		n.prefixObserver().Tools(p.id, tools)
	}
	if resumed {
		n.ttft.arm(p.id, time.Now(), "")
		n.notifySessionsSoon()
	}
}

func (o claudeAssistantOutput) Compacted(boundary proto.ContextBoundary) {
	n, p := o.process.ownerOr(o.startedBy), o.process
	p.mu.Lock()
	if boundary.PostTokens != nil {
		p.context = int(*boundary.PostTokens)
	}
	at := harness.ContextPositionOf(proto.Session{Facets: p.liveContext})
	p.observeContextLocked(at, proto.NativeObservation{CompactBoundary: &boundary})
	p.counted = false
	manual := p.manual
	p.manual = false
	p.mu.Unlock()
	p.askClaudeContext()
	n.contextCompacted(p.id)
	n.notifySessionsSoon()
	if manual {
		n.compactionEnded(p.id, "")
	}
}

func (o claudeAssistantOutput) Tasks(raw json.RawMessage) {
	n, p := o.process.ownerOr(o.startedBy), o.process
	tasks, err := p.recordBackgroundTasks(raw)
	if err != nil {
		n.logf("assistant background inventory: %v", err)
		return
	}
	n.rememberTasks(p.id, tasks)
}

func (o claudeAssistantOutput) Command(id, state string) {
	n, p := o.process.ownerOr(o.startedBy), o.process
	if state == "started" {
		n.ttft.arm(p.id, time.Now(), id)
	}
	if p.commandLifecycle(id, state) {
		n.notifySessionsSoon() // the queue strip shows it, or no longer
	}
}

func (o claudeAssistantOutput) Usage(line []byte) {
	n, p := o.process.ownerOr(o.startedBy), o.process
	n.claudeStreamUsage(p.launcher, p.model.ConfigDir, line, time.Now())
}

func (o claudeAssistantOutput) BackgroundActivity() {
	p := o.process
	p.mu.Lock()
	p.lastActive = time.Now()
	p.mu.Unlock()
}

func (o claudeAssistantOutput) MessageStart(request assistantrt.ClaudeRequest) {
	n, p := o.process.ownerOr(o.startedBy), o.process
	// A turn can start without a message from us: claude takes up a finished background task's
	// notification on its own, and a message sent meanwhile waits behind it. The result of that turn
	// cleared busy while claude went on working, so the phone showed the chat as finished. Its init (above)
	// or the queued message's started (commandLifecycle) set busy already; this is the last word.
	// A new message: the last one's text is in the transcript by now. Clear the app's live text, or a
	// message that went on to call tools stays on screen twice (its item, and the live copy) meanwhile.
	p.mu.Lock()
	had := p.partial.Len() > 0
	p.partial.Reset()
	p.partialPhase, p.deltaSent, p.deltaPhase = "", "", ""
	p.turnError = ""
	p.turnErrorKind = ""
	resumed := !p.busy
	p.busy = true
	p.lastActive = time.Now()
	p.counted = request.Valid && request.Tokens > 0
	if request.Valid {
		if request.Tokens > 0 {
			p.context = request.Tokens
			row := proto.Session{Facets: p.liveContext}
			model := claudecontext.ContextModel(row, request.Model)
			p.observeContextLocked(harness.ContextPositionOf(row), proto.NativeObservation{NativeModel: model, Basis: contextpolicy.BasisTotal, UsedTokens: proto.Int64(int64(request.Tokens))})
		}
		if request.Model != "" {
			p.replyModel, p.repliedAt = request.Model, time.Now()
		}
	}
	p.mu.Unlock()
	p.askClaudeContext()
	if request.Valid && request.Tokens > 0 {
		n.prefixObserver().Request(p.id, request.Model, request.ID, request.Usage)
	}
	if resumed || request.Valid && request.Tokens > 0 {
		n.notifySessionsSoon()
	}
	if had {
		n.emitDelta(p.id, "")
	}
}

func (o claudeAssistantOutput) Delta(delta string, showText, hasToken bool) {
	n, p := o.process.ownerOr(o.startedBy), o.process
	if hasToken {
		n.ttft.firstToken(p.id, time.Now(), "")
	}
	if !showText {
		return
	}
	p.mu.Lock()
	p.partial.WriteString(delta)
	text := n.partialGrewLocked(p)
	p.mu.Unlock()
	if text != "" {
		n.emitDelta(p.id, text)
	}
}

func (o claudeAssistantOutput) MessageStop() {
	n, p := o.process.ownerOr(o.startedBy), o.process
	// The finished block lands in the transcript; keep showing it until the item arrives.
	p.mu.Lock()
	text := p.partial.String()
	p.deltaSent = text
	p.mu.Unlock()
	n.emitDelta(p.id, text)
}

func (o claudeAssistantOutput) Result(failed bool, result string, models map[string]int64) {
	n, p := o.process.ownerOr(o.startedBy), o.process
	n.ttft.clearPending(p.id)
	var kinds []string
	if failed {
		kinds = n.claudeResultKinds(p.id)
	}
	recovering := n.recoverAssistantResult(p, failed, result, kinds...)
	if !recovering {
		n.clearAssistantRecovery(p, !failed)
		// A turn that ended well is newer evidence than an exhausted chain: the failure card's cause and reset
		// time must not survive onto a later error, so drop the marker on any successful result (#7824).
		if !failed {
			if r := n.modelRecovery(p.id); r != nil && r.ChainExhausted {
				n.clearModelRecovery(p.id)
			}
		}
	}
	p.mu.Lock()
	if !failed && !transcript.ClaudeInterruptDiagnostic(result) {
		if window := claudecontext.ModelUsageFor(p.replyModel, models); window > 0 {
			row := proto.Session{Facets: p.liveContext}
			p.observeContextLocked(harness.ContextPositionOf(row), claudecontext.ResultContextSample(row, p.replyModel, window))
		}
	}
	p.counted = false
	manual := p.manual
	p.manual = false
	p.compacting = false
	if !recovering {
		p.busy, p.ownerTurn = false, false
		// A failed turn (is_error, or an answer that is only an auth / upstream error) is the session's turn
		// error, as Codex's is: the apps show it failed and the push says so (#4669). The transcript may hold no
		// line for it at all (a start refused before the model ran).
		if text, kind := claudeTurnFailure(failed, result, kinds); text != "" {
			p.turnError, p.turnErrorKind = text, kind
		}
	}
	p.lastActive = time.Now()
	p.partial.Reset()
	p.partialPhase, p.deltaSent, p.deltaPhase = "", "", ""
	p.mu.Unlock()
	if manual { // an explicit /compact ended without a boundary: it did not compact
		n.compactionEnded(p.id, compactFailure(failed, result))
	}
	if f, err := n.file(p.id); err == nil {
		n.refresh(p.id, f)
	}
	n.emitDelta(p.id, "")
	if !recovering {
		n.notifySessionsSoon() // not here on the reader: a long build held up the control answers a send waits on
		go n.checkTurnUsage(p)
		p.askClaudeContext()
	}
}

func (p *assistantProc) observeContextLocked(at harness.ContextPosition, sample proto.NativeObservation) bool {
	row := proto.Session{Facets: p.liveContext}
	if harness.ObserveContext(&row, at, sample) {
		p.liveContext = row.Facets
		return true
	}
	return false
}

// askClaudeContext sends a ContextAsk; Control applies what comes back.
func (p *assistantProc) askClaudeContext() {
	p.mu.Lock()
	answers := claudecontext.HasContextUsage(p.claudeVersion)
	p.mu.Unlock()
	if answers {
		ask, _ := json.Marshal(claudecontext.ContextAsk())
		go func() { _ = p.write(ask) }() // this may be the reader Claude Code waits for before it reads on
	}
}

// stopUnreadAssistant stops a process whose stdout the node can no longer read (a line longer than the scanner's
// buffer: a big image or tool result). Nobody drains its stdout any more, so it would block on its next write and
// never exit, leaving its conversation busy for good; stopped, its exit watcher cleans up. os.ErrClosed is the pipe
// closed by cmd.Wait: the process has already exited.
func stopUnreadAssistant(logger *log.Logger, p *assistantProc, name string, err error) {
	if err == nil || errors.Is(err, os.ErrClosed) {
		return
	}
	logger.Printf("assistant %s: stdout read: %v", name, err)
	p.stop()
}

// deltaEvery is how often the text of a reply being generated goes to the hub (as `session.delta`, the whole text so
// far): the model's text comes in bursts of a few dozen characters, each made of many small deltas.
const deltaEvery = 80 * time.Millisecond

// partialGrewLocked is called with p.mu held once the reply's text grew. It returns the text to send now, at most once
// every deltaEvery ("" for nothing now). When it is too soon, one send of whatever the text is by then is armed for when
// deltaEvery has passed: without it the rest of a burst waited for the next burst, 350 ms and up to 2 s (#6651).
func (n *Node) partialGrewLocked(p *assistantProc) string {
	if wait := deltaEvery - time.Since(p.lastDelta); wait > 0 {
		if !p.deltaArmed {
			p.deltaArmed = true
			time.AfterFunc(wait, func() { p.ownerOr(n).flushPartial(p) })
		}
		return ""
	}
	text := p.partial.String()
	p.lastDelta, p.deltaSent, p.deltaPhase = time.Now(), text, p.partialPhase
	return text
}

// flushPartial is the armed send: the reply's text as it is now, unless it is empty (a new message or the turn's end
// cleared it meanwhile) or was sent already. Under deltaMu with the read, so a clear sent after the read goes after it.
func (n *Node) flushPartial(p *assistantProc) {
	n.deltaMu.Lock()
	defer n.deltaMu.Unlock()
	p.mu.Lock()
	p.deltaArmed = false
	text, phase := p.partial.String(), p.partialPhase
	if text == "" || (text == p.deltaSent && phase == p.deltaPhase) {
		p.mu.Unlock()
		return
	}
	p.lastDelta, p.deltaSent, p.deltaPhase = time.Now(), text, phase
	p.mu.Unlock()
	n.notifyDelta(p.id, text, phase)
}

// emitDelta sends a conversation's live text ("" clears it). Sends are serialized (deltaMu) with flushPartial's.
func (n *Node) emitDelta(id, text string) {
	n.emitDeltaPhase(id, text, "")
}

func (n *Node) emitDeltaPhase(id, text, phase string) {
	n.deltaMu.Lock()
	defer n.deltaMu.Unlock()
	n.notifyDelta(id, text, phase)
}

func (n *Node) notifyDelta(id, text, phase string) {
	if n.peer != nil && !n.textMissed(text) {
		n.tell(&n.liveText, "session.delta", proto.SessionTextDelta{SessionID: id, Text: text, Phase: phase}, nil)
	}
}

// textMissed: live text is not kept for a manager that is away: each is the whole text so far, and the next one after
// it is back has it all. Clearing the text ("") is.
func (n *Node) textMissed(text string) bool { return text != "" && n.peer.Lost() }

// needsRestartFor: the process can't switch to mode, a new one has to start in it. Claude refuses
// set_permission_mode bypassPermissions unless it was started in that mode (Persona doesn't pass
// --dangerously-skip-permissions), so switching there resumes the conversation in a fresh process.
func (p *assistantProc) needsRestartFor(mode string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.needsRestartForLocked(mode)
}

// needsRestartForLocked is needsRestartFor with p.mu held.
func (p *assistantProc) needsRestartForLocked(mode string) bool {
	return p.agent == "claude" && mode == proto.ModeBypass && !p.canBypass
}

// rememberTasks keeps a conversation's running background tasks in the session state (the hub's Postgres), so a
// node restart — which kills them with their process — can distinguish old background work from new reports.
func (n *Node) rememberTasks(id string, tasks []string) {
	st, ok := n.state.Get(id)
	if !ok || slices.Equal(st.Tasks, tasks) || (len(st.Tasks) == 0 && len(tasks) == 0) {
		return
	}
	st.Tasks = tasks
	n.state.Put(id, st)
}

// assistantSessions lists running headless conversations as live sessions.
func (n *Node) assistantSessions() []proto.Session {
	n.mu.Lock()
	procs := make([]*assistantProc, 0, len(n.procs))
	for _, p := range n.procs {
		procs = append(procs, p)
	}
	recovering := make(map[string]bool, len(n.recoveries))
	for id, r := range n.recoveries {
		recovering[id] = true
		if _, running := n.procs[id]; !running && r.schedule.Active() && r.proc != nil {
			// A model switch has already stopped the old process and not registered its replacement yet. Keep the turn
			// working: an offline row here can fail and rerun a scheduled task while its fallback is still starting.
			procs = append(procs, r.proc)
		}
	}
	n.mu.Unlock()
	var out []proto.Session
	for _, p := range procs {
		p.mu.Lock()
		// A registered replacement is still starting until its recovery message is sent.
		busy := p.busy || recovering[p.id]
		status := proto.StatusDone // finished turn; the hub turns it into idle once seen
		if busy {
			status = proto.StatusWorking
		}
		updated := p.lastActive
		turnError := p.turnError
		turnErrorKind, pendingRestart := p.turnErrorKind, p.pendingRestart
		liveContext, loaded := p.liveContext, p.loaded
		var queued []string
		if busy {
			queued = p.queue.Texts() // typed while it works and not taken yet (assistant_queue.go)
		}
		p.mu.Unlock()
		if !busy {
			if st, ok := n.state.Get(p.id); ok && st.AwaitingFirstMessage {
				status = proto.StatusIdle
			}
		}
		s := proto.Session{SessionID: p.id, Cwd: p.cwd, Status: status, Launcher: p.launcher, UpdatedAt: updated.UTC(),
			Queued: queued, ControllerDriven: true, PendingRestart: pendingRestart} // the host's reload waits for its turn
		if p.agent == "codex" {
			s.Agent = "codex"
		}
		var record turnFailure // the transcript's word on a failed turn
		if path := n.transcriptPath(p.id); path != "" {
			if st, err := os.Stat(path); err == nil {
				m := n.meta(path, st)
				s.Title, s.Model, s.LastText, s.Rev = m.title, m.model, snippet(assistantAnswer(m)), st.Size()
				s.PermissionMode, s.Effort = n.currentModes(p.id, m)
				n.setSessionContext(&s, m)
				// Background shells outlive the turn, as in a pane's session: a channel run (Lark) waits for the turn
				// they start, and a list shows them (channel.Background).
				n.setBackground(&s, m)
				s.ModelFallback = m.modelFallback
				n.setModelRestore(&s, path, m)
				untitled(&s, m)
				if !busy {
					s.UpdatedAt = lastUsed(m, st)
					record = m.turnErr
				}
			}
		}
		if !busy { // a finished turn's failure: what Codex's app-server said, else the transcript's (Claude Code's, a rollout's)
			if turnError != "" {
				record = reported(turnError, turnErrorKind, record)
			}
			record.set(&s)
		}
		if p.agent == "codex" && p.cx != nil {
			p.cx.speedRow(&s)
		}
		if liveContext != nil || loaded != nil {
			var facets proto.SessionFacets
			if s.Facets != nil {
				facets = *s.Facets
			}
			if liveContext != nil {
				facets.ContextBinding, facets.NativeContext = liveContext.ContextBinding, liveContext.NativeContext
			}
			facets.InstructionFiles = loaded
			s.Facets = &facets
		}
		n.decorate(&s)
		out = append(out, s)
	}
	return out
}

// notifySessions pushes the session list right away instead of waiting for the next poll. A list the manager holds
// already, byte for byte, does not go again (sessions_sent.go).
func (n *Node) notifySessions() {
	if n.peer == nil {
		return
	}
	n.notifyList(n.sessionList(context.Background(), false))
}

// notifySessionsSoon is notifySessions without holding the caller for the list. A message's send returns once its
// line is written (after awaitList's short wait): building the list reads every row's transcript and the hosts'
// panes, and on a computer with a few hundred sessions that took longer than the manager waits for the send (90 s),
// so a delivered message was reported failed and sent again. Asks that come while a list is being built fold into one
// more build after it, so the last list pushed has them all, and sends in a row build one list at a time. The channel
// closes once a list built after the ask has gone out.
func (n *Node) notifySessionsSoon() <-chan struct{} {
	return n.scheduleSessionsSoon(true)
}

// publishSessionsSoon coalesces runtime lists while keeping publish's startup guard and revision-only pushes.
func (n *Node) publishSessionsSoon() <-chan struct{} {
	return n.scheduleSessionsSoon(false)
}

func (n *Node) scheduleSessionsSoon(notify bool) <-chan struct{} {
	if n.peer == nil {
		done := make(chan struct{})
		close(done)
		return done
	}
	return n.listPush.Ask(notify, func(notify bool) { // listpace: one build at a time, a publish-only one once a second
		if notify {
			n.notifySessions()
		} else {
			n.publish(n.sessionList(context.Background(), false))
		}
	})
}

// listPushWait is how long a send waits for the list that shows its conversation working, so its answer goes after
// that list as it did when the list was built inside the send (the manager drains its queues and counts rounds by
// the lists it is pushed). A list slower than this is not waited for: the answer goes first, and the list after it.
var listPushWait = 3 * time.Second

// awaitList waits for done at most listPushWait.
func awaitList(done <-chan struct{}) {
	t := time.NewTimer(listPushWait)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
	}
}

// notifyList is notifySessions with the list built.
func (n *Node) notifyList(list []proto.Session) {
	n.sessionDomain().TrackInventory(list, true)
	n.sendSessions(list)
}

// assistantAnswer is what a conversation's row says it last said: its latest turn's answer from the first words on
// (transcript.Meta.TurnAnswer), the push body when the turn ends, so a report written before a tool call is not left
// out for the line after it. Its last words when those are an error notice (the push marks the turn cut off by
// their start, turnmodel.LegacyTurnCutOff) or the tail read held none of the turn's words.
func assistantAnswer(m quickMeta) string {
	if m.answer == "" || turnmodel.LegacyTurnCutOff(m.lastText) {
		return m.lastText
	}
	return m.answer
}
