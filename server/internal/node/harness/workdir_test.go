package harness

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// A folder that is gone is said to be gone, with nothing sent, rather than reported as a missing shell.
func TestCheckWorkdir(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, ok := range []string{"", dir} {
		if err := CheckWorkdir(ok); err != nil {
			t.Fatalf("%q: %v", ok, err)
		}
	}
	for _, gone := range []string{filepath.Join(dir, "removed-worktree"), file} {
		var re *rpc.Error
		if err := CheckWorkdir(gone); !errors.As(err, &re) || re.Code != proto.CodeNoFolder || !strings.Contains(re.Message, gone) ||
			string(re.Data) != `{"delivered":"none"}` {
			t.Fatalf("%q: %v", gone, err)
		}
	}
}
