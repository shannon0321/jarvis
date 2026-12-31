package node

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/runtime"
	"github.com/shannon0321/jarvis/server/internal/node/sessionplace"
	"github.com/shannon0321/jarvis/server/internal/node/sessiontools"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func (n *Node) taskDriverCapabilities(raw json.RawMessage) (assistantwire.DriverCapabilities, error) {
	var target assistantwire.DriverTarget
	if err := json.Unmarshal(raw, &target); err != nil {
		return assistantwire.DriverCapabilities{}, err
	}
	if kind := n.structuredLauncher(target.Launcher, target.AgentType); kind != "" {
		driver, _ := n.structuredRuntime(kind, target.Launcher)
		if driver == nil {
			return assistantwire.DriverCapabilities{}, errRuntimeAway(kind)
		}
		return sessiontools.CheckManagedRole(driver.toolPreparation(), target.ManagedRole)
	}
	if driver, _ := n.startRuntime(target.Launcher); driver != nil {
		return sessiontools.CheckManagedRole(driver.toolPreparation(), target.ManagedRole)
	}
	return sessiontools.CheckManagedRole(sessiontools.TerminalCapabilities(n.agentKindOf(target.Launcher, target.AgentType)), target.ManagedRole)
}

// runtimeOf resolves a runtime's launcher after shell and managed launchers have claimed their names.
func (n *Node) runtimeOf(name string) *runtimeConn {
	if shellLauncherNames()[name] {
		return nil
	}
	if _, managed := n.managedLauncher(name); managed {
		return nil
	}
	return n.runtimes.launcherRuntime(name)
}

func (n *Node) startRuntime(name string) (h *runtimeConn, model string) {
	if id := n.structuredLauncher(name, ""); id != "" {
		return n.structuredRuntime(id, name)
	}
	if n.agentKindOf(name, "") == agyAgent {
		if l, ok := n.managedLauncher(name); ok {
			model = l.Model
		}
		return n.runtimes.launcherRuntime(agyAgent), model
	}
	if h = n.runtimeOf(name); h != nil {
		return h, ""
	}
	return nil, ""
}

// runtimeStart returns false when the launch is not owned by a runtime.
func (n *Node) runtimeStart(ctx context.Context, p runtimeStartParams) (*proto.Session, error, bool) {
	var h *runtimeConn
	var model string
	if id := n.structuredLauncher(p.Launcher, p.AgentType); id != "" {
		p.Launcher = cmp.Or(p.Launcher, id)
		h, model = n.structuredRuntime(id, p.Launcher)
		if h == nil {
			return nil, errRuntimeAway(id), true
		}
		var err error
		p.Cwd, p.Launcher, err = n.checkStartWith(ctx, p.Cwd, p.Launcher, "", p.PermissionMode, p.Effort, id, p.CreateDir && p.Resume == "", p.Resume != "")
		if err != nil {
			return nil, err, true
		}
	} else {
		h, model = n.startRuntime(p.Launcher)
	}
	if h == nil && n.agentKindOf(p.Launcher, p.AgentType) == agyAgent {
		return nil, errRuntimeAway("Antigravity"), true
	}
	if h == nil {
		if p.PermissionMode == harnesspolicy.ModeReadOnly {
			return nil, readonlyStartUnsupported(), true
		}
		if p.ContextBinding != nil {
			return nil, contextpolicy.Refuse(contextpolicy.Unsupported), true
		}
		return nil, nil, false
	}
	if p.ContextBinding != nil && h.builtin == "" {
		return nil, contextpolicy.Refuse(contextpolicy.Unsupported), true
	}
	if proto.FasterSpeed(p.Speed) && harness.BuiltinStartRoute(h.builtin) != harness.StartCodex {
		return nil, unsupportedStartSpeed(p.Launcher, p.Speed), true
	}
	if p.CreateDir && p.Resume == "" {
		resolved, err := n.resolveStartDir(ctx, p.Cwd, true, false)
		if err != nil {
			return nil, err, true
		}
		p.Cwd = resolved
	}
	if p.Model == "" {
		p.Model = model
	}
	if p.Async && h.builtin != "" {
		s, err := n.startRuntimeAsync(h, p)
		return s, err, true
	}
	if h.id() == agyRuntimeID && p.SessionID == "" {
		p.SessionID = "agy-" + identity.NewUUID()
	}
	s, err := n.runtimeStartOn(ctx, h, p)
	// A drain can overtake a selected start. Only this pre-admission refusal
	// allows one retry, with the same identity and the successor's tool binding.
	if rpcCode(err) == "draining" && h.isRunner() {
		next, _ := n.structuredRuntime(h.builtin, p.Launcher)
		if next != nil && next != h && next.isRunner() {
			s, err = n.runtimeStartOn(ctx, next, p)
		}
	}
	return s, err, true
}

