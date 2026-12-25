package harness

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/i18n"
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

func TestResolveStartDirectoryGuardrails(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	stateDir := filepath.Join(home, "custom-state")
	projects := filepath.Join(home, "projects")
	worktreeRepo := filepath.Join(home, ".herdr", "worktrees", "repo")
	customWT := filepath.Join(home, "wt-root", "repo")
	tracksDir := filepath.Join(stateDir, "tracks")
	for _, dir := range []string{projects, worktreeRepo, customWT, tracksDir, filepath.Join(home, ".persona", "tracks")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	wtLink := filepath.Join(home, "wt-link")
	if err := os.Symlink(worktreeRepo, wtLink); err != nil {
		t.Fatal(err)
	}

	opts := func(createDir, resuming bool) StartDirectoryOptions {
		return StartDirectoryOptions{
			Home:          home,
			StateDir:      stateDir,
			WorktreeRoots: []string{filepath.Join(home, "wt-root")},
			CreateDir:     createDir,
			Resuming:      resuming,
			Lang:          i18n.ZhHans,
		}
	}

	t.Run("missing directory rejected when create_dir is false", func(t *testing.T) {
		target := filepath.Join(projects, "not-there")
		_, err := ResolveStartDirectory(target, opts(false, false))
		var re *rpc.Error
		if !errors.As(err, &re) || re.Code != proto.CodeNoFolder {
			t.Fatalf("got %v, want CodeNoFolder", err)
		}
		if _, statErr := os.Stat(target); !os.IsNotExist(statErr) {
			t.Fatalf("directory should not have been created: %v", statErr)
		}
	})

	t.Run("single-level create succeeds when parent exists", func(t *testing.T) {
		target := filepath.Join(projects, "new-app")
		got, err := ResolveStartDirectory(target, opts(true, false))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != target {
			t.Fatalf("got %q, want %q", got, target)
		}
		if st, err := os.Stat(target); err != nil || !st.IsDir() {
			t.Fatalf("expected created directory, got %v %v", st, err)
		}
	})

	t.Run("multi-level missing parent is rejected without recursive mkdir", func(t *testing.T) {
		mid := filepath.Join(projects, "missing-parent")
		target := filepath.Join(mid, "child")
		_, err := ResolveStartDirectory(target, opts(true, false))
		var re *rpc.Error
		if !errors.As(err, &re) || re.Code != proto.CodeNoFolder {
			t.Fatalf("got %v, want CodeNoFolder", err)
		}
		var data map[string]string
		if json.Unmarshal(re.Data, &data) != nil || data["reason"] != "parent_missing" {
			t.Fatalf("expected parent_missing reason, got %s", re.Data)
		}
		if _, statErr := os.Stat(mid); !os.IsNotExist(statErr) {
			t.Fatalf("parent must not be created: %v", statErr)
		}
	})

	t.Run("resume never creates directory even if create_dir is true", func(t *testing.T) {
		target := filepath.Join(projects, "removed-resume-dir")
		_, err := ResolveStartDirectory(target, opts(true, true))
		var re *rpc.Error
		if !errors.As(err, &re) || re.Code != proto.CodeWorkdirGone {
			t.Fatalf("got %v, want CodeWorkdirGone", err)
		}
		if _, statErr := os.Stat(target); !os.IsNotExist(statErr) {
			t.Fatalf("resume must not create directory: %v", statErr)
		}
	})

	t.Run("managed and worktree directories are excluded from create_dir", func(t *testing.T) {
		forbidden := []string{
			filepath.Join(worktreeRepo, "task-deleted"),
			filepath.Join(wtLink, "task-via-symlink"),
			filepath.Join(customWT, "task-custom-root"),
			filepath.Join(home, ".persona", "assistant"),
			filepath.Join(home, ".persona", "tracks", "private-track"),
			filepath.Join(tracksDir, "custom-track"),
		}
		for _, target := range forbidden {
			_, err := ResolveStartDirectory(target, opts(true, false))
			var re *rpc.Error
			if !errors.As(err, &re) || re.Code != proto.CodeNoFolder {
				t.Errorf("%s: got %v, want CodeNoFolder", target, err)
				continue
			}
			var data map[string]string
			if json.Unmarshal(re.Data, &data) != nil || data["reason"] != "reserved" {
				t.Errorf("%s: expected reserved reason, got %s", target, re.Data)
			}
			if _, statErr := os.Stat(target); !os.IsNotExist(statErr) {
				t.Errorf("%s: forbidden directory was created", target)
			}
		}
	})
}
