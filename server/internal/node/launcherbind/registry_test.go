package launcherbind

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/extension/sandbox"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
)

func TestAgyNativeGatewayOpenAIChatAndGenAI(t *testing.T) {
	t.Parallel()
	reg := NewRegistry(Dependencies{})
	b, ok := reg.For("agy")
	if !ok {
		t.Fatal("agy binder not registered")
	}

	// OpenAI Chat gateway mode (default for custom non-Google base URL)
	bundle := proto.LaunchBundle{
		BindingID:    "agy-gw",
		Harness:      "agy",
		Protocol:     proto.ProtocolOpenAIChat,
		BaseURL:      "https://gw.example.com/v1/chat/completions",
		APIKey:       "sk-test",
		Headers:      "X-Team: core\nX-Route: fast",
		Proxy:        "http://127.0.0.1:7890",
		DefaultModel: "custom-model-a",
		Models: []proto.ProviderModel{
			{ID: "custom-model-a", Name: "Custom A", ContextWindow: 131072, MaxOutputTokens: 16384},
			{ID: "custom-model-b"},
		},
		HarnessOptions: map[string]any{
			"tier_pro":        "custom-model-a",
			"tier_flash":      "custom-model-b",
			"tier_flash_lite": "custom-model-c",
		},
	}
	env, clear := b.Environment(bundle)
	if got := shellcmd.EnvValue(env, "AGY_LLM_GATEWAY_URL"); got != "https://gw.example.com/v1" {
		t.Fatalf("AGY_LLM_GATEWAY_URL = %q", got)
	}
	if got := shellcmd.EnvValue(env, "AGY_LLM_GATEWAY_WIRE_PROTOCOL"); got != "openai" {
		t.Fatalf("AGY_LLM_GATEWAY_WIRE_PROTOCOL = %q", got)
	}
	if got := shellcmd.EnvValue(env, "AGY_LLM_GATEWAY_API_KEY"); got != "sk-test" {
		t.Fatalf("AGY_LLM_GATEWAY_API_KEY = %q", got)
	}
	if got := shellcmd.EnvValue(env, "AGY_LLM_GATEWAY_HEADERS"); !strings.Contains(got, "X-Team: core") || !strings.Contains(got, "X-Route: fast") {
		t.Fatalf("AGY_LLM_GATEWAY_HEADERS = %q", got)
	}
	// Uses AGY_LLM_GATEWAY_EXTRA_MODELS (never AGY_LLM_GATEWAY_MODELS) so agy lifts the 4096-token cap natively.
	if got := shellcmd.EnvValue(env, "AGY_LLM_GATEWAY_EXTRA_MODELS"); got != "custom-model-a,custom-model-b" {
		t.Fatalf("AGY_LLM_GATEWAY_EXTRA_MODELS = %q", got)
	}
	if got := shellcmd.EnvValue(env, "AGY_LLM_GATEWAY_MODELS"); got != "" {
		t.Fatalf("AGY_LLM_GATEWAY_MODELS should not be set, got %q", got)
	}
	// Tier env variables must be emitted in deterministic order (pro, flash, flash_lite).
	proIdx := slices.Index(env, "AGY_LLM_GATEWAY_TIER_PRO=custom-model-a")
	flashIdx := slices.Index(env, "AGY_LLM_GATEWAY_TIER_FLASH=custom-model-b")
	liteIdx := slices.Index(env, "AGY_LLM_GATEWAY_TIER_FLASH_LITE=custom-model-c")
	if proIdx < 0 || flashIdx <= proIdx || liteIdx <= flashIdx {
		t.Fatalf("tier env vars not deterministic: %v", env)
	}
	// Clear list must strip gateway vars and all proxy spellings including ALL_PROXY/all_proxy.
	for _, wantClear := range []string{"AGY_LLM_GATEWAY_*", "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "all_proxy", "NO_PROXY", "no_proxy"} {
		if !slices.Contains(clear, wantClear) {
			t.Fatalf("clear missing %q: %v", wantClear, clear)
		}
	}

	// ACP subcommand must NOT receive --model or --settings before acp!
	acpArgv := b.BuildArgv(bundle, BindContext{CallerArgs: []string{"acp", "--log-file", "/tmp/agy.log"}}, env, "high")
	if !slices.Equal(acpArgv, []string{"agy", "acp", "--log-file", "/tmp/agy.log"}) {
		t.Fatalf("acp argv = %v", acpArgv)
	}
	// Leading option with value before acp must still recognize acp as a subcommand.
	acpWithFlagArgv := b.BuildArgv(bundle, BindContext{CallerArgs: []string{"--log-file", "/tmp/agy.log", "acp"}}, env, "high")
	if !slices.Equal(acpWithFlagArgv, []string{"agy", "--log-file", "/tmp/agy.log", "acp"}) {
		t.Fatalf("acp with leading flag argv = %v", acpWithFlagArgv)
	}
	// Prompt value that happens to equal a subcommand name ("-p models") must NOT be misclassified as subcommand!
	promptModelsArgv := b.BuildArgv(bundle, BindContext{CallerArgs: []string{"-p", "models"}}, env, "high")
	if !slices.Equal(promptModelsArgv, []string{"agy", "--model", "custom-model-a", "--effort", "high", "-p", "models"}) {
		t.Fatalf("-p models argv = %v", promptModelsArgv)
	}
	// Interactive/print invocation gets --model and --effort.
	cliArgv := b.BuildArgv(bundle, BindContext{CallerArgs: []string{"-p", "hi"}}, env, "high")
	if !slices.Equal(cliArgv, []string{"agy", "--model", "custom-model-a", "--effort", "high", "-p", "hi"}) {
		t.Fatalf("cli argv = %v", cliArgv)
	}

	// Gateway mode requires no admin_settings.json filesystem overlay.
	if overlay, files := b.Overlays(bundle); overlay != nil || len(files) != 0 {
		t.Fatalf("gateway mode Overlays = (%+v, %+v), want nil, nil", overlay, files)
	}

	// Google GenAI gateway mode strips /v1beta so agy constructs /v1beta/models/... cleanly.
	genaiBundle := proto.LaunchBundle{
		BindingID:    "agy-genai",
		Harness:      "agy",
		Protocol:     proto.ProtocolGoogleGenAI,
		BaseURL:      "https://gw.example.com/v1beta/",
		APIKey:       "sk-genai",
		DefaultModel: "model-gen",
	}
	genv, _ := b.Environment(genaiBundle)
	if got := shellcmd.EnvValue(genv, "AGY_LLM_GATEWAY_URL"); got != "https://gw.example.com" {
		t.Fatalf("genai URL = %q", got)
	}
	if got := shellcmd.EnvValue(genv, "AGY_LLM_GATEWAY_WIRE_PROTOCOL"); got != "genai" {
		t.Fatalf("genai wire protocol = %q", got)
	}
}

