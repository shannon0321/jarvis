package agyhost

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/osproc"
)

type mcpServer struct {
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env,omitempty"`
}

// resetPersonaMCP is used only after the managed host stops. The terminal
// CLI's shared cache is outside dir.
func resetPersonaMCP(platform, dir string) error {
	base, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	cache := filepath.Join(nativeData(filepath.Join(base, "home")), "mcp")
	if platform == "linux" {
		cache = filepath.Join(privateData(base), "mcp")
	}
	resolved, err := filepath.EvalSymlinks(cache)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if resolved != cache {
		return errors.New("Antigravity host MCP cache is not private")
	}
	return errors.Join(os.RemoveAll(filepath.Join(cache, "persona")), os.RemoveAll(filepath.Join(cache, "persona_a2a")))
}

// PaneMCP checks or installs Persona's unscoped terminal gateway. It keeps
// private agy server profiles and other user-managed servers intact.
func PaneMCP(home, nodeHome, program string, fix bool) (bool, error) {
	path := mcpConfig(home)
	raw, err := os.ReadFile(path)
	config := map[string]json.RawMessage{}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if len(bytes.TrimSpace(raw)) != 0 {
		if err := json.Unmarshal(raw, &config); err != nil {
			return false, err
		}
	}
	if config == nil {
		return false, errors.New("Antigravity MCP configuration must be a JSON object")
	}
	var servers map[string]json.RawMessage
	if raw := config["mcpServers"]; len(raw) != 0 {
		if err := json.Unmarshal(raw, &servers); err != nil {
			return false, err
		}
	}
	want := mcpServer{Command: program, Args: []string{"node-agy-mcp"}, Env: map[string]string{"PERSONA_HOME": nodeHome}}
	current := false
	if raw, exists := servers["persona"]; exists {
		var server mcpServer
		if err := json.Unmarshal(raw, &server); err != nil {
			return false, err
		}
		current = server.Command == want.Command && slices.Equal(server.Args, want.Args) && maps.Equal(server.Env, want.Env)
		if !current && !isPersonaStdio(server) {
			return false, errors.New("Antigravity already has a user-managed MCP server named persona")
		}
	}
	var legacy mcpServer
	removeLegacy := json.Unmarshal(servers["persona_a2a"], &legacy) == nil && isPersonaStdio(legacy)
	if current && !removeLegacy {
		return true, nil
	}
	if !fix {
		return false, nil
	}
	if servers == nil {
		servers = make(map[string]json.RawMessage)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, err
	}
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		path, err = filepath.EvalSymlinks(path)
		if err != nil {
			return false, err
		}
	}
	servers["persona"], _ = json.Marshal(want)
	if removeLegacy {
		delete(servers, "persona_a2a")
	}
	config["mcpServers"], _ = json.Marshal(servers)
	return true, writeJSON(path, config)
}

func isPersonaStdio(server mcpServer) bool {
	switch osproc.ProgramName(server.Command) {
	case "persona-node", "personad", "jarvisd":
		return slices.Equal(server.Args, []string{"mcp"}) || slices.Equal(server.Args, []string{"node-agy-mcp"})
	}
	return false
}
