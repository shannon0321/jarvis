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

	protocol := agyEffectiveProtocol(bundle)
	normBase := modelproto.NormalizeBaseURL(string(protocol), bundle.BaseURL)
	var env []string

	if agyGatewayMode(bundle) == "direct_byok" {
		if normBase != "" && baseEnv != "" {
			env = append(env, baseEnv+"="+normBase)
		}
		if bundle.APIKey != "" && keyEnv != "" {
			env = append(env, keyEnv+"="+bundle.APIKey)
		}
		env = withProxyEnv(env, bundle.Proxy, bundle.NoProxy)
		env = withCustomEnv(env, bundle.Env)
		return env, clearWithCustomEnv(clear, bundle.Env)
	}

	// Native AGY_LLM_GATEWAY_* mode: works identically in agy models, agy -p, and agy acp.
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
		env = append(env, "AGY_LLM_GATEWAY_MODELS="+strings.Join(models, ","))
	}
	for optKey, envKey := range map[string]string{
		"tier_pro":        "AGY_LLM_GATEWAY_TIER_PRO",
		"tier_flash":      "AGY_LLM_GATEWAY_TIER_FLASH",
		"tier_flash_lite": "AGY_LLM_GATEWAY_TIER_FLASH_LITE",
	} {
		if v := optionString(bundle.HarnessOptions, optKey); v != "" {
			env = append(env, envKey+"="+v)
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
	}
	return clear
}

var agySubcommands = []string{"acp", "models", "agent", "agents", "agentview", "changelog", "conversations", "help", "install", "login", "logout", "mcp", "plugin", "plugins", "remote-control", "server", "update", "usage"}

func isAgySubcommand(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		return slices.Contains(agySubcommands, a)
	}
	return false
}

// BuildArgv constructs clean agy arguments: never passes broken --settings before acp, and omits --model/--effort
// before subcommands such as acp or models (acp selects models via session/set_model).
func (agyBinder) BuildArgv(bundle proto.LaunchBundle, bc BindContext, _ []string, resolvedEffort string) []string {
	cleanRespArgs := slices.Clone(bundle.Args)
	if isAgySubcommand(bc.CallerArgs) {
		cleanRespArgs = withoutModelArgs(cleanRespArgs)
		return append(append([]string{"agy"}, cleanRespArgs...), bc.CallerArgs...)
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

// Overlays produces isolated settings.json and optional admin_settings.json overlays for agyhost so that:
//   - direct_byok writes modelProvider and customModels into the host's private settings.json (working in agy acp);
//   - gateway mode supplies models.list[].maxOutputTokens in an isolated admin_settings.json overlay when declared
//     models specify MaxOutputTokens > 0 (preventing agy's 4096-token default cap on unrecognized model families).
func (agyBinder) Overlays(bundle proto.LaunchBundle) (map[string]any, []OverlayFile) {
	_, _, providerName := agyDirectVars()
	var settingsOverlay map[string]any
	var files []OverlayFile

	if agyGatewayMode(bundle) == "direct_byok" {
		settingsOverlay = map[string]any{}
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

	// Gateway mode: build isolated admin_settings.json overlay when any declared model sets MaxOutputTokens or ContextWindow.
	protocol := agyEffectiveProtocol(bundle)
	normBase := modelproto.NormalizeBaseURL(string(protocol), bundle.BaseURL)
	if normBase == "" {
		return nil, nil
	}
	hasLimits := false
	list := make([]map[string]any, 0, len(bundle.Models))
	for _, m := range bundle.Models {
		if m.ID == "" {
			continue
		}
		entry := map[string]any{"modelId": m.ID}
		if m.Name != "" {
			entry["displayName"] = m.Name
		}
		if m.MaxOutputTokens > 0 {
			entry["maxOutputTokens"] = m.MaxOutputTokens
			hasLimits = true
		}
		if m.ContextWindow > 0 {
			entry["maxContextTokens"] = m.ContextWindow
			hasLimits = true
		}
		list = append(list, entry)
	}
	if !hasLimits {
		return nil, nil
	}
	doc := map[string]any{
		"gateway": map[string]any{
			"enabled":      true,
			"url":          normBase,
			"wireProtocol": agyWireProtocol(protocol),
		},
		"models": map[string]any{
			"list": list,
		},
	}
	if raw, err := json.MarshalIndent(doc, "", "  "); err == nil {
		files = append(files, OverlayFile{
			Kind:    "agy_admin_settings",
			RelPath: "admin_settings.json",
			Content: append(raw, '\n'),
			Mode:    0o600,
		})
	}
	return nil, files
}

func (agyBinder) SandboxInnerCheck(_ []string, _ []string, _, _ string) *sandbox.StatusReason {
	return sandbox.NewStatusReason("node-doctor.sandbox_unmanaged_agent", i18n.Args{"agent": "agy"})
}
