package modelconfig

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The Claude profiles the main chat's new conversations can start in: Persona's own profile (the default, stored as
// none) or this computer's existing Claude Code setup. Selecting one copies nothing between profiles.
const (
	ConfigDirPrivate = "private"
	ConfigDirLegacy  = "legacy"
)

// ConfigDirs are the profiles a purpose with a profile chooses from.
func ConfigDirs() []string { return []string{ConfigDirPrivate, ConfigDirLegacy} }

// Patch is PATCH /api/v1/model-config/purposes/{id}'s body: a field left out keeps its value, null clears it.
type Patch struct {
	Revision       *int64          `json:"revision"`
	Provider       json.RawMessage `json:"provider"`
	Model          json.RawMessage `json:"model"`
	Speed          json.RawMessage `json:"speed"`
	Effort         json.RawMessage `json:"effort"`
	PermissionMode json.RawMessage `json:"permission_mode"`
	ContextPolicy  json.RawMessage `json:"context_policy"`
	// Runtime is accepted and ignored, whatever its value: an older app still sends the main chat's "cli" or
	// "agentsdk", and every assistant conversation runs on Claude Code's CLI.
	Runtime json.RawMessage `json:"runtime"`
	// ConfigDir: the main chat's profile for new conversations, private (stored as none) or legacy.
	ConfigDir json.RawMessage `json:"config_dir"`
	// Candidates: an extension's purpose only: {mode, custom}, or null for the extension's own lists.
	Candidates json.RawMessage `json:"candidates"`
}

// Apply puts the patch's binding fields on b. A different provider starts from nothing: the old provider's model,
// effort and permission mode go with it.
func (in Patch) Apply(b Binding) (Binding, error) {
	previousModel := b.Model
	if in.Provider != nil {
		var provider string
		if string(in.Provider) != "null" {
			if err := json.Unmarshal(in.Provider, &provider); err != nil {
				return b, i18n.Err("assistant-models.err_provider_type")
			}
		}
		if provider != b.Provider {
			b.Model, b.Effort, b.PermissionMode, b.Speed = "", "", "", ""
			b.ContextPolicy = nil
		}
	}
	if in.ContextPolicy != nil {
		policy, err := contextpolicy.Decode(in.ContextPolicy)
		if err != nil {
			return b, err
		}
		b.ContextPolicy = policy
		if contextpolicy.Empty(policy) {
			b.ContextPolicy = nil
		}
	}
	for _, f := range []struct {
		raw json.RawMessage
		dst *string
	}{{in.Provider, &b.Provider}, {in.Model, &b.Model}, {in.Effort, &b.Effort}, {in.Speed, &b.Speed}, {in.PermissionMode, &b.PermissionMode}, {in.ConfigDir, &b.ConfigDir}} {
		if f.raw == nil {
			continue
		}
		if string(f.raw) == "null" {
			*f.dst = ""
			continue
		}
		var v string
		if err := json.Unmarshal(f.raw, &v); err != nil {
			return b, i18n.Err("assistant-models.err_field_type")
		}
		if v == "" || strings.TrimSpace(v) != v || strings.ContainsAny(v, "\r\n\x00") || len(v) > 512 {
			return b, i18n.Err("assistant-models.err_field_invalid")
		}
		*f.dst = v
	}
	if b.Model != previousModel && in.Speed == nil {
		b.Speed = ""
	}
	if !proto.ValidSpeed(b.Speed) {
		return b, i18n.Err("assistant-models.err_speed")
	}
	if err := RefuseExternal(b); err != nil {
		return b, err
	}
	if b.ConfigDir != "" && !slices.Contains(ConfigDirs(), b.ConfigDir) {
		return b, i18n.Err("assistant-models.err_config_dir_invalid")
	}
	if b.ConfigDir == ConfigDirPrivate {
		b.ConfigDir = "" // the default, stored as none
	}
	return b, nil
}

// External: provider is an external launcher, a machine-local advertisement that is never a configurable default or
// fallback provider. Only the actual main's persisted pick, or its manager-proven clear handoff, grants it scope.
func External(provider string) bool {
	name, ok := strings.CutPrefix(provider, "launcher.")
	return ok && proto.IsExternalLauncher(name)
}

// RefuseExternal refuses a binding on an external launcher.
func RefuseExternal(b Binding) error {
	if External(b.Provider) {
		return i18n.Err("external-adapter.purpose_unsupported")
	}
	return nil
}
