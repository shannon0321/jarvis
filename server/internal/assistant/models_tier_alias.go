package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	modeldomain "github.com/shannon0321/jarvis/server/internal/assistant/models"
)

var errModelRecordEnumeration = errors.New("the store cannot enumerate model configuration")

type tierAliasMigration struct {
	service  *Service
	ctx      context.Context
	provider string
	moved    map[string]string
	current  map[string]modelRecord
	hidden   []string
	hiddenOK bool
}

func modelRecordKeyID(key string) (string, bool) {
	for _, prefix := range []string{modelOverrideKeyPrefix, modelKeyPrefix} {
		if id, ok := strings.CutPrefix(key, prefix); ok && id != "" {
			return id, true
		}
	}
	return "", false
}

// isRetiredModelPurpose reports built-in purpose IDs that were removed and may still exist in older persisted stores.
func isRetiredModelPurpose(id string) bool {
	switch id {
	case "inbox.triage", "inbox.draft", "agent.delegate", "agent.triage", "inbox.judge", "info.tag",
		"capture.sort", "agent.title", "assistant.title", "assistant.route", "suggest.next",
		"kb.compress", "kb.project", "kb.dedupe", "kb.items", "kb.moments":
		return true
	}
	return false
}

// tierAliasPurpose is the static inheritance rule for a persisted purpose. Disabled and deleted extensions and tasks
// keep their records, so migration cannot depend on their current catalogs.
func tierAliasPurpose(id string) (ModelPurpose, bool) {
	for _, p := range modelPurposes {
		if p.ID == id {
			return p, true
		}
	}
	if isRetiredModelPurpose(id) {
		return ModelPurpose{ID: id, Kind: "api", Parent: "kb"}, true
	}
	if isTaskPurpose(id) {
		return ModelPurpose{ID: id, Kind: "launcher", Parent: "assistant"}, true
	}
	if isExtensionPurpose(id) {
		return ModelPurpose{ID: id, Kind: "api", Parent: "kb"}, true
	}
	if strings.HasPrefix(id, "plugin.") {
		return ModelPurpose{ID: id, Kind: "plugin"}, true
	}
	return ModelPurpose{}, false
}

// providerFor resolves only the provider, using a profile's bindings before the current records where the profile has
// one. Model and effort defaults do not affect whether an alias belongs to the Chat provider being changed.
func (m *tierAliasMigration) providerFor(id string, overlay map[string]ModelBinding, visiting map[string]bool) (string, error) {
	if visiting[id] {
		return "", fmt.Errorf("model purpose %s has an inheritance cycle", id)
	}
	visiting[id] = true
	defer delete(visiting, id)

	var binding ModelBinding
	if b, ok := overlay[id]; ok {
		binding = b
	} else if r, ok := m.current[id]; ok {
		binding = r.Binding
	}
	if binding.Provider != "" {
		return binding.Provider, nil
	}
	p, ok := tierAliasPurpose(id)
	if !ok {
		return "", fmt.Errorf("model purpose %s has no persisted inheritance rule", id)
	}
	if p.Parent != "" {
		return m.providerFor(p.Parent, overlay, visiting)
	}
	if p.Kind == "api" {
		legacy := "legacy.ai"
		if p.ID == "kb" {
			legacy = "legacy.kb"
		}
		if m.service.legacyModelConfig(m.ctx, legacy).BaseURL != "" {
			return legacy, nil
		}
		if !m.hiddenOK {
			hidden, err := m.service.readHiddenLaunchers(m.ctx)
			if err != nil {
				return "", err
			}
			m.hidden, m.hiddenOK = hidden, true
		}
		stored, known := m.service.storedLaunchersKnown(m.ctx)
		if !known {
			return "", errManagedLaunchersRead
		}
		return launcherProvider(fallbackAPIProviderFrom(stored, m.hidden)), nil
	}
	if p.ID == "assistant" {
		settings, ok := m.service.savedSettings(m.ctx)
		if !ok {
			return "", errors.New("the assistant's settings could not be read")
		}
		return launcherProvider(m.service.effective(m.ctx, settings).Launcher), nil
	}
	if p.Kind == "launcher" {
		return "launcher.claude", nil
	}
	return p.ID, nil
}

func (m *tierAliasMigration) binding(id string, binding ModelBinding) (ModelBinding, bool, error) {
	alias, ok := modeldomain.APITierAliasKey(binding.Model)
	if !ok || m.moved[alias] == "" {
		return binding, false, nil
	}
	if binding.Provider != m.provider {
		if binding.Provider != "" {
			return binding, false, nil
		}
		provider, err := m.providerFor(id, map[string]ModelBinding{id: binding}, map[string]bool{})
		if err != nil {
			return binding, false, err
		}
		if provider != m.provider {
			return binding, false, nil
		}
	}
	binding.Model = m.moved[alias]
	return binding, true, nil
}

func sameTierAliasTargets(a, b storedLauncher) bool {
	return a.OpusModel == b.OpusModel && a.SonnetModel == b.SonnetModel && a.HaikuModel == b.HaikuModel &&
		a.SmallModel == b.SmallModel && a.FableModel == b.FableModel
}

// movedTierAliases are the aliases next no longer resolves as old did, each with the model old gave it.
func movedTierAliases(old, next storedLauncher) map[string]string {
	moved := map[string]string{}
	for _, alias := range modeldomain.APITierAliases() {
		before, err := modeldomain.ResolveAPITierAlias(old.ManagedLauncher, alias)
		if err != nil {
			continue
		}
		if after, err := modeldomain.ResolveAPITierAlias(next.ManagedLauncher, alias); err != nil || after != before {
			moved[alias] = before
		}
	}
	return moved
}

// migrateTierAliases keeps every persisted binding callable when a Chat save removes the tier fields it uses: the
// records to write with the save. All of them are read; any failure aborts before the caller's single transaction. The caller holds models.mu and supplies the candidate post-save managed-launcher snapshot in ctx.
func (s *Service) migrateTierAliases(ctx context.Context, old storedLauncher, next *storedLauncher) (map[string]any, error) {
	moved := movedTierAliases(old, *next)
	if sameTierAliasTargets(old, *next) {
		return nil, nil // no binding can resolve differently
	}
	if alias, ok := modeldomain.APITierAliasKey(next.Model); ok && moved[alias] != "" {
		next.Model = moved[alias]
	}

	store, ok := s.store().(settingsPrefixStore)
	if !ok {
		return nil, errModelRecordEnumeration
	}
	raw, err := store.SettingsPrefix(ctx, modelKeyPrefix)
	if err != nil {
		return nil, err
	}
	type record struct {
		key, id string
		value   modelRecord
	}
	records := make([]record, 0, len(raw))
	migration := tierAliasMigration{service: s, ctx: ctx, provider: launcherProvider(old.Name), moved: moved, current: map[string]modelRecord{}}
	for _, key := range slices.Sorted(maps.Keys(raw)) {
		var value modelRecord
		if err := json.Unmarshal(raw[key], &value); err != nil {
			return nil, fmt.Errorf("read %s: %w", key, err)
		}
		id, ok := modelRecordKeyID(key)
		if !ok {
			continue
		}
		records = append(records, record{key: key, id: id, value: value})
		if key == modelRecordKey(id) {
			migration.current[id] = value
		}
	}

	writes := map[string]any{}
	for _, record := range records {
		binding, changed, err := migration.binding(record.id, record.value.Binding)
		if err != nil {
			return nil, err
		}
		if changed {
			record.value.Binding = binding
			record.value.Revision++
			writes[record.key] = record.value
		}
	}
	return writes, nil
}
