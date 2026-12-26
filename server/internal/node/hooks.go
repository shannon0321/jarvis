package node

import (
	"bufio"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/acceptloop"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire/eval"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/mcptrace"
	"github.com/shannon0321/jarvis/server/internal/node/harness/claude"
	"github.com/shannon0321/jarvis/server/internal/node/hookengine"
	"github.com/shannon0321/jarvis/server/internal/node/interactivetty"
	"github.com/shannon0321/jarvis/server/internal/node/launchkey"
	"github.com/shannon0321/jarvis/server/internal/node/mcpledger"
	"github.com/shannon0321/jarvis/server/internal/node/sessiontools"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"
	"github.com/shannon0321/jarvis/server/internal/osproc"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/ttyexec"
)

// listenHookSocket serves node.sock until ctx ends.
func (n *Node) listenHookSocket(ctx context.Context) error {
	if _, err := n.listenOnce(ctx); err != nil {
		return err
	}
	// A node from an earlier hub connection may still be shutting down; if its cleanup (or anything else) removes
	// our socket file, hooks silently fall back to the terminal. Re-create it whenever it disappears, or when another
	// file took its place that nothing answers on (a node that started, listened and exited without unlinking: every
	// `personad launch` then failed with "connection refused" and the assistant's messages stayed undelivered).
	go func() {
		t := time.NewTicker(15 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			if why := n.sockGone(); why != "" && ctx.Err() == nil { // once ctx ended the socket is the next Node's
				n.logger.Printf("hook socket %s, re-creating", why)
				if _, err := n.listenOnce(ctx); err != nil {
					n.logger.Printf("hook socket: %v", err)
				}
			}
		}
	}()
	return nil
}

// sockGone says why the node socket needs re-creating, "" when it does not: the file is gone, or it is another file
// than the one this node listens on and nothing answers there. A live one is left alone: a newer node owns it.
func (n *Node) sockGone() string {
	fi, err := os.Stat(nodeclient.SocketPath())
	if os.IsNotExist(err) {
		return "vanished"
	}
	if err != nil {
		return ""
	}
	n.sockMu.Lock()
	mine := n.sock != nil && os.SameFile(fi, n.sock)
	n.sockMu.Unlock()
	if mine {
		return ""
	}
	c, err := net.DialTimeout("unix", nodeclient.SocketPath(), time.Second)
	if err != nil {
		return "replaced by one nothing answers on"
	}
	c.Close()
	return ""
}

func (n *Node) listenOnce(ctx context.Context) (net.Listener, error) {
	path := nodeclient.SocketPath()
	_ = os.Remove(path)
	ln, err := osproc.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	// Never unlink on close: by then the path may belong to a newer node.
	ln.(*osproc.UnixListener).SetUnlinkOnClose(false)
	_ = os.Chmod(path, 0o600)
	if _, err := launchkey.Ensure(nodeclient.LaunchKeyPath()); err != nil { // before any personad launch reads it
		n.logf("launch key: %v", err)
	}
	if fi, err := os.Stat(path); err == nil {
		n.sockMu.Lock()
		n.sock = fi
		n.sockMu.Unlock()
	}
	go func() {
		<-ctx.Done()
		ln.Close()
	}()
	go acceptloop.Run(ctx, ln, n.logf, func(c net.Conn) { go n.serveSock(ctx, c) })
	return ln, nil
}

