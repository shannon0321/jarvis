package node

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantskills"
	"github.com/shannon0321/jarvis/server/internal/filemeta"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/assistantrt"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harnesscaps"
	"github.com/shannon0321/jarvis/server/internal/node/runnergen"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/node/sessiontools"
	"github.com/shannon0321/jarvis/server/internal/node/supervisioninput"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"
	"github.com/shannon0321/jarvis/server/internal/osproc"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The assistant on an agent runtime (AGENTS/integrations/runtimes.md "Assistant"; DSH first): a runtime that declares
// the assistant capability runs the conversation, driven with the runtime protocol's own session calls. What is the
// assistant's stays here, as for Claude and Codex: the conversation's state (launcher, directory), one-off context,
// the permission mode, the shared memory, and the gated skill commands Feishu goes through
// (larkgate.go; their credentials never leave the node). Nothing in this file is any one runtime's.

// assistantOnRuntime is assistantAgent's answer for a launcher a runtime offers as an assistant launcher.
const assistantOnRuntime = "runtime"

// assistantCall are the calls about an assistant conversation on a runtime that the assistant answers (node.handle).
var assistantCall = map[string]bool{"session.send": true, "session.interrupt": true, "session.close": true, "session.modes": true, "assistant.permissions.reset": true}

// gateToolTimeout bounds one run of a gated command as a runtime's tool (ol events waits at most 300 s by its own
// flags).
var gateToolTimeout = 6 * time.Minute

// assistantRuntime is the runtime offering launcher as an assistant launcher (caps.assistant), nil when none does or
// the login shell has a launcher of that name (it runs instead, as for session.start).
func (n *Node) assistantRuntime(launcher string) *runtimeConn {
	if launcher == "" || shellLauncherNames()[launcher] {
		return nil
	}
	if m, ok := n.managedLauncher(launcher); ok && m.AgentType() == "agy" {
		if h := n.runtimes.launcherRuntime("agy"); h != nil && h.assistant() {
			return h
		}
	}
	h := n.runtimeOf(launcher)
	if h == nil || !h.assistant() {
		return nil
	}
	return h
}

// sameRuntime: a and b are runners of one runtime, of two builds perhaps. After an update a conversation stays with the
// older one until it rests, while the launcher's is the newer one already.
func sameRuntime(a, b *runtimeConn) bool { return a != nil && b != nil && (a == b || a.id() == b.id()) }

// runtimeAssistant: id is an assistant conversation a runtime runs.
func (n *Node) runtimeAssistant(id string) bool {
	return runtimeSessionID(id) && n.isAssistantSession(id)
}

func (n *Node) strictRuntimeSession(id string, strict bool) bool {
	if !strict {
		return false
	}
	_, _, known := n.runtimes.belongs(id)
	return known
}

// assistantRuntimeRoute classifies the resolved launcher and the existing conversation.
func (n *Node) assistantRuntimeRoute(id, launcher string, strictRuntime bool) (*runtimeConn, bool) {
	return n.assistantRuntime(launcher), n.runtimeAssistant(id) || strictRuntime
}

// runtimeSessionID: id is shaped like a runtime's conversation. Claude's and Codex's ids are uuids (validID); a
// runtime's are its own (DSH: session-<uuid>).
func runtimeSessionID(id string) bool { return id != "" && !validID(id) && runtimeIDRe.MatchString(id) }

func (n *Node) runtimeAssistantCwd(id, cwd string, st sessions.Record) string {
	if cwd != "" {
		return cwd
	}
	if st.Cwd != "" {
		return st.Cwd
	}
	if id != "" {
		if row, _, ok := n.runtimes.rowOf(id); ok && row.Cwd != "" {
			return row.Cwd
		}
	}
	return identity.AssistantDir(n.home)
}

