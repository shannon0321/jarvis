package node

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantskills"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/speed"
	"github.com/shannon0321/jarvis/server/internal/node/segmentjournal"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// start does the handshake and opens the thread: thread/start for a new conversation (Codex picks the id),
// thread/resume for an existing one.
func (c *codexConn) start(ctx context.Context, id, cwd string, resume bool, startupMode ...string) error {
	n := c.p.ownerOr(c.n)
	var init codex.ThreadContextSource
	if err := c.call(ctx, "initialize", map[string]any{
		"clientInfo":   map[string]any{"name": "persona", "title": "Persona", "version": "1"},
		"capabilities": map[string]any{"experimentalApi": true, "requestAttestation": false},
	}, &init); err != nil {
		return err
	}
	if err := c.send(map[string]any{"jsonrpc": "2.0", "method": "initialized"}); err != nil {
		return err
	}
	// The extensions' skills are installed for Claude under .claude/skills (assistantLarkEnv); Codex reads the same format.
	if err := c.call(ctx, "skills/extraRoots/set", map[string]any{"extraRoots": []string{filepath.Join(cwd, ".claude", "skills")}}, nil); err != nil {
		n.logger.Printf("assistant codex: skills root: %v", err)
	}
	mode := n.codexPermissionMode(id)
	if len(startupMode) > 0 && startupMode[0] != "" {
		mode = startupMode[0]
	}
	params := map[string]any{"cwd": cwd}
	config, err := codex.ThreadContextConfig(c.p.model.ContextBinding, "")
	if err != nil {
		return err
	}
	if len(config) > 0 {
		params["config"] = config
	}
	if mode != "" {
		approval, sandbox := codexPolicy(mode)
		params["approvalPolicy"], params["sandbox"] = approval, sandbox
	}
	if c.p.model.Model != "" {
		params["model"] = c.p.model.Model
	}
	// Point the thread at shared memory for on-demand reads.
	params["developerInstructions"] = prompts.RenderCodexInstructions(c.memDir)
	var res struct {
		Model       string          `json:"model"`
		ServiceTier json.RawMessage `json:"serviceTier"`
		Thread      struct {
			ID   string `json:"id"`
			Path string `json:"path"`
		} `json:"thread"`
	}
	c.p.mu.Lock()
	tier := c.p.model.ServiceTier
	c.p.model.ServiceTier = ""
	c.p.mu.Unlock()
	if tier != "" && !resume {
		params["serviceTier"] = tier
	}
	method := "thread/start"
	if resume {
		method = "thread/resume"
		params["threadId"] = id
		params["excludeTurns"] = true
	}
	if err := c.call(ctx, method, params, &res); err != nil {
		return err
	}
	if res.Thread.ID == "" {
		return errors.New("no thread id")
	}
	if resume && res.Thread.ID != id {
		return resumeUnknown()
	}
	if !resume && c.p.model.FirstInputDeferred {
		// thread/start assigns a path before the empty rollout exists.
		// Reading turns materializes it without consuming a model turn.
		var saved struct{ Thread struct{ ID, Path string } }
		if err := c.call(ctx, "thread/read", map[string]any{"threadId": res.Thread.ID, "includeTurns": true}, &saved); err != nil {
			return err
		}
		if saved.Thread.ID != res.Thread.ID || !fileExists(saved.Thread.Path) || !n.scopedTranscriptAllows(saved.Thread.Path) {
			return resumeUnknown()
		}
		res.Thread.Path = saved.Thread.Path
	}
	contextConfig := init.ReadThreadContext(ctx, c.call, cwd, config)
	c.mu.Lock()
	c.threadID = res.Thread.ID
	c.speedModel = res.Model
	c.serviceTier = codex.ServiceTier(res.ServiceTier)
	c.contextConfig = contextConfig
	c.mu.Unlock()
	c.p.mu.Lock()
	row := proto.Session{Model: res.Model}
	contextConfig.Start(&row, res.Thread.ID, c.p.model.ContextBinding)
	c.p.liveContext = row.Facets
	c.p.mu.Unlock()
	n.mu.Lock()
	c.p.id = res.Thread.ID
	if res.Thread.Path != "" {
		n.paths[res.Thread.ID] = res.Thread.Path // Codex said so (CODEX_HOME may not be ~/.codex)
		if n.pathsAt == nil {
			n.pathsAt = map[string]time.Time{}
		}
		n.pathsAt[res.Thread.ID] = time.Now()
	}
	n.mu.Unlock()
	if tier != "" && !resume {
		c.loadSpeedModels(ctx)
		c.mu.Lock()
		applied := c.serviceTier == tier && speed.Offered(c.models[c.speedModel].Tiers, tier)
		c.mu.Unlock()
		if !applied {
			return serviceTierRefusal(ctx, "assistant_service_tier_refused")
		}
	} else if len(res.ServiceTier) != 0 {
		// Load speed tiers asynchronously so cold start and resume never block on model/list
		// while Standard-tier ("serviceTier": null) Codex threads still advertise service_tiers.
		go c.loadSpeedModelsAsync()
	}
	if c.nameGates != nil { // larkCheck records what it confirmed under this id (p.id): the addresses stand for it from now on
		c.nameGates(res.Thread.ID)
	}
	return nil
}

