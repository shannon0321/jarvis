package harnesspolicy

import (
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestDescriptorsCoverAllEnginesAndDirectAPI(t *testing.T) {
	t.Parallel()
	descs := Descriptors()
	ids := make([]string, 0, len(descs))
	for _, d := range descs {
		ids = append(ids, d.ID)
		if d.DisplayName == "" {
			t.Errorf("%s: empty display name", d.ID)
		}
		if len(d.SupportedProtocols) == 0 {
			t.Errorf("%s: no supported protocols", d.ID)
		}
		if !slices.Contains(d.SupportedProtocols, d.DefaultProtocol) {
			t.Errorf("%s: default protocol %q not in supported %v", d.ID, d.DefaultProtocol, d.SupportedProtocols)
		}
		if d.DefaultOwnService != proto.OwnServiceUse {
			t.Errorf("%s: default own_service = %q, want %q", d.ID, d.DefaultOwnService, proto.OwnServiceUse)
		}
	}
	for _, want := range []string{"claude", "codex", "agy", DirectAPIHarnessID} {
		if !slices.Contains(ids, want) {
			t.Fatalf("Descriptors() = %v, missing %q", ids, want)
		}
	}
}

func TestProtocolCompatibilityAndDefaults(t *testing.T) {
	t.Parallel()
	if !SupportsProtocol("claude", proto.ProtocolAnthropicMessages) || SupportsProtocol("claude", proto.ProtocolOpenAIResponses) {
		t.Fatal("claude protocol support mismatch")
	}
	if !SupportsProtocol("codex", proto.ProtocolOpenAIResponses) || SupportsProtocol("codex", proto.ProtocolOpenAIChat) {
		t.Fatal("codex must accept openai_responses and reject openai_chat")
	}
	if !SupportsProtocol("agy", proto.ProtocolOpenAIChat) || !SupportsProtocol("agy", proto.ProtocolGoogleGenAI) || SupportsProtocol("agy", proto.ProtocolAnthropicMessages) {
		t.Fatal("agy must accept openai_chat and google_genai and reject anthropic_messages")
	}
	if got := DefaultProtocolOf("agy", "https://gateway.example.com/v1"); got != proto.ProtocolOpenAIChat {
		t.Fatalf("agy custom gateway default = %q, want %q", got, proto.ProtocolOpenAIChat)
	}
	if got := DefaultProtocolOf("agy", "https://generativelanguage.googleapis.com"); got != proto.ProtocolGoogleGenAI {
		t.Fatalf("agy google host default = %q, want %q", got, proto.ProtocolGoogleGenAI)
	}
	if d, ok := ResolveHarness("api", ""); !ok || d.ID != DirectAPIHarnessID {
		t.Fatalf("ResolveHarness(api, '') = (%+v, %v), want direct_api", d, ok)
	}
	if d, ok := ResolveHarness("", ""); !ok || d.ID != "claude" {
		t.Fatalf("ResolveHarness('', '') = (%+v, %v), want claude", d, ok)
	}
}

func TestValidateHarnessOptions(t *testing.T) {
	t.Parallel()
	if issues := ValidateHarnessOptions("agy", map[string]any{"gateway_mode": "gateway", "tier_pro": "example-pro"}); len(issues) != 0 {
		t.Fatalf("valid agy options rejected: %+v", issues)
	}
	issues := ValidateHarnessOptions("agy", map[string]any{"gateway_mode": "invalid", "bogus": true})
	if len(issues) != 2 {
		t.Fatalf("want 2 issues, got %+v", issues)
	}
}
