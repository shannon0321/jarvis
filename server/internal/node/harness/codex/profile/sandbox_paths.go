package profile

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
	"github.com/shannon0321/jarvis/server/internal/tomltext"
)

// Codex protects these children as read-only within each workspace-write root.
// A symlink here makes the Linux sandbox fail before any command can execute.
func IncompatibleWritableSymlink(argv, env []string, cwd, home string) string {
	if OnRemote(argv) {
		return ""
	}
	roots := []string{cwd}
	var overrideRoots []string
	for i := 1; i < len(argv); i++ {
		if argv[i] == "--" {
			break
		}
		flag, value, hasValue := strings.Cut(argv[i], "=")
		if flag == "-c" || flag == "--config" {
			if !hasValue && i+1 < len(argv) {
				i++
				value = argv[i]
			}
			if key, raw, ok := strings.Cut(value, "="); ok && strings.TrimSpace(key) == "sandbox_workspace_write.writable_roots" {
				overrideRoots = tomlPathArray(raw)
			}
			continue
		}
		if flag != "--add-dir" && flag != "--cd" && flag != "-C" {
			if FlagTakesValue(flag) && !hasValue {
				i++
			}
			continue
		}
		if !hasValue && i+1 < len(argv) {
			i++
			value = argv[i]
		}
		if flag == "--add-dir" {
			roots = append(roots, value)
		} else {
			roots[0] = value
		}
	}
	effective := proto.ExpandHome(roots[0], home)
	if !filepath.IsAbs(effective) {
		effective = filepath.Join(cwd, effective)
	}
	if resolved, err := filepath.EvalSymlinks(effective); err == nil {
		effective = resolved
	}
	roots[0] = effective
	configs := codexGuardConfigPaths(env, effective, home)
	reason := codexSandboxModeReason(argv, env, home, configs...)
	if reason == nil || reason.Key != "node-doctor.sandbox_codex_own" || reason.Args["mode"] != "workspace-write" {
		return ""
	}
	var configuredRoots []string
	for _, path := range configs {
		if body, err := os.ReadFile(path); err == nil {
			if parsed := codexConfigWritableRoots(string(body)); parsed != nil {
				configuredRoots = parsed
			}
		}
	}
	if overrideRoots != nil {
		configuredRoots = overrideRoots
	}
	roots = append(roots, configuredRoots...)
	for _, root := range roots {
		root = proto.ExpandHome(root, home)
		if root == "" {
			root = cwd
		}
		if !filepath.IsAbs(root) {
			root = filepath.Join(effective, root)
		}
		if resolved, err := filepath.EvalSymlinks(root); err == nil {
			root = resolved
		}
		for _, name := range []string{".aws", ".codex", ".agents", ".git"} {
			info, err := os.Lstat(filepath.Join(root, name))
			if err == nil && info.Mode()&os.ModeSymlink != 0 {
				return name
			}
		}
	}
	return ""
}

// Apply ordinary config layers from the user home to the closest project directory, from the project's root as Codex.
func codexGuardConfigPaths(env []string, cwd, home string) []string {
	codexHome := proto.ExpandHome(shellcmd.EnvValue(env, "CODEX_HOME"), home)
	if codexHome == "" {
		codexHome = filepath.Join(home, ".codex")
	}
	paths := []string{filepath.Join(codexHome, "config.toml")}
	var project []string
	for dir := cwd; dir != ""; dir = filepath.Dir(dir) {
		file := filepath.Join(dir, ".codex", "config.toml")
		if file != paths[0] {
			project = append(project, file)
		}
		if IsProjectRoot(dir) || dir == filepath.Dir(dir) {
			break
		}
	}
	for i := len(project) - 1; i >= 0; i-- {
		paths = append(paths, project[i])
	}
	return paths
}

func codexConfigWritableRoots(body string) []string {
	inWorkspace := false
	lines := strings.Split(body, "\n")
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			inWorkspace = line == "[sandbox_workspace_write]"
			continue
		}
		if key, value, ok := strings.Cut(line, "="); ok && inWorkspace && strings.TrimSpace(key) == "writable_roots" {
			for j := i + 1; ; j++ {
				if roots := tomlPathArray(value); roots != nil {
					return roots
				}
				if j >= len(lines) {
					break
				}
				value += "\n" + lines[j]
			}
		}
	}
	return nil
}

// Common TOML path arrays use basic or literal strings, optionally trailing commas.
func tomlPathArray(raw string) []string {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, "[") {
		return nil
	}
	raw = strings.TrimSpace(raw[1:])
	paths := []string{}
	skip := func() {
		raw = strings.TrimSpace(raw)
		for strings.HasPrefix(raw, "#") {
			_, rest, ok := strings.Cut(raw, "\n")
			if !ok {
				raw = ""
				return
			}
			raw = strings.TrimSpace(rest)
		}
	}
	skip()
	for !strings.HasPrefix(raw, "]") {
		if raw == "" || raw[0] != '\'' && raw[0] != '"' {
			return nil
		}
		quote, end := raw[0], 1
		for end < len(raw) {
			if quote == '"' && raw[end] == '\\' {
				end += 2
				continue
			}
			if raw[end] == quote {
				break
			}
			end++
		}
		if end >= len(raw) {
			return nil
		}
		value, ok := tomltext.Scalar(raw[:end+1])
		path, isString := value.(string)
		if !ok || !isString {
			return nil
		}
		paths = append(paths, path)
		raw = strings.TrimSpace(raw[end+1:])
		skip()
		if strings.HasPrefix(raw, ",") {
			raw = strings.TrimSpace(raw[1:])
			skip()
		} else if !strings.HasPrefix(raw, "]") {
			return nil
		}
	}
	return paths
}
