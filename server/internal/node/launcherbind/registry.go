// Package launcherbind provides the pluggable Node-side RuntimeBinder registry that projects a normalized
// proto.LaunchBundle into process environment variables, CLI arguments, settings overlays, and sandbox checks.
// Every CLI brand registers one self-contained RuntimeBinder; adding a new CLI requires zero edits to node/managed.go.
package launcherbind

import (
	"cmp"
	"context"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/extension/sandbox"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
)

// OverlayFile is an isolated configuration file produced by a binder for a launch or host process.
type OverlayFile struct {
	Kind    string      // e.g. "agy_settings"
	RelPath string      // relative path inside the session/host private directory
	Content []byte      // JSON/TOML payload
	Mode    os.FileMode // file permissions (0o600 default)
}

// ExecPlan is the secret-safe launch recipe computed by a RuntimeBinder.
type ExecPlan struct {
	Binary          string
	Env             []string
	ClearEnv        []string
	ArgvPrefix      []string
	ArgvSuffix      []string
	SettingsOverlay map[string]any
	OverlayFiles    []OverlayFile
	ExtraMeta       map[string]any
	Cleanup         func()
}

// BindContext holds invocation-time context passed to a RuntimeBinder.
type BindContext struct {
	Home         string
	NodeDir      string
	Cwd          string
	CallerArgs   []string
	HostEnv      []string
	IsAssistant  bool
	Model        string
	Effort       string
	CodexCatalog string
}

// OwnServiceProbe supplies host checks needed to detect whether a CLI already has a usable local login/service.
type OwnServiceProbe interface {
	HasUserLauncher(ctx context.Context, harness string) bool
	ClaudeAuthStatus(ctx context.Context) (proto.ClaudeAuthStatus, error)
	RunLoginCheck(ctx context.Context, script string) (loggedIn, known bool)
}

// RuntimeBinder projects a normalized LaunchBundle for a single CLI harness.
type RuntimeBinder interface {
	HarnessID() string
	ResolveBinary(home string, systemDirs []string) (string, error)
	DetectOwnService(ctx context.Context, probe OwnServiceProbe) proto.OwnServiceState
	// Environment computes the provider environment variables and clear-env patterns for launcher.env.
	Environment(b proto.LaunchBundle) (env []string, clear []string)
	// BuildArgv computes the complete argv slice (including argv[0] = harness binary name) for personad launch.
	BuildArgv(b proto.LaunchBundle, bc BindContext, resolvedEnv []string, resolvedEffort string) []string
	// Overlays builds any isolated settings/admin_settings overlays required for this launch (e.g. agy host).
	Overlays(b proto.LaunchBundle) (settingsOverlay map[string]any, files []OverlayFile)
	// SandboxInnerCheck reports whether the CLI's own sandbox blocks wrapping it in Persona's agent sandbox.
	SandboxInnerCheck(argv, env []string, cwd, home string) *sandbox.StatusReason
}

// Dependencies injects node/harness profile helpers from the node composition root so launcherbind imports
// neither internal/node nor sibling node/* domain packages (archguard TestPackageRules).
type Dependencies struct {
	Claude ClaudeDeps
	Codex  CodexDeps
	Agy    AgyDeps
}

// Registry owns the active RuntimeBinder instances by harness ID (zero package-level mutable state).
type Registry struct {
	binders map[string]RuntimeBinder
	order   []string
}

// NewRegistry builds a Registry populated with the built-in CLI binders (claude, codex, agy).
func NewRegistry(deps Dependencies) *Registry {
	r := &Registry{binders: make(map[string]RuntimeBinder, 4)}
	r.Register(newClaudeBinder(deps.Claude))
	r.Register(newCodexBinder(deps.Codex))
	r.Register(newAgyBinder(deps.Agy))
	return r
}

// Register adds or replaces a RuntimeBinder in r.
func (r *Registry) Register(b RuntimeBinder) {
	if r == nil || b == nil || b.HarnessID() == "" {
		return
	}
	id := b.HarnessID()
	if _, exists := r.binders[id]; !exists {
		r.order = append(r.order, id)
	}
	r.binders[id] = b
}

// For returns the RuntimeBinder registered for harnessID. Empty harnessID resolves to the unnamed default engine.
func (r *Registry) For(harnessID string) (RuntimeBinder, bool) {
	if r == nil {
		return nil, false
	}
	id := strings.ToLower(strings.TrimSpace(harnessID))
	if id == "" {
		if u, ok := harnesspolicy.UnnamedEngine(); ok {
			id = u.ID
		}
	}
	b, ok := r.binders[id]
	return b, ok
}

