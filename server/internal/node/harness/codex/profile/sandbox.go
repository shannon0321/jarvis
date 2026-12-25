package profile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/extension/sandbox"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
	"github.com/shannon0321/jarvis/server/internal/tomltext"
)

func InnerSandboxReason(argv, env []string, cwd, home string, managedConfig []string) *sandbox.StatusReason {
	if OnRemote(argv) {
		return sandbox.NewStatusReason("node-doctor.sandbox_codex_remote", nil)
	}
	if OwnProcess(argv) == "" {
		return sandbox.NewStatusReason("node-doctor.sandbox_codex_shared", nil)
	}
	for _, f := range managedConfig {
		if _, err := os.Stat(f); err == nil {
			return sandbox.NewStatusReason("node-doctor.sandbox_codex_managed_config", i18n.Args{"path": f})
		}
	}
	codexHome := shellcmd.EnvValue(env, "CODEX_HOME")
	if codexHome == "" {
		codexHome = filepath.Join(home, ".codex")
	}
	codexHome = proto.ExpandHome(codexHome, home)
	if cwd != "" {
		for d := filepath.Clean(cwd); ; d = filepath.Dir(d) {
			if p := filepath.Join(d, ".codex"); p != filepath.Clean(codexHome) {
				if _, err := os.Stat(filepath.Join(p, "config.toml")); err == nil {
					return sandbox.NewStatusReason("node-doctor.sandbox_codex_project_config", i18n.Args{"path": filepath.Join(p, "config.toml")})
				}
			}
			if IsProjectRoot(d) || d == filepath.Dir(d) { // none above the project's root (noProjectEffort)
				break
			}
		}
	}
	return codexSandboxModeReason(argv, env, home)
}

// Resolve the local mode separately from the outer-sandbox compatibility decision:
// the shared daemon also enforces workspace-write and needs the same preflight.
func codexSandboxModeReason(argv, env []string, home string, configPaths ...string) *sandbox.StatusReason {
	codexHome := proto.ExpandHome(shellcmd.EnvValue(env, "CODEX_HOME"), home)
	if codexHome == "" {
		codexHome = filepath.Join(home, ".codex")
	}
	mode, profile, override := "", "", ""
	for i := 1; i < len(argv); i++ {
		a := argv[i]
		next := func() string {
			if i+1 < len(argv) {
				i++
				return argv[i]
			}
			return ""
		}
		flag, val, hasVal := strings.Cut(a, "=")
		switch {
		case a == "--":
			i = len(argv)
		case a == "--dangerously-bypass-approvals-and-sandbox" || a == "--yolo":
			return nil
		case flag == "-s" || flag == "--sandbox":
			if !hasVal {
				val = next()
			}
			if mode == "" {
				mode = val
			}
		case a == "--full-auto":
			if mode == "" {
				mode = "workspace-write"
			}
		case flag == "-p" || flag == "--profile":
			if !hasVal {
				val = next()
			}
			profile = val
		case flag == "-c" || flag == "--config":
			kv := val
			if !hasVal {
				kv = next()
			}
			k, v, _ := strings.Cut(kv, "=")
			k = strings.TrimSpace(k)
			switch {
			case k == "sandbox_mode":
				override = tomlWord(v)
			case k == "profile":
				if profile == "" {
					profile = tomlWord(v)
				}
			case strings.HasPrefix(k, "profiles."):
				return sandbox.NewStatusReason("node-doctor.sandbox_codex_profile_override", i18n.Args{"key": k})
			}
		}
	}
	if mode == "" {
		if len(configPaths) == 0 {
			configPaths = []string{filepath.Join(codexHome, "config.toml")}
		}
		cfg := codexConfig{profiles: map[string]string{}}
		for _, path := range configPaths {
			b, err := os.ReadFile(path)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return sandbox.NewStatusReason("node-doctor.sandbox_codex_config_unreadable", nil)
			}
			layer, ok := codexSandboxConfig(string(b))
			if !ok {
				return sandbox.NewStatusReason("node-doctor.sandbox_codex_config_invalid_profile", nil)
			}
			if layer.mode != "" {
				cfg.mode = layer.mode
			}
			if layer.profile != "" {
				cfg.profile = layer.profile
			}
			for name, mode := range layer.profiles {
				cfg.profiles[name] = mode
			}
		}
		if profile == "" {
			profile = cfg.profile
		}
		switch {
		case profile != "" && cfg.profiles[profile] != "":
			mode = cfg.profiles[profile]
		case override != "":
			mode = override
		default:
			mode = cfg.mode
		}
	}
	if mode == "danger-full-access" {
		return nil
	}
	if mode == "" {
		return sandbox.NewStatusReason("node-doctor.sandbox_codex_own_default", nil)
	}
	return sandbox.NewStatusReason("node-doctor.sandbox_codex_own", i18n.Args{"mode": mode})
}

// codexConfig is what a config.toml says about the sandbox.
type codexConfig struct {
	mode, profile string
	profiles      map[string]string // profile -> its sandbox_mode
}

var (
	tomlProfileTable = lazyre.New(`^\s*\[\s*profiles\.(?:"([^"]*)"|'([^']*)'|([A-Za-z0-9_-]+))\s*\]`)
	tomlDottedKey    = lazyre.New(`^\s*"?profiles"?\s*\.`)
)

// codexSandboxConfig reads the top-level sandbox_mode and profile and each [profiles.<name>]'s sandbox_mode; ok false
// for a profile written some other way (a dotted key, an inline table).
func codexSandboxConfig(text string) (codexConfig, bool) {
	c := codexConfig{profiles: map[string]string{}}
	table, top := "", true
	for _, line := range strings.Split(text, "\n") {
		if m := tomlProfileTable.FindStringSubmatch(line); m != nil {
			table, top = m[1]+m[2]+m[3], false
			continue
		}
		if tomltext.IsTable(line) {
			table, top = "", false
			continue
		}
		if top && tomlDottedKey.MatchString(line) {
			return c, false
		}
		key, raw, ok := tomltext.SplitKeyValue(line)
		if !ok {
			continue
		}
		v, _ := tomltext.Scalar(raw)
		s, _ := v.(string)
		switch {
		case top && key == "sandbox_mode":
			c.mode = s
		case top && key == "profile":
			c.profile = s
		case top && key == "profiles":
			return c, false
		case table != "" && key == "sandbox_mode":
			c.profiles[table] = s
		}
	}
	return c, true
}

// tomlWord is a -c value: a TOML string, or the word as it is.
func tomlWord(v string) string {
	if s, ok := tomltext.Scalar(v); ok {
		if str, ok := s.(string); ok {
			return str
		}
	}
	return strings.TrimSpace(v)
}
