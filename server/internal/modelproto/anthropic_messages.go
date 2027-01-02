package modelproto

import (
	"io"
	"net/http"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type anthropicMessagesDriver struct{}

func (anthropicMessagesDriver) ID() proto.ProtocolID    { return proto.ProtocolAnthropicMessages }
func (anthropicMessagesDriver) LegacyAliases() []string { return []string{"messages"} }
func (anthropicMessagesDriver) DisplayName() string     { return "Anthropic Messages" }

func (anthropicMessagesDriver) NormalizeBaseURL(raw string) string {
	return proto.MessagesBaseURL(raw)
}

func (anthropicMessagesDriver) SupportedAuth() []proto.AuthScheme {
	return []proto.AuthScheme{proto.AuthAPIKey, proto.AuthBearer, proto.AuthAuto}
}

func (anthropicMessagesDriver) DefaultAuth() proto.AuthScheme { return proto.AuthAPIKey }

func (anthropicMessagesDriver) ApplyHeaders(h http.Header, scheme proto.AuthScheme, apiKey string, hasBody bool) {
	if h.Get("anthropic-version") == "" {
		h.Set("anthropic-version", "2023-06-01")
	}
	if hasBody {
		h.Set("content-type", "application/json")
	}
	if apiKey == "" {
		return
	}
	switch scheme {
	case proto.AuthBearer:
		h.Set("authorization", "Bearer "+apiKey)
	case proto.AuthAPIKey:
		h.Set("x-api-key", apiKey)
	default:
		h.Set("x-api-key", apiKey)
		h.Set("authorization", "Bearer "+apiKey)
	}
}

func (d anthropicMessagesDriver) Endpoint(baseURL, path string) string {
	return d.NormalizeBaseURL(baseURL) + "/v1/" + path
}

func (d anthropicMessagesDriver) ModelsEndpoint(baseURL string) string {
	return d.Endpoint(baseURL, "models")
}

func (anthropicMessagesDriver) CapabilityProtocol() string { return "messages" }
func (anthropicMessagesDriver) ProbePath(string) string    { return "messages" }

func (anthropicMessagesDriver) BuildProbePayload(model string) map[string]any {
	return map[string]any{
		"model":      model,
		"max_tokens": 1,
		"messages":   []any{map[string]any{"role": "user", "content": "ping"}},
	}
}

func (anthropicMessagesDriver) VerifyProbeBody(body io.Reader) bool {
	_, _ = io.Copy(io.Discard, io.LimitReader(body, 64<<10))
	return true
}