// HarnessIDs returns every registered harness ID in registration order.
func (r *Registry) HarnessIDs() []string {
	if r == nil {
		return nil
	}
	return slices.Clone(r.order)
}

// FromManagedLauncher converts a legacy or materialized proto.ManagedLauncher into a normalized proto.LaunchBundle
// so both legacy managers and new Model A managers execute through the exact same RuntimeBinder pipeline.
func FromManagedLauncher(l proto.ManagedLauncher) proto.LaunchBundle {
	harnessID := l.AgentType()
	protocol := proto.NormalizeProtocolID(l.API)
	if protocol == "" || !harnesspolicy.SupportsProtocol(harnessID, protocol) {
		protocol = harnesspolicy.DefaultProtocolOf(harnessID, l.BaseURL)
	}
	opts := maps.Clone(l.HarnessOptions)
	setOpt := func(k string, v any) {
		if opts == nil {
			opts = map[string]any{}
		}
		if _, exists := opts[k]; !exists {
			opts[k] = v
		}
	}
	if l.OpusModel != "" {
		setOpt("opus_model", l.OpusModel)
	}
	if l.SonnetModel != "" {
		setOpt("sonnet_model", l.SonnetModel)
	}
	if l.HaikuModel != "" {
		setOpt("haiku_model", l.HaikuModel)
	}
	if l.FableModel != "" {
		setOpt("fable_model", l.FableModel)
	}
	if l.SmallModel != "" {
		setOpt("small_model", l.SmallModel)
	}
	if l.SubagentModel != "" {
		setOpt("subagent_model", l.SubagentModel)
	}
	if l.SubagentForce {
		setOpt("subagent_force", true)
	}
	if l.CatalogOnly {
		setOpt("catalog_only", true)
	}
	if l.CustomModel != "" {
		setOpt("custom_model", l.CustomModel)
	}
	if l.CustomModelName != "" {
		setOpt("custom_model_name", l.CustomModelName)
	}
	if l.CustomModelDescription != "" {
		setOpt("custom_model_description", l.CustomModelDescription)
	}
	if l.CompactWindow != 0 {
		setOpt("compact_window", l.CompactWindow)
	}
	if l.MaxContext != 0 {
		setOpt("max_context", l.MaxContext)
	}
	isLegacyDirectAgy := harnessID == "agy" && l.API == "" && l.Model == "" && len(l.Models) == 0 && l.Headers == "" && len(l.HarnessOptions) == 0
	if isLegacyDirectAgy {
		setOpt("gateway_mode", "direct_byok")
	}
	baseURL := proto.APIBaseURL(l.BaseURL, string(protocol))
	if isLegacyDirectAgy {
		baseURL = strings.TrimRight(strings.TrimSpace(l.BaseURL), "/")
	}
	return proto.LaunchBundle{
		BindingID:            l.Name,
		EndpointID:           l.EndpointID,
		Rev:                  l.Rev,
		Kind:                 l.Kind,
		Harness:              harnessID,
		Protocol:             protocol,
		BaseURL:              baseURL,
		Auth:                 proto.AuthScheme(l.Auth),
		APIKey:               l.APIKey,
		Headers:              l.Headers,
		Env:                  l.Env,
		Proxy:                l.Proxy,
		NoProxy:              l.NoProxy,
		TimeoutMS:            l.TimeoutMS,
		DefaultModel:         l.Model,
		DefaultEffort:        l.Effort,
		Models:               slices.Clone(l.Models),
		Args:                 slices.Clone(l.Args),
		HarnessOptions:       opts,
		ContextPolicy:        l.ContextPolicy,
		ModelContextPolicies: maps.Clone(l.ModelContextPolicies),
		Catalog:              l.Catalog,
		Delivery:             l.Delivery,
		OwnService:           l.OwnService,
		Withheld:             l.Withheld,
	}
}

