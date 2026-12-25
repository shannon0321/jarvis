package claude

import (
	"cmp"
	"encoding/json"

	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// decodeModelCatalog is the /model menu in Claude Code's answer to initialize.
// A missing catalog is nil. An empty catalog can be distinguished from an older CLI that did not send one.
func decodeModelCatalog(raw json.RawMessage) ([]proto.AgentModel, error) {
	var catalog struct {
		Models []struct {
			Value           string   `json:"value"`
			ResolvedModel   string   `json:"resolvedModel"`
			DisplayName     string   `json:"displayName"`
			Description     string   `json:"description"`
			SupportedEffort []string `json:"supportedEffortLevels"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &catalog); err != nil {
		return nil, err
	}
	if catalog.Models == nil {
		return nil, nil
	}
	out := make([]proto.AgentModel, 0, len(catalog.Models))
	seen := make(map[string]bool, len(catalog.Models))
	for _, m := range catalog.Models {
		// Claude Code can list "default" twice when it is also the configured model.
		if m.Value == "" || seen[m.Value] {
			continue
		}
		seen[m.Value] = true
		a := proto.AgentModel{
			ID: m.Value, Name: cmp.Or(m.DisplayName, m.Value), Description: m.Description,
			Default: m.Value == "default", Efforts: modelcatalog.Efforts(m.SupportedEffort),
		}
		if m.ResolvedModel != m.Value {
			a.Resolved = m.ResolvedModel
		}
		out = append(out, a)
	}
	return out, nil
}