// runtimeStartOn sends the selected settings and initial input to the runtime.
func (n *Node) runtimeStartOn(ctx context.Context, h *runtimeConn, p runtimeStartParams) (*proto.Session, error) {
	if h.builtin != "" {
		if err := n.guardAgentDirectory(ctx, p.Cwd); err != nil {
			return nil, err
		}
		if err := n.ensureManaged(ctx, p.Launcher); err != nil {
			return nil, err
		}
		if err := n.prepareClaudeLauncher(ctx, h, p.Launcher); err != nil {
			return nil, err
		}
	}
	if err := h.checkReadOnlyStart(p.PermissionMode); err != nil {
		return nil, err
	}
	params, err := sessiontools.ManagedStartPayload(p.Cwd, p.Prompt, p.FirstInputDeferred, p.SessionID, p.ManagedRole, h.toolPreparation(), &h.catalogEpoch)
	if err != nil {
		return nil, err
	}
	for k, v := range map[string]string{"launcher": p.Launcher, "model": p.Model, "permission_mode": p.PermissionMode,
		"effort": p.Effort, "workspace_id": p.WorkspaceID, "session_id": p.SessionID, "client_msg_id": p.ClientMsgID} {
		if v != "" {
			params[k] = v
		}
	}
	if p.ContextBinding != nil {
		params["context_binding"] = p.ContextBinding
	}
	if harness.BuiltinStartRoute(h.builtin) == harness.StartCodex && p.Speed != "" {
		params["speed"] = p.Speed
	}
	if h.builtin == "claude" && p.TaskWorker {
		params["task_worker"] = true
	}
	if len(p.Images) > 0 {
		params["images"] = p.Images
	}
	sentAt := time.Now()
	if p.SessionID != "" && p.Prompt != "" {
		n.ttft.arm(p.SessionID, sentAt, "")
	}
	started, err := n.runtimeStartWith(ctx, h, params)
	if err != nil {
		if p.SessionID != "" && p.Prompt != "" && !maybeDelivered(err) {
			n.ttft.disarm(p.SessionID, sentAt)
		}
		return nil, err
	}
	if p.Prompt != "" && started.SessionID != "" && p.SessionID == "" {
		n.ttft.armIfUnarmed(started.SessionID, sentAt, "")
	}
	return started, nil
}

