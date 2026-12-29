package assistant

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/agentnaming"
	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
	"github.com/shannon0321/jarvis/server/internal/assistant/conditions"
	"github.com/shannon0321/jarvis/server/internal/assistant/knowledge"
	"github.com/shannon0321/jarvis/server/internal/assistant/references"
	"github.com/shannon0321/jarvis/server/internal/assistant/sessioncap"
	"github.com/shannon0321/jarvis/server/internal/assistant/toolreg"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func (s *Service) newAgentsDomain() *agents.Domain {
	return agents.New(agents.Dependencies{
		Store: storeOf[agents.Store](s),
		Nodes: agentNodes{s}, Machines: agentMachines{s}, Visibility: agentVisibility{s},
		Outbound: agentOutbound{s}, Launches: agentLaunches{s}, Admission: agentAdmission{s}, Hooks: agentHooks{s},
		RunContext: s.runCtx, NewSessionID: newStartSessionID, NewID: func() string { return randomHex(16) },
		LaunchConfirmed: func(ctx context.Context, machine string, row proto.Session) {
			s.nameStartedPeer(ctx, machine, row.SessionID)
			if s.autoLinkTodos(machine, []proto.Session{row}) {
				s.linksChanged(ctx)
				s.todosChanged(ctx)
			}
		},
		WatchOpening: func(ctx context.Context, id string, caller, peer agents.Ref) error {
			return s.conditions.WatchOpening(ctx, id,
				conditions.Ref{Machine: s.canonical(caller.Machine), Session: caller.Session},
				conditions.Ref{Machine: s.canonical(peer.Machine), Session: peer.Session})
		},
		PeerReplied: func(ctx context.Context, peer, target agents.Ref) {
			if s.conditions == nil {
				return
			}
			_ = s.conditions.CancelOpeningFor(ctx,
				conditions.Ref{Machine: s.canonical(target.Machine), Session: target.Session},
				conditions.Ref{Machine: s.canonical(peer.Machine), Session: peer.Session})
		},
		StartTimeout: func() time.Duration { return agentStartTimeout }, Logf: s.logf, Peers: s.peerA2A, Standing: agentStanding{s},
		Roles: agentRoles{s},
	})
}

// agentRoles gives a2a_create's new Agents the owner's derived roles, never more than their starter holds.
type agentRoles struct{ s *Service }

func (a agentRoles) Spawn(ctx context.Context, caller agents.Ref, machine, role string) (string, error) {
	return a.s.spawnRole(ctx, caller.Machine, caller.Session, machine, role)
}

// spawnRole is the derived role the Agent that the session of machine starts on target is born with, "" for none. It is
// refused when the tool policy defines no such role for a new Agent, or when the Agent would hold what its starter does
// not (sessioncap.CanSpawnRole). A plain start of a plain session is as it always was.
func (s *Service) spawnRole(ctx context.Context, machine, session, target, role string) (string, error) {
	machine = s.canonical(machine)
	mine, err := s.roles.Of(ctx, machine, session)
	if err != nil || role == "" && mine == "" {
		return "", err
	}
	policy, _, err := s.ownerPolicy(ctx)
	if err != nil {
		return "", err
	}
	kind := sessioncap.KindWorker
	var derived *sessioncap.KindPolicy
	if role != "" {
		if derived = policy.Derived(role); derived == nil {
			return "", fmt.Errorf("tool_policy has no role %q for a new Agent (persona_settings describe tool_policy)", role)
		}
		if kind = derived.Extends; kind != sessioncap.KindWorker && kind != sessioncap.KindGuest {
			return "", fmt.Errorf("role %q extends %s: a new Agent takes a role that extends worker or guest", role, kind)
		}
	}
	if !s.isWorkMachine(machine) && s.fromMainConversation(ctx, ToolCall{MachineID: machine, SessionID: session}) {
		return role, nil
	}
	meta, err := s.toolSession(ctx, machine, session, s.assistantDiscovery(ctx, machine, session), false)
	if err != nil {
		return "", err
	}
	mineRole := sessioncap.Role(meta.Call.Role)
	child := sessioncap.Builtin(kind.Role(), nil).Under(policy.For(kind))
	if derived != nil {
		child = sessioncap.Builtin(kind.Role(), nil).Under(derived)
	}
	held, err := s.effectiveTools(ctx, meta.Session, meta.Call.Assistant)
	if err != nil {
		return "", err
	}
	given, err := s.effectiveTools(ctx, toolreg.Session{Policy: child, MachineID: s.canonical(target),
		RemoteSources: child.Owner().RemoteSources(), WorkNode: s.isWorkMachine(target), Knowledge: s.knowledge.Mounted()}, kind == sessioncap.KindGuest)
	if err != nil {
		return "", err
	}
	if err := sessioncap.CanSpawnRole(held, given, s.conversationKind(ctx, machine, session, mineRole), kind); err != nil {
		return "", err
	}
	return role, nil
}

