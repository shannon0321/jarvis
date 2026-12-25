package claude

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// Resuming in a folder that was removed names the folder; the system would name the shell instead.
func TestSpawnRefusesAMissingFolder(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "removed-worktree")
	var re *rpc.Error
	if _, err := (execSpawner{}).Spawn(t.Context(), LaunchSpec{Binary: "zsh", Args: []string{"-ic", "true"}, Cwd: gone}); !errors.As(err, &re) ||
		re.Code != proto.CodeNoFolder || !strings.Contains(re.Message, gone) {
		t.Fatalf("spawn = %v", err)
	}
}
