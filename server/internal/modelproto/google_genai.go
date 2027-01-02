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
	return []proto.AuthScheme{proto.AuthBearer, proto.AuthAPIKey}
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
	default:
		h.Set("authorization", "Bearer "+apiKey)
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

// ParseModelsPage decodes Google GenAI's {"models":[{"name":"models/<id>","displayName":...,"inputTokenLimit":...,"outputTokenLimit":...}],"nextPageToken":...}
// into normalized maps matching Persona's model discovery field names.
func (googleGenAIDriver) ParseModelsPage(raw []byte) ([]map[string]any, string, bool, bool) {
	var body struct {
		Models        []map[string]any `json:"models"`
		NextPageToken string           `json:"nextPageToken"`
	}
	if err := json.Unmarshal(raw, &body); err != nil || body.Models == nil {
		return nil, "", false, false
	}
	out := make([]map[string]any, 0, len(body.Models))
	for _, entry := range body.Models {
		row := make(map[string]any, len(entry)+2)
		for k, v := range entry {
			row[k] = v
		}
		if name, _ := entry["name"].(string); name != "" {
			row["id"] = strings.TrimPrefix(name, "models/")
		}
		if display, _ := entry["displayName"].(string); display != "" {
			row["display_name"] = display
		}
		if inLimit, ok := entry["inputTokenLimit"]; ok {
			row["context_window"] = inLimit
		}
		if outLimit, ok := entry["outputTokenLimit"]; ok {
			row["max_output_tokens"] = outLimit
		}
		out = append(out, row)
	}
	return out, body.NextPageToken, body.NextPageToken != "", true
}