// assistantSendRuntime is assistantSend on a runtime (h, nil when it is not connected): a new conversation is started
// there (session.start with assistant). The message carries any notices or recovery due on a private turn, the
// permission mode and the memory directory. Its first turn also maps any installed gated commands.
func (n *Node) assistantSendRuntime(ctx context.Context, h *runtimeConn, id, cwd, launcher, text string, images []proto.Image, mode string, public, strict bool, choice assistantrt.CompanionModel, selected []assistantskills.Entry, binding *proto.LaunchBinding, interject bool) (string, error) {
	hasInput := strings.TrimSpace(text) != "" || len(images) != 0
	if id != "" && hasInput && n.runtimes.compacting(id) {
		return "", runtimeCompactingRefusal(ctx)
	}
	st, known := n.state.Get(id)
	cwd = n.runtimeAssistantCwd(id, cwd, st)
	if launcher == "" {
		launcher = st.Launcher
	}
	if binding != nil {
		choice.Model, choice.Effort = binding.Model, binding.Effort
	}
	if choice.Model == "" {
		if m, ok := n.managedLauncher(launcher); ok && m.Model != "" {
			choice.Model = m.Model
		}
	}
	if id != "" {
		// To the runner that has the conversation, as session.send finds it. The launcher's own is the one that starts new
		// ones: while an older build's runner still has the conversation, a message given to the newest started a second
		// server on it, which the node gave no tools, for the conversation was not that runner's.
		own, err := n.runtimeFor(ctx, "session.send", id)
		switch {
		case own != nil && (h == nil || sameRuntime(own, h)):
			h = own
		case h == nil && err != nil:
			return "", undelivered(err)
		}
	}
	if h == nil {
		return "", errRuntimeAway(launcher)
	}
	if n.assistantDirectoryPrepared(cwd) {
		n.assistantRuntimeSkills(cwd)
	}
	memDir := n.memoryForUse(cwd)
	startedNew := id == ""
	if startedNew {
		start := assistantrt.CompanionStart{Cwd: cwd, PermissionMode: mode, Model: choice}
		startParams := start.Arguments()
		if binding != nil {
			startParams["context_binding"] = binding
		}
		if h.id() == agyRuntimeID {
			startParams["launcher"] = launcher
		}
		sessiontools.SetRuntimeRole(startParams, "assistant", h.toolPreparation())
		s, err := n.runtimeStartWith(ctx, h, startParams)
		if err != nil {
			return "", undelivered(err) // the message goes with the next call
		}
		id = s.SessionID
		st.AwaitingFirstMessage = true
	}
	n.noteModes(id, mode, choice.Effort)
	confirmedMode := n.assistantModeOf(id)
	if !known || st.Launcher != launcher || st.Cwd != cwd || st.IsMain != choice.Main || st.MainCompactWindow != choice.MainWindow || hasInput && st.TaskExecution != strict {
		if st.StartedAt.IsZero() {
			st.StartedAt = time.Now().UTC()
		}
		st.Launcher, st.Cwd = launcher, cwd
		st.IsMain, st.MainCompactWindow = choice.Main, choice.MainWindow
		st.ContextBinding = binding
		if hasInput {
			st.TaskExecution = strict
		}
		n.state.Put(id, st)
	}
	n.persistModes(id, mode, choice.Effort)
	if !hasInput {
		awaitList(n.notifySessionsSoon())
		return id, nil
	}
	// A message that is only a slash command goes on its own: with the context block in front, an agent that runs its own
	// commands (Antigravity's /compact) takes the line for plain text, records it as `/compact/compact` and runs nothing.
	// Notices and recovery wait for the next message. The first message keeps any gated CLI mapping.
	command := harness.CommandOnly(text, len(images)) && !st.AwaitingFirstMessage
	turnPrefix, commit := "", func() {}
	if !command {
		if ref := h.agyOf(id); ref.Conversation != "" && !startedNew { // a compaction agy made since the last look (agyCheckpointed)
			if history, err := n.agyReader().Read(ref); err == nil {
				n.agyCheckpointed(id, history)
			}
		}
		if !public {
			supervision := supervisioninput.Is(ctx)
			turnPrefix, commit = n.turnContext(id, n.assistantContext(id, supervision))
		}
		if st.AwaitingFirstMessage {
			if gates := n.runtimeInstructions(cwd); gates != "" {
				turnPrefix = strings.TrimSpace(gates + "\n" + turnPrefix)
			}
		}
	}
	if len(selected) > 0 {
		skillBlock := selectedSkillInstructions(selected)
		if turnPrefix != "" {
			turnPrefix = strings.TrimSpace(turnPrefix + "\n" + skillBlock)
		} else {
			turnPrefix = skillBlock
		}
	}
	if h.builtinAgy && len(images) != 0 {
		paths, err := n.saveImages(images)
		if err != nil {
			return "", undelivered(err)
		}
		text = withAttachedImages(text, paths)
	}
	row, hasRow := h.row(id)
	wait := runtimeSendWait(row)
	h.mu.Lock()
	outcomes := h.hello.Caps.SegmentOutcomes
	priority := h.hello.Caps.PriorityInput && interject && !supervisioninput.Is(ctx) && !runtimeCold(row)
	h.mu.Unlock()
	// The runtime's native echo carries the original client message ID to reconcile delivery.
	input := assistantrt.CompanionInput{
		ID: id, Text: text, Images: images, ClientMsgID: clientMsgIDFrom(ctx),
		Context: turnPrefix, MemoryDir: memDir, Mode: confirmedMode, Model: choice, Priority: priority,
		WaitForIdle: supervisioninput.WaitsForIdle(ctx, harnesscaps.AssistantMidTurn(h.agent())),
	}
	params := input.Arguments()
	if op, ok := segmentOperation(ctx); ok && outcomes {
		// Idle acceptance can precede discovery just as steering can. A
		// turn boundary or a native cancellation settles the exact grant.
		params["dispatch_id"] = op.Dispatch
		markSendQueued(ctx)
	}
	sessiontools.SetRuntimeRole(params, "assistant", h.toolPreparation())
	compactCommand := command && harness.CommandWord(text) == "/compact"
	var beforeSend *proto.Session
	if !h.builtinAgy && h.agent() == "agy" && (!command || compactCommand) && hasRow {
		r := row
		beforeSend = &r
	}
	var sentAt time.Time
	trace, generation := proto.SendTraceID(clientMsgIDFrom(ctx)), proto.SendTraceID(toolTicketGeneration)
	receipt, err := assistantrt.DeliverCompanion(ctx, wait, input, func(ctx context.Context, input assistantrt.CompanionInput) (json.RawMessage, error) {
		sentAt = time.Now()
		n.logger.Printf("send_timing trace=%s generation=%s phase=admitted attempt=1 elapsed_ms=0", trace, generation)
		if !command {
			n.ttft.arm(id, sentAt, "")
		}
		var said json.RawMessage
		send := func() (err error) {
			said, err = runtimePeerCallTimeout(ctx, h, wait, "session.send", params)
			return unanswered(err)
		}
		var err error
		if input.ClientMsgID != "" && h.agyOf(input.ID).Conversation != "" {
			err = n.sendEchoed(input.ID, input.ClientMsgID, input.Text, len(input.Images), n.agyEchoBase(input.ID), send)
		} else {
			err = send()
		}
		return said, err
	})
	if err != nil {
		if !command && !maybeDelivered(err) {
			n.ttft.disarm(id, sentAt)
		}
		return "", err
	}
	if receipt.Accepted {
		n.logger.Printf("send_timing trace=%s generation=%s phase=native_accepted attempt=1 elapsed_ms=%d", trace, generation, time.Since(sentAt).Milliseconds())
	}
	if receipt.Queued {
		if !command {
			n.ttft.disarm(id, sentAt)
		}
		markSendQueued(ctx)
	}
	if !h.builtinAgy && (st.AwaitingFirstMessage || beforeSend != nil) {
		n.noteRuntimeWorking(h, id, beforeSend)
	}
	commit()
	if compactCommand {
		// The runtime summarizes the conversation: the blocks it was told are gone, so the next message tells it everything
		// again, as after Persona's own compaction.
		n.contextCompacted(id)
	}
	n.publishSessionsSoon()
	return id, nil
}