func (n *Node) serveSock(ctx context.Context, c net.Conn) {
	defer c.Close()
	if ctx.Err() != nil { // this node is going away (its listener closes): it answers nothing, not even a ping
		return
	}
	r := bufio.NewReader(c)
	line, err := r.ReadBytes('\n')
	if err != nil {
		return
	}
	if isHTTPRequestLine(line) { // Persona's Claude Code plugin (ccplugin.go)
		n.serveCCPluginHTTP(ctx, c, line, r)
		return
	}
	var req sockRequest
	if json.Unmarshal(line, &req) != nil {
		return
	}
	sent := req // as it came: what the spool keeps of a hook event the connection could not send (hook_outbox.go)
	req.SessionID = n.resolveAssistantKey(req.SessionID)
	req.Pane = n.ownPane(req.Pane)
	// The caller going away (hook killed because the user answered in the terminal) cancels the request.
	ctx, cancel := context.WithCancel(withHookCall(ctx, sent))
	defer cancel()
	go func() {
		_, _ = r.ReadByte()
		cancel()
	}()

	switch req.Kind {
	case "hook", "ask", "notify": // after what standby took while the manager was away (spool_replay.go)
		if n.replayed != nil {
			// Not for ever: a report-only hook gives up after 3 s (nodeclient.ReportHook), and a replay that takes long
			// (a manager slow to answer) must not hold the others past what they wait for. Out of order beats lost.
			wait := replayGateMost
			if req.ReportOnly {
				wait = 2 * time.Second
			}
			late := time.After(wait)
			select {
			case <-n.replayed:
			case <-late:
			case <-ctx.Done():
				return
			}
			if req.Kind == "hook" {
				n.ahead.note(req) // before the replay is done: it leaves what this one moved on alone (spool_replay.go)
			}
		}
	}

	var resp any
	var lost bool // a ledger call's answer was lost on its way to the manager: its client asks again
	var recoveryDelivered *compactRecoveryHookOutput
	var waitID string
	var wait *pendingMCPWait
	switch req.Kind {
	case ttyexec.Method:
		if n.interactiveTTY == nil {
			resp = ttyexec.Reply{Error: i18n.T(i18n.From(ctx), "node-tty.unavailable")}
		} else {
			resp = n.interactiveTTY.Handle(ctx, c, req, n.authorizeInteractiveTerminal)
		}
	case "hook":
		out, err := n.handleHook(ctx, req)
		recoveryDelivered, _ = out.(*compactRecoveryHookOutput)
		if combined, ok := out.(lifecycleRecoveryOutput); ok {
			recoveryDelivered, out = combined.checkpoint, combined.output
		}
		if recoveryDelivered != nil && recoveryDelivered.release != nil {
			defer recoveryDelivered.release()
		}
		if errors.Is(err, errNodeGone) {
			// This node is going away under a pending question: the hook asks the next one (runHook).
			resp = map[string]any{"retry": true}
		} else {
			resp = map[string]any{"output": out}
		}
	case "hook.decided": // another PermissionRequest hook answered a call (hookdecided.go)
		var in hookInput
		if json.Unmarshal(req.Input, &in) == nil && in.HookEventName == "PermissionRequest" && validID(in.SessionID) {
			n.decided.decide(in, time.Now())
		}
		resp = map[string]any{"ok": true}
	case "claude-plugin.status": // which sessions' Persona plugin polls this node (ccplugin.go): installers, doctor
		resp = n.ccPluginStatusNow()
	case "ping": // personad node doctor, persona-link node switch: a round trip that changes nothing
		n.mu.Lock()
		machine := n.machineID
		n.mu.Unlock()
		pong := map[string]any{"ok": true, "program": n.Program, "version": n.Version}
		if machine != "" {
			pong["machine_id"] = machine
		}
		resp = pong
	case "preflight": // personad node doctor's path-access check, read with this node's permissions (preflight.go)
		resp = n.preflightIn(ctx, i18n.Resolve(req.Locale).Or(i18n.Default))
	case "ask": // personad ask (scriptcli.go)
		resp = n.handleAsk(ctx, req)
	case "notify": // personad notify (scriptcli.go)
		resp = n.handleNotify(ctx, req)
	case assistantwire.MethodDecisionRaise, assistantwire.MethodDecisionGet, assistantwire.MethodDecisionWithdraw:
		resp = n.handleDecision(ctx, req) // personad decision: non-blocking, never spooled
	case "launcher.env": // personad launch <name>
		resp = n.launcherEnvFor(req)
	case "mcp.tools":
		if req.SessionToolTicket != "" {
			resp = n.scopedRuntimeMCP(ctx, req, nil)
			break
		}
		var res proto.MCPToolsSnapshot
		// The assistant's only when the node says so too (clicall.go mcpSession).
		session, assistant, rt := n.mcpSession(ctx, c, req)
		if req.AgyPane && session == "" {
			resp = sessiontools.OwnerUnavailable(true)
			break
		}
		if session == "" && !assistant {
			session = n.paneCaller(req.Pane) // an agent's: the hub tells a task leader's tools from any other's by it
		}
		// A guest's (its MCP server says so, or this node knows it is one): the hub gives it only its own tools.
		guest := req.Guest || n.guestOf(session) != nil
		params := sessiontools.DiscoveryParams(req.Input, session, assistant, guest)
		if err := n.peer.Call(ctx, "mcp.tools", params, &res); err != nil {
			res.Error = err.Error()
		}
		verified := assistant && !guest && (res.Assistant == nil || *res.Assistant)
		if rt != nil && verified && !res.Unchanged && res.Error == "" {
			res.Tools = append(res.Tools, n.gateTools()...)
		}
		res.Session, res.Assistant = session, &verified
		resp = res
	case "cli.call": // personad tg: the node, not the caller, says whether it is the assistant (clicall.go)
		resp = n.cliCall(ctx, c, req)
	case "mcp.call":
		done, err := n.reload.enter()
		if err != nil {
			resp = proto.ErrorResult(proto.ToolErrorUnavailable, err.Error(), 0)
			if mcpledger.Valid(req.Attempt) { // a ledger client asks the next host (mcpserver resumeCall)
				resp = map[string]bool{"retry": true}
			}
			break
		}
		defer done()
		ctx, traced := mcptrace.Start(ctx, n.logger.Printf, "node", req.Name, req.TraceID)
		defer func() {
			res, _ := resp.(proto.ToolResult)
			traced(mcptrace.Outcome(ctx, mcptrace.Result(res.IsError)))
		}()
		forward := func(sid string, assistant, guest bool, host *runtimeConn) proto.ToolResult {
			params := map[string]any{"name": req.Name, "args": req.Args, "session_id": sid,
				"assistant": assistant, "guest": guest, "trace_id": req.TraceID}
			settings := req.Name == "persona_settings"
			if !settings || assistant && !guest && host == nil {
				n.putSourcePermission(c, params, sid, req.Name, req.Args)
			}
			if !guest && (!settings || assistant) {
				putRuntimeSourcePermission(ctx, host, params, sid, req.Name, req.Args)
			}
			if req.WaitUpdates {
				waitID, wait = n.beginMCPWait(c)
				if wait != nil {
					params["wait_updates"], params["call_id"] = true, waitID
				}
			}
			res, err := mcpCalls.Do(ctx, req.Attempt, req.Resume, func(prior bool) (res proto.ToolResult, err error) {
				if !mcpledger.Valid(req.Attempt) {
					err = n.peer.Call(ctx, "mcp.call", params, &res)
				} else if params["attempt"], params["prior"] = req.Attempt, prior; true {
					if err = n.peer.Call(ctx, "mcp.call", params, &res); err != nil && mcpledger.Lost(err) {
						return res, err // asked again by the client (mcpserver resumeCall), never answered with this
					}
				}
				if err != nil {
					return proto.TextResult("Persona hub error: "+err.Error(), true), nil
				}
				return res, nil
			})
			lost = lost || mcpledger.Valid(req.Attempt) && err != nil
			return res
		}
		if req.SessionToolTicket != "" {
			resp = n.scopedRuntimeMCP(ctx, req, func(sid string, assistant, guest bool, host *runtimeConn) proto.ToolResult {
				return n.runtimeToolLifecycle(ctx, sid, req.Name, req.Args, func(args json.RawMessage) proto.ToolResult {
					req.Args = args
					return forward(sid, assistant, guest, host)
				})
			})
			break
		}
		session, assistant, rt := n.mcpSession(ctx, c, req)
		if req.AgyPane && session == "" {
			resp = sessiontools.OwnerUnavailable(false)
			break
		}
		sid := n.mcpCaller(req.Name, session, req.Pane, assistant)
		if !req.AgyPane && assistantwire.ProcessBoundTool(req.Name) {
			sid, assistant = n.a2aCaller(ctx, c, req, sid)
			if sid == "" {
				resp = proto.TextResult("A2A requires a verified local session", true)
				break
			}
		}
		if n.recordedInbox(sid) {
			resp = proto.TextResult(i18n.T(i18n.En, "rpc-errors.retired_inbox"), true)
			break
		}
		guest := req.Guest || n.guestOf(sid) != nil
		// A command gate's tool runs here for one of the runtime's assistant conversations only, as on the runtime
		// socket (runtimehost.go): through the gate (larkCheck), then the skill's script.
		if rt != nil && !guest && n.runtimeAssistantChat(rt, sid) && n.runtimeWorkerCaller(c, rt, sid) {
			if g := n.gateTool(req.Name); g != nil {
				resp = n.assistantGateTool(ctx, g, sid, req.Args)
				break
			}
		}
		resp = forward(sid, assistant, guest, nil)
	default:
		resp = map[string]any{"error": "unknown kind"}
	}
	if snapshot, ok := resp.(proto.MCPToolsSnapshot); ok && req.Kind == "mcp.tools" {
		snapshot.CallLedger = true // this node answers a call asked again by its attempt once (mcpledger)
		resp = snapshot
	}
	if lost {
		resp = map[string]bool{"retry": true}
	} else if res, ok := resp.(proto.ToolResult); ok && req.Kind == "mcp.call" && mcpledger.Valid(req.Attempt) {
		res.CallLedger = true
		resp = res
	}
	if wait != nil {
		n.finishMCPWait(waitID, wait, resp)
		return
	}
	b, _ := json.Marshal(resp)
	written, err := c.Write(append(b, '\n'))
	if recoveryDelivered != nil {
		if err == nil && written == len(b)+1 {
			n.compactRecoveryHookDelivered(recoveryDelivered)
		} else {
			n.logf("compaction recovery reply for %s was not written: %v", recoveryDelivered.session, err)
		}
	}
}