// ToManagedLauncher projects a proto.LaunchBundle back to proto.ManagedLauncher for legacy profile helpers.
func ToManagedLauncher(b proto.LaunchBundle) proto.ManagedLauncher {
	optStr := func(k string) string {
		if b.HarnessOptions == nil {
			return ""
		}
		v, _ := b.HarnessOptions[k].(string)
		return v
	}
	optBool := func(k string) bool {
		if b.HarnessOptions == nil {
			return false
		}
		v, _ := b.HarnessOptions[k].(bool)
		return v
	}
	optInt := func(k string) int {
		if b.HarnessOptions == nil {
			return 0
		}
		switch n := b.HarnessOptions[k].(type) {
		case int:
			return n
		case float64:
			return int(n)
		}
		return 0
	}
	agent := b.Harness
	if u, ok := harnesspolicy.UnnamedEngine(); ok && agent == u.ID {
		agent = ""
	}
	return proto.ManagedLauncher{
		EndpointID:             b.EndpointID,
		HarnessOptions:         maps.Clone(b.HarnessOptions),
		ContextPolicy:          b.ContextPolicy,
		ModelContextPolicies:   maps.Clone(b.ModelContextPolicies),
		Catalog:                b.Catalog,
		Kind:                   b.Kind,
		Agent:                  agent,
		API:                    proto.LegacyAPIString(b.Protocol),
		Name:                   b.BindingID,
		BaseURL:                b.BaseURL,
		Model:                  b.DefaultModel,
		SmallModel:             optStr("small_model"),
		SubagentModel:          optStr("subagent_model"),
		SubagentForce:          optBool("subagent_force"),
		CustomModel:            optStr("custom_model"),
		CustomModelName:        optStr("custom_model_name"),
		CustomModelDescription: optStr("custom_model_description"),
		Args:                   slices.Clone(b.Args),
		APIKey:                 b.APIKey,
		Auth:                   string(b.Auth),
		CatalogOnly:            optBool("catalog_only"),
		Models:                 slices.Clone(b.Models),
		OpusModel:              optStr("opus_model"),
		SonnetModel:            optStr("sonnet_model"),
		HaikuModel:             optStr("haiku_model"),
		FableModel:             optStr("fable_model"),
		Headers:                b.Headers,
		HasHeaders:             b.Headers != "",
		Proxy:                  b.Proxy,
		NoProxy:                b.NoProxy,
		Env:                    b.Env,
		HasEnv:                 b.Env != "",
		TimeoutMS:              b.TimeoutMS,
		CompactWindow:          optInt("compact_window"),
		MaxContext:             optInt("max_context"),
		Effort:                 b.DefaultEffort,
		Delivery:               b.Delivery,
		OwnService:             b.OwnService,
		Withheld:               b.Withheld,
		Rev:                    b.Rev,
	}
}

func withCustomEnv(env []string, raw string) []string {
	for _, kv := range shellcmd.EnvAssignments(raw) {
		env = slices.DeleteFunc(env, func(e string) bool { return strings.HasPrefix(e, kv[0]+"=") })
		env = append(env, kv[0]+"="+kv[1])
	}
	return env
}

func setEnvKey(env []string, k, v string) []string {
	env = slices.DeleteFunc(env, func(e string) bool { return strings.HasPrefix(e, k+"=") })
	return append(env, k+"="+v)
}

func withProxyEnv(env []string, proxy, noProxy string) []string {
	if proxy != "" {
		for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
			env = setEnvKey(env, k, proxy)
		}
	}
	if noProxy != "" || proxy != "" {
		env = setEnvKey(env, "NO_PROXY", noProxy)
		env = setEnvKey(env, "no_proxy", noProxy)
	}
	return env
}

func withoutModelArgs(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return append(out, args[i:]...)
		}
		if (arg == "-m" || arg == "--model") && i+1 < len(args) {
			i++
			continue
		}
		if strings.HasPrefix(arg, "--model=") {
			continue
		}
		out = append(out, arg)
	}
	return out
}

func insertBeforeDashDash(args, insert []string) []string {
	if len(insert) == 0 {
		return args
	}
	at := slices.Index(args, "--")
	if at < 0 {
		return append(args, insert...)
	}
	out := make([]string, 0, len(args)+len(insert))
	out = append(out, args[:at]...)
	out = append(out, insert...)
	return append(out, args[at:]...)
}

func hasFlagBeforeDashDash(args []string, names ...string) bool {
	for _, arg := range args {
		if arg == "--" {
			break
		}
		for _, n := range names {
			if arg == n || strings.HasPrefix(arg, n+"=") {
				return true
			}
		}
	}
	return false
}

func providerHeadersMap(raw string) map[string]string {
	var out map[string]string
	for _, line := range strings.Split(raw, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if k, v = strings.TrimSpace(k), strings.TrimSpace(v); !ok || k == "" {
			continue
		}
		if out == nil {
			out = map[string]string{}
		}
		out[k] = v
	}
	return out
}

func optionString(opts map[string]any, key string) string {
	if opts == nil {
		return ""
	}
	s, _ := opts[key].(string)
	return strings.TrimSpace(s)
}

func optionStringOr(opts map[string]any, key, fallback string) string {
	return cmp.Or(optionString(opts, key), fallback)
}