// codexPermissionMode returns only a mode selected for this conversation, including a manager default.
// The transcript describes Codex's effective policy, which must not become an explicit Persona override:
// projecting a configured workspace policy onto "auto", for example, would disable its network access.
func (n *Node) codexPermissionMode(id string) string {
	n.mu.Lock()
	mode := n.modes[id].Mode
	n.mu.Unlock()
	if mode != "" {
		return mode
	}
	if n.state != nil {
		if st, ok := n.state.Get(id); ok {
			return st.AppMode
		}
	}
	return ""
}

// codexPolicy maps the explicitly selected permission mode to the native thread and turn settings.
// Full access disables command approvals; connector confirmations remain in their proxies and CLI wrappers.
func codexPolicy(mode string) (approval, sandbox string) {
	binding, ok := harnesspolicy.Codex.Modes[mode]
	if !ok {
		binding = harnesspolicy.Codex.Modes[proto.ModeDefault]
	}
	return binding.ApprovalPolicy, binding.Sandbox
}

// codexSandboxPolicy is the turn's sandbox. The network is open in workspace-write where every command is asked
// about anyway (the Lark extension's ol, ssh to the user's computers); in auto it stays closed, so going out (ol included)
// is an escalation that comes to the node. The memory directory (outside the assistant's own) is writable.
func codexSandboxPolicy(mode, memDir string) map[string]any {
	roots := []string{}
	if memDir != "" {
		roots = append(roots, memDir)
	}
	switch _, sandbox := codexPolicy(mode); sandbox {
	case "read-only":
		return map[string]any{"type": "readOnly", "networkAccess": false}
	case "danger-full-access":
		return map[string]any{"type": "dangerFullAccess"}
	}
	return map[string]any{"type": "workspaceWrite", "writableRoots": roots, "networkAccess": mode != "auto",
		"excludeTmpdirEnvVar": false, "excludeSlashTmp": false}
}

// deliver hands a user message to the thread: a new turn when idle, steered into the running turn otherwise. turnPrefix is
// the optional recovery or notice text that precedes it (assistant_context.go).
func (c *codexConn) deliver(ctx context.Context, turnPrefix, text string, images []proto.Image, skills ...assistantskills.Entry) error {
	n := c.p.ownerOr(c.n)
	input := []map[string]any{}
	for _, skill := range skills {
		input = append(input, map[string]any{"type": "skill", "name": skill.Name, "path": skill.Path})
	}
	if turnPrefix != "" {
		input = append(input, map[string]any{"type": "text", "text": turnPrefix, "text_elements": []any{}})
	}
	if strings.TrimSpace(text) != "" || len(images) == 0 {
		input = append(input, map[string]any{"type": "text", "text": text, "text_elements": []any{}})
	}
	// Local files: the rollout records their paths, which the app shows as thumbnails (transcript/codex.go).
	paths, err := n.saveImages(images)
	if err != nil {
		return err
	}
	for _, p := range paths {
		input = append(input, map[string]any{"type": "localImage", "path": p})
	}
	op, tracked := segmentOperation(ctx)
	if tracked {
		if err := op.RequireNative(n.dir); err != nil {
			return undelivered(err)
		}
		n.echoes.requireNative(op.Session, op.Client)
	}
	c.mu.Lock()
	thread, turn, last := c.threadID, c.turnID, c.lastTurnID
	if tracked {
		// The Manager dispatches only the head. Register it before the
		// RPC because the userMessage event can precede the reply.
		c.segmentInput, c.segmentApplied = op, false
	}
	c.mu.Unlock()
	params := map[string]any{"threadId": thread, "input": input}
	if tracked {
		params["clientUserMessageId"] = op.Client
		markSendQueued(ctx)
	}
	if turn != "" {
		if recovery, _ := assistantRecoveryOf(ctx); recovery != nil {
			return errAssistantRecoveryCancelled
		}
		params["expectedTurnId"] = turn
		err := c.call(ctx, "turn/steer", params, nil)
		if codex.TurnNotSteerable(err) {
			c.mu.Lock()
			if tracked && c.segmentInput == op && !c.segmentApplied {
				c.segmentInput = segmentjournal.Operation{}
			}
			c.mu.Unlock()
			return refusal(assistantwire.CodeConversationBusy, "", nil)
		}
		if !appserver.NoActiveTurn(err) {
			return err
		}
		delete(params, "expectedTurnId")
	}
	_, effort := n.modesOf(c.p.id)
	mode := n.codexPermissionMode(c.p.id)
	c.p.mu.Lock()
	execution := c.p.model
	c.p.mu.Unlock()
	if execution.UseEffort {
		effort = execution.Effort
	}
	if mode != "" {
		approval, _ := codexPolicy(mode)
		params["approvalPolicy"], params["sandboxPolicy"] = approval, codexSandboxPolicy(mode, c.memDir)
	}
	if execution.Model != "" {
		params["model"] = execution.Model
	}
	if effort != "" && effort != effortAuto { // auto: the model's own default, which is no effort at all for Codex
		params["effort"] = effort
	}
	var res struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	sentAt := time.Now()
	if err := c.call(ctx, "turn/start", params, &res); err != nil {
		return err
	}
	c.mu.Lock()
	if effort != "" && effort != effortAuto {
		c.appliedEffort = effort
	}
	// Native events may have completed this turn or started its successor
	// while the request was waiting for its response.
	if res.Turn.ID != "" && c.lastTurnID == last && c.lastTurnID != res.Turn.ID && (c.turnID == turn || c.turnID == "") {
		c.turnID = res.Turn.ID
		n.ttft.arm(c.p.id, sentAt, res.Turn.ID)
	}
	c.mu.Unlock()
	return nil
}