type clientMsgIDKey struct{}

// withClientMsgID: the message ctx's assistant send delivers came with client_msg_id id (the app's, a channel's…; ""
// none). A runtime gets it with the message (assistantSendRuntime); Claude's and Codex's lines get it from echo.go.
func withClientMsgID(ctx context.Context, id string) context.Context {
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, clientMsgIDKey{}, id)
}

func clientMsgIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(clientMsgIDKey{}).(string)
	return id
}

// assistantModeOf is the permission mode the conversation was last set to (session.modes, or a message's), "" none.
func (n *Node) assistantModeOf(id string) string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.modes[id].Mode
}

// assistantInterruptRuntime stops the turn of an assistant conversation a runtime runs; nothing when it is away.
func (n *Node) assistantInterruptRuntime(ctx context.Context, id string) error {
	h, label, _ := n.runtimes.belongs(id)
	if h == nil {
		return errRuntimeAway(label)
	}
	cctx, cancel := context.WithTimeout(ctx, runtimeCallTimeout)
	defer cancel()
	return h.Call(cctx, "session.interrupt", map[string]any{"session_id": id}, nil)
}

// runtimeStartWith starts a session on h with params (cwd and the rest) and lists it right away (runtimeStart).
func (n *Node) runtimeStartWith(ctx context.Context, h *runtimeConn, params map[string]any) (*proto.Session, error) {
	cctx, cancel := context.WithTimeout(ctx, runtimeStartTimeout)
	defer cancel()
	var res struct {
		Session json.RawMessage `json:"session"`
	}
	method := sessiontools.RuntimeLaunchMethod(params)
	if method == "session.start" && h.drainState() != runnergen.Serving {
		return nil, refusal("draining", i18n.T(i18n.From(ctx), "rpc-errors.draining"), nil)
	}
	if err := h.Call(cctx, method, params, &res); err != nil {
		return nil, err
	}
	var row proto.Session
	var fields struct {
		Transcript string `json:"transcript"`
		runtimeAgyFields
	}
	if len(res.Session) > 0 {
		if err := json.Unmarshal(res.Session, &row); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(res.Session, &fields)
	}
	if id, _ := params["resume_session_id"].(string); id != "" && id != row.SessionID {
		return nil, errors.New("the runtime returned a different conversation on resume")
	}
	return n.listStarted(h, row, fields.Transcript, fields.runtimeAgyFields)
}

