package launcherbind

import (
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/extension/sandbox"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/modelproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
)

//go:embed agy_direct_vars.txt
var agyDirectVarsRaw string

func agyDirectVars() (baseEnv, keyEnv, providerName string) {
	lines := strings.Fields(agyDirectVarsRaw)
	if len(lines) >= 3 {
		return lines[0], lines[1], lines[2]
	}
	return "", "", ""
}

// AgyDeps injects AntiGravity binary discovery from the node composition root.
type AgyDeps struct {
	ResolveBinary func(home string, systemDirs []string) (string, error)
}

type agyBinder struct {
	deps AgyDeps
}

func newAgyBinder(deps AgyDeps) RuntimeBinder {
	return agyBinder{deps: deps}
}

func (agyBinder) HarnessID() string { return "agy" }

func (b agyBinder) ResolveBinary(home string, systemDirs []string) (string, error) {
	if b.deps.ResolveBinary != nil {
		return b.deps.ResolveBinary(home, systemDirs)
	}
	return "agy", nil
}

func (agyBinder) DetectOwnService(context.Context, OwnServiceProbe) proto.OwnServiceState {
	return proto.OwnServiceState{Agent: "agy"}
}

func agyGatewayMode(bundle proto.LaunchBundle) string {
	mode := optionStringOr(bundle.HarnessOptions, "gateway_mode", "gateway")
	if mode == "direct_byok" {
		return "direct_byok"
	}
	return "gateway"
}

func agyEffectiveProtocol(bundle proto.LaunchBundle) proto.ProtocolID {
	p := proto.NormalizeProtocolID(string(bundle.Protocol))
	if harnesspolicy.SupportsProtocol("agy", p) {
		return p
	}
	return harnesspolicy.DefaultProtocolOf("agy", bundle.BaseURL)
}

func agyWireProtocol(p proto.ProtocolID) string {
	if p == proto.ProtocolGoogleGenAI {
		return "genai"
	}
	return "openai"
}

func agyDeclaredModelIDs(bundle proto.LaunchBundle) []string {
	var ids []string
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	for _, m := range bundle.Models {
		add(m.ID)
	}
	add(bundle.DefaultModel)
	return ids
}

// Environment binds AntiGravity natively via AGY_LLM_GATEWAY_* (verified across agy models, agy -p, and agy acp
// without requiring Google OAuth), or via direct developer BYOK variables when gateway_mode == "direct_byok".
func (agyBinder) Environment(bundle proto.LaunchBundle) ([]string, []string) {
	baseEnv, keyEnv, _ := agyDirectVars()
	clear := []string{"AGY_LLM_GATEWAY_*"}
	if baseEnv != "" {
		clear = append(clear, baseEnv)
	}
	if keyEnv != "" {
		clear = append(clear, keyEnv)
	}

	if bundle.Proxy != "" {
		for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy", "ALL_PROXY", "all_proxy", "NO_PROXY", "no_proxy"} {
			if !slices.Contains(clear, k) {
				clear = append(clear, k)
			}
		}
	} else if bundle.NoProxy != "" {
		for _, k := range []string{"NO_PROXY", "no_proxy"} {
			if !slices.Contains(clear, k) {
				clear = append(clear, k)
			}
		}
	}

	protocol := agyEffectiveProtocol(bundle)
	normBase := modelproto.NormalizeBaseURL(string(protocol), bundle.BaseURL)
	var env []string

	if agyGatewayMode(bundle) == "direct_byok" {
		if rawBase := strings.TrimRight(strings.TrimSpace(bundle.BaseURL), "/"); rawBase != "" && baseEnv != "" {
			env = append(env, baseEnv+"="+rawBase)
		}
		if bundle.APIKey != "" && keyEnv != "" {
			env = append(env, keyEnv+"="+bundle.APIKey)
		}
		env = withProxyEnv(env, bundle.Proxy, bundle.NoProxy)
		env = withCustomEnv(env, bundle.Env)
		return env, clearWithCustomEnv(clear, bundle.Env)
	}

	// Native AGY_LLM_GATEWAY_* mode: works identically in agy models, agy -p, and agy acp.
	// Using AGY_LLM_GATEWAY_EXTRA_MODELS (instead of AGY_LLM_GATEWAY_MODELS) enables live gateway discovery
	// while making all declared custom models selectable with full output token limits (no 4096-token cap).
	if normBase != "" {
		env = append(env, "AGY_LLM_GATEWAY_URL="+normBase)
		env = append(env, "AGY_LLM_GATEWAY_WIRE_PROTOCOL="+agyWireProtocol(protocol))
	}
	if bundle.APIKey != "" {
		env = append(env, "AGY_LLM_GATEWAY_API_KEY="+bundle.APIKey)
	}
	if headers := formatGatewayHeaders(bundle.Headers); headers != "" {
		env = append(env, "AGY_LLM_GATEWAY_HEADERS="+headers)
	}
	if bundle.Proxy != "" {
		env = append(env, "AGY_LLM_GATEWAY_PROXY_URL="+bundle.Proxy)
	}
	if models := agyDeclaredModelIDs(bundle); len(models) > 0 {
		env = append(env, "AGY_LLM_GATEWAY_EXTRA_MODELS="+strings.Join(models, ","))
	}
	for _, tier := range []struct {
		opt string
		env string
	}{
		{"tier_pro", "AGY_LLM_GATEWAY_TIER_PRO"},
		{"tier_flash", "AGY_LLM_GATEWAY_TIER_FLASH"},
		{"tier_flash_lite", "AGY_LLM_GATEWAY_TIER_FLASH_LITE"},
	} {
		if v := optionString(bundle.HarnessOptions, tier.opt); v != "" {
			env = append(env, tier.env+"="+v)
		}
	}
	env = withProxyEnv(env, bundle.Proxy, bundle.NoProxy)
	env = withCustomEnv(env, bundle.Env)
	return env, clearWithCustomEnv(clear, bundle.Env)
}

