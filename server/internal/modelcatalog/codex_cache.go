package modelcatalog

import (
	"bufio"
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type CodexCachedModel struct {
	Slug              string              `json:"slug"`
	Model             string              `json:"model"`
	ID                string              `json:"id"`
	DisplayName       string              `json:"display_name"`
	DisplayNameCamel  string              `json:"displayName"`
	Description       string              `json:"description"`
	Visibility        string              `json:"visibility"`
	Hidden            bool                `json:"hidden"`
	IsDefault         bool                `json:"isDefault"`
	ContextWindow     int                 `json:"context_window"`
	EffectivePercent  int                 `json:"effective_context_window_percent"`
	DefaultLevel      string              `json:"default_reasoning_level"`
	DefaultLevelCamel string              `json:"defaultReasoningEffort"`
	ServiceTiers      []proto.ServiceTier `json:"service_tiers"`
	ServiceTiersCamel []proto.ServiceTier `json:"serviceTiers"`
	Levels            []struct {
		Effort string `json:"effort"`
	} `json:"supported_reasoning_levels"`
	LevelsCamel []struct {
		Effort string `json:"reasoningEffort"`
		Level  string `json:"effort"`
	} `json:"supportedReasoningEfforts"`
}

// row is m as the pickers list it.
func (m CodexCachedModel) Row() proto.AgentModel {
	levels, def, tiers := m.Efforts()
	id := m.ModelID()
	return proto.AgentModel{ID: id, Name: strings.TrimSpace(cmp.Or(m.DisplayName, m.DisplayNameCamel, id)),
		Description: strings.TrimSpace(m.Description), Default: m.IsDefault, Efforts: levels, DefaultEffort: def, ServiceTiers: tiers}
}

func (m CodexCachedModel) ModelID() string {
	return strings.TrimSpace(cmp.Or(m.Slug, m.Model, m.ID))
}

func (m CodexCachedModel) Visible() bool {
	if m.Hidden {
		return false
	}
	return m.Visibility == "" || m.Visibility == "list"
}

func (m CodexCachedModel) Efforts() (levels []string, def string, tiers []proto.ServiceTier) {
	if m.Levels != nil || m.LevelsCamel != nil {
		levels = []string{}
	}
	for _, x := range m.Levels {
		if e := strings.TrimSpace(x.Effort); e != "" && !slices.Contains(levels, e) {
			levels = append(levels, e)
		}
	}
	for _, x := range m.LevelsCamel {
		if e := strings.TrimSpace(cmp.Or(x.Effort, x.Level)); e != "" && !slices.Contains(levels, e) {
			levels = append(levels, e)
		}
	}
	def = strings.TrimSpace(cmp.Or(m.DefaultLevel, m.DefaultLevelCamel))

	tiers = m.ServiceTiers
	if len(tiers) == 0 {
		tiers = m.ServiceTiersCamel
	}
	return levels, def, tiers
}

func readCodexCacheEntries(path string) ([]CodexCachedModel, bool) {
	if path == "" {
		return nil, false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var doc struct {
		Models []CodexCachedModel `json:"models"`
	}
	if json.Unmarshal(b, &doc) != nil {
		return nil, false
	}
	return doc.Models, true
}

// ReadHomeModelWindows returns effective context windows from the CLI's local model cache.
func ReadHomeModelWindows(home string) map[string]int {
	entries, _ := readCodexCacheEntries(filepath.Join(home, "models_cache.json"))
	windows := make(map[string]int, len(entries))
	for _, m := range entries {
		if id := m.ModelID(); proto.ValidModelID(id) && m.ContextWindow > 0 {
			window := m.ContextWindow
			if percent := m.EffectivePercent; percent > 0 && percent < 100 {
				window = window/100*percent + window%100*percent/100
			}
			windows[id] = window
		}
	}
	return windows
}

// readCodexConfigDefault reads top-level `model` and `model_reasoning_effort` from <home>/config.toml without touching it.
func readCodexConfigDefault(path string) (model, effort string) {
	if path == "" {
		return "", ""
	}
	f, err := os.Open(path)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			break // only top-level keys before the first table header
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		if idx := strings.IndexByte(v, '#'); idx >= 0 {
			// Strip trailing comment outside quotes when simple.
			if strings.Count(v[:idx], `"`)%2 == 0 && strings.Count(v[:idx], `'`)%2 == 0 {
				v = v[:idx]
			}
		}
		v = strings.TrimSpace(v)
		v = strings.Trim(v, `"'`)
		switch k {
		case "model":
			if proto.ValidModelID(v) {
				model = v
			}
		case "model_reasoning_effort":
			effort = v
		}
	}
	return model, effort
}

// readCodexHomeModels reads visible models from <home>/models_cache.json and <home>/config.toml as a local fallback when
// `codex app-server` model/list is unavailable or empty. Full provider-prefixed slugs (e.g. acme/gpt-5-codex) are kept.
func CodexCacheModels(path, defaults string) []proto.AgentModel {
	entries, hasCache := readCodexCacheEntries(path)
	cfgModel, cfgEffort := readCodexConfigDefault(defaults)
	if !hasCache && cfgModel == "" {
		return []proto.AgentModel{}
	}
	out := make([]proto.AgentModel, 0, len(entries))
	seen := map[string]bool{}
	hasDefault := false
	for _, m := range entries {
		id := m.ModelID()
		if !m.Visible() || id == "" || !proto.ValidModelID(id) || seen[id] {
			continue
		}
		seen[id] = true
		row := m.Row()
		row.Default = cfgModel != "" && id == cfgModel
		hasDefault = hasDefault || row.Default
		out = append(out, row)
	}
	if cfgModel != "" && !seen[cfgModel] {
		def := cfgEffort
		out = slices.Insert(out, 0, proto.AgentModel{
			ID:            cfgModel,
			Name:          cfgModel,
			Default:       true,
			DefaultEffort: def,
		})
		hasDefault = true
	}
	if !hasDefault && len(out) > 0 {
		out[0].Default = true
	}
	return out
}

// readCodexHomeModelEfforts reads effort metadata (including hidden models) from <home>/models_cache.json.
func ReadHomeModelEfforts(home string) (map[string]CachedModelEfforts, bool) {
	entries, ok := readCodexCacheEntries(filepath.Join(home, "models_cache.json"))
	if !ok || len(entries) == 0 {
		return nil, false
	}
	models := make(map[string]CachedModelEfforts, len(entries))
	for _, m := range entries {
		levels, def, tiers := m.Efforts()
		for _, k := range []string{strings.TrimSpace(m.Slug), strings.TrimSpace(m.Model), strings.TrimSpace(m.ID)} {
			if k != "" {
				models[k] = CachedModelEfforts{Levels: levels, Default: def, Tiers: tiers}
			}
		}
	}
	return models, len(models) > 0
}

type CachedModelEfforts struct {
	Levels  []string
	Default string
	Tiers   []proto.ServiceTier
}
