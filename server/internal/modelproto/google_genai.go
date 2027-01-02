package modelproto

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type googleGenAIDriver struct{}

func (googleGenAIDriver) ID() proto.ProtocolID    { return proto.ProtocolGoogleGenAI }
func (googleGenAIDriver) LegacyAliases() []string { return []string{"genai"} }
func (googleGenAIDriver) DisplayName() string     { return "Google GenAI" }

func (googleGenAIDriver) NormalizeBaseURL(raw string) string {
	return proto.APIBaseURL(raw, string(proto.ProtocolGoogleGenAI))
}

func (googleGenAIDriver) SupportedAuth() []proto.AuthScheme {
	return []proto.AuthScheme{proto.AuthBearer, proto.AuthAPIKey, proto.AuthAuto}
}

func (googleGenAIDriver) DefaultAuth() proto.AuthScheme { return proto.AuthBearer }

func (googleGenAIDriver) ApplyHeaders(h http.Header, scheme proto.AuthScheme, apiKey string, hasBody bool) {
	if hasBody {
		h.Set("content-type", "application/json")
	}
	if apiKey == "" {
		return
	}
	switch scheme {
	case proto.AuthAPIKey:
		h.Set("x-goog-api-key", apiKey)
	case proto.AuthBearer:
		h.Set("authorization", "Bearer "+apiKey)
	default:
		h.Set("authorization", "Bearer "+apiKey)
		h.Set("x-goog-api-key", apiKey)
	}
}

func (d googleGenAIDriver) Endpoint(baseURL, path string) string {
	return d.NormalizeBaseURL(baseURL) + "/v1beta/" + strings.TrimPrefix(path, "/")
}

func (d googleGenAIDriver) ModelsEndpoint(baseURL string) string {
	return d.Endpoint(baseURL, "models?pageSize=1000")
}

func (googleGenAIDriver) CapabilityProtocol() string { return "genai" }

func (googleGenAIDriver) ProbePath(model string) string {
	id := strings.TrimPrefix(strings.TrimSpace(model), "models/")
	return "models/" + url.PathEscape(id) + ":generateContent"
}

func (googleGenAIDriver) BuildProbePayload(_ string) map[string]any {
	return map[string]any{
		"contents":         []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": "ping"}}}},
		"generationConfig": map[string]any{"maxOutputTokens": 1},
	}
}

func (googleGenAIDriver) VerifyProbeBody(body io.Reader) bool {
	raw, err := io.ReadAll(io.LimitReader(body, 256<<10))
	if err != nil {
		return false
	}
	var resp struct {
		Candidates []json.RawMessage `json:"candidates"`
		Error      json.RawMessage   `json:"error"`
	}
	if json.Unmarshal(raw, &resp) != nil {
		return false
	}
	return (len(resp.Error) == 0 || string(resp.Error) == "null") && len(resp.Candidates) > 0
}
