package node

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/node/files"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestPreviewUsesRemoteHomeAndChecksSymlinkTargets(t *testing.T) {
	home := t.TempDir()
	n := &Node{home: home, state: newState()}
	project := filepath.Join(home, "project")
	if err := os.Mkdir(project, 0o700); err != nil {
		t.Fatal(err)
	}
	filename := filepath.Join(project, "guide.md")
	if err := os.WriteFile(filename, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".ssh", "config"), []byte("protected"), 0o600); err != nil {
		t.Fatal(err)
	}
	read := func(p fileReadParams) (any, error) {
		t.Helper()
		request, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		return n.handle(t.Context(), methodFileRead, request)
	}
	check := func(p fileReadParams, code string) {
		t.Helper()
		result, err := read(p)
		if code != "" {
			var re *rpc.Error
			if !errors.As(err, &re) || re.Code != code {
				t.Fatalf("%+v returned %v; want %s", p, err, code)
			}
		} else if doc, ok := result.(*files.FileContent); err != nil || !ok || doc.Text != "hello" {
			t.Fatalf("%+v returned %+v, %v", p, result, err)
		}
	}
	check(fileReadParams{Path: "~/project/guide.md", Cwd: project}, "")
	check(fileReadParams{Path: "guide.md", Cwd: "~/project"}, "")
	check(fileReadParams{Path: "missing.md", Cwd: project}, "not_found")
	check(fileReadParams{Path: "guide.md", Cwd: project, Offset: 20}, "bad_request")
	check(fileReadParams{Path: "~/.ssh/config", Cwd: project}, "forbidden")
	if runtime.GOOS == "windows" {
		return // Windows requires extra privileges to create symlinks.
	}
	if err := os.Symlink(project, filepath.Join(home, "linked-project")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, ".ssh"), filepath.Join(project, "restricted")); err != nil {
		t.Fatal(err)
	}
	check(fileReadParams{Path: "./guide.md", Cwd: "~/linked-project"}, "")
	check(fileReadParams{Path: "restricted/config", Cwd: "~/linked-project"}, "forbidden")
}
