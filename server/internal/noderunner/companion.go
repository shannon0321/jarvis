package noderunner

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// CompanionEnv is what a companion's agents run with: the node's directory (dir: runtime.sock's) as their data
// directory and its bin first on PATH, then env.
func CompanionEnv(dir string, env ...string) []string {
	return append([]string{"PERSONA_HOME=" + dir,
		"PATH=" + filepath.Join(dir, "bin") + string(os.PathListSeparator) + os.Getenv("PATH")}, env...)
}

// CodexConfig is an app-server companion's configuration, the same in the host and in a runner: dir is
// runtime.sock's directory, exe this program, resolve the host's launcher profiles, tickets its session tool tickets.
func CodexConfig(dialect, dir, exe string, resolve func(string) (codex.Profile, bool), tickets codex.TicketIssuer,
	logf func(string, ...any)) codex.Config {
	return codex.Config{Dialect: dialect, Profiles: []codex.Profile{{Name: dialect, Env: CompanionEnv(dir)}},
		PersonaExecutable: exe, State: CodexStatePath(dir, dialect), ResolveProfile: resolve,
		ResolveRestrictedAssetRecovery: func(launcher string) (launchpolicy.RestrictedAssetRecovery, bool, error) {
			return launchpolicy.ReadRestrictedAssetRecovery(dir, launcher)
		},
		Instructions: prompts.RenderInteractiveTTY(), TicketIssuer: tickets, Logf: logf}
}

// WriteCompanionMCP writes the MCP configuration a companion's session starts its Persona tools with: program's MCP
// server, given the session and its tool ticket (0600, replaced whole).
func WriteCompanionMCP(program, sessionID, path, ticket string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"persona": map[string]any{
		"command": program, "args": []string{"mcp"}, "env": map[string]string{
			"PERSONA_SESSION_ID": sessionID, "PERSONA_SESSION_TOOL_TICKET": ticket,
		},
	}}})
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	_, err = tmp.Write(raw)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

// CodexStatePath is the on-disk companion inventory for a Codex dialect.
func CodexStatePath(dir, dialect string) string {
	return filepath.Join(dir, "companions", dialect+".json")
}
