//go:build !windows

package herdr

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The answer belongs to the binary that gave it: none before herdr is there, asked once while it stays, asked again
// when another build takes its place.
func TestHasCommandFollowsTheInstalledBinary(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "herdr")
	asked := bin + ".asked"
	install := func(name, exit string) {
		t.Helper()
		next := filepath.Join(filepath.Dir(bin), name)
		if err := os.WriteFile(next, []byte("#!/bin/sh\necho \"$*\" >> "+asked+"\nexit "+exit+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(next, bin); err != nil {
			t.Fatal(err)
		}
	}
	c := &Client{Bin: bin}
	if c.HasCommand("worktree") {
		t.Fatal("a herdr that is not installed knows a command")
	}
	install("old", "2")
	if c.HasCommand("worktree") || c.HasCommand("worktree") {
		t.Fatal("a herdr that refused the command knows it")
	}
	install("new", "00")
	if !c.HasCommand("worktree") || !c.HasCommand("worktree") {
		t.Fatal("the new build was not asked")
	}
	if b, _ := os.ReadFile(asked); strings.Count(string(b), "worktree --help") != 2 {
		t.Fatalf("asked:\n%s", b)
	}
}
