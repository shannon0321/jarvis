package modelproto

import (
	"net/http"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestResolveAndNormalizeBaseURL(t *testing.T) {
	t.Parallel()
	cases := []struct {
		rawProto string
		wantID   proto.ProtocolID
		inURL    string
		wantURL  string
	}{
		{"messages", proto.ProtocolAnthropicMessages, "https://gw.example.com/v1/messages", "https://gw.example.com"},
		{"anthropic_messages", proto.ProtocolAnthropicMessages, "https://gw.example.com/prefix/v1/", "https://gw.example.com/prefix"},
		{"responses", proto.ProtocolOpenAIResponses, "https://gw.example.com/v1/responses", "https://gw.example.com/v1"},
		{"openai_responses", proto.ProtocolOpenAIResponses, "https://gw.example.com/v1", "https://gw.example.com/v1"},
		{"chat", proto.ProtocolOpenAIChat, "https://gw.example.com/v1/chat/completions", "https://gw.example.com/v1"},
		{"openai_chat", proto.ProtocolOpenAIChat, "https://gw.example.com/v1/", "https://gw.example.com/v1"},
		{"genai", proto.ProtocolGoogleGenAI, "https://gw.example.com/v1beta/", "https://gw.example.com"},
		{"google_genai", proto.ProtocolGoogleGenAI, "https://gw.example.com/v1/", "https://gw.example.com"},
	}
	for _, tc := range cases {
		d, ok := Resolve(tc.rawProto)
		if !ok || d.ID() != tc.wantID {
			t.Fatalf("Resolve(%q) = (%v, %v), want %q", tc.rawProto, d, ok, tc.wantID)
		}
		if got := d.NormalizeBaseURL(tc.inURL); got != tc.wantURL {
			t.Errorf("%s NormalizeBaseURL(%q) = %q, want %q", tc.wantID, tc.inURL, got, tc.wantURL)
		}
	}
}

func TestOpenAIResponsesUsesBearerOnly(t *testing.T) {
	t.Parallel()
	d, _ := For(proto.ProtocolOpenAIResponses)
	h := http.Header{}
	d.ApplyHeaders(h, "", "sk-example", true)
	if h.Get("authorization") != "Bearer sk-example" || h.Get("x-api-key") != "" {
		t.Fatalf("unexpected headers: %+v", h)
	}
}

func TestGoogleGenAIProbeAndDiscovery(t *testing.T) {
	t.Parallel()
	d, _ := For(proto.ProtocolGoogleGenAI)
	if got := d.ModelsEndpoint("https://gw.example.com/v1beta"); got != "https://gw.example.com/v1beta/models?pageSize=1000" {
		t.Fatalf("ModelsEndpoint = %q", got)
	}
	if got := d.Endpoint("https://gw.example.com", d.ProbePath("models/example-m1")); got != "https://gw.example.com/v1beta/models/example-m1:generateContent" {
		t.Fatalf("Probe endpoint = %q", got)
	}
	h := http.Header{}
	d.ApplyHeaders(h, proto.AuthAPIKey, "gm-key", true)
	if h.Get("x-goog-api-key") != "gm-key" || h.Get("authorization") != "" {
		t.Fatalf("APIKey headers = %+v", h)
	}
	h = http.Header{}
	d.ApplyHeaders(h, proto.AuthBearer, "sk-key", true)
	if h.Get("authorization") != "Bearer sk-key" || h.Get("x-goog-api-key") != "" {
		t.Fatalf("Bearer headers = %+v", h)
	}
	entries, next, more, ok := d.ParseModelsPage([]byte(`{"models":[{"name":"models/example-m1","displayName":"Example M1","inputTokenLimit":1048576,"outputTokenLimit":65536}],"nextPageToken":"tok2"}`))
	if !ok || !more || next != "tok2" || len(entries) != 1 || entries[0]["id"] != "example-m1" || entries[0]["display_name"] != "Example M1" {
		t.Fatalf("ParseModelsPage = (%+v, %q, %v, %v)", entries, next, more, ok)
	}
	if !d.VerifyProbeBody(strings.NewReader(`{"candidates":[{"content":{"parts":[{"text":"pong"}]}}]}`)) {
		t.Fatal("expected valid GenAI probe response to verify")
	}
	if d.VerifyProbeBody(strings.NewReader(`{"error":{"message":"bad"}}`)) {
		t.Fatal("expected GenAI error response to fail verification")
	}
}
