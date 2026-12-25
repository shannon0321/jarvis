package claude

import (
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/osproc"
)

// ProcessEnvironment is what the scan keeps from a running claude's environment: its config directory, and the API endpoint
// and model a launcher function exported (used to tell which launcher started a claude Persona did not start).
type ProcessEnvironment struct {
	ConfigDir string // CLAUDE_CONFIG_DIR
	BaseURL   string // ANTHROPIC_BASE_URL
	Model     string // ANTHROPIC_MODEL
	// From its command line, not its environment (offlauncher.go): Cmd says it was kept (not on Windows, scanClaudeProcesses), MCPConfig
	// is then each --mcp-config value it was started with, NUL-separated ("" for none).
	Cmd       bool
	MCPConfig string
}

var (
	claudeConfigEnvRe = processEnvPattern("CLAUDE_CONFIG_DIR")
	anthropicBaseRe   = processEnvPattern("ANTHROPIC_BASE_URL")
	anthropicModelRe  = processEnvPattern("ANTHROPIC_MODEL")
)

// processEnvPattern matches NAME=value in a NUL- (/proc/<pid>/environ) or space-separated (ps -E) environment.
func processEnvPattern(name string) *lazyre.Regexp {
	return lazyre.New(`(?:^|[\x00\s])` + name + `=([^\x00\s]+)`)
}

// ParseProcessEnvironment picks the variables ProcessEnvironment keeps out of an environment listing.
func ParseProcessEnvironment(env string) ProcessEnvironment {
	get := func(re *lazyre.Regexp) string {
		if m := re.FindStringSubmatch(env); m != nil {
			return m[1]
		}
		return ""
	}
	return ProcessEnvironment{ConfigDir: get(claudeConfigEnvRe), BaseURL: get(anthropicBaseRe), Model: get(anthropicModelRe)}
}

// ParseProcessTable reads `ps -E -o pid=,command=` output: the command line is followed by the environment.
func ParseProcessTable(s string) map[int]ProcessEnvironment {
	out := map[int]ProcessEnvironment{}
	for _, line := range strings.Split(s, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		pid, err := strconv.Atoi(f[0])
		if err != nil || !osproc.IsClaudeCommand(f[1:]) {
			continue
		}
		pe := ParseProcessEnvironment(line)
		pe.Cmd, pe.MCPConfig = true, PSMCPConfigs(line)
		out[pid] = pe
	}
	return out
}