// runtimeInstructions maps installed gated CLI commands to the tools that own them.
func (n *Node) runtimeInstructions(cwd string) string {
	var gates []prompts.RuntimeGate
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, g := range n.assistantLark(ctx).Gates {
		if g.Tool != nil && n.gateScript(cwd, &g) != "" {
			gates = append(gates, prompts.RuntimeGate{Command: g.Command, Tool: g.Tool.Name})
		}
	}
	return prompts.RenderRuntimeInstructions(gates)
}

// assistantRuntimeSkills puts the assistant's skills where agent runtimes look for a project's (<cwd>/.agents/skills),
// beside Claude's (.claude/skills, assistantLarkEnv).
func (n *Node) assistantRuntimeSkills(cwd string) {
	n.syncRuntimeSkillDir(cwd, filepath.Join(cwd, ".agents", "skills"))
}

// gateScript is a command gate's script in the assistant's directory, "" when its skill is not there.
func (n *Node) gateScript(cwd string, g *proto.CommandGate) string {
	if g == nil || g.Script == "" {
		return ""
	}
	for _, dir := range []string{filepath.Join(cwd, ".agents", "skills"), filepath.Join(cwd, ".claude", "skills")} {
		p := filepath.Join(dir, filepath.FromSlash(g.Script))
		if strings.HasPrefix(filepath.Clean(p), filepath.Clean(dir)+string(os.PathSeparator)) && fileExists(p) {
			return p
		}
	}
	return ""
}

// gateTool is the command gate offering the runtime tool name, nil when none does.
func (n *Node) gateTool(name string) *proto.CommandGate {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, g := range n.assistantLark(ctx).Gates {
		if g.Tool != nil && g.Tool.Name == name {
			return &g
		}
	}
	return nil
}

// gateTools are the runtime tools of the command gates whose skill is on this machine (the user's skills, or already
// in the assistant's directory).
func (n *Node) gateTools() []proto.Tool {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var out []proto.Tool
	for _, g := range n.assistantLark(ctx).Gates {
		if g.Tool == nil || g.Tool.Name == "" {
			continue
		}
		if !fileExists(filepath.Join(assistantskills.UserDir(), filepath.FromSlash(g.Script))) && n.gateScript(identity.AssistantDir(n.home), &g) == "" {
			continue
		}
		out = append(out, proto.Tool{Name: g.Tool.Name, Description: g.Tool.Description, InputSchema: gateToolSchema(g),
			Shell: []string{g.Command, g.Script}})
	}
	return out
}

func gateToolSchema(g proto.CommandGate) json.RawMessage {
	raw, _ := json.Marshal(map[string]any{"type": "object", "required": []string{"args"}, "properties": map[string]any{
		"args": map[string]any{"type": "array", "items": map[string]any{"type": "string"},
			"description": "The words after " + g.Command + ": METHOD PATH [JSON body] and its flags, one per item"}}})
	return raw
}

