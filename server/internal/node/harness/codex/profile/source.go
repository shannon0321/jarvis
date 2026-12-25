package profile

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/shannon0321/jarvis/server/internal/modelhttp"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
)

// WithSource attaches attribution only to a verified local provider.
func WithSource(argv, env []string, cwd, home string, source modelhttp.Source) ([]string, []string) {
	config, err := SourceConfig(argv, env, cwd, home)
	if err != nil {
		return argv, env // unknown effective destination: never inject speculatively
	}
	provider, _ := config["model_provider"].(string)
	if provider == "" || provider == "openai" {
		// Codex ignores ordinary header overrides for its built-in provider. Keep its authentication/routing intact.
		return argv, env
	}
	providers, _ := config["model_providers"].(map[string]any)
	selected, _ := providers[provider].(map[string]any)
	base, _ := selected["base_url"].(string)
	if !modelhttp.SourceAllowed(base) {
		return argv, env
	}
	bindings := map[string]string{}
	if headers, ok := selected["env_http_headers"].(map[string]any); ok {
		for name, value := range headers {
			if variable, ok := value.(string); ok && !modelhttp.SourceHeader(name) {
				bindings[http.CanonicalHeaderKey(name)] = variable
			}
		}
	}
	// Move literal headers into environment bindings so an existing credential never enters argv.
	literals, _ := selected["http_headers"].(map[string]any)
	values := map[string]string{}
	for name, value := range literals {
		if text, ok := value.(string); ok && !modelhttp.SourceHeader(name) {
			// Codex's environment bindings take precedence over literal headers.
			if variable := bindings[http.CanonicalHeaderKey(name)]; variable != "" && shellcmd.EnvValue(env, variable) != "" {
				continue
			}
			values[http.CanonicalHeaderKey(name)] = text
		}
	}
	source = source.Safe()
	values[modelhttp.RoleHeader] = source.Role
	if source.Todo != "" {
		values[modelhttp.TodoHeader] = source.Todo
	}
	if source.Routine != "" {
		values[modelhttp.RoutineHeader] = source.Routine
	}
	if source.Session != "" {
		values[modelhttp.SessionHeader] = source.Session
	}
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	sort.Strings(names)
	for i, name := range names {
		variable := "PERSONA_SOURCE_HEADER_" + strconv.Itoa(i)
		for slices.Contains(shellcmd.EnvNames(env), variable) {
			variable += "_"
		}
		env = append(env, variable+"="+values[name])
		bindings[http.CanonicalHeaderKey(name)] = variable
	}
	names = names[:0]
	for name := range bindings {
		names = append(names, name)
	}
	sort.Strings(names)
	var entries []string
	for _, name := range names {
		entries = append(entries, quoteTOML(name)+"="+quoteTOML(bindings[name]))
	}
	prefix := "model_providers." + quoteTOML(provider)
	flags := []string{"-c", prefix + ".http_headers={}", "-c", prefix + ".env_http_headers={" + strings.Join(entries, ",") + "}"}
	// These global options also force a local CLI off a shared daemon, keeping attribution process-specific.
	at := len(argv)
	for i, arg := range argv {
		if arg == "--" || arg == "-" {
			at = i
			break
		}
	}
	out := append(slices.Clone(argv[:at]), flags...)
	return append(out, argv[at:]...), env
}