// interrupt stops the running turn; the process and its thread stay for the next message. The turn's commands go
// too: turn/interrupt leaves a running command behind as a background terminal (a `sleep 120` kept running), so
// they are cleaned up like Claude's are when its process is killed.
func (c *codexConn) interrupt(ctx context.Context) error {
	c.mu.Lock()
	thread, turn := c.threadID, c.turnID
	c.mu.Unlock()
	if turn != "" {
		if err := c.call(ctx, "turn/interrupt", map[string]any{"threadId": thread, "turnId": turn}, nil); err != nil {
			return err
		}
	}
	if err := c.call(ctx, "thread/backgroundTerminals/clean", map[string]any{"threadId": thread}, nil); err != nil {
		c.p.ownerOr(c.n).logger.Printf("assistant codex %s: clean background terminals: %v", short(thread), err)
	}
	c.p.mu.Lock()
	c.p.inventory.ClearTasks()
	c.p.mu.Unlock()
	return nil
}

// compact asks Codex to compact the thread (the user's compaction, assistant_compact.go); it reports the end with
// thread/compacted or a contextCompaction item, or a turn that ends without one.
func (c *codexConn) compact(ctx context.Context) error {
	c.mu.Lock()
	thread, idle := c.threadID, c.turnID == ""
	if idle {
		c.contextEvents.RequestIdleCompaction()
	}
	c.mu.Unlock()
	err := c.call(ctx, "thread/compact/start", map[string]any{"threadId": thread}, nil)
	if err != nil && idle {
		c.mu.Lock()
		c.contextEvents.CancelIdleCompaction()
		c.mu.Unlock()
	}
	return err
}

// compacted: Codex compacted the thread; the user's compaction, if one was running, is done.
func (c *codexConn) compacted(turn, item string) {
	c.mu.Lock()
	boundary := c.contextEvents.Boundary(c.turnID, turn, item)
	c.mu.Unlock()
	if !boundary {
		return
	}
	c.p.mu.Lock()
	at := harness.ContextPositionOf(proto.Session{Facets: c.p.liveContext})
	c.p.observeContextLocked(at, proto.NativeObservation{CompactBoundary: &proto.ContextBoundary{Source: "thread.compacted"}})
	manual := c.p.manual
	c.p.manual, c.p.compacting = false, false
	c.p.mu.Unlock()
	c.compactedInTurn(manual) // whether it made room, the next request says (assistant_codex_compaction_loop.go)
	n := c.p.ownerOr(c.n)
	n.contextCompacted(c.p.id)
	if manual {
		n.compactionEnded(c.p.id, "")
	}
	n.notifySessionsSoon()
}

// syncTasks tracks the thread's background terminals so the process stays available while tasks are running.
func (c *codexConn) syncTasks(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	c.mu.Lock()
	thread := c.threadID
	c.mu.Unlock()
	var res struct {
		Data *[]struct {
			Command string `json:"command"`
		} `json:"data"`
	}
	if err := c.call(ctx, "thread/backgroundTerminals/list", map[string]any{"threadId": thread}, &res); err != nil {
		c.p.invalidateUpdateTasks()
		return
	}
	if res.Data == nil {
		c.p.invalidateUpdateTasks() // an absent or null list is unknown, never proof that a restart kills no work
		return
	}
	tasks := []string{}
	for _, t := range *res.Data {
		tasks = append(tasks, "后台命令："+unwrapShell(t.Command))
	}
	c.p.mu.Lock()
	c.p.inventory.Report(tasks)
	c.p.mu.Unlock()
	c.p.ownerOr(c.n).rememberTasks(c.p.id, tasks)
}