type hookInput struct {
	HookEventName        string          `json:"hook_event_name"`
	Source               string          `json:"source"`
	SessionID            string          `json:"session_id"`
	TranscriptPath       string          `json:"transcript_path"`
	Cwd                  string          `json:"cwd"`
	PermissionMode       string          `json:"permission_mode"`
	ToolName             string          `json:"tool_name"`
	ToolInput            json.RawMessage `json:"tool_input"`
	ToolUseID            string          `json:"tool_use_id"`
	ToolResponse         json.RawMessage `json:"tool_response"`
	NotificationType     string          `json:"notification_type"`
	Message              string          `json:"message"`
	LastAssistantMessage string          `json:"last_assistant_message"`
	StopHookActive       bool            `json:"stop_hook_active"`
	Prompt               string          `json:"prompt"`
	PromptID             string          `json:"prompt_id"` // the turn's user line (its promptId in the transcript)
	AgentID              string          `json:"agent_id"`
	AgentType            string          `json:"agent_type"`
	MCPServerName        string          `json:"mcp_server_name"`
	MCPConfigSource      string          `json:"mcp_config_source"`
	MCPServer            *struct {
		Name   string `json:"name"`
		Source string `json:"source"`
	} `json:"mcp_server"`
	Mode            string          `json:"mode"`
	URL             string          `json:"url"`
	ElicitationID   string          `json:"elicitation_id"`
	RequestedSchema json.RawMessage `json:"requested_schema"`
	Trigger         string          `json:"trigger"` // PreCompact's: manual or auto
}

// errNodeGone: the hub connection ended while a hook waited (the node is going away).
var errNodeGone = errors.New("node going away")

// interactionID is the same for every attempt of one hook call, so a hook that reconnects after a restart finds
// its interaction again: the tool call it is about, else the hook process's own id.
func interactionID(in hookInput, attempt string) string {
	key := in.SessionID + "\x00" + in.HookEventName + "\x00" + in.ToolName + "\x00"
	switch {
	case in.HookEventName == "Elicitation":
		// One tool can ask multiple questions; only this hook attempt identifies a form request.
		if attempt == "" {
			return "ix_" + identity.NewUUID()[:12]
		}
		key += in.MCPServerName + "\x00" + in.ElicitationID + "\x00attempt:" + attempt
	case in.ToolUseID != "":
		key += in.ToolUseID
	case attempt != "":
		key += "attempt:" + attempt
	default: // an older hook that does not reconnect
		return "ix_" + identity.NewUUID()[:12]
	}
	sum := sha256.Sum256([]byte(key))
	return "ix_" + hex.EncodeToString(sum[:])[:16]
}