// effectiveTools are the tools policy lists for a session on a computer for work or not, each with whether a call of
// it waits for the owner; assistant: its extension tools are the assistant conversations' too.
func (s *Service) effectiveTools(ctx context.Context, session toolreg.Session, assistant bool) (sessioncap.Effective, error) {
	policy := session.Policy.(sessioncap.Policy)
	var shared, own []proto.Tool
	if !session.WorkNode {
		shared, own = s.extensionCatalog(ctx, assistant)
	}
	brokered, err := s.mcpSources.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	// Only listed, never called: no handlers are bound.
	registry := newToolRegistry(shared, own, nil, nil, s.mcpSourceProvider(brokered, policy))
	out := sessioncap.Effective{}
	for source, machine := range session.RemoteSources {
		// Check the explicit grant even when the source currently declares no tools.
		selector := "source:" + source
		for _, effect := range []string{"tag:read", "tag:write"} {
			tags := []string{"mcp", "tag:mcp", selector, effect}
			if _, _, allowed := policy.Select("", tags, session.WorkNode); allowed {
				out[selector+"@"+machine+":"+effect] = policy.Asks("", tags)
			}
		}
	}
	for _, t := range registry.Catalog(session, nil) {
		entry, _ := registry.Resolve(session, t.Name)
		target, _ := session.Target(entry.ToolManifest)
		name := t.Name
		if target != "" {
			name += "@" + target
		}
		out[name] = policy.Asks(t.Name, entry.Labels())
	}
	return out, nil
}

// agentStanding hands a new peer Agent the owner's rules; a work computer's gets none.
type agentStanding struct{ s *Service }

func (a agentStanding) Brief(ctx context.Context, machine, cwd, repo, title, prompt string) (string, func(agents.Ref)) {
	if a.s.isWorkMachine(machine) {
		return "", nil
	}
	var named []string
	if repo != "" {
		named = []string{repo}
	}
	rules, told := a.s.knowledge.Brief(ctx, knowledge.Place{Named: named, Origin: a.s.folderOrigin(machine, cwd), Title: title, Texts: []string{title, prompt}})
	if told == nil {
		return rules, nil
	}
	return rules, func(ref agents.Ref) { told(a.s.sessionKey(ref.Machine, ref.Session)) }
}

type agentNodes struct{ s *Service }

func (a agentNodes) Call(ctx context.Context, machine, method string, params, result any) error {
	return a.s.call(ctx, machine, method, params, result)
}
func (a agentNodes) Resume(ctx context.Context, machine string, params map[string]any, result any) error {
	return a.s.sessionDriver(machine).Resume(ctx, params, result)
}
func (a agentNodes) Session(ctx context.Context, machine, session string) (proto.Session, bool, error) {
	return a.s.sessionNow(ctx, machine, session)
}
func (a agentNodes) Sessions(ctx context.Context, machine string) []proto.Session {
	list, _ := a.s.sessions(ctx, machine)
	return list
}
func (a agentNodes) Listed(ref agents.Ref) (proto.Session, bool) {
	row, ok := a.s.nodeSession(ref.Machine, ref.Session)
	if ok { // another Agent reads the name the owner reads, and nobody is called by the beginning of a prompt
		a.s.nameAgentRow(a.s.lang(context.Background()), ref.Machine, &row)
		row.Title = agentnaming.Name(row.Title)
	}
	return row, ok
}
func (a agentNodes) Unlisted(machine string) bool {
	c := a.s.computerState(machine)
	return c.state == "" && !c.listed
}
func (a agentNodes) LegacyCodexSessions(machine, thread string) []string {
	if a.s.devs == nil {
		return nil
	}
	summary, ok := a.s.devs.Summary(machine)
	if !ok {
		return nil
	}
	if summary.Kind != "local" || summary.DataDir == "" || !identity.IsUUID(thread) {
		return nil
	}
	root := identity.HomeDir()
	local, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil
	}
	remote, err := filepath.EvalSymlinks(summary.DataDir)
	if err != nil || remote != local {
		return nil
	}
	file, err := os.OpenInRoot(local, filepath.Join("companions", "codex.json"))
	if err != nil {
		return nil
	}
	defer file.Close()
	return devicewire.LegacyCodexSessions(file, thread)
}
func (a agentNodes) ExecutionMachine(ctx context.Context, ref agents.Ref) string {
	return a.s.logicalExecutionMachine(ctx, ref.Machine, ref.Session)
}
func (a agentNodes) Executable(ctx context.Context, machine string) string {
	return a.s.nodeExecutable(ctx, machine)
}
func (agentNodes) Delivered(err error) string { return nodeDelivered(err) }

