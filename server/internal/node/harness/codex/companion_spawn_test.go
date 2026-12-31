package codex

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// Resuming in a folder that was removed names the folder; the system would name the shell instead.
func TestCompanionSpawnRefusesAMissingFolder(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "removed-worktree")
	var re *rpc.Error
	if _, err := (ExecSpawner{}).Spawn(t.Context(), Launch{Program: "zsh", Args: []string{"-ic", "true"}, Cwd: gone}); !errors.As(err, &re) ||
		re.Code != proto.CodeNoFolder || !strings.Contains(re.Message, gone) {
		t.Fatalf("spawn = %v", err)
	}
}

// A worker starts without the ChatGPT connectors of the machine's sign-in, with a session's tools or without them, and
// before the subcommand, where a wrapper's own configuration is read too.
func TestCompanionStartsWithoutChatGPTConnectors(t *testing.T) {
	t.Parallel()
	for _, ticket := range []string{"", "fixture"} {
		args := NewRuntime(Config{Dialect: "codex"}).launch(Profile{}, "/work", &proto.Session{SessionID: "session"}, ticket).Args
		off := slices.Index(args, "features.apps=false")
		if off < 1 || args[off-1] != "-c" || off > slices.Index(args, "app-server") {
			t.Fatalf("ticket %q: the connectors are not turned off: %q", ticket, args)
		}
	}
}