// handleHook returns the JSON Claude Code should read from the hook's stdout, or nil to let the TUI decide;
// errNodeGone when this node lost the hub before the phone answered.
func (n *Node) handleHook(ctx context.Context, req sockRequest) (out any, err error) {
	var in hookInput
	if json.Unmarshal(req.Input, &in) != nil {
		return nil, nil
	}
	if hookCallOf(ctx) == nil { // not from node.sock (serveSock): as it is
		ctx = withHookCall(ctx, req)
	}
	compacted := in.HookEventName == "SessionStart" && in.Source == "compact" && in.AgentID == "" && !req.ReportOnly
	if compacted {
		in.SessionID = n.compactHookSession(req, in)
	}
	defer n.hookFlights.enter(in.SessionID)() // its process waits on this call: not idle (model_restore.go)
	if n.sessionBlocked(in.SessionID, in.Cwd) {
		return nil, nil // a blocked Agent folder (agentdirs.go): nothing reported, no card; Claude Code asks itself
	}
	if req.ReportOnly && !n.takesReport(in) {
		return nil, nil // before the counters: a session the plugin reports for would count each prompt twice
	}
	if in.HookEventName == "PreCompact" {
		// It only watches, and prints nothing: Claude Code would take it as compaction instructions. A subagent compacting
		// is not its conversation compacting.
		if !req.ReportOnly && in.AgentID == "" {
			n.observeCompaction(in.SessionID, "claude", in.Cwd, in.Trigger)
		}
		return nil, nil
	}
	if compacted {
		if h := n.runtimes.ownerOf(in.SessionID); h != nil && h.compactionHook() {
			// The companion publishes lifecycle and transcript events over its own connection.
			n.lifecycleHooks.Notify(hookwire.SessionStart, func() hookwire.SessionContext {
				return n.hookSession(in.SessionID, h.id(), in.Cwd)
			}, in.lifecyclePayload())
			release, ok := n.recoveryDelivery.TryLock(in.SessionID)
			if !ok {
				return nil, nil
			}
			if recovery := n.compactRecoveryStart(ctx, req, in); recovery != nil {
				recovery.release = release
				return recovery, nil
			}
			release()
			return nil, nil
		}
	}
	n.ultracodeHook(req, in)
	var nativeOut any
	event := hookengine.NativeEvent(in.HookEventName, in.NotificationType)
	beforeTurn := event == hookwire.UserInputSubmit || event == hookwire.TurnEnd
	if !req.ReportOnly && beforeTurn {
		var stop bool
		nativeOut, stop, err = n.runNativeLifecycle(ctx, req, in, event)
		if stop || err != nil {
			return nativeOut, err
		}
	}

	stopSig := n.recordHookTurn(req, in, time.Now())
	if n.lifecycle != nil && in.AgentID == "" && validID(in.SessionID) && !req.Resume {
		if err := n.lifecycle.Hook(in.SessionID, in.HookEventName, req.Attempt, in.PromptID, req.AgentPID, req.AgentStart); err != nil {
			n.logger.Printf("lifecycle hook: %v", err)
		}
	}
	if req.ReportOnly {
		if n.peer != nil {
			n.rememberTranscript(in)
			n.notifyHookEvent(ctx, req, in, stopSig)
		}
		return nil, nil
	}
	if n.peer != nil {
		n.bindPane(req.Pane, in.SessionID)
		if in.HookEventName == "SessionStart" {
			n.noteSessionStart(req.Pane, in.SessionID) // rule 2 of a session's owner (ownership.go)
			n.resumeOnSessionStart(req.Pane, in.SessionID)
		}
		n.rememberTranscript(in)
		if !req.Resume { // the event was reported on the first attempt
			n.notifyHookEvent(ctx, req, in, stopSig)
		}
	}
	if event != "" && !beforeTurn {
		var stop bool
		nativeOut, stop, err = n.runNativeLifecycle(ctx, req, in, event)
		if stop || err != nil {
			return nativeOut, err
		}
	}
	if n.peer == nil {
		return nativeOut, nil
	}
	defer func() { out = hookengine.MergeNative(out, nativeOut) }()
	switch in.HookEventName {
	case "PermissionRequest", "Elicitation":
	case "PreToolUse", "PostToolUse":
		if in.ToolName != "AskUserQuestion" {
			return nil, nil
		}
		if updated := hookengine.NativeUpdatedInput(nativeOut); updated != nil {
			in.ToolInput = updated
		}
	default:
		return nil, nil
	}
	ix := n.nativeHookInteraction(req, in)
	assistantQuestion := in.ToolName == "AskUserQuestion" && n.isAssistantSession(in.SessionID)
	answerBeforePermission := assistantQuestion || in.ToolName == "AskUserQuestion" && req.Pane == "" && in.PermissionMode == proto.ModeBypass
	if asksPhone(in) || in.HookEventName == "PreToolUse" && answerBeforePermission {
		var stopWatch func()
		ctx, stopWatch = n.watchAgent(ctx, req)
		defer stopWatch()
	}

	switch {
	case in.HookEventName == "Elicitation":
		if !elicitationInteraction(in, &ix) {
			return nil, nil
		}
		res, ok, err := n.ask(ctx, ix)
		if err != nil || !ok {
			return nil, err
		}
		return elicitationOutput(ix, res), nil

	case in.HookEventName == "PostToolUse" && in.ToolName == "AskUserQuestion":
		// A terminal answer includes answers; PermissionRequest's original input did not. Complete only the same
		// tool_use_id, whether its waiter is already present or its completion arrives first (#2382).
		in.ToolInput = claude.QuestionWithoutAnswers(in.ToolInput)
		n.questions.complete(in, time.Now())
		return nil, nil

	case in.HookEventName == "PreToolUse" && in.ToolName == "AskUserQuestion":
		if !claude.PopulateQuestion(in.ToolInput, &ix) {
			return nil, nil
		}
		// Answers are keyed by question text: refuse alike-worded questions instead of silently dropping one answer.
		if proto.HasDuplicateQuestionText(ix.Questions) {
			return preToolDecision("deny", duplicateQuestionReason), nil
		}
		if answerBeforePermission {
			res, _, err := n.ask(ctx, ix)
			return claude.PreQuestionAnswer(in.ToolInput, res), err
		}
		// Interactive Claude draws its dialog while PermissionRequest waits for the phone (#2382).
		n.questions.before(in, time.Now())
		return nil, nil

	case in.HookEventName == "PermissionRequest" && in.ToolName == "ExitPlanMode":
		var p struct {
			Plan string `json:"plan"`
		}
		_ = json.Unmarshal(in.ToolInput, &p)
		ix.Kind, ix.Plan, ix.PlanThen = proto.IxPlan, p.Plan, n.planThen(in.SessionID)
		// The terminal's own dialog may decide the plan while the card still waits (the card is not always
		// withdrawn then): the footer is watched from now, until the card is answered.
		decided := &terminalDecided{}
		askCtx, endAsk := context.WithCancel(context.WithValue(ctx, terminalDecidedKey{}, decided))
		defer endAsk()
		stopWatch := n.planAfterTerminal(in.SessionID, func() {
			decided.Store(true) // the card is withdrawn as decided on the computer, not as a hook that went away
			endAsk()
		})
		res, ok, err := n.ask(askCtx, ix)
		if err != nil || !ok || res.Approve == nil {
			return nil, err // the watch goes on: the terminal decides, and with it the mode that follows
		}
		stopWatch()
		if !*res.Approve {
			msg := "The user sent this plan back from their phone."
			if strings.TrimSpace(res.Feedback) != "" {
				msg += " Feedback: " + res.Feedback
			}
			return permissionDecision(map[string]any{"behavior": "deny", "message": msg}), nil
		}
		mode := cmp.Or(proto.PlanAfterMode(ix.PlanThen), res.Mode, proto.ModeBypass)
		if n.peer != nil && res.ModeActor != nil {
			_ = n.peer.Notify(proto.EventModeSet, proto.ModeSetEvent{SessionID: in.SessionID, From: in.PermissionMode, To: mode, Actor: res.ModeActor})
		}
		var input map[string]any
		_ = json.Unmarshal(in.ToolInput, &input)
		// A bare allow does not close the plan dialog; it needs updatedInput plus a setMode update (2.1.310).
		return permissionDecision(map[string]any{
			"behavior": "allow", "updatedInput": input,
			"updatedPermissions": []any{map[string]any{"type": "setMode", "mode": mode, "destination": "session"}},
		}), nil

	case in.HookEventName == "PermissionRequest" && in.ToolName == "AskUserQuestion":
		if assistantQuestion || claude.QuestionHasAnswers(in.ToolInput) {
			return nil, nil // PreToolUse owns the question.
		}
		if !claude.PopulateQuestion(in.ToolInput, &ix) {
			return nil, nil
		}
		if proto.HasDuplicateQuestionText(ix.Questions) {
			return permissionDecision(map[string]any{"behavior": "deny", "message": duplicateQuestionReason}), nil
		}
		if req.Resume && n.restoreQuestionFromTranscript(in, req.Attempt, time.Now()) {
			// Several identical calls fit no exact PostToolUse. Hand this attempt back to the terminal and withdraw
			// its restored card instead of waiting for a completion that may never come (#2382).
			_ = n.peer.Notify("interaction.cancel", map[string]any{"id": ix.ID})
			return nil, nil
		}
		ctx, otherAnswered, stopOther := n.decided.watch(ctx, permissionKey(in))
		defer stopOther()
		ctx, questionAnswered, stopQuestion, toolUseID := n.questions.watch(ctx, in, req.Attempt, req.Resume)
		defer stopQuestion()
		answered := func() bool { return otherAnswered() || questionAnswered() }
		ix.ToolUseID = toolUseID
		if n.decided.grace(ctx, answered) {
			if questionAnswered() {
				// No new ask means askOnce cannot withdraw the resumable card retained by the hub (#2382).
				_ = n.peer.Notify("interaction.cancel", map[string]any{"id": ix.ID})
			}
			return nil, nil
		}
		res, ok, err := n.ask(ctx, ix)
		if answered() {
			return nil, nil
		}
		if err == nil && ok && res.Cancel {
			return permissionDecision(map[string]any{"behavior": "deny", "message": prompts.RenderQuestionCancelled()}), nil
		}
		if err != nil || !ok || len(res.Answers) == 0 {
			return nil, err
		}
		return permissionDecision(map[string]any{"behavior": "allow", "updatedInput": claude.QuestionWithAnswers(in.ToolInput, res.Answers)}), nil

	case in.HookEventName == "PermissionRequest":
		ix.Kind, ix.AgentPrompt, ix.Summary = proto.IxPermission, true, claude.ToolSummary(in.ToolName, in.ToolInput)
		// Assistant grants live at the hub so revocation applies to the next request. File grants cover
		// only the file's directory; terminal Agents retain Claude's own whole-tool session rules.
		assistant := n.isAssistantSession(in.SessionID)
		rule := map[string]any{"toolName": in.ToolName}
		if assistant {
			alwaysKey := "tool:" + in.ToolName
			if scope := fileRuleScope(in.ToolName, in.ToolInput); scope != "" {
				// Claude Code matches path rules on Read and Edit only; Edit(path) covers every file-editing tool,
				// a Write(path) rule is never matched.
				tool := "Edit"
				if in.ToolName == "Read" {
					tool = "Read"
				}
				alwaysKey = "tool:" + tool + "(" + scope + ")"
			}
			// Keep the existing keys compatible with grants made by earlier nodes.
			ix.AlwaysKeys = []string{alwaysKey}
		}
		// Another hook may answer it first (hookdecided.go): then nothing is shown, or what was is withdrawn.
		ctx, answered, stop := n.decided.watch(ctx, permissionKey(in))
		defer stop()
		if n.decided.grace(ctx, answered) {
			return nil, nil
		}
		res, ok, err := n.ask(ctx, ix)
		if answered() {
			return nil, nil
		}
		if err != nil || !ok || res.Allow == nil {
			return nil, err
		}
		if !*res.Allow {
			msg := res.Message
			if msg == "" {
				msg = "The user denied this call on their phone."
			}
			return permissionDecision(map[string]any{"behavior": "deny", "message": msg}), nil
		}
		var input map[string]any
		_ = json.Unmarshal(in.ToolInput, &input)
		d := map[string]any{"behavior": "allow", "updatedInput": input}
		if res.Always && !assistant {
			d["updatedPermissions"] = []any{map[string]any{
				"type": "addRules", "rules": []any{rule},
				"behavior": "allow", "destination": "session",
			}}
		}
		return permissionDecision(d), nil
	}
	return nil, nil
}

