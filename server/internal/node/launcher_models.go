package node

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/modelhttp"
	"github.com/shannon0321/jarvis/server/internal/node/applaunch"
	"github.com/shannon0321/jarvis/server/internal/node/catalogsrc"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
)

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
	catalog, _ := n.launcherModels(ctx, name, "", false)
	if catalog.Agent != kind {
		return nil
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
			if _, managed := n.managedCatalog(l.Name); managed || modelcatalog.ForLauncher(l.Name, l.Agent).Spec.CheckFlagOverride {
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
	if !assistantLauncherPurpose(ctx) && slices.ContainsFunc(catalog.Models, func(row proto.AgentModel) bool {
		return row.ContextCapability != nil
	}) && n.structuredLauncher(name, catalog.Agent) == "" {
		driver, _ := n.startRuntime(name)
		if driver == nil || driver.builtin == "" {
			catalog.Models = slices.Clone(catalog.Models)
			for i := range catalog.Models {
				if cap := catalog.Models[i].ContextCapability; cap != nil {
					unsupported := *cap
					unsupported.Evidence, unsupported.Reason = "", contextpolicy.Unsupported
					catalog.Models[i].ContextCapability = &unsupported
				}
			}
		}
	}
	catalog, err = n.nativeHarness(catalog.Agent).Bridge().Models(ctx, catalog)
	if err != nil || !slices.ContainsFunc(catalog.Models, func(row proto.AgentModel) bool { return len(row.Speeds) > 0 }) || n.fasterStartRoute(name) {
		return catalog, err
	}
	catalog.Models = slices.Clone(catalog.Models)
	for i := range catalog.Models {
		catalog.Models[i].Speeds = nil
	}
	return catalog, nil
}

func (n *Node) launcherModels(ctx context.Context, name, agentType string, refresh bool) (proto.LauncherModels, error) {
	if !shellcmd.NameRe.MatchString(name) {
		return proto.LauncherModels{}, fmt.Errorf("invalid launcher %q", name)
	}
	if proto.IsExternalLauncher(name) {
		return n.externalLauncherModels(ctx, name, refresh)
	}
	// A registered launcher uses its owner's catalog even when the runtime
	// runs a CLI whose built-in companion also answers model requests.
	owner := n.runtimeOf(name)
	if owner != nil && owner.builtin == "" {
		advertised, _ := launcherModelsOf(owner, name)
		agentType = advertised.Agent
	} else {
		owner = nil
	}
	spec, kind, revision := n.catalogSpec(name, agentType)
	key := n.launcherModelsKey(name, kind)
	var h *runtimeConn
	if spec.Source.Kind == "protocol" ||
		spec.FallbackSource != nil && spec.FallbackSource.Kind == "protocol" ||
		spec.SupplementSource != nil && spec.SupplementSource.Kind == "protocol" {
		h = owner
		if h == nil {
			h = n.launcherDriver(name, kind)
		}
		if h != nil && h.builtin == "" {
			key += "\x00" + h.id()
		}
	}
	return n.modelCatalogCache().Read(ctx, key, revision, refresh, launcherModelsTimeout,
		func(ctx context.Context, refresh bool) (proto.LauncherModels, error) {
			if spec.Source.Kind != "static" {
				if err := n.ensureManaged(ctx, name); err != nil {
					return proto.LauncherModels{}, err
				}
			}
			reader := catalogsrc.New(catalogsrc.Dependencies{
				Env:          n.catalogEnvironment(name, spec),
				ContextRules: modelcatalog.ForLauncher(name, kind).ContextRules,
				ContextEndpoint: func(ctx context.Context, key string) (string, error) {
					if l, ok := n.managedLauncher(name); ok {
						return cmp.Or(shellcmd.EnvValue(managedEnv(l), key), l.LaunchBaseURL()), nil
					}
					p, err := n.keptProbe(ctx, name)
					return cmp.Or(p.Env[key], os.Getenv(key)), err
				},
				SupportsContext: func(cap proto.ModelContextCapability) bool {
					native := n.nativeHarness(kind)
					return native != nil && native.Bridge().SupportsContext(cap)
				},
				Exec: func(ctx context.Context, argv, unsetEnv []string) ([]byte, error) {
					cmd, err := n.launcherCmd(ctx, name, unsetEnvSetup(unsetEnv), argv...)
					if err != nil {
						return nil, err
					}
					return catalogsrc.Output(cmd)
				},
				Protocol: func(ctx context.Context, refresh bool) (proto.LauncherModels, error) {
					out, ok := launcherModelsOf(h, name)
					if !ok {
						return out, errDriverAway(ctx, kind)
					}
					h.mu.Lock()
					supported := h.hello.Caps.Models
					h.mu.Unlock()
					if supported {
						var err error
						out, err = n.liveRuntimeModels(ctx, h, name, refresh, out)
						if err != nil {
							return out, err
						}
					}
					if spec.CheckFlagOverride && h.builtin != "" {
						if _, err := n.launcherModelCheck(withLauncherPurpose(ctx, "assistant"), name, modelCheckProbe); err != nil {
							out.Locked = err.Error()
						}
						out.Models = n.launcherSettingsModelDefault(ctx, name, os.TempDir(), out.Models)
					}
					return out, nil
				},
			})
			out, err := reader.Read(ctx, spec, refresh)
			out.Agent, out.CatalogFingerprint = cmp.Or(out.Agent, kind), revision
			if out.Locked != "" {
				out.AllowTypedModel = new(false)
			}
			return modelcatalog.Policy(*spec.Policy).Project(name, out), err
		})
}

func (n *Node) catalogSpec(name, given string) (modelcatalog.CatalogSpec, string, string) {
	declared, local := n.declaredLauncher(name)
	managed, remote := n.managedCatalog(name)
	kind := n.agentKindOf(name, given)
	switch {
	case local:
		kind = declared.Agent()
	case remote:
		kind = managed.AgentType()
	case kind == "":
		if res, ok := launcherModelsOf(n.launcherDriver(name, ""), name); ok {
			kind = res.Agent
		}
		kind = cmp.Or(kind, "claude")
	}
	profile := modelcatalog.ForLauncher(name, kind)
	spec := profile.Spec
	switch {
	case remote && managed.CatalogOnly:
		spec = modelcatalog.CatalogSpec{Source: modelcatalog.Source{Kind: "static", Models: modelcatalog.Declared(managed).Models},
			Closed: true, DefaultModel: managed.Model}
		if managed.Catalog != nil {
			spec.ContextModels = managed.Catalog.ContextModels
		}
	case remote && managed.Catalog != nil && managed.Catalog.Source.Kind != "":
		spec = *managed.Catalog
	case local && declared.Catalog != nil:
		spec = *declared.Catalog
	default:
		if !remote || !managed.MessagesBase() || managed.BaseURL == "" {
			spec.SupplementSource = nil
		}
		if remote {
			spec.CheckFlagOverride = false
			if managed.Catalog != nil {
				spec.ContextModels = managed.Catalog.ContextModels
			}
		}
	}
	if spec.Policy == nil {
		spec.Policy = new(proto.CatalogPolicy(profile.Catalog))
	}
	if spec.Source.Kind == "" {
		spec.Source.Kind = "protocol"
	}
	if local || spec.Source.Kind == "exec" {
		spec.DefaultModel = cmp.Or(spec.DefaultModel, declared.Model, managed.Model)
	}
	if spec.AllowTypedModel == nil && profile.Spec.AllowTypedModel != nil {
		spec.AllowTypedModel = profile.Spec.AllowTypedModel
	}
	expand := func(path string) string {
		path = os.Expand(path, func(key string) string {
			name, fallback, _ := strings.Cut(key, ":-")
			return cmp.Or(os.Getenv(name), fallback)
		})
		if strings.HasPrefix(path, "~/") {
			return filepath.Join(n.home, path[2:])
		}
		return path
	}
	spec.WatchFiles = slices.Clone(spec.WatchFiles)
	for i, path := range spec.WatchFiles {
		spec.WatchFiles[i] = expand(path)
	}
	if local {
		spec.WatchFiles = append(spec.WatchFiles, filepath.Join(n.dir, applaunch.Filename), filepath.Join(n.dir, applaunch.LegacyFilename))
	}
	spec.Source.Path = expand(spec.Source.Path)
	spec.Source.DefaultFrom = expand(spec.Source.DefaultFrom)
	for _, optional := range []**modelcatalog.Source{&spec.FallbackSource, &spec.SupplementSource} {
		if source := *optional; source != nil && (source.Kind == "file" || source.DefaultFrom != "") {
			copy := *source
			if source.Kind == "file" {
				copy.Path = expand(source.Path)
			}
			copy.DefaultFrom = expand(source.DefaultFrom)
			*optional = &copy
		}
	}
	launcherCache.Lock()
	path := cmp.Or(launcherCache.scripts[name], launcherCache.native[name])
	if own := launcherCache.settings[name]; own != "" {
		spec.WatchFiles = append(spec.WatchFiles, expand(own))
	}
	launcherCache.Unlock()
	if local {
		path, _ = exec.LookPath(expand(declared.Command[0]))
	} else {
		binary := nativePath(name)
		if path == "" && binary == "" {
			path, _ = exec.LookPath(name)
		}
		if binary == "" && kind != name {
			binary = nativePath(kind)
		}
		if path != "" && binary != "" && path != binary {
			spec.WatchFiles = append(spec.WatchFiles, path)
		}
		path = cmp.Or(binary, path)
	}
	return spec, kind, catalogsrc.Fingerprint(spec, path, managed.Rev, os.Getenv(modelhttp.SourceHostsEnv), profile.ContextRules...)
}

func (n *Node) catalogEnvironment(name string, spec modelcatalog.CatalogSpec) map[string]string {
	sources := []*modelcatalog.Source{&spec.Source, spec.FallbackSource, spec.SupplementSource}
	if !slices.ContainsFunc(sources, func(s *modelcatalog.Source) bool { return s != nil && s.Kind == "http" }) {
		return nil
	}
	env := map[string]string{}
	for _, pair := range os.Environ() {
		if key, value, ok := strings.Cut(pair, "="); ok {
			env[key] = value
		}
	}
	if l, ok := n.managedLauncher(name); ok {
		if !slices.ContainsFunc(sources, func(s *modelcatalog.Source) bool { return s != nil && s.AuthMode == "messages_env" }) {
			for _, pair := range managedEnv(l) {
				if key, value, ok := strings.Cut(pair, "="); ok {
					env[key] = value
				}
			}
			return env
		}
		ours := claudeProvider.Environment(l, "", "", false)
		// A managed source uses its own credentials and headers.
		for key, value := range n.userSettingsEnv(map[string]any{"CLAUDE_CONFIG_DIR": ours["CLAUDE_CONFIG_DIR"]}) {
			switch value.(type) {
			case string, bool, float64:
				env[key] = fmt.Sprint(value)
			}
		}
		for _, key := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_CUSTOM_HEADERS"} {
			delete(env, key)
		}
		maps.Copy(env, ours)
	}
	return env
}

func unsetEnvSetup(names []string) string {
	var safe []string
	for _, name := range names {
		if isEnvIdent(name) {
			safe = append(safe, name)
		}
	}
	if len(safe) == 0 {
		return ""
	}
	return "unset " + strings.Join(safe, " ") + "; "
}

func isEnvIdent(name string) bool {
	if name == "" {
		return false
	}
	for i := range len(name) {
		c := name[i]
		letter := c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c == '_'
		digit := c >= '0' && c <= '9'
		if !letter && (i == 0 || !digit) {
			return false
		}
	}
	return true
}
