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
	MaxContextWindow  int                 `json:"max_context_window"`
	EffectivePercent  int                 `json:"effective_context_window_percent"`
	AutoCompactTokens int                 `json:"auto_compact_token_limit"`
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

type codexCache struct {
	Version string             `json:"client_version"`
	Models  []CodexCachedModel `json:"models"`
}

func readCodexCache(path string) (codexCache, bool) {
	var doc codexCache
	if path == "" {
		return doc, false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return doc, false
	}
	if json.Unmarshal(b, &doc) != nil {
		return codexCache{}, false
	}
	return doc, true
}

// ContextCapability projects the model math published by the native client
// version, leaving the installed launcher's version check to catalog discovery.
func (m CodexCachedModel) ContextCapability(version string) *proto.ModelContextCapability {
	window := cmp.Or(m.ContextWindow, m.MaxContextWindow)
	if window <= 0 || m.EffectivePercent <= 0 || m.EffectivePercent > 100 {
		return nil
	}
	capacity := max(window, m.MaxContextWindow)
	out := &proto.ModelContextCapability{
		Contract: "thread_context_v1", Version: version, MeterBasis: "total",
		DefaultWindowTokens: window, UsablePercent: m.EffectivePercent,
		Window: &proto.ContextTokenRange{Min: 1, Max: capacity},
	}
	// This release defines a 90% raw-window ceiling in ModelInfo.
	if version == "0.177.3" {
		out.Evidence, out.AutoCompactPercent = "models_cache.json", 90
		out.AutoCompact = &proto.ContextTokenRange{Min: 1, Max: capacity/10*9 + capacity%10*9/10}
	} else {
		out.Reason = "launcher_version_unverified"
	}
	return out
}

// ReadCodexContextModels reads the metadata behind the app-server's exact model
// IDs. A native catalog file inherits the version of the server that loaded it.
func ReadCodexContextModels(path, nativeVersion string) (map[string]CodexCachedModel, string) {
	cache, _ := readCodexCache(path)
	version := cmp.Or(cache.Version, nativeVersion)
	out := make(map[string]CodexCachedModel, len(cache.Models))
	for _, m := range cache.Models {
		if id := m.ModelID(); id != "" && proto.ValidModelID(id) {
			out[id] = m
		}
	}
	return out, version
}

// ReadHomeModelWindows returns effective context windows from the CLI's local model cache.
func ReadHomeModelWindows(home string) map[string]int {
	cache, _ := readCodexCache(filepath.Join(home, "models_cache.json"))
	windows := make(map[string]int, len(cache.Models))
	for _, m := range cache.Models {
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
	cache, hasCache := readCodexCache(path)
	cfgModel, cfgEffort := readCodexConfigDefault(defaults)
	if !hasCache && cfgModel == "" {
		return []proto.AgentModel{}
	}
	out := make([]proto.AgentModel, 0, len(cache.Models))
	seen := map[string]bool{}
	hasDefault := false
	for _, m := range cache.Models {
		id := m.ModelID()
		if !m.Visible() || id == "" || !proto.ValidModelID(id) || seen[id] {
			continue
		}
		seen[id] = true
		row := m.Row()
		row.ContextCapability = m.ContextCapability(cache.Version)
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
	cache, ok := readCodexCache(filepath.Join(home, "models_cache.json"))
	if !ok || len(cache.Models) == 0 {
		return nil, false
	}
	models := make(map[string]CachedModelEfforts, len(cache.Models))
	for _, m := range cache.Models {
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