// recordHookTurn feeds the session's turn counters (hookturn.go) from a hook event and returns the signature of the
// reply a Stop ended the turn with. A subagent's events and a reconnecting hook's repeat do not count: they are not
// the main agent's turns.
func (n *Node) recordHookTurn(req sockRequest, in hookInput, now time.Time) (stopSig string) {
	if req.Resume || in.AgentID != "" || !validID(in.SessionID) {
		return ""
	}
	n.hooks.agent(in.SessionID, req.AgentPID, req.AgentStart, now) // before counting: a new process starts from zero
	switch in.HookEventName {
	case "UserPromptSubmit":
		n.hooks.prompt(in.SessionID, now)
	case "Stop":
		n.hooks.stop(in.SessionID, now)
		return stopSignature(in.LastAssistantMessage)
	}
	return ""
}

// rememberTranscript keeps the transcript path a hook names for its session.
func (n *Node) rememberTranscript(in hookInput) {
	if in.TranscriptPath == "" || !validID(in.SessionID) {
		return
	}
	n.setPath(in.SessionID, in.TranscriptPath)
}

// notifyHookEvent tells the hub what a hook saw. A report-only request marks an event from a global hook
// (globalhooks.go), so that the hub does not take the session for one with Persona's hooks, which would hold its screen
// cards back for a hook card that never comes (hub/machine.go, hasHooks). stopSig lets the hub tell a second completion
// of the same reply from a new one.
//
// The hook does not wait for a manager that is away (tell). A card it asks for afterwards waits for its event all the
// same (afterHookEvent).
func (n *Node) notifyHookEvent(ctx context.Context, req sockRequest, in hookInput, stopSig string) {
	hc, at := hookCallOf(ctx), time.Now() // handleHook made one if serveSock did not
	if hc == nil {
		hc = &hookCall{sent: req}
	}
	hc.event.Store(n.tell(&n.out, "hook.event", hookEventParams(in, stopSig, req.ReportOnly), func(err error) {
		if errors.Is(err, rpc.ErrNotSent) {
			n.keepHookEvent(hc.sent, in, at)
		}
	}))
}

// hookEventParams is hook.event's params for what a hook saw.
func hookEventParams(in hookInput, stopSig string, reportOnly bool) map[string]any {
	p := map[string]any{
		"session_id": in.SessionID, "event": in.HookEventName, "tool_name": in.ToolName,
		"message": in.Message, "last_assistant_message": snippet(in.LastAssistantMessage), "cwd": in.Cwd,
		"stop_sig": stopSig,
	}
	if reportOnly {
		p["report_only"] = true
	}
	if in.HookEventName == "UserPromptSubmit" {
		p["prompt_source"] = promptSource(in.Prompt) // never the prompt itself: the apps see the event too
	}
	return p
}

// promptSource says who a UserPromptSubmit's prompt is from, for the manager (a meeting's batch is not the user's own
// message: docs/assistant/meeting-minutes.md "Feeding the attending session"): the kind of message source it carries
// (meeting, conversation, task…), "notification" for a background task reporting back, else "user".
func promptSource(prompt string) string {
	if src := prompts.ItemSource(proto.Item{Role: "user", Kind: proto.KindText, Text: prompt}); src != nil && src.Kind != "" {
		return src.Kind
	}
	if strings.Contains(prompt, "<task-notification>") {
		return "notification"
	}
	return "user"
}

// reportedEvent: what a global report-only hook (globalhooks.go) may tell the hub; the tools are the cards.
func reportedEvent(in hookInput) bool {
	switch in.HookEventName {
	case "SessionStart", "UserPromptSubmit", "Stop", "Notification":
		return true
	case "PreToolUse", "PostToolUse":
		return in.ToolName == "AskUserQuestion" || in.ToolName == "ExitPlanMode"
	}
	return false
}

// takesReport says whether an event from a global report-only hook is for the hub and the counters. A session Persona
// started or the assistant reports through its own hooks (hooksplugin.go), so it is not taken twice. A report-only
// event never binds a pane (a claude that a tmux server started inherits the pane's variable without being in it, and
// would take the pane from the claude that is; the node finds the session of a pane by itself, panes_bind.go).
func (n *Node) takesReport(in hookInput) bool {
	if !validID(in.SessionID) || !reportedEvent(in) {
		return false
	}
	_, ours := n.state.Get(in.SessionID)
	return !ours && !n.isAssistantSession(in.SessionID)
}

func permissionDecision(d map[string]any) any {
	return map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": "PermissionRequest", "decision": d}}
}

// duplicateQuestionReason goes back to the model when two questions share one text, telling it how to ask again.
const duplicateQuestionReason = "Two of the questions in this ask have exactly the same text, so I cannot hand their answers back to you separately. " +
	"Rephrase each question differently, or merge them into one multi-select question, then call AskUserQuestion again."

// agentWatch is how often a hook waiting on the phone looks whether the claude it runs under still lives.
var agentWatch = 2 * time.Second

// agentGone says the claude seen with that start is surely gone (procGone); a variable so tests can say who lives.
var agentGone = procGone

func asksPhone(in hookInput) bool {
	switch in.HookEventName {
	case "Elicitation", "PermissionRequest":
		return true
	case "PreToolUse":
		return in.ToolName == "Bash"
	}
	return false
}