// assistantGateTool runs a gated command for an assistant conversation on a runtime: the gate decides first, as for a
// Bash call of Claude's (larkCheck: reads go, writes are confirmed on the phone, the configured rules deny), then the
// skill's script runs here with the gate's credentials in its environment only.
func (n *Node) assistantGateTool(ctx context.Context, g *proto.CommandGate, session string, raw json.RawMessage) proto.ToolResult {
	var a struct {
		Args []string `json:"args"`
	}
	if json.Unmarshal(raw, &a) != nil || len(a.Args) == 0 {
		return proto.TextResult(`args: the words after `+g.Command+`, e.g. ["GET", "/me"]`, true)
	}
	st, _ := n.state.Get(session)
	cwd := st.Cwd
	if cwd == "" {
		cwd = identity.AssistantDir(n.home)
	}
	env, release := n.assistantLarkEnv(cwd, session) // also syncs the skills into .claude/skills
	defer release()                                  // this run's address at the gate proxy
	script := n.gateScript(cwd, g)
	if script == "" {
		return proto.TextResult("This computer has no skill that provides "+g.Command+" ("+g.Script+")", true)
	}
	words := make([]string, len(a.Args))
	for i, w := range a.Args {
		words[i] = shellQuote(w)
	}
	command := g.Command + " " + strings.Join(words, " ")
	ix := proto.Interaction{SessionID: session, Cwd: cwd, CreatedAt: time.Now().UTC(), ExpiresAt: time.Now().Add(nodeclient.HookTimeout).UTC(),
		ToolName: g.Tool.Name, ToolInput: raw, SessionTitle: filepath.Base(cwd)}
	if s, _, ok := n.runtimes.rowOf(session); ok && s.Title != "" {
		ix.SessionTitle = s.Title
	}
	decision, reason, err := n.larkCheck(ctx, session, cwd, command, ix)
	if err != nil {
		return proto.TextResult("Not run: "+err.Error(), true)
	}
	if decision == "deny" {
		return proto.TextResult("Not run: "+reason, true)
	}
	rctx, cancel := context.WithTimeout(ctx, gateToolTimeout)
	defer cancel()
	return runGateScript(rctx, g.Command, script, a.Args, cwd, env)
}

// gateOutputCap is how much of a gated command's output goes back to the assistant; gateOutputNotice follows it when
// there was more.
const gateOutputCap = 64 * 1024

const gateOutputNotice = "\n… (output too long, the rest is not included; write it to a file with -o and read that)"

// runGateScript runs a gated command's skill script with bash in cwd and returns its combined output as the tool's
// result: an error result when it exits non-zero (with its output) or cannot run. The script runs in a process group of
// its own (killGroupOnCancel): at ctx's end the whole group is killed, and a child that still holds the output pipe
// (sleep 300 &) no longer keeps the call waiting past WaitDelay. On Unix the group is also stopped once the script has
// exited, so what it left running does not outlive the call. Only the first gateOutputCap bytes are kept in memory.
func runGateScript(ctx context.Context, name, script string, args []string, cwd string, env []string) proto.ToolResult {
	cmd := exec.CommandContext(ctx, "bash", append([]string{script}, args...)...)
	cmd.Dir = cwd
	cmd.Env = append(os.Environ(), env...)
	killGroupOnCancel(cmd)
	out := &cappedBuffer{max: gateOutputCap}
	cmd.Stdout, cmd.Stderr = out, out // the same comparable writer: exec calls it from one goroutine at a time
	if err := cmd.Start(); err != nil {
		return proto.TextResult(name+": "+err.Error(), true)
	}
	err := cmd.Wait()
	if runtime.GOOS != "windows" {
		// The group outlives its leader while a member is left; already empty is ESRCH. Not on Windows: there the
		// stop is taskkill /T by the leader's pid, which is gone (and may be reused) once it has exited.
		_ = osproc.StopGroup(cmd.Process.Pid, true)
	}
	if errors.Is(err, exec.ErrWaitDelay) { // the script exited 0; a child it left held the pipe until WaitDelay
		err = nil
	}
	text := string(out.buf)
	if out.dropped > 0 {
		text += gateOutputNotice
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return proto.TextResult(name+": "+err.Error(), true)
	}
	return proto.TextResult(text, err != nil)
}

// cappedBuffer keeps the first max bytes written to it and counts the rest without holding them.
type cappedBuffer struct {
	buf     []byte
	max     int
	dropped int64
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	keep := min(len(p), b.max-len(b.buf))
	b.buf = append(b.buf, p[:keep]...)
	b.dropped += int64(len(p) - keep)
	return len(p), nil
}

func fileExists(p string) bool { return filemeta.Exists(p) }
