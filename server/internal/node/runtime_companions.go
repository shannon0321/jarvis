package node

import (
	"cmp"
	"context"
	"io"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/idlereap"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/node/eventdiag"
	agydriver "github.com/shannon0321/jarvis/server/internal/node/harness/agy"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyhost"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime"
	"github.com/shannon0321/jarvis/server/internal/node/harness/claude"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	runtimeadapter "github.com/shannon0321/jarvis/server/internal/node/harness/runtime"
	"github.com/shannon0321/jarvis/server/internal/node/launcherbind"
	"github.com/shannon0321/jarvis/server/internal/noderunner"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
	"github.com/shannon0321/jarvis/server/internal/sqlitecli"
)

const agyRuntimeID = "agy"

var agyConversationID = lazyre.New(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func (n *Node) agyResumeIdentity(session string) string {
	row, _ := n.state.Get(session)
	if agyConversationID.MatchString(row.AgyConversation) {
		return row.AgyConversation
	}
	return ""
}

func (rh *RuntimeHost) builtinAgyInstance() string { return rh.agy.Instance() }

func (rh *RuntimeHost) wakeAgyRuntime() { rh.agy.Wake() }

func (rh *RuntimeHost) EnableAutoCompanions() { rh.autoCompanions = true }

func (rh *RuntimeHost) setAgyRuntime(on bool) {
	if !on {
		rh.agy.Stop()
		return
	}
	if noderunner.Runs(agyRuntimeID) {
		return // the runner serves the runtime outside this controller
	}
	rh.agy.Start(rh.ctx, agyRuntimeLink{rh}, identity.NewUUID, rh.logger.Printf)
}

var findAgyExecutable = func() string {
	return agydriver.FindExecutable(userHome(), agentSystemDirs)
}

type agyRuntimeLink struct{ host *RuntimeHost }

func (link agyRuntimeLink) OpenAgyDriver(ctx context.Context, id string) (agyruntime.CompanionDriver, func(), error) {
	rh := link.host
	return noderunner.Agy(ctx, filepath.Dir(rh.path), ownProgram(), id, rh.agyHooks())
}

func (link agyRuntimeLink) ConnectAgyDriver(ctx context.Context, conn io.ReadWriteCloser) {
	link.host.serveRuntime(ctx, conn, "", agyRuntimeID)
}

// agyHooks are this host's answers to Antigravity's driver, its own or a runner's (runner.agy).
func (rh *RuntimeHost) agyHooks() noderunner.AgyHooks {
	return noderunner.AgyHooks{Known: rh.knownAgySessions, Launch: rh.agyLaunch, QuerySQLite: sqlitecli.Query,
		Logf: rh.logger.Printf, CLI: findAgyExecutable() != "",
		Unhandled: func(e agyruntime.UnhandledEvent) {
			rh.recordProtocolEvent(eventdiag.Observation{SessionID: e.SessionID, Harness: agyRuntimeID, EventKind: cmp.Or(e.StepType, e.Event), Reason: e.Reason})
		},
		TurnCompleted: func(ctx context.Context, launcher string) {
			if n := rh.current(); n != nil {
				n.refreshAgyUsage(ctx, launcher, agyUsageTurnCooldown)
			}
		},
		Window: func(id, launcher, model string) int {
			if n := rh.current(); n != nil {
				if managed, ok := n.sessionManagedLauncher(id, launcher); ok {
					return launcherContextWindow(managed, model)
				}
			}
			return 0
		}}
}

func (rh *RuntimeHost) agyLaunch(launcher string) (agyhost.Launch, error) {
	n := rh.current()
	if n != nil && n.managedLaunchCommand(launcher, scriptPath) != "" {
		launch := agyhost.Launch{Binary: n.bin, Args: []string{"launch", launcher}}
		if l, ok := n.managedLauncher(launcher); ok {
			if binder, ok := newLauncherBinders().For(l.AgentType()); ok {
				overlay, files := binder.Overlays(launcherbind.FromManagedLauncher(l))
				launch.SettingsOverlay = overlay
				for _, f := range files {
					if f.Kind == "agy_admin_settings" {
						launch.AdminSettings = f.Content
					}
				}
			}
		}
		return launch, nil
	}
	if path := nativePath(launcher); filepath.IsAbs(path) {
		return agyhost.Launch{Binary: path}, nil
	}
	shell, err := interactiveShell()
	if err != nil {
		return agyhost.Launch{}, err
	}
	program, err := exec.LookPath(shell)
	if err != nil {
		return agyhost.Launch{}, err
	}
	return agyhost.Launch{Binary: program, Invocation: n.launcherScript(launcher, "")}, nil
}

func (rh *RuntimeHost) agyUsageCommand(launcher string) (agydriver.UsageCommand, bool) {
	launch, err := rh.agyLaunch(cmp.Or(launcher, agyAgent))
	if err != nil || launch.Binary == "" {
		return agydriver.UsageCommand{}, false
	}
	home := userHome()
	return agydriver.UsageCommand{
		Binary: launch.Binary, Args: launch.Args, Invocation: launch.Invocation, Dir: home, Home: home,
	}, true
}

func (rh *RuntimeHost) knownAgySessions() []agyruntime.KnownSession {
	n := rh.current()
	if n == nil || n.state == nil {
		return nil
	}

	var result []agyruntime.KnownSession
	for id, state := range n.state.Records {
		if !strings.HasPrefix(id, "agy-") || !filepath.IsAbs(state.Cwd) {
			continue
		}
		result = append(result, agyruntime.KnownSession{Conversation: state.AgyConversation, Main: state.IsMain, Window: uint32(max(state.MainCompactWindow, 0)), Session: proto.Session{
			SessionID: id, Agent: "agy", Launcher: state.Launcher, Cwd: state.Cwd, UpdatedAt: state.StartedAt,
			TitleSource: proto.TitleSourceRuntime, Status: proto.StatusIdle, StartedByPersona: true,
			Model: state.Model, Effort: state.ModelEffort, PermissionMode: state.AppMode,
		}})
	}

	return result
}

func (n *Node) agyLiveItems(id string) []proto.Item {
	if n.runtimeHost == nil {
		return nil
	}
	return n.runtimeHost.agy.Notices(id)
}

// CompanionsBusy reports work that would be cut by reloading this controller.
func (rh *RuntimeHost) CompanionsBusy() bool {
	return rh.companionBlocker() != ""
}

// companionBlocker names a session whose work a reload would cut: every
// built-in companion, Antigravity's servers too, runs inside this controller.
func (rh *RuntimeHost) companionBlocker() string {
	if rh == nil {
		return ""
	}
	rh.reg.mu.Lock()
	defer rh.reg.mu.Unlock()
	for _, h := range rh.reg.conns {
		h.mu.Lock()
		if h.builtin == "" || h.runner != nil { // a runner's turns outlive this controller
			h.mu.Unlock()
			continue
		}
		i := slices.IndexFunc(h.sessions, func(s proto.Session) bool { return runtimeadapter.SessionBusy(s) })
		if i >= 0 {
			sid := h.sessions[i].SessionID
			h.mu.Unlock()
			return cmp.Or(sid, h.builtin)
		}
		h.mu.Unlock()
	}
	return ""
}

func (n *Node) notifyAgyStateReady() {
	if h := n.runtimes.launcherRuntime(agyAgent); h != nil && h.builtinAgy {
		_ = h.peer.Notify("runtime.hub", map[string]bool{"connected": true})
	}
}

// structuredExecutable checks the standard CLI names understood by the bundled drivers.
func structuredExecutable(kind string) string {
	if kind == "codex" {
		return cmp.Or(agentExecutableOnDisk(kind), bundledCodexCLI())
	}
	if kind == agyAgent {
		return findAgyExecutable()
	}
	return agentExecutableOnDisk(kind)
}

func builtinStructuredKind(kind string) bool {
	_, builtIn := harnesspolicy.EngineOf(kind)
	return builtIn
}

type companionTicket func(context.Context, string) (string, error)

func (issue companionTicket) Issue(ctx context.Context, id string) (string, error) {
	return issue(ctx, id)
}

func (rh *RuntimeHost) companionTicket(kind string) companionTicket {
	return func(_ context.Context, id string) (string, error) {
		rh.reg.mu.Lock()
		h := rh.reg.byRuntime(kind)
		rh.reg.mu.Unlock()
		if h == nil {
			return "", errRuntimeAway(kind)
		}
		return signRuntimeTools(h, id)
	}
}

func (rh *RuntimeHost) recordProtocolEvent(e eventdiag.Observation) *proto.NoticeFacet {
	if n := rh.current(); n != nil && e.SessionID != "" {
		item, _ := n.eventDiag.Record(e)
		n.notifySessions()
		return item.Facets.Notice
	}
	return nil
}

func (rh *RuntimeHost) companionEnvironment(env []string) []string {
	return noderunner.CompanionEnv(filepath.Dir(rh.path), env...)
}

func (rh *RuntimeHost) serveCompanion(ctx context.Context, name string, serve func(context.Context, io.ReadWriteCloser) error) {
	local, controller := net.Pipe()
	go rh.serveRuntime(ctx, local, "", name)
	go func() {
		defer controller.Close()
		if err := serve(ctx, controller); err != nil && ctx.Err() == nil {
			rh.logger.Printf("companion %s: %v", name, err)
		}
	}()
}

func (rh *RuntimeHost) startStructuredCompanions(ctx context.Context) {
	if !noderunner.Runs("claude") { // else its runner serves it (noderunner), from outside this controller
		issueClaude := rh.companionTicket("claude")
		driver := claude.NewRuntime(claude.Config{
			IdleTTL: idlereap.TTL(os.Getenv(idlereap.EnvTTL)),
			Logf:    rh.logger.Printf, State: filepath.Join(filepath.Dir(rh.path), "companions", "claude.json"),
			Launchers: func(named, cwd string) []claude.LauncherSpec { return rh.launchersOf("claude", named, cwd) },
			Transcript: func(id string) string {
				if n := rh.current(); n != nil {
					return n.claudeTranscript(id, true)
				}
				return ""
			},
			TicketIssuer: func(id string) (string, string, error) {
				ticket, err := issueClaude(ctx, id)
				if err != nil {
					return "", "", err
				}
				path := filepath.Join(filepath.Dir(rh.path), "session-tools", id, "mcp-config.json")
				return ticket, path, noderunner.WriteCompanionMCP(ownProgram(), id, path, ticket)
			},
			OnUnhandledEvent: func(e claude.UnhandledEvent) {
				rh.recordProtocolEvent(eventdiag.Observation{SessionID: e.SessionID, Harness: e.Harness, TurnID: e.TurnID,
					EventKind: e.EventKind, Reason: e.Reason, RawExcerpt: e.RawExcerpt})
			},
		})
		rh.serveCompanion(ctx, "claude", driver.Serve)
	}
	for _, engine := range harnesspolicy.EnginesOf(harnesspolicy.FamilyAppServer) {
		dialect := engine.ID
		if noderunner.Runs(dialect) {
			continue // its runner serves it (noderunner), from outside this controller
		}
		cfg := noderunner.CodexConfig(dialect, filepath.Dir(rh.path), ownProgram(), func(name string) (codex.Profile, bool) {
			return rh.appServerProfile(dialect, name)
		}, rh.companionTicket(dialect), rh.logger.Printf)
		cfg.OnUnhandledEvent = func(e codex.UnhandledEvent) {
			rh.recordProtocolEvent(eventdiag.Observation{SessionID: e.SessionID, Harness: e.Dialect, EventKind: cmp.Or(e.ItemType, e.Method), Reason: e.Reason})
		}
		rh.serveCompanion(ctx, dialect, codex.NewRuntime(cfg).Serve)
	}
}

// launchersOf are the launchers that the stream-json driver of the CLI kind starts, the CLI's own name first (a start that
// names none): the login shell's, those kept in Persona, and named, which the shell may know without listing it (one that
// hub.json names).
func (rh *RuntimeHost) launchersOf(kind, named, cwd string) []claude.LauncherSpec {
	n := rh.current()
	shell := loginShellProgram()
	env, own := rh.companionEnvironment(nil), []string{"--append-system-prompt", prompts.RenderInteractiveTTY()}
	engine, _ := harnesspolicy.EngineOf(kind)
	plugins := false
	if engine.CompactionHook && n != nil && n.claudeLoadsPlugins(context.Background()) {
		for _, plugin := range []string{n.hooksPlugin("runtime"), n.pluginDir()} {
			if _, err := os.Stat(filepath.Join(plugin, ".claude-plugin", "plugin.json")); err == nil {
				own, plugins = append(own, "--plugin-dir", plugin), plugins || plugin == n.pluginDir()
			}
		}
	}
	if engine.Harness.PersonaMCP && n != nil { // Persona's own tools run without a card: one list with a terminal's start
		own = append(own, "--allowedTools", n.agentAllowedTools(plugins))
	}
	byName := make(map[string]claude.LauncherSpec)
	inShell := func(name, title, model string) claude.LauncherSpec {
		return claude.LauncherSpec{Name: name, DisplayName: title, Model: model, Env: env, Binary: shell,
			Args: append([]string{"-ic", n.launcherScript(name, ""), "persona"}, own...)}
	}
	if shell != "" {
		byName[kind] = inShell(kind, modelcatalog.Builtin(kind).DisplayName, "")
		if shellcmd.NameRe.MatchString(named) {
			byName[named] = inShell(named, named, "")
		}
		launcherCache.Lock()
		listed := slices.Clone(launcherCache.list)
		launcherCache.Unlock()
		for _, l := range listed {
			if !l.RuntimeFallback && harnesspolicy.LauncherCLI(l) == kind && shellcmd.NameRe.MatchString(l.Name) {
				byName[l.Name] = inShell(l.Name, cmp.Or(l.DisplayName, l.Name), l.Model)
			}
		}
	}
	for _, name := range n.managedNames() {
		l, ok := n.managedLauncher(name)
		if !ok || l.AgentType() != kind {
			continue
		}
		spec := inShell(l.Name, l.Name, l.Model)
		if l.CatalogOnly || shell == "" { // a closed catalog runs in no shell of the owner's
			spec.Binary, spec.Args = n.bin, append([]string{"launch", l.Name}, own...)
		}
		spec.CatalogOnly, spec.Catalog = l.CatalogOnly, l.Models
		byName[l.Name] = spec
	}
	if plugins && cwd != "" {
		name := cmp.Or(named, kind)
		if spec, ok := byName[name]; ok && !spec.CatalogOnly {
			if _, managed := n.managedLauncher(name); !managed {
				spec.SkillFiles = n.agentPluginSkills(context.Background(), name, cwd)
				byName[name] = spec
			}
		}
	}
	launchers := make([]claude.LauncherSpec, 0, len(byName))
	if first, ok := byName[kind]; ok {
		launchers = append(launchers, first)
		delete(byName, kind)
	}
	for _, name := range slices.Sorted(maps.Keys(byName)) {
		launchers = append(launchers, byName[name])
	}
	return launchers
}

// managedNames are the launchers kept in Persona that this computer has.
func (n *Node) managedNames() []string {
	if n == nil {
		return nil
	}
	n.managed.mu.Lock()
	defer n.managed.mu.Unlock()
	return slices.Collect(maps.Keys(n.managed.byID))
}

func (rh *RuntimeHost) appServerProfile(dialect, name string) (codex.Profile, bool) {
	profile := codex.Profile{Name: name, Env: rh.companionEnvironment(nil)}
	n := rh.current()
	shell, err := interactiveShell()
	if n != nil {
		if name == dialect && dialect == "codex" {
			profile.CatalogHome = n.codexHome()
		}
		if l, ok := n.managedLauncher(name); ok {
			if l.AgentType() != dialect {
				return codex.Profile{}, false
			}
			profile.Model, profile.Models, profile.Gateway = l.Model, l.Models, l.BaseURL != ""
			if err != nil {
				profile.Command, profile.Args = n.bin, []string{"launch", name}
				return profile, true
			}
		}
	}
	if err != nil {
		return codex.Profile{}, false
	}
	profile.Shell, profile.Command = shell, n.launcherScript(name, "")
	return profile, true
}

type agyContent interface {
	Summary(agydriver.Ref) (*agydriver.Projection, error)
	Read(agydriver.Ref) (*agydriver.Projection, error)
	Poll(agydriver.Ref) (*agydriver.Projection, error)
	WatchChanges(context.Context, agydriver.Ref, func(), *atomic.Bool)
	PresenceHeld(data, id string) bool
}

func (n *Node) agyPaneCaller(ctx context.Context, pids []int, pane string) string {
	n.mu.Lock()
	candidates := map[string]string{}
	for id, a := range n.agents {
		if a.Agent == agyAgent && a.PaneID != "" && (pane == "" || a.PaneID == pane) {
			candidates[id] = a.PaneID
		}
	}
	n.mu.Unlock()
	return agydriver.PaneCaller(ctx, pids, candidates, n.paneProcesses)
}

type agyClock struct{}

func (agyClock) Now() time.Time { return time.Now() }

func newAgyReader() agyContent { return agydriver.New(agydriver.Dependencies{Clock: agyClock{}}) }

// agyReader is the resident node's one reader (carry.go), or, without one, this Node's own.
func (n *Node) agyReader() agyContent {
	n.agyOnce.Do(func() { n.agy = newAgyReader() })
	return n.agy
}

func (n *Node) agyPresence(session string) agyhost.Occupancy {
	var hosts string
	if n.runtimeHost != nil {
		hosts = filepath.Join(filepath.Dir(n.runtimeHost.path), "agy-language-server", "hosts")
	}
	ref := n.runtimes.agyOf(session)
	id := cmp.Or(ref.Conversation, strings.TrimPrefix(session, "agy-"))
	return agyhost.Presence(n.agyReader().PresenceHeld, hosts, cmp.Or(ref.Root, n.agyDataRoot()), session, id)
}