// watchAgent ends ctx once the claude the hook runs under is gone (killed, crashed, out of memory). Claude Code starts
// its hooks in their own process group on Linux and macOS, so a claude that dies without cleaning up leaves its hook
// waiting, and the card on the phone, until nodeclient.HookTimeout (#4344). Ending ctx withdraws the card the way the hook going
// away does (ask sends interaction.cancel). Gone takes two looks in a row, so one odd read does not withdraw the card
// of a claude still waiting. Not watched: a hook whose claude was not found (AgentPID 0), or one already gone when it
// asks (a pid from another pid namespace reads as gone). stop also waits for the watcher.
func (n *Node) watchAgent(ctx context.Context, req sockRequest) (_ context.Context, stop func()) {
	if req.AgentPID <= 0 || agentGone(req.AgentPID, req.AgentStart) {
		return ctx, func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		t := time.NewTicker(agentWatch)
		defer t.Stop()
		misses := 0
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			if !agentGone(req.AgentPID, req.AgentStart) {
				misses = 0
				continue
			}
			if misses++; misses >= 2 {
				cancel()
				return
			}
		}
	}()
	return ctx, func() { cancel(); <-exited }
}

// ask forwards an interaction to the hub and blocks until the phone answers, it expires, or the hook is cancelled.
func (n *Node) ask(ctx context.Context, ix proto.Interaction) (proto.Resolution, bool, error) {
	afterHookEvent(ctx) // a hook's card goes after its event
	if c, ok := ctx.Value(codexApprovalOwner{}).(*codexConn); ok {
		return c.askResumable(ctx, ix)
	}
	return n.askOnce(ctx, ix)
}

func (n *Node) askOnce(ctx context.Context, ix proto.Interaction) (proto.Resolution, bool, error) {
	if n.peer == nil { // no hub: nobody to ask
		return proto.Resolution{}, false, nil
	}
	ctx, cancel := context.WithDeadline(ctx, ix.ExpiresAt)
	defer cancel()
	var withdraw func()
	if (ix.Kind == proto.IxPermission || ix.Kind == proto.IxQuestion) &&
		ix.HookRoute == "" && len(ix.Fields) == 0 && !ix.Secret && ix.Elicitation == nil {
		withdraw = cancel
	}
	defer n.interactionWaits.Hold(ix.SessionID, withdraw)()
	var res proto.Resolution
	err := n.peer.Call(ctx, "interaction.create", map[string]any{"interaction": ix}, &res)
	if err != nil {
		select {
		case <-n.peer.Done():
			if ix.Resumable {
				return res, false, errNodeGone
			}
			return res, false, nil
		default:
		}
		if errors.Is(err, rpc.ErrClosed) {
			return res, false, errNodeGone
		}
		if d, _ := ctx.Value(terminalDecidedKey{}).(*terminalDecided); d != nil && d.Load() {
			_ = n.peer.Notify("interaction.dismiss", map[string]any{"id": ix.ID}) // answered in the terminal (planthen.go)
			return res, false, nil
		}
		_ = n.peer.Notify("interaction.cancel", map[string]any{"id": ix.ID})
		return res, false, nil
	}
	if res.Cancel && (ix.Kind != proto.IxQuestion || !ix.CanCancel || !res.IsQuestionCancel()) {
		return proto.Resolution{}, false, fmt.Errorf("invalid question cancellation")
	}
	if res.Dismiss {
		return res, false, nil
	}
	if ix.EditableText != "" && res.EditedText != "" {
		n.editedAnswers.Store(ix.ID, res.EditedText)
	}
	return res, true, nil
}

// fileRuleScope is the permission rule content for a file tool's call: its file's directory and below
// ("//abs/dir/**"), or "" for another tool or a path that is not absolute.
func fileRuleScope(name string, input json.RawMessage) string {
	switch name {
	case "Read", "Edit", "Write", "MultiEdit", "NotebookEdit":
	default:
		return ""
	}
	var a struct {
		FilePath     string `json:"file_path"`
		NotebookPath string `json:"notebook_path"`
	}
	_ = json.Unmarshal(input, &a)
	p := a.FilePath
	if p == "" {
		p = a.NotebookPath
	}
	if p == "" || !filepath.IsAbs(p) {
		return ""
	}
	dir := filepath.ToSlash(filepath.Dir(p))
	if !strings.HasPrefix(dir, "/") {
		dir = "/" + dir // a Windows drive path
	}
	return "/" + strings.TrimSuffix(dir, "/") + "/**"
}

// mcpCaller is the session an MCP call of tool name goes to the hub with: the one it names, else, for an agent's
// tools that need to know whose call it is (assistantwire.CallerTools), the session its pane runs. The rest go on as before, with
// none (a connector's card is not hung on the agent).
func (n *Node) mcpCaller(name, session, pane string, assistant bool) string {
	if session == "" && !assistant && slices.Contains(assistantwire.CallerTools, name) {
		return n.paneCaller(pane)
	}
	return session
}