// listStarted publishes the session and transcript before the next runtime snapshot. A runtime that starts a session
// elsewhere reports it offline so the registry can retain its running owner.
func (n *Node) listStarted(h *runtimeConn, started proto.Session, transcript string, fields runtimeAgyFields) (*proto.Session, error) {
	list := normalizeRuntimeSessions(h, []proto.Session{started})
	if len(list) == 0 {
		return nil, fmt.Errorf("%s started a session without a valid id", h.label())
	}
	s := list[0]
	known := !h.isDaemon() && namesTranscript(s.SessionID, transcript) && n.transcriptPath(transcript) != ""
	ref := fields.ref(h, n.home)
	b := n.runtimes
	b.mu.Lock()
	h.mu.Lock()
	h.setSessionsLocked(harness.UpsertSession(h.sessions, s))
	if known {
		if h.transcripts == nil {
			h.transcripts = map[string]string{}
		}
		h.transcripts[s.SessionID] = transcript
	}
	if ref.Conversation != "" {
		h.setAgyRefLocked(s.SessionID, ref)
	}
	h.mu.Unlock()
	b.recomputeOwners()
	if startedHere(s) { // not while it is only starting: a takeover that fails leaves the session this machine's (#8130)
		b.remember(h, s.SessionID, time.Now())
	}
	b.noteStarted(h, s.SessionID, time.Now())
	var tell *runtimeConn // runs it already, and is to hear that the hub started it (runtime.driven)
	if o := b.owner[s.SessionID]; o != nil && o != h {
		o.mu.Lock()
		for _, r := range o.sessions {
			if r.SessionID == s.SessionID {
				s = r // the running one's row: its status, title, agent
				if r.Status != proto.StatusOffline && !o.drivenTold[r.SessionID] {
					if o.drivenTold == nil {
						o.drivenTold = map[string]bool{}
					}
					o.drivenTold[r.SessionID] = true
					tell = o
				}
			}
		}
		o.mu.Unlock()
	}
	b.mu.Unlock()
	if tell != nil && tell.peer != nil {
		_ = tell.peer.Notify("runtime.driven", map[string]any{"session_id": s.SessionID})
	}
	listed := n.sessionList(context.Background(), false)
	n.publish(listed)
	if !sessionplace.Listed(&s, listed) { // the answer is the row the hub lists, in its folder's space, not the runtime's own
		n.mergeRuntimeAgy(&s, n.runtimes.agyOf(s.SessionID))
	}
	return &s, nil
}

func (n *Node) noteRuntimeWorking(h *runtimeConn, id string, before *proto.Session) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sessions = runtime.MarkInputAccepted(h.sessions, id, before, time.Now().UTC())
}

// runtimeResume addresses companion-owned sessions and stopped native conversations on disk.
// The caller holds the conversation's recovery lock.
func (n *Node) runtimeResume(ctx context.Context, p runtimeStartParams) (*proto.Session, error, bool) {
	if p.Resume == "" {
		return nil, nil, false
	}
	h, _, known := n.runtimes.belongs(p.Resume)
	row, _, _ := n.runtimes.rowOf(p.Resume)
	if !known {
		if n.runtimeHost == nil || !n.runtimeHost.autoCompanions || n.isAssistantSession(p.Resume) || !validID(p.Resume) {
			return nil, nil, false
		}
		st, _ := n.state.Get(p.Resume)
		launcher, kind := cmp.Or(p.Launcher, st.Launcher), ""
		switch {
		case n.codexPath(p.Resume) != "":
			kind = "codex"
		case n.claudeTranscript(p.Resume, true) != "":
			kind = "claude"
		default:
			return nil, nil, false
		}
		launcher = cmp.Or(launcher, kind)
		if n.agentKindOf(launcher, "") != kind {
			return nil, refusal(proto.CodeSwitchOtherAgent, "The launcher runs a different agent.", nil), true
		}
		if _, live := n.agent(p.Resume); live ||
			kind == "codex" && n.codices != nil && n.codexHeldNow(n.codexPath(p.Resume)) {
			return nil, refusal("agent_busy", "The conversation already has an active writer.", nil), true
		}
		if err := n.openElsewhereRefusal(p.Resume); err != nil {
			return nil, err, true
		}
		meta := n.metaOf(p.Resume)
		p.Cwd, p.Launcher = cmp.Or(p.Cwd, st.Cwd, meta.cwd), launcher
		p.PermissionMode = cmp.Or(p.PermissionMode, st.AppMode)
		h, _ = n.structuredRuntime(kind, launcher)
	}
	if h == nil || !h.toolPreparation().ResumeExisting {
		return nil, refusal("runtime_session", "The session's runtime cannot resume its existing conversation.", nil), true
	}
	if row.PermissionMode == harnesspolicy.ModeReadOnly {
		if p.PermissionMode != "" && p.PermissionMode != row.PermissionMode {
			return nil, readonlyStartUnsupported(), true
		}
		p.PermissionMode = row.PermissionMode
	}
	if err := h.checkReadOnlyStart(p.PermissionMode); err != nil {
		return nil, err, true
	}
	p.Cwd = cmp.Or(row.Cwd, p.Cwd)
	binding := cmp.Or(p.ContextBinding, contextpolicy.Binding(row))
	if binding != nil && h.builtin == "" {
		return nil, contextpolicy.Refuse(contextpolicy.Unsupported), true
	}
	if p.ContextBinding != nil && !contextpolicy.Equal(p.ContextBinding, contextpolicy.Binding(row)) &&
		(row.Status != proto.StatusOffline || len(row.Queued) > 0 || row.PendingInteractions > 0) {
		return nil, contextpolicy.Refuse(contextpolicy.RequiresRebind), true
	}
	if h.builtin != "" {
		p.Launcher = cmp.Or(p.Launcher, row.Launcher, h.builtin)
		if n.structuredLauncher(p.Launcher, "") != h.builtin {
			return nil, refusal(proto.CodeSwitchOtherAgent, "The launcher runs a different agent.", nil), true
		}
		var err error
		p.Cwd, p.Launcher, err = n.checkStartWith(ctx, p.Cwd, p.Launcher, "", p.PermissionMode, p.Effort, h.builtin, false, true)
		if err != nil {
			return nil, err, true
		}
		if err := n.guardAgentDirectory(ctx, p.Cwd); err != nil {
			return nil, err, true
		}
		if err := n.ensureManaged(ctx, p.Launcher); err != nil {
			return nil, err, true
		}
		if err := n.prepareClaudeLauncher(ctx, h, p.Launcher); err != nil {
			return nil, err, true
		}
	}
	params := sessiontools.RuntimeResumePayload(p.Resume, p.Cwd, p.Prompt, p.Model, p.Effort, p.ClientMsgID, p.Images)
	if p.Model == "" {
		delete(params, "model")
	}
	if binding != nil {
		params["context_binding"] = binding
	}
	if h.builtin != "" {
		params["launcher"] = p.Launcher
		if p.PermissionMode != "" {
			params["permission_mode"] = p.PermissionMode
		}
	}
	sessiontools.SetRuntimeRole(params, "", h.toolPreparation())
	s, err := n.runtimeStartWith(ctx, h, params)
	if err == nil {
		n.recordRunning(p.Resume) // it runs again: the stop it had no longer stands
	}
	return s, err, true
}

