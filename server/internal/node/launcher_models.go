package node

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/osproc"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
)

// The models a launcher's CLI offers, for every model picker: the list its own /model menu shows. That list is in no
// config file (settings.json and config.toml hold the default model and the gateway; the CLI makes the list from its
// aliases and what its gateway answers), so the launcher's driver asks the CLI itself (launchers.models), run the way
// the launcher runs it. Nothing is sent to a model. The node adds what a driver does not see: a managed provider's
// gateway models (launcher_gateway_models.go: the CLI's answer has them only when its discovery cache was that
// gateway's), the model a launcher's own settings start with (launcher_models_default.go), and a launcher that fixes
// its model.

// launcherModelsTimeout covers a slow ~/.zshrc, the CLI's start and the gateway's /models.
var launcherModelsTimeout = modelcatalog.ProbeTimeout

// modelCheckProbe is the model the override check asks the launcher to pass on (model_probe.go): any name the
// launcher does not fix itself.
const modelCheckProbe = "persona-model-override-check"

func (n *Node) modelCatalogCache() *modelcatalog.Cache {
	return n.launcherCatalogs().get(n)
}

func (n *Node) launcherCatalogs() *launcherCatalogs {
	if rh := n.runtimeHost; rh != nil {
		return &rh.catalogs
	}
	return &n.catalogs
}

type launcherCatalogs struct {
	once  sync.Once
	cache *modelcatalog.Cache
}

func (c *launcherCatalogs) get(n *Node) *modelcatalog.Cache {
	c.once.Do(func() {
		dir := ""
		if n.dir != "" {
			dir = filepath.Join(n.dir, "cache", "launcher-models")
		}
		c.cache = modelcatalog.NewCache(dir, time.Now, n.logf)
	})
	return c.cache
}

func (n *Node) launcherModelsKey(name, agent string) string {
	return n.home + "\x00" + name + "\x00" + agent
}

// catalogEfforts are the efforts in the catalog that launcher name, which runs kind, last answered with: whoever offers a
// level to pick has read it. Its driver is asked where nothing is kept any more (modelcatalog.Cache keeps a day).
func (n *Node) catalogEfforts(ctx context.Context, name, kind string) (efforts []string) {
	catalog, kept := n.modelCatalogCache().Peek(n.launcherModelsKey(name, kind), n.executionFingerprint(name, modelExecution{}), false)
	if res, _ := launcherModelsOf(n.launcherDriver(name, kind), name); !kept && res.Agent == kind {
		catalog, _ = n.launcherModels(ctx, name, kind, false)
	}
	for _, m := range catalog.Models {
		efforts = append(efforts, m.Efforts...)
	}
	return efforts
}

func (n *Node) warmLauncherModels(ctx context.Context) {
	n.mu.Lock()
	machine := n.machineID
	n.mu.Unlock()
	n.modelCatalogCache().Warm(ctx, machine, func(ctx context.Context) {
		list, _ := n.launchers(ctx)
		for _, l := range n.runtimes.withShell(n.runtimes.launchers(), list) {
			if ctx.Err() != nil {
				return
			}
			// Never open a personal CLI for background model discovery.
			if _, managed := n.managedCatalog(l.Name); managed || cmp.Or(l.Agent, "claude") == "claude" {
				continue
			}
			_, _ = n.launcherModels(ctx, l.Name, l.Agent, false)
		}
	})
}

// launcherModelChannel projects the discovered models through the provider's standard channel.
func (n *Node) launcherModelChannel(ctx context.Context, name, agentType string, refresh bool) (proto.LauncherModels, error) {
	catalog, err := n.launcherModels(ctx, name, agentType, refresh)
	if err != nil {
		return catalog, err
	}
	return n.nativeHarness(catalog.Agent).Bridge().Models(ctx, modelcatalog.Project(name, catalog))
}

