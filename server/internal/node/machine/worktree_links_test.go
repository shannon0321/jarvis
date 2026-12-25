package machine

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPortableWorktreeLinksLeavesWindowsAlone(t *testing.T) {
	base := t.TempDir()
	real, home := filepath.Join(base, "real"), filepath.Join(base, "home")
	dest := filepath.Join(real, "trees", "win")
	admin := filepath.Join(real, "proj", ".git", "worktrees", "win")
	for _, dir := range []string{dest, admin} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(real, home); err != nil {
		t.Fatal(err)
	}
	links := map[string]string{
		filepath.Join(dest, ".git"):    "gitdir: " + filepath.ToSlash(admin) + "\n",
		filepath.Join(admin, "gitdir"): filepath.ToSlash(filepath.Join(dest, ".git")) + "\n",
	}
	for path, text := range links {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	svc := New(Dependencies{Home: home, Worktrees: WorktreeDependencies{
		VisiblePath: func(string) string {
			t.Fatal("Windows worktree attempted to respell a Git link")
			return ""
		},
	}})
	svc.goos = "windows"
	svc.MakeWorktreeLinksPortable(dest)
	for path, text := range links {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != text {
			t.Fatalf("%s: links rewritten on Windows: %q, %v", path, got, err)
		}
	}
}