func TestAgyLegacyBareLauncherPreservesDirectBaseURL(t *testing.T) {
	t.Parallel()
	reg := NewRegistry(Dependencies{})
	b, _ := reg.For("agy")
	bundle := FromManagedLauncher(proto.ManagedLauncher{
		Name:    "legacy-agy",
		Agent:   "agy",
		BaseURL: "https://gw.example.com/v1",
		Env:     "HTTP_PROXY=http://127.0.0.1:8080",
	})
	env, clear := b.Environment(bundle)
	baseEnv, _, _ := agyDirectVars()
	if got := shellcmd.EnvValue(env, baseEnv); got != "https://gw.example.com/v1" {
		t.Fatalf("%s = %q, want https://gw.example.com/v1", baseEnv, got)
	}
	if !slices.Contains(clear, "HTTP_PROXY") || !slices.Contains(clear, "http_proxy") {
		t.Fatalf("custom env proxy spelling not cleared: %v", clear)
	}
}

func TestAgyDirectBYOKOverlayFixesACPSettings(t *testing.T) {
	t.Parallel()
	reg := NewRegistry(Dependencies{})
	b, _ := reg.For("agy")
	bundle := proto.LaunchBundle{
		BindingID:      "agy-byok",
		Harness:        "agy",
		Protocol:       proto.ProtocolGoogleGenAI,
		BaseURL:        "https://generativelanguage.googleapis.com",
		APIKey:         "direct-key",
		DefaultModel:   "custom-gen",
		Models:         []proto.ProviderModel{{ID: "custom-gen", Name: "Custom Gen", MaxOutputTokens: 32768}},
		HarnessOptions: map[string]any{"gateway_mode": "direct_byok"},
	}
	env, _ := b.Environment(bundle)
	baseEnv, keyEnv, providerName := agyDirectVars()
	if shellcmd.EnvValue(env, baseEnv) != "https://generativelanguage.googleapis.com" || shellcmd.EnvValue(env, keyEnv) != "direct-key" {
		t.Fatalf("direct_byok env = %v", env)
	}
	// ACP subcommand still omits --settings (overlay writes settings.json instead!).
	if got := b.BuildArgv(bundle, BindContext{CallerArgs: []string{"acp"}}, env, ""); !slices.Equal(got, []string{"agy", "acp"}) {
		t.Fatalf("direct_byok acp argv = %v", got)
	}
	overlay, _ := b.Overlays(bundle)
	if overlay["modelProvider"] != providerName {
		t.Fatalf("direct_byok overlay = %+v, want modelProvider=%q", overlay, providerName)
	}
}

