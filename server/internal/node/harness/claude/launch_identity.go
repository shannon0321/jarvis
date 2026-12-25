package claude

import (
	"path/filepath"
	"strings"
)

// mcpConfigsHold: path is one of configs, the NUL-separated --mcp-config values of a claude (claudeMCPConfigs).
func HasMCPConfig(configs, path string) bool {
	want := filepath.Clean(path)
	for _, c := range strings.Split(configs, "\x00") {
		if c != "" && filepath.Clean(c) == want {
			return true
		}
	}
	return false
}

// claudeMCPConfigs are the --mcp-config values of a claude's command line, NUL-separated: Claude Code takes several
// after the flag (up to the next option) and the flag more than once; nothing after "--", the prompt.
func MCPConfigs(argv []string) string {
	var out []string
	in := false
	for _, a := range argv {
		switch {
		case a == "--":
			return strings.Join(out, "\x00")
		case a == "--mcp-config":
			in = true
		case strings.HasPrefix(a, "--mcp-config="):
			out, in = append(out, strings.TrimPrefix(a, "--mcp-config=")), false
		case strings.HasPrefix(a, "-"):
			in = false
		case in:
			out = append(out, a)
		}
	}
	return strings.Join(out, "\x00")
}

// psMCPConfigs is claudeMCPConfigs for a line of `ps -E -o pid=,command=`, whose arguments are joined by spaces and
// followed by the environment: the value after " --mcp-config " runs up to the next option, so a path with a space in
// it stays whole (Persona's command always has another option after it).
func PSMCPConfigs(line string) string {
	var out []string
	for rest := line; ; {
		i := strings.Index(rest, " --mcp-config ")
		if i < 0 {
			return strings.Join(out, "\x00")
		}
		rest = rest[i+len(" --mcp-config "):]
		end := strings.Index(rest, " -")
		if end < 0 {
			end = len(rest)
		}
		if v := strings.TrimSpace(rest[:end]); v != "" {
			out = append(out, v)
		}
		rest = rest[end:]
	}
}
