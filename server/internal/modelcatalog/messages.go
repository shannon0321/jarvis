package modelcatalog

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/modelhttp"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// MessagesMetadata overlays the limits and capabilities declared by a Messages gateway.
// Missing effort metadata and an explicit negative declaration have distinct meanings.
func MessagesMetadata(fields map[string]json.RawMessage, m *proto.ProviderModel) bool {
	// Only the Messages pair disambiguates max_tokens from a context limit.
	var window, output int
	if json.Unmarshal(fields["max_input_tokens"], &window) == nil && window > 0 {
		m.ContextWindow = window
		if json.Unmarshal(fields["max_tokens"], &output) == nil && output > 0 {
			m.MaxOutputTokens = output
		}
	}
	var caps struct {
		Image  struct{ Supported *bool } `json:"image_input"`
		Effort map[string]json.RawMessage
	}
	if json.Unmarshal(fields["capabilities"], &caps) != nil {
		return false
	}
	if caps.Image.Supported != nil {
		m.ImageInput = caps.Image.Supported
	}
	var supported *bool
	if json.Unmarshal(caps.Effort["supported"], &supported) != nil || supported == nil {
		return false
	}
	if !*supported {
		m.NoEffort = true
		m.Efforts, m.AllEfforts, m.DefaultEffort = nil, nil, ""
		return true
	}
	var levels []string
	for _, level := range proto.EffortLevels {
		var value struct{ Supported bool }
		if json.Unmarshal(caps.Effort[level], &value) == nil && value.Supported {
			levels = append(levels, level)
		}
	}
	m.NoEffort = false
	if len(levels) > 0 {
		m.Efforts, m.AllEfforts = levels, levels
		if !slices.Contains(levels, m.DefaultEffort) {
			m.DefaultEffort = ""
		}
	}
	return true
}

type MessageModel struct {
	proto.ProviderModel
	Description string
}

// MessagesModels only sends credentials owned by the selected launcher.
func MessagesModels(ctx context.Context, client *http.Client, base string, ours map[string]string) []MessageModel {
	if ours["ANTHROPIC_AUTH_TOKEN"] == "" && ours["ANTHROPIC_API_KEY"] == "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/models?limit=1000", nil)
	if err != nil {
		return nil
	}
	return ReadMessagesModels(req, client, ours)
}

// ReadMessagesModels applies Messages headers and projects native capabilities.
func ReadMessagesModels(req *http.Request, client *http.Client, ours map[string]string) []MessageModel {
	token, key := ours["ANTHROPIC_AUTH_TOKEN"], ours["ANTHROPIC_API_KEY"]
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if key != "" {
		req.Header.Set("x-api-key", key)
	}
	req.Header.Set("anthropic-version", "2023-06-01")
	for _, line := range strings.Split(ours["ANTHROPIC_CUSTOM_HEADERS"], "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), ":"); ok && strings.TrimSpace(k) != "" {
			req.Header.Set(strings.TrimSpace(k), strings.TrimSpace(v))
		}
	}
	modelhttp.SetDefaultUserAgent(req.Header)
	modelhttp.SetOpenCodeSession(req.Header, req.URL.String(), "")
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return nil
	}

	var body struct{ Data []map[string]json.RawMessage }
	if json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&body) != nil {
		return nil
	}
	var rows []MessageModel
	for _, fields := range body.Data {
		var m MessageModel
		if json.Unmarshal(fields["id"], &m.ID) != nil || !proto.ValidModelID(m.ID) {
			continue
		}
		_ = json.Unmarshal(fields["display_name"], &m.Name)
		_ = json.Unmarshal(fields["description"], &m.Description)
		MessagesMetadata(fields, &m.ProviderModel)
		rows = append(rows, m)
	}
	return rows
}

// Verified intersects approved models with a fresh catalog. Limits are
// process-wide, so changing them requires a new approved snapshot.
func Verified(approved []proto.ProviderModel, live []MessageModel) []proto.ProviderModel {
	byID := make(map[string]MessageModel, len(live))
	for _, m := range live {
		byID[m.ID] = m
	}
	var rows []proto.ProviderModel
	for _, p := range approved {
		m, ok := byID[p.ID]
		if !ok || m.ContextWindow != p.ContextWindow || m.MaxOutputTokens != p.MaxOutputTokens || m.NoEffort != p.NoEffort || !slices.Equal(m.Efforts, p.Efforts) {
			continue
		}
		rows = append(rows, p)
	}
	return rows
}