type agentMachines struct{ s *Service }

func (a agentMachines) List(ctx context.Context) []Device { return a.s.devices(ctx) }
func (a agentMachines) Resolve(ctx context.Context, id string) (Device, bool) {
	return a.s.machineByName(ctx, id)
}
func (a agentMachines) Lookup(ctx context.Context, id string) (Device, bool) {
	return a.s.device(ctx, id)
}
func (a agentMachines) Trusted(ctx context.Context, machine string) bool {
	if a.s.isWorkMachine(machine) || a.s.machinePending(ctx, machine) {
		return false
	}
	if a.s.devs != nil {
		return a.s.devs.Has(machine)
	}
	dev, ok := a.s.machineByName(ctx, machine)
	return ok && dev.ID == machine
}
func (a agentMachines) Offline(machine string) bool {
	return a.s.computerState(machine).state == standingComputerOffline
}

type agentVisibility struct{ s *Service }

type roomAgentScopeKey struct{}

// Each room call uses one task inventory for A2A discovery and resolved session reads.
func (s *Service) roomAgentScope(ctx context.Context, self string) context.Context {
	visible := s.roomTasks(ctx, self)
	if visible == nil {
		return ctx
	}
	hidden := map[agents.Ref]bool{}
	for key, task := range s.agentTodos(ctx) {
		if visible.Hidden(task.id) {
			hidden[agents.Ref{Machine: key[0], Session: key[1]}] = true
		}
	}
	return context.WithValue(ctx, roomAgentScopeKey{}, hidden)
}

func (a agentVisibility) Config(ctx context.Context) assistantwire.A2AConfig {
	return assistantwire.A2AConfig{Disabled: a.s.hello(ctx).Assistant.Standby}
}
func (a agentVisibility) Available(ctx context.Context, ref agents.Ref) bool {
	return a.s.conversationAvailable(ctx, ref.Machine, ref.Session) == nil
}
func (a agentVisibility) Main(ctx context.Context, ref agents.Ref) bool {
	return a.s.isMain(ctx, ref.Session)
}
func (a agentVisibility) OpenTodo(ctx context.Context, ref agents.Ref) bool {
	return a.s.ensureTodosLoaded(ctx) == nil && a.s.activeTodoOf(ref.Machine, ref.Session) != ""
}
func (a agentVisibility) Private(ctx context.Context, ref agents.Ref) bool {
	hidden, _ := ctx.Value(roomAgentScopeKey{}).(map[agents.Ref]bool)
	if hidden[ref] || a.Archived(ctx, ref) {
		return true
	}
	_, guest, err := a.s.guestOf(ctx, ref.Machine, ref.Session)
	return err != nil || guest || a.s.selfPolicy(ctx, ref.Session).HideFromExtensions
}
func (a agentVisibility) PrivateLaunchPath(ctx context.Context, cwd string) bool {
	return a.s.trackPolicy(ctx, identity.SpaceAt(cwd)).HideFromExtensions
}
func (a agentVisibility) Deleted(ctx context.Context, ref agents.Ref) bool {
	_, deleted, _ := a.s.deletedConversation(ctx, ref.Machine, ref.Session)
	return deleted || a.s.sessionDeleted(ctx, ref.Machine, ref.Session)
}
func (a agentVisibility) Archived(ctx context.Context, ref agents.Ref) bool {
	row, ok, _ := a.s.archivedRow(ctx, ref.Machine, ref.Session)
	return ok && row.Archived
}
func (agentVisibility) InTrack(session proto.Session) bool { return runSpace(session) != "" }
func (a agentVisibility) HiddenByDirectory(machine string, row proto.Session) bool {
	return a.s.hiddenByDirectory(machine, row)
}

