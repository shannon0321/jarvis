package harness

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Setting is one editable option in a CLI's native configuration.
type Setting struct {
	Key          string   `json:"key"`
	Title        string   `json:"title"`
	Detail       string   `json:"detail"`
	Type         string   `json:"type"` // bool | enum | string
	Options      []string `json:"options,omitempty"`
	Default      any      `json:"default"`
	Value        any      `json:"value"`                   // nil when unset (Claude Code uses the default)
	IgnoredValue string   `json:"ignored_value,omitempty"` // stored but not applied by Claude Code
}

// ConfigTarget resolves a config file symlink before an atomic edit.
func ConfigTarget(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real // the file may be a symlink into a dotfiles repo; edit the target
	}
	return p
}

// maxSettings is far more than a settings file holds.
const maxSettings = 1 << 20

// ReadSettings reads a settings file, none for one that is missing. The file can be a repository's: not one without an
// end, as a link to a device has none.
func ReadSettings(path string) (map[string]any, error) {
	if st, err := os.Stat(path); err == nil && (!st.Mode().IsRegular() || st.Size() > maxSettings) {
		return nil, fmt.Errorf("%s is no settings file", path)
	}
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	return decodeSettings(path, b)
}

func decodeSettings(path string, b []byte) (map[string]any, error) {
	raw := map[string]any{}
	if len(b) > 0 {
		if err := json.Unmarshal(b, &raw); err != nil {
			return nil, fmt.Errorf("%s is not valid JSON: %w", path, err)
		}
	}
	return raw, nil
}

// SettingValue is key's value in raw (nil unset); a dotted key is one inside an object.
func SettingValue(raw map[string]any, key string) any {
	if obj, leaf, nested := strings.Cut(key, "."); nested {
		m, _ := raw[obj].(map[string]any)
		return m[leaf]
	}
	return raw[key]
}

// agentConfigMu serializes every read-edit-write of an agent's own settings file: RPCs are handled concurrently and the
// app lets several saves be in flight, so two unserialized edits of one file would each drop the other's change.
var agentConfigMu sync.Mutex

// writeConfigFile replaces path with data through a temp file of its own (so two writers never share one), keeping the
// file's mode, or defMode for a new file.
func writeConfigFile(path string, data []byte, defMode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	mode := defMode
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.persona.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	err = f.Chmod(mode)
	if err == nil {
		_, err = f.Write(data)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// SetJSONSetting edits one key while preserving the file's other settings.
func SetJSONSetting(path, key string, value any) error {
	return UpdateConfig(path, 0o644, func(data []byte) ([]byte, error) {
		raw, err := decodeSettings(path, data)
		if err != nil {
			return nil, err
		}
		if obj, leaf, nested := strings.Cut(key, "."); nested {
			m, isObject := raw[obj].(map[string]any)
			if raw[obj] != nil && !isObject {
				return nil, fmt.Errorf("%s: %s is not an object", path, obj)
			}
			if value == nil || value == "" {
				delete(m, leaf) // the object stays, with whatever else it holds (permissions.allow …)
			} else {
				if m == nil {
					m = map[string]any{}
				}
				m[leaf] = value
				raw[obj] = m
			}
		} else if value == nil || value == "" {
			delete(raw, key)
		} else {
			raw[key] = value
		}
		b, err := json.MarshalIndent(raw, "", "  ")
		return append(b, '\n'), err
	})
}

// ValidateSetting checks a value of the option's type (nil = back to the default).
func ValidateSetting(def Setting, value any) error {
	if value == nil {
		return nil
	}
	switch def.Type {
	case "bool":
		if _, ok := value.(bool); !ok {
			return fmt.Errorf("%s must be true or false", def.Key)
		}
	case "enum":
		s, _ := value.(string)
		for _, o := range def.Options {
			if o == s {
				return nil
			}
		}
		return fmt.Errorf("%s must be one of %v", def.Key, def.Options)
	case "string":
		if _, ok := value.(string); !ok {
			return fmt.Errorf("%s must be a string", def.Key)
		}
	}
	return nil
}

// UpdateConfig serializes edits and preserves the existing file mode.
func UpdateConfig(path string, mode os.FileMode, edit func([]byte) ([]byte, error)) error {
	agentConfigMu.Lock()
	defer agentConfigMu.Unlock()
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	data, err := edit(raw)
	if err != nil {
		return err
	}
	return writeConfigFile(path, data, mode)
}
