package assistantrt

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	bypassHookTag       = "--persona-extension=agent-bypass-allow"
	legacyBypassHookTag = "--persona-extension=claude-bypass-allow"
)

type ProfileSource struct {
	SettingsPath  string
	Authoritative bool
}

type ProfileSettings interface {
	ProfileSources() []ProfileSource
	ReadProfileSettings(path string) (map[string]any, error)
	WriteProfileSettings(path string, body []byte) error
	IgnoredProfileSource(path string, err error)
}

// ProfileSeeder serializes first-start seeding across conversations. Its zero value is ready to use.
type ProfileSeeder struct{ mu sync.Mutex }

// Prepare creates the selected profile. Nonempty profiles keep their settings, while empty profiles retry a failed seed.
func (p *ProfileSeeder) Prepare(configPath string, settings ProfileSettings) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, statErr := os.Stat(configPath)
	created := errors.Is(statErr, os.ErrNotExist)
	if err := os.MkdirAll(configPath, 0o700); err != nil {
		return err
	}
	if !created {
		entries, err := os.ReadDir(configPath)
		if err != nil {
			return err
		}
		if len(entries) != 0 {
			return nil
		}
	}
	if err := seedAssistantBypassHook(configPath, settings); err != nil {
		if created {
			_ = os.Remove(configPath) // empty after a failed atomic write: the next start can claim it again
		}
		return err // abort this start; a later one retries instead of running unprotected and making the profile nonempty
	}
	return nil
}

// seedAssistantBypassHook gives a newly created assistant profile the
// extension's existing opt-in entry before Claude reads hooks at first startup.
// The extension owns later reconciliation and rewrites the entry with the new
// profile's --config-dir. Until then the source directory is the right policy
// context: this directory was just created and has no local ask/deny rules.
//
// Nonempty existing profiles never come here (Prepare). No
// readable source entry means no file. The default directory and ~/.claude are
// authoritative: an unreadable one aborts the start when no later source supplies
// the tagged opt-in. An unrelated profile or session directory is logged and
// skipped instead, so its unrelated typo cannot block every new profile.
// Only the tagged entries are copied: other hooks, credentials, modes and
// settings stay out of the private profile, and the source file is not changed.
func seedAssistantBypassHook(configPath string, store ProfileSettings) error {
	var sourceReadErr error
	for _, source := range store.ProfileSources() {
		settings, err := store.ReadProfileSettings(source.SettingsPath)
		if err != nil {
			if !source.Authoritative {
				store.IgnoredProfileSource(source.SettingsPath, err)
				continue
			}
			if sourceReadErr == nil {
				sourceReadErr = err
			}
			continue
		}
		groups := taggedAssistantBypassGroups(settings)
		if len(groups) == 0 {
			continue
		}
		body, err := json.MarshalIndent(map[string]any{
			"hooks": map[string]any{"PermissionRequest": groups},
		}, "", "  ")
		if err != nil {
			return err
		}
		return store.WriteProfileSettings(filepath.Join(configPath, "settings.json"), append(body, '\n'))
	}
	return sourceReadErr
}

// taggedAssistantBypassGroups clones only the groups and entries belonging to
// the extension. A user's unrelated hook beside one in the same matcher group
// is neither copied nor removed from the source.
func taggedAssistantBypassGroups(settings map[string]any) []any {
	hooks, _ := settings["hooks"].(map[string]any)
	groups, _ := hooks["PermissionRequest"].([]any)
	var out []any
	for _, raw := range groups {
		group, _ := raw.(map[string]any)
		entries, _ := group["hooks"].([]any)
		var owned []any
		for _, rawEntry := range entries {
			entry, _ := rawEntry.(map[string]any)
			command, _ := entry["command"].(string)
			if isAssistantBypassHookCommand(command) {
				owned = append(owned, rawEntry)
			}
		}
		if len(owned) == 0 {
			continue
		}
		clone := make(map[string]any, len(group))
		for key, value := range group {
			clone[key] = value
		}
		clone["hooks"] = owned
		out = append(out, clone)
	}
	return out
}

func isAssistantBypassHookCommand(command string) bool {
	command = strings.TrimSpace(command)
	return strings.HasSuffix(command, bypassHookTag) || strings.HasSuffix(command, legacyBypassHookTag)
}