func TestCodexBinderEmitsResponsesProviderAndHeaders(t *testing.T) {
	t.Parallel()
	reg := NewRegistry(Dependencies{})
	b, _ := reg.For("codex")
	bundle := proto.LaunchBundle{
		BindingID:    "codex-gw",
		Harness:      "codex",
		Protocol:     proto.ProtocolOpenAIResponses,
		BaseURL:      "https://gw.example.com/v1/responses",
		APIKey:       "sk-codex",
		Headers:      "X-Tenant: team-a",
		DefaultModel: "example-m1",
	}
	env, _ := b.Environment(bundle)
	if shellcmd.EnvValue(env, "OPENAI_BASE_URL") != "https://gw.example.com/v1" || shellcmd.EnvValue(env, "OPENAI_API_KEY") != "sk-codex" {
		t.Fatalf("codex env = %v", env)
	}
	argv := b.BuildArgv(bundle, BindContext{CallerArgs: []string{"exec", "hi"}, CodexCatalog: "https://gw.example.com/v1/models"}, env, "")
	joined := strings.Join(argv, " ")
	if !strings.Contains(joined, `wire_api="responses"`) || !strings.Contains(joined, `env_http_headers={"X-Tenant"=`) || !strings.Contains(joined, `model_catalog_url="https://gw.example.com/v1/models"`) {
		t.Fatalf("codex argv = %v", argv)
	}
}

type fakeBrandBinder struct{}

func (fakeBrandBinder) HarnessID() string { return "opencode" }
func (fakeBrandBinder) ResolveBinary(string, []string) (string, error) {
	return "/usr/local/bin/opencode", nil
}
func (fakeBrandBinder) DetectOwnService(context.Context, OwnServiceProbe) proto.OwnServiceState {
	return proto.OwnServiceState{Agent: "opencode"}
}
func (fakeBrandBinder) Environment(b proto.LaunchBundle) ([]string, []string) {
	return []string{"OPENCODE_BASE_URL=" + b.BaseURL}, nil
}
func (fakeBrandBinder) BuildArgv(b proto.LaunchBundle, bc BindContext, _ []string, _ string) []string {
	return append([]string{"opencode", "--model", b.DefaultModel}, bc.CallerArgs...)
}
func (fakeBrandBinder) Overlays(proto.LaunchBundle) (map[string]any, []OverlayFile) { return nil, nil }
func (fakeBrandBinder) SandboxInnerCheck([]string, []string, string, string) *sandbox.StatusReason {
	return nil
}

func TestPluggableFourthBrandRegistration(t *testing.T) {
	t.Parallel()
	reg := NewRegistry(Dependencies{})
	reg.Register(fakeBrandBinder{})
	b, ok := reg.For("opencode")
	if !ok {
		t.Fatal("4th brand binder not found after Register")
	}
	env, _ := b.Environment(proto.LaunchBundle{Harness: "opencode", BaseURL: "https://gw.example.com/v1", DefaultModel: "m1"})
	if !slices.Contains(env, "OPENCODE_BASE_URL=https://gw.example.com/v1") {
		t.Fatalf("4th brand env = %v", env)
	}
}