func formatGatewayHeaders(raw string) string {
	headers := providerHeadersMap(raw)
	if len(headers) == 0 {
		return ""
	}
	names := make([]string, 0, len(headers))
	for k := range headers {
		names = append(names, k)
	}
	slices.Sort(names)
	lines := make([]string, 0, len(names))
	for _, k := range names {
		lines = append(lines, k+": "+headers[k])
	}
	return strings.Join(lines, "\n")
}

func clearWithCustomEnv(clear []string, rawEnv string) []string {
	for _, kv := range shellcmd.EnvAssignments(rawEnv) {
		if !slices.Contains(clear, kv[0]) {
			clear = append(clear, kv[0])
		}
		for _, other := range shellcmd.ProxySpellings(kv[0]) {
			if !slices.Contains(clear, other) {
				clear = append(clear, other)
			}
		}
	}
	return clear
}

var agySubcommands = []string{"acp", "models", "agent", "agents", "agentview", "changelog", "conversations", "help", "install", "login", "logout", "mcp", "mic-serve", "plugin", "plugins", "remote-control", "server", "update", "usage"}

var agyValueFlags = map[string]bool{
	"--add-dir":            true,
	"--agent":              true,
	"--conversation":       true,
	"-r":                   true,
	"--resume":             true,
	"--effort":             true,
	"--hub-port":           true,
	"-i":                   true,
	"--prompt-interactive": true,
	"--input-format":       true,
	"--json-schema":        true,
	"--log-file":           true,
	"--log-level":          true,
	"--mode":               true,
	"-m":                   true,
	"--model":              true,
	"--output-format":      true,
	"-p":                   true,
	"--print":              true,
	"--prompt":             true,
	"--print-timeout":      true,
	"--project":            true,
	"--settings":           true,
}

func agySubcommand(args []string) (string, bool) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return "", false
		}
		if strings.HasPrefix(a, "-") {
			if !strings.Contains(a, "=") && agyValueFlags[a] {
				i++
			}
			continue
		}
		if slices.Contains(agySubcommands, a) {
			return a, true
		}
		return "", false
	}
	return "", false
}

