package eval

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
)

const maxConfigBytes = 256 << 10

type config struct {
	Version           int                   `json:"version"`
	Hooks             []hookwire.RuleConfig `json:"hooks"`
	TrustedWorkspaces []string              `json:"trusted_workspaces"`
}

func (e *Engine) globalRules() ([]hookwire.RuleConfig, []string) {
	if e.deps.ConfigDir == "" {
		return nil, nil
	}
	root, err := os.OpenRoot(e.deps.ConfigDir)
	if err != nil {
		e.logConfig(e.deps.ConfigDir, err)
		return nil, nil
	}
	defer root.Close()
	files, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		e.logConfig(e.deps.ConfigDir, err)
		return nil, nil
	}
	var rules []hookwire.RuleConfig
	var trusted []string
	for _, file := range files {
		if file.Type().IsRegular() && strings.HasSuffix(file.Name(), ".json") {
			c := e.readConfig(root, file.Name())
			rules = append(rules, c.Hooks...)
			for _, dir := range c.TrustedWorkspaces {
				if filepath.IsAbs(dir) {
					// Trust an exact physical worktree, even when it shares the same Git common directory.
					if physical, err := filepath.EvalSymlinks(dir); err == nil {
						trusted = append(trusted, physical)
					}
				}
			}
		}
	}
	return rules, trusted
}

func (e *Engine) workspaceRules(dir string) []hookwire.RuleConfig {
	root, err := os.OpenRoot(dir)
	if err != nil {
		e.logConfig(dir, err)
		return nil
	}
	defer root.Close()
	return e.readConfig(root, filepath.Join(".persona", "hooks.json")).Hooks
}

func (e *Engine) logConfig(name string, err error) {
	if !errors.Is(err, fs.ErrNotExist) {
		e.deps.Logf("hooks: %s: %v", name, err)
	}
}

func (e *Engine) readConfig(root *os.Root, name string) config {
	stat, err := root.Lstat(name)
	if err != nil {
		e.logConfig(name, err)
		return config{}
	}
	if !stat.Mode().IsRegular() {
		return config{}
	}
	f, err := root.Open(name)
	if err != nil {
		e.logConfig(name, err)
		return config{}
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxConfigBytes+1))
	var c config
	switch {
	case err != nil:
	case len(raw) > maxConfigBytes:
		err = errors.New("hook configuration is too large")
	default:
		err = json.Unmarshal(raw, &c)
		if err == nil && c.Version != 1 {
			err = errors.New("unsupported hook configuration version")
		}
	}
	if err != nil {
		e.logConfig(name, err)
		return config{}
	}
	strict := json.NewDecoder(bytes.NewReader(raw))
	strict.DisallowUnknownFields()
	if unknown := strict.Decode(new(config)); unknown != nil {
		e.logConfig(name, unknown) // most likely a misspelled key: the rest of the file still applies
	}
	return c
}