// codexSourceConfig resolves only local configuration layers. It never logs their contents or writes user files.
func SourceConfig(argv, env []string, cwd, home string) (map[string]any, error) {
	for _, key := range []string{"HOME", "USERPROFILE", "CODEX_HOME"} {
		seen, found := "", false
		for _, entry := range env {
			name, value, _ := strings.Cut(entry, "=")
			if name == key {
				if found && seen != value {
					return nil, errors.New("ambiguous provider configuration environment")
				}
				seen, found = value, true
			}
		}
	}

	if actual := shellcmd.EnvValue(env, "HOME"); actual != "" {
		home = actual
	}
	if actual := shellcmd.EnvValue(env, "USERPROFILE"); actual != "" && shellcmd.EnvValue(env, "HOME") == "" {
		home = actual
	}
	startDir := cwd
	for i := 1; i < len(argv); i++ {
		arg, selected := argv[i], ""
		if arg == "--" {
			break
		}
		switch {
		case (arg == "-C" || arg == "--cd") && i+1 < len(argv):
			i++
			selected = argv[i]
		case strings.HasPrefix(arg, "--cd="):
			selected = strings.TrimPrefix(arg, "--cd=")
		case strings.HasPrefix(arg, "-C") && len(arg) > 2:
			selected = strings.TrimPrefix(strings.TrimPrefix(arg, "-C"), "=")
		case FlagTakesValue(arg) && i+1 < len(argv):
			i++
		}
		if selected != "" {
			if strings.HasPrefix(selected, "~") {
				return nil, errors.New("unknown provider working directory")
			}
			if !filepath.IsAbs(selected) {
				selected = filepath.Join(startDir, selected)
			}
			cwd = selected
		}
	}
	resolved, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return nil, err
	}
	cwd = resolved
	// Legacy administrator overlays can change the endpoint after user/CLI configuration.
	// Their precedence is runtime-owned; do not attach attribution when one is present.
	if _, err := os.Stat("/etc/codex/managed_config.toml"); err == nil || !os.IsNotExist(err) {
		return nil, errors.New("administrator provider policy is runtime-owned")
	}
	config := map[string]any{}
	read := func(path string) error {
		raw, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		var layer map[string]any
		if err := toml.Unmarshal(raw, &layer); err != nil {
			return errors.New("unreadable model provider configuration")
		}
		mergeSourceConfig(config, layer)
		return nil
	}
	codexHome := shellcmd.EnvValue(env, "CODEX_HOME")
	if codexHome == "" {
		codexHome = filepath.Join(home, ".codex")
	}
	if !filepath.IsAbs(codexHome) {
		return nil, errors.New("relative provider configuration home")
	}
	if err := read("/etc/codex/config.toml"); err != nil {
		return nil, err
	}
	if err := read(filepath.Join(codexHome, "config.toml")); err != nil {
		return nil, err
	}
	for dir := filepath.Clean(cwd); ; dir = filepath.Dir(dir) {
		if filepath.Join(dir, ".codex") != codexHome {
			raw, err := os.ReadFile(filepath.Join(dir, ".codex", "config.toml"))
			if err != nil && !os.IsNotExist(err) {
				return nil, err
			}
			if err == nil {
				var layer map[string]any
				if toml.Unmarshal(raw, &layer) != nil {
					return nil, errors.New("unknown project provider configuration")
				}
				for _, key := range []string{"model_provider", "model_providers", "profile", "profiles"} {
					if _, present := layer[key]; present {
						return nil, errors.New("project provider trust is runtime-owned")
					}
				}
			}
		}
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil || filepath.Dir(dir) == dir {
			break
		}
	}
	profileFlag := ""
	var overrides []string
	for i := 1; i < len(argv); i++ {
		arg := argv[i]
		if arg == "--" {
			break
		}
		switch {
		case (arg == "-c" || arg == "--config") && i+1 < len(argv):
			i++
			overrides = append(overrides, argv[i])
		case strings.HasPrefix(arg, "--config="):
			overrides = append(overrides, strings.TrimPrefix(arg, "--config="))
		case (arg == "-p" || arg == "--profile") && i+1 < len(argv):
			i++
			profileFlag = argv[i]
		case strings.HasPrefix(arg, "--profile="):
			profileFlag = strings.TrimPrefix(arg, "--profile=")
		case strings.HasPrefix(arg, "-c") && arg != "-c", strings.HasPrefix(arg, "-p") && arg != "-p":
			return nil, errors.New("compact provider options are runtime-owned")
		}
	}
	for _, override := range overrides {
		if err := setSourceOverride(config, override); err != nil {
			return nil, err
		}
	}
	profile, _ := config["profile"].(string)
	if profileFlag != "" {
		profile = profileFlag
	}
	if profile != "" {
		profiles, _ := config["profiles"].(map[string]any)
		layer, _ := profiles[profile].(map[string]any)
		if layer == nil {
			return nil, errors.New("unknown model provider profile")
		}
		mergeSourceConfig(config, layer)
	}
	for _, override := range overrides {
		if err := setSourceOverride(config, override); err != nil {
			return nil, err
		}
	}
	return config, nil
}

func mergeSourceConfig(dst, src map[string]any) {
	for key, value := range src {
		if table, ok := value.(map[string]any); ok {
			current, _ := dst[key].(map[string]any)
			if current == nil {
				current = map[string]any{}
			}
			mergeSourceConfig(current, table)
			dst[key] = current
		} else {
			dst[key] = value
		}
	}
}

func setSourceOverride(config map[string]any, raw string) error {
	key, value, ok := strings.Cut(raw, "=")
	if !ok {
		return errors.New("invalid model provider override")
	}
	// Let TOML parse quoted dotted keys, including provider names containing punctuation.
	var path map[string]any
	if toml.Unmarshal([]byte(key+"=0"), &path) != nil {
		return errors.New("invalid model provider override")
	}
	var wrapped struct{ Value any }
	if toml.Unmarshal([]byte("Value="+value), &wrapped) != nil {
		wrapped.Value = value // Codex accepts unquoted strings in -c values.
	}
	current := config
	for {
		for name, entry := range path {
			if nested, ok := entry.(map[string]any); ok {
				next, _ := current[name].(map[string]any)
				if next == nil {
					next = map[string]any{}
					current[name] = next
				}
				current, path = next, nested
			} else {
				current[name] = wrapped.Value
				return nil
			}
			break
		}
	}
}

func quoteTOML(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