// BuildArgv constructs clean agy arguments: never passes broken --settings before acp, omits --model/--effort
// before subcommands such as acp or models (acp selects models via session/set_model), and keeps legacy
// --settings modelProvider injection strictly for direct BYOK models discovery and non-subcommand invocations.
func (agyBinder) BuildArgv(bundle proto.LaunchBundle, bc BindContext, resolvedEnv []string, resolvedEffort string) []string {
	cleanRespArgs := slices.Clone(bundle.Args)
	if subcmd, ok := agySubcommand(bc.CallerArgs); ok {
		cleanRespArgs = withoutModelArgs(cleanRespArgs)
		argv := append([]string{"agy"}, cleanRespArgs...)
		if subcmd == "models" && !hasFlagBeforeDashDash(bc.CallerArgs, "--settings") && !hasFlagBeforeDashDash(cleanRespArgs, "--settings") {
			_, keyEnv, providerName := agyDirectVars()
			useDirectSettings := agyGatewayMode(bundle) == "direct_byok" ||
				(keyEnv != "" && shellcmd.EnvValue(resolvedEnv, keyEnv) != "" && shellcmd.EnvValue(resolvedEnv, "AGY_LLM_GATEWAY_URL") == "")
			if useDirectSettings && providerName != "" {
				raw, _ := json.Marshal(map[string]any{"modelProvider": providerName})
				argv = append(argv, "--settings", string(raw))
			}
		}
		return append(argv, bc.CallerArgs...)
	}
	hasModel := hasFlagBeforeDashDash(bc.CallerArgs, "-m", "--model")
	if hasModel {
		cleanRespArgs = withoutModelArgs(cleanRespArgs)
	} else {
		hasModel = hasFlagBeforeDashDash(cleanRespArgs, "-m", "--model")
	}
	hasEffort := hasFlagBeforeDashDash(bc.CallerArgs, "--effort") || hasFlagBeforeDashDash(cleanRespArgs, "--effort")
	argv := append([]string{"agy"}, cleanRespArgs...)
	model := cmp.Or(bc.Model, bundle.DefaultModel)
	if model != "" && !hasModel {
		argv = append(argv, "--model", model)
	}
	effort := cmp.Or(bc.Effort, resolvedEffort, bundle.DefaultEffort)
	if effort != "" && !hasEffort {
		argv = append(argv, "--effort", effort)
	}
	if agyGatewayMode(bundle) == "direct_byok" && !hasFlagBeforeDashDash(bc.CallerArgs, "--settings") && !hasFlagBeforeDashDash(cleanRespArgs, "--settings") {
		_, _, providerName := agyDirectVars()
		if providerName != "" {
			raw, _ := json.Marshal(map[string]any{"modelProvider": providerName})
			argv = append(argv, "--settings", string(raw))
		}
	}
	return append(argv, bc.CallerArgs...)
}

// Overlays produces an isolated settings.json overlay for agyhost in direct_byok mode so modelProvider and
// customModels apply inside agy acp without mutating the owner's settings.json. Native AGY_LLM_GATEWAY_* mode
// uses AGY_LLM_GATEWAY_EXTRA_MODELS and requires no filesystem overlay.
func (agyBinder) Overlays(bundle proto.LaunchBundle) (map[string]any, []OverlayFile) {
	if agyGatewayMode(bundle) != "direct_byok" {
		return nil, nil
	}
	_, _, providerName := agyDirectVars()
	settingsOverlay := map[string]any{}
	if providerName != "" {
		settingsOverlay["modelProvider"] = providerName
	}
	if len(bundle.Models) > 0 {
		custom := make([]map[string]any, 0, len(bundle.Models))
		for _, m := range bundle.Models {
			entry := map[string]any{"id": m.ID}
			if m.Name != "" {
				entry["label"] = m.Name
			}
			if m.ContextWindow > 0 {
				entry["maxTokens"] = m.ContextWindow
			}
			if m.MaxOutputTokens > 0 {
				entry["maxOutputTokens"] = m.MaxOutputTokens
			}
			if m.DefaultEffort != "" {
				entry["thinkingLevel"] = m.DefaultEffort
			}
			custom = append(custom, entry)
		}
		settingsOverlay["customModels"] = custom
	}
	return settingsOverlay, nil
}

func (agyBinder) SandboxInnerCheck(_ []string, _ []string, _, _ string) *sandbox.StatusReason {
	return sandbox.NewStatusReason("node-doctor.sandbox_unmanaged_agent", i18n.Args{"agent": "agy"})
}