func (n *Node) launcherModels(ctx context.Context, name, agentType string, refresh bool) (proto.LauncherModels, error) {
	if !shellcmd.NameRe.MatchString(name) {
		return proto.LauncherModels{}, fmt.Errorf("invalid launcher %q", name)
	}
	if l, ok := n.managedCatalog(name); ok && l.CatalogOnly {
		return modelcatalog.Declared(l), nil
	}
	if proto.IsExternalLauncher(name) {
		return n.externalLauncherModels(ctx, name, refresh)
	}
	if isCodexAppLauncher(name) {
		return n.codexAppLauncherModels(), nil
	}
	h := n.launcherDriver(name, agentType)
	if h == nil { // the host has just started, or the driver is gone: what it said last, never another program's answer
		kind := n.agentKindOf(name, agentType)
		if kept, ok := n.modelCatalogCache().Peek(n.launcherModelsKey(name, kind), n.executionFingerprint(name, modelExecution{}), false); ok && !refresh {
			return kept, nil
		}
		return proto.LauncherModels{}, errDriverAway(ctx, kind)
	}
	res, _ := launcherModelsOf(h, name)
	h.mu.Lock()
	supported := h.hello.Caps.Models
	h.mu.Unlock()
	if !supported {
		return res, nil // what the runtime said with its launchers
	}
	key := n.launcherModelsKey(name, res.Agent)
	if h.builtin == "" {
		key += "\x00" + h.id() // two runtimes of the owner's may offer a launcher of one name
	}
	return n.modelCatalogCache().Read(ctx, key, n.executionFingerprint(name, modelExecution{}), refresh, launcherModelsTimeout,
		func(ctx context.Context, refresh bool) (proto.LauncherModels, error) {
			if err := n.ensureManaged(ctx, name); err != nil {
				return proto.LauncherModels{}, err
			}
			// A provider kept in Persona has its gateway's models; any other launcher whose CLI takes the model as an argument
			// can fix that argument, or name a model in settings of its own.
			managed, isManaged := n.managedLauncher(name)
			argument := !isManaged && h.builtin != "" && harness.FamilyOf(res.Agent) == harnesspolicy.FamilyStreamJSON
			var gateway []proto.AgentModel
			var locked string
			var wg sync.WaitGroup
			wg.Go(func() {
				if isManaged {
					gateway = n.gatewayModels(ctx, managed)
				} else if argument {
					if _, err := n.launcherModelCheck(withLauncherPurpose(ctx, "assistant"), name, modelCheckProbe); err != nil {
						locked = err.Error()
					}
				}
			})
			out, err := n.liveRuntimeModels(ctx, h, name, refresh, res)
			wg.Wait()
			if err != nil && len(gateway) == 0 {
				return out, err
			}
			if argument {
				out.Models = n.launcherSettingsModelDefault(ctx, name, os.TempDir(), out.Models)
			}
			out.Agent, out.Models, out.Locked = res.Agent, withGatewayModels(out.Models, gateway), locked
			return out, nil
		})
}

// knownLauncher: asking a launcher for its models runs it under the login shell, so only what this machine offers as a
// launcher is asked. One the hub's hub.json names (a wrapper the node may not list) is the hub's to vouch for.
// runnableLauncher: what the hub asks about a launcher (its probe, gateway, models, whether it forwards --model) runs it in
// a login shell as `( name … )`, so it is asked only of a launcher this machine offers (knownLauncher) or one the hub's
// hub.json names (configured). Any other word would run as a command: `reboot` (#1185).
func (n *Node) runnableLauncher(ctx context.Context, name string, configured bool) error {
	if proto.IsExternalLauncher(name) {
		_, err := n.externalInventoryTarget(ctx, name, false)
		return err
	}
	if configured || n.knownLauncher(ctx, name) {
		return nil
	}
	return fmt.Errorf("unknown launcher %q", name)
}

func (n *Node) knownLauncher(ctx context.Context, name string) bool {
	if proto.IsExternalLauncher(name) {
		_, err := n.externalInventoryTarget(ctx, name, false)
		return err == nil
	}
	if name == "" {
		return false
	}
	if _, ok := n.managedLauncher(name); ok {
		return true
	}
	if isCodexAppLauncher(name) {
		_, offered := n.withCodexAppLauncher(nil)
		return offered
	}
	if shellLauncherNames()[name] || slices.ContainsFunc(n.runtimes.launchers(), func(l proto.Launcher) bool { return l.Name == name }) {
		return true // the shell's last list will do: no login shell to wait for when the models are kept anyway
	}
	list, err := n.launchers(ctx)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(list, func(l proto.Launcher) bool { return l.Name == name })
}

// launcherModelsAgent is the agent the launcher runs: agentType, the user's word for it, else what the node knows of it. A
// known Codex launcher keeps its protocol even when its shell probe fails.
func (n *Node) launcherModelsAgent(ctx context.Context, name, agentType string) string {
	switch {
	case agentType != "":
		return agentType
	case name == "claude":
		return "claude"
	}
	if m, ok := n.managedLauncher(name); ok {
		return m.AgentType()
	}
	if n.agentKindOf(name, "") == agyAgent {
		return agyAgent
	}
	if _, ok := n.codexLauncher(ctx, name); ok {
		return "codex"
	}
	if res, ok := n.runtimeLauncherModels(name); ok { // a runtime's launcher (DSH): not run by a shell
		return res.Agent
	}
	if d := n.launcherProbeCached(ctx, name); d.Agent != "" {
		return d.Agent
	}
	return "claude" // a probe that failed: as claude, like every other start
}

type tailBuffer = osproc.TailBuffer