func (n *Node) prepareClaudeLauncher(ctx context.Context, runtime *runtimeConn, name string) error {
	if runtime.builtin != "claude" {
		return nil
	}
	if _, managed := n.managedLauncher(name); managed {
		return nil
	}
	// The catalogue records the executables, scripts and functions the
	// owner's login shell resolves, including its default Claude command.
	if _, err := n.launchers(ctx); err != nil {
		return err
	}
	if !n.knownLauncher(ctx, name) {
		return refusal(proto.CodeSwitchLauncherMissing, "the configured launcher is unavailable", nil)
	}
	return nil
}

// structuredLauncher resolves installed launchers before shell routing.
func (n *Node) structuredLauncher(name, declared string) string {
	if n.runtimeHost == nil || !n.runtimeHost.autoCompanions {
		return ""
	}
	if name == "" {
		name = cmp.Or(declared, "claude")
	}
	if l, ok := n.managedLauncher(name); ok && builtinStructuredKind(l.AgentType()) {
		return l.AgentType()
	}
	switch name {
	case "claude", "codex", "agy":
		return name
	}
	launcherCache.Lock()
	defer launcherCache.Unlock()
	for _, l := range launcherCache.list {
		if l.Name == name && builtinStructuredKind(cmp.Or(l.Agent, "claude")) {
			return cmp.Or(l.Agent, "claude")
		}
	}
	if builtinStructuredKind(declared) {
		return declared
	}
	return ""
}

// launcherPersonaMCP: a session the launcher starts has Persona's MCP tools natively, mounted with that session's
// ticket by a structured companion (runtime_companions.go).
func (n *Node) launcherPersonaMCP(l proto.Launcher) bool {
	return n.structuredLauncher(l.Name, l.Agent) != ""
}

func (n *Node) structuredRuntime(id, launcher string) (*runtimeConn, string) {
	n.runtimes.mu.Lock()
	h := n.runtimes.byRuntime(id)
	n.runtimes.mu.Unlock()
	if h == nil || h.builtin != id {
		return nil, ""
	}
	l, _ := n.managedLauncher(launcher)
	return h, l.Model
}