// paneCaller is the agent session running in pane (a hook's PaneRef): the one the host shows there now, else the one
// its hooks bound it to (an agent the host does not recognise); "" when none is known.
func (n *Node) paneCaller(pane string) string {
	if pane == "" {
		return ""
	}
	if id := n.sessionOfPane(pane); id != "" {
		return id
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.panes[pane]
}

func (n *Node) nativeHookInteraction(req sockRequest, in hookInput) proto.Interaction {
	ix := proto.Interaction{
		ID: interactionID(in, req.Attempt), SessionID: in.SessionID, Cwd: in.Cwd, CreatedAt: time.Now().UTC(),
		ExpiresAt: time.Now().Add(nodeclient.HookTimeout).UTC(), ToolName: in.ToolName, ToolUseID: in.ToolUseID, ToolInput: in.ToolInput,
		Resumable: req.Attempt != "",
		AgentID:   in.AgentID, AgentType: in.AgentType, MCPServerName: in.MCPServerName, MCPConfigSource: in.MCPConfigSource,
	}
	if in.MCPServer != nil {
		ix.MCPServerName, ix.MCPConfigSource = in.MCPServer.Name, in.MCPServer.Source
	}
	// A card of a headless conversation is placed in its directory, where it started, not where the model's last
	// `cd` left the hook: a health conversation's card in health/reports or /tmp is still the health space's (#2368).
	n.mu.Lock()
	proc := n.procs[in.SessionID]
	n.mu.Unlock()
	if proc != nil {
		ix.Cwd = identity.CardCwd(proc.cwd, in.Cwd)
	}
	if p := n.transcriptPath(in.SessionID); p != "" {
		if st, err := os.Stat(p); err == nil {
			ix.SessionTitle = n.meta(p, st).title
		}
	}
	if ix.SessionTitle == "" {
		ix.SessionTitle = filepath.Base(ix.Cwd)
	}
	return ix
}

type nativeHookState struct {
	request   sockRequest
	input     hookInput
	output    any
	checkLark func(context.Context) (any, error)
}

type nativeHookKey struct{}

type lifecycleRecoveryOutput struct {
	checkpoint *compactRecoveryHookOutput
	output     any
}

func (n *Node) newLifecycleHooks(home string) *hookengine.Engine {
	providers := append(n.toolGate().Providers(),
		hookengine.Provider{ID: "assistant-view", Event: hookwire.TurnEnd, Evaluate: n.lifecycleView},
		hookengine.Provider{ID: "compact-recovery", Event: hookwire.SessionStart, Evaluate: n.lifecycleRecovery},
	)
	return hookengine.New(hookengine.Dependencies{Home: home, Providers: providers, Logf: n.logf,
		Commands: eval.Process{Path: eval.HookPath(os.Getenv("PATH"))}, HTTP: eval.Webhook{},
		Extensions: nodeHookExtension{n}, Rules: n.hookRules, Emit: n.emitHooks, ManagerJudges: n.managerJudges})
}

// managerJudges: the manager runs the hooks of a call of this Persona tool. A command gate's tool runs here, so its
// hooks do too.
func (n *Node) managerJudges(tool string) bool {
	return n.managerMCPHooks.Load() && n.gateTool(tool) == nil
}

type nodeHookExtension struct{ n *Node }

func (p nodeHookExtension) CallExtension(ctx context.Context, rule hookwire.HandlerConfig, in hookwire.Invocation) ([]byte, error) {
	var out json.RawMessage
	if p.n.peer == nil || !p.n.managerHooks.Load() {
		return nil, rpc.ErrClosed
	}
	err := p.n.peer.Call(ctx, hookwire.MethodCall, hookwire.CallRequest{SessionID: in.Session.SessionID, ExtensionID: rule.ExtensionID, ContributionID: rule.ContributionID, Invocation: in}, &out)
	return out, err
}

func (n *Node) hookRules(ctx context.Context, in hookwire.Invocation) []hookwire.RuleConfig {
	if n.peer == nil || !n.managerHooks.Load() {
		return nil
	}
	var out []hookwire.RuleConfig
	err := rpc.ErrClosed // a lost peer: nobody answers in time
	if !n.peer.Lost() {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		err = n.peer.Call(ctx, hookwire.MethodRules, hookwire.RulesRequest{SessionID: in.Session.SessionID, Event: in.Event}, &out)
	}
	return n.hookAnswers.Keep(in.Event, out, err)
}

func (n *Node) emitHooks(_ context.Context, in hookwire.Invocation, messages []hookwire.Message) {
	if n.peer != nil && n.managerHooks.Load() {
		n.tell(&n.out, hookwire.MethodEmit, hookwire.Emission{SessionID: in.Session.SessionID, Session: in.Session, Messages: messages}, nil)
	}
}

func (n *Node) lifecycleView(ctx context.Context, _ hookwire.Invocation) (hookwire.Decision, error) {
	d := hookwire.Decision{Action: hookwire.Pass}
	if state, ok := ctx.Value(nativeHookKey{}).(*nativeHookState); ok {
		if out, ok := n.assistantViewStop(ctx, state.request, state.input).(map[string]any); ok {
			d.Action, d.Reason = hookwire.ContinueTurn, out["reason"].(string)
		}
	}
	return d, nil
}

func (n *Node) lifecycleRecovery(ctx context.Context, _ hookwire.Invocation) (hookwire.Decision, error) {
	if state, ok := ctx.Value(nativeHookKey{}).(*nativeHookState); ok {
		if recovery := n.compactRecoveryStart(ctx, state.request, state.input); recovery != nil {
			state.output = recovery // the socket commits the checkpoint after its response is written
		}
	}
	return hookwire.Decision{Action: hookwire.Pass}, nil
}

func (n *Node) lifecycleLark(ctx context.Context, in hookwire.Invocation, tool hookwire.ToolPayload) (hookwire.Decision, error) {
	d := hookwire.Decision{Action: hookwire.Pass}
	if n.peer == nil || !n.isAssistantSession(in.Session.SessionID) {
		return d, nil
	}
	if state, ok := ctx.Value(nativeHookKey{}).(*nativeHookState); ok {
		state.input.ToolInput = tool.ToolInput
		state.checkLark = func(ctx context.Context) (any, error) {
			ix := n.nativeHookInteraction(state.request, state.input)
			ctx, stop := n.watchAgent(ctx, state.request)
			defer stop()
			return n.larkGate(ctx, state.input, ix)
		}
	}
	return d, nil
}

func (n *Node) hookSession(session, harness, cwd string) hookwire.SessionContext {
	n.mu.Lock()
	machine := n.machineID
	n.mu.Unlock()
	info := hookwire.SessionContext{MachineID: machine, SessionID: session, Harness: harness, Cwd: cwd}
	if n.state != nil {
		st, _ := n.state.Get(session)
		info.Cwd, info.TodoID = cmp.Or(cwd, st.Cwd), st.TaskID
		switch {
		case n.isAssistantSession(session):
			info.Role = "assistant"
		case st.TaskID != "":
			info.Role = "worker"
		}
	}
	place := physicalDirs.lookup(info.Cwd)
	info.RepoRoot, info.Branch = place.worktree, place.branch
	return info
}

// observeCompaction tells the PreCompact rules that session id is about to be compacted (trigger as
// hookwire.PreCompactPayload says), none for a blocked Agent folder's. The compaction waits for nothing.
func (n *Node) observeCompaction(id, harness, cwd, trigger string) {
	if n.sessionBlocked(id, cwd) {
		return
	}
	n.lifecycleHooks.Notify(hookwire.PreCompact, func() hookwire.SessionContext { return n.hookSession(id, harness, cwd) },
		hookwire.PreCompactPayload{Trigger: trigger})
}

func (n *Node) evaluateLifecycle(ctx context.Context, in hookwire.Invocation, valid func(json.RawMessage) bool) (eval.Result, error) {
	engine := n.lifecycleHooks
	if engine == nil {
		engine = n.newLifecycleHooks("")
	}
	return engine.Run(ctx, in, valid)
}

func (n *Node) hookInput(ctx context.Context, id, kind, cwd, text string) (string, error) {
	if n.lifecycleHooks == nil {
		return text, nil
	}
	if kind == "" {
		kind = n.nativeHarnessID(id)
		cwd = n.sessionCwd(id)
	}
	updated, err := n.lifecycleHooks.Submit(ctx, n.hookSession(id, kind, cwd), text)
	if err != nil {
		return "", refusal("hook_input_denied", err.Error(), map[string]any{"delivered": "none"})
	}
	return updated, nil
}

func (in hookInput) lifecyclePayload() map[string]any {
	return map[string]any{"prompt": in.Prompt, "source": in.Source, "stop_hook_active": in.StopHookActive,
		"last_assistant_message": in.LastAssistantMessage, "message": in.Message}
}

func (n *Node) runNativeLifecycle(ctx context.Context, req sockRequest, in hookInput, event hookwire.Event) (any, bool, error) {
	state := &nativeHookState{request: req, input: in}
	ctx = context.WithValue(ctx, nativeHookKey{}, state)
	run := hookwire.Invocation{InvocationID: interactionID(in, req.Attempt), Event: event, Session: n.hookSession(in.SessionID, "claude", in.Cwd)}
	tool := hookengine.Tool(in.ToolName, in.ToolUseID, in.ToolInput, in.ToolResponse)
	if tool.ToolName != "" {
		run.Payload, _ = json.Marshal(tool)
	} else {
		run.Payload, _ = json.Marshal(in.lifecyclePayload())
	}
	var result eval.Result
	var err error
	if event != hookwire.UserInputSubmit || n.lifecycleHooks == nil || !n.lifecycleHooks.TakeOutbound(in.SessionID, in.Prompt) {
		result, err = n.evaluateLifecycle(ctx, run, func(raw json.RawMessage) bool {
			if event == hookwire.UserInputSubmit {
				return hookengine.ValidPromptTransform(raw)
			}
			return event == hookwire.PreToolCall && hookwire.ValidToolTransform(tool, raw)
		})
	}
	if err != nil {
		return nil, true, err
	}
	if event == hookwire.UserInputSubmit && result.Action != hookwire.Deny && result.TransformPayload != nil &&
		!hookengine.KeepsPrompt(result.TransformPayload, in.Prompt) {
		// Claude Code cannot replace a typed prompt, and sent as typed, what a rewrite redacts would reach the model.
		result.Action = hookwire.Deny
		result.Reason = i18n.T(i18n.From(ctx), "node-hooks.typed_rewrite", i18n.Args{"rule": result.RuleID})
	}
	if result.Action == hookwire.AskOwner || result.Action == hookwire.AskSupervisor {
		ix := n.nativeHookInteraction(req, in)
		ix.ID = run.InvocationID + "-lifecycle"
		if updated := hookengine.UpdatedToolInput(result); updated != nil {
			ix.ToolInput = updated
		}
		askCtx, stopWatch := n.watchAgent(ctx, req)
		defer stopWatch()
		if err := n.approveHook(askCtx, ix, result); err != nil {
			if errors.Is(err, errNodeGone) {
				return nil, true, err
			}
			return hookengine.NativeBlock(in.HookEventName, err.Error()), true, nil
		}
	}
	if result.Action != hookwire.Deny && state.checkLark != nil {
		state.output, err = state.checkLark(ctx)
		if err != nil {
			return nil, true, err
		}
	}
	if result.Stopped != "" { // hooks kept the turn going to the limit: it ends, and says so
		result.EmitMessages = append(result.EmitMessages, hookwire.Message{Kind: "hook_stopped",
			Summary: i18n.T(i18n.From(ctx), "node-hooks.continue_limit", i18n.Args{"limit": hookwire.ContinueLimit, "rule": result.Stopped})})
	}
	out := hookengine.NativeOutput(in.HookEventName, result)
	if event == hookwire.UserInputSubmit && result.Action != hookwire.Deny && !req.Resume && in.AgentID == "" {
		run.Event, run.InvocationID = hookwire.TurnStart, run.InvocationID+"-turn"
		started, _ := n.evaluateLifecycle(ctx, run, nil)
		if started.Action == hookwire.Deny {
			return hookengine.NativeOutput(in.HookEventName, started), true, nil
		}
		out = hookengine.MergeNative(out, hookengine.NativeOutput(in.HookEventName, started))
	}
	if recovery, ok := state.output.(*compactRecoveryHookOutput); ok && out != nil && result.Action != hookwire.Deny {
		return lifecycleRecoveryOutput{recovery, hookengine.MergeNative(map[string]any{"hookSpecificOutput": recovery.HookSpecificOutput}, out)}, false, nil
	}
	if result.Action == hookwire.Deny {
		return out, true, nil
	}
	return hookengine.MergeNative(state.output, out), result.Action == hookwire.ContinueTurn, nil
}

func (n *Node) approveHook(ctx context.Context, ix proto.Interaction, d eval.Result) error {
	reason := cmp.Or(d.Reason, d.RuleID)
	if n.peer != nil {
		ix.Kind, ix.Summary = proto.IxPermission, d.RuleID+": "+reason
		ix.HookRoute, ix.AlwaysKeys, ix.AlwaysLabel = string(d.Action), nil, ""
		res, ok, err := n.ask(ctx, ix)
		if err != nil {
			return err
		}
		if ok && res.Allow != nil && *res.Allow {
			return nil
		}
		reason = cmp.Or(res.Message, reason)
	}
	return errors.New(reason)
}

func (n *Node) authorizeInteractiveTerminal(ctx context.Context, conn net.Conn, req sockRequest) (string, context.Context) {
	id := req.SessionID
	if !runtimeIDRe.MatchString(id) || n.runtimes == nil || n.guestOf(id) != nil {
		return "", nil
	}
	h, _, _ := n.runtimes.belongs(id)
	if h == nil || h.builtin == "" {
		return "", nil
	}
	row, ok := h.row(id)
	if !ok || row.Archived || (row.Status != proto.StatusWorking && row.Status != proto.StatusBlocked) ||
		n.runtimeSessionBlocked(id, row.Cwd) || row.PermissionMode == "plan" {
		return "", nil
	}
	var tty ttyexec.Request
	if err := json.Unmarshal(req.Input, &tty); err != nil || n.guardAgentDirectory(ctx, tty.Cwd) != nil {
		return "", nil
	}
	expected, err := signRuntimeTools(h, id)
	if err != nil {
		return "", nil
	}
	if req.SessionToolTicket != "" && sessiontools.Match(expected, req.SessionToolTicket) {
		return id, ctx
	}
	// App servers may withhold the scoped MCP ticket from their tool shells.
	// Recover it from the verified socket peer's ancestors, bound to this session.
	pid, err := peerPID(conn)
	if req.SessionToolTicket == "" && err == nil {
		for _, ancestor := range lineage(pid, parentPID) {
			env := n.paneEnvOfPID(ancestor)
			if env["PERSONA_SESSION_ID"] == id && sessiontools.Match(expected, env["PERSONA_SESSION_TOOL_TICKET"]) {
				return id, ctx
			}
		}
	}
	return "", nil
}

func (n *Node) interactiveTerminalChanged(id string, active *interactivetty.ActiveTerminal) {
	if active == nil {
		n.interactivePanes.Delete(id)
		n.terminalUnwatch(id)
	} else {
		n.interactivePanes.Store(id, active)
	}
	n.notifySessions()
}

func (n *Node) decorateCompanion(s *proto.Session) {
	var diagnostics *proto.SessionDiagnostics
	if n.eventDiag != nil {
		diagnostics = n.eventDiag.Snapshot(s.SessionID)
	}
	active, interactive := n.interactivePanes.Load(s.SessionID)
	if diagnostics == nil && !interactive {
		return
	}
	facets := proto.SessionFacets{}
	if s.Facets != nil {
		facets = *s.Facets
	}
	facets.Diagnostics = diagnostics
	s.Facets = &facets
	if interactive {
		terminal := active.(*interactivetty.ActiveTerminal)
		facets.InteractiveTerminal = terminal.Facet()
		caps := proto.SessionCapabilities{Read: true}
		if s.Capabilities != nil {
			caps = *s.Capabilities
		}
		caps.Terminal = true
		s.Capabilities = &caps
		s.PaneID, s.Status = terminal.PaneID, terminal.Status()
		if terminal.Prompt != "" {
			s.AttentionReason = i18n.T(i18n.Default, "node-tty.input_required")
		}
	}
}