type agentOutbound struct{ s *Service }

func (a agentOutbound) AllowLaunch(ctx context.Context, from agents.Ref) error {
	if a.s.isLeaderSession(from.Machine, from.Session) {
		return errLeaderScope
	}
	if err := a.s.guard.Refusal(ctx, from.Machine, from.Session, "agent_start"); err != nil {
		return err
	}
	return a.s.dispatchToolGuard(ctx, from.Machine, from.Session, "agent_start")
}
func (a agentOutbound) AllowSend(ctx context.Context, from agents.Ref) error {
	if a.s.isLeaderSession(from.Machine, from.Session) {
		return errLeaderScope
	}
	return a.s.guard.Refusal(ctx, from.Machine, from.Session, "conversation_send")
}

type agentLaunches struct{ s *Service }

func (a agentLaunches) Tier(ctx context.Context, tier string) (agents.Run, error) {
	t, err := a.s.tierModel(ctx, tier)
	return agents.Run{Launcher: t.Launcher, Model: t.Model, Effort: t.Effort, Speed: t.Speed, TierContextPolicy: t.ContextPolicy}, err
}
func (a agentLaunches) Presets(ctx context.Context, machine string, byMain bool) agents.PresetList {
	return a.s.machinePresets(ctx, machine, byMain)
}
func (a agentLaunches) Prepare(ctx context.Context, m Device, run agents.Run, named agents.Named, request map[string]any) error {
	return a.s.preparePeerLaunch(ctx, m, run, named, request)
}

// PersonaMCP: the sessions launcher starts on machine have Persona's MCP tools, as the node lists the launcher
// (node launcherPersonaMCP). One that nobody describes (an older node) counts as a structured companion's, which always
// have them.
func (a agentLaunches) PersonaMCP(ctx context.Context, machine, launcher string) bool {
	if launcher == "" {
		return true
	}
	list, _ := a.s.machineLaunchers(ctx, machine)
	l, _ := launcherNamed(list, launcher)
	return l.Harness == nil || l.Harness.PersonaMcp
}
func (agentLaunches) StartUnknown(err error) bool { return startResultUnknown(err) || sendUnknown(err) }

type agentAdmission struct{ s *Service }

func (a agentAdmission) Lock() func() { return a.s.dispatch.Lock() }
func (a agentAdmission) ParentTask(ctx context.Context, from agents.Ref) (string, error) {
	if err := a.s.ensureTodosLoaded(ctx); err != nil {
		return "", err
	}
	if todo, ok := a.s.openTodoOfAgent(from.Machine, from.Session); ok {
		return todo.ID, nil
	}
	parent, err := a.s.agents.SpawnParentTask(ctx, from)
	if err != nil || parent == "" {
		return "", err
	}
	if todo, ok := a.s.todoNow(parent); ok && todo.DoneAt == nil {
		return parent, nil
	}
	return "", nil
}
func (a agentAdmission) Active(ctx context.Context, ref agents.Ref, age time.Duration) bool {
	return a.s.dispatchWorking(ctx, ref, age)
}
func (a agentAdmission) Legacy(ctx context.Context) ([]agents.DispatchTask, error) {
	return a.s.dispatched(ctx)
}

type refSource struct{ s *Service }

func (r refSource) Machines(ctx context.Context) ([]Device, bool) {
	var res struct {
		Devices []Device `json:"devices"`
	}
	err := r.s.call(ctx, DeviceAll, DeviceDevicesList, map[string]any{}, &res)
	return res.Devices, err == nil
}
func (r refSource) Sessions(ctx context.Context, mid string) ([]proto.Session, bool, error) {
	if r.s.fleetOn() {
		if _, ok := r.s.fleetMachine(mid); !ok {
			return nil, false, ErrNoDevice
		}
		return r.s.decoratedUnarchived(mid), true, nil
	}
	list, err := r.s.sessions(ctx, mid)
	return list, err == nil, err
}
func (r refSource) IsDeleted(ctx context.Context, mid, sid string) bool {
	_, del, _ := r.s.deletedConversation(ctx, mid, sid)
	return del || r.s.sessionDeleted(ctx, mid, sid)
}

var _ references.Source = refSource{}
