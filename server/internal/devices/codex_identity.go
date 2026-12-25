package devices

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/shannon0321/jarvis/server/internal/identity"
)

// LegacyCodexSessions supplies the native mapping omitted from old local Nodes'
// session lists. The companion already writes it before publishing its row. Use
// only the colocated profile and let the caller join it to the current Node list.
func LegacyCodexSessions(machine Summary, thread string) []string {
	if machine.Kind != "local" || machine.DataDir == "" || !identity.IsUUID(thread) {
		return nil
	}
	root := identity.HomeDir()
	local, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil
	}
	remote, err := filepath.EvalSymlinks(machine.DataDir)
	if err != nil || remote != local {
		return nil
	}
	file, err := os.OpenInRoot(local, filepath.Join("companions", "codex.json"))
	if err != nil {
		return nil
	}
	defer file.Close()
	var rows []struct {
		Session  string `json:"session_id"`
		Thread   string `json:"thread"`
		Archived bool   `json:"archived"`
	}
	if json.NewDecoder(file).Decode(&rows) != nil {
		return nil
	}
	var ids []string
	for _, row := range rows {
		if row.Thread == thread && !row.Archived {
			ids = append(ids, row.Session)
		}
	}
	return ids
}
