package gitworktree

import (
	"strings"
	"testing"
)

func TestWorktreeSlug(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"Feat/A_b.c": "feat-a-b-c", "fix/中文": "fix", "x.lock-y": "x-lock-y", "feat/2431-worktree": "feat-2431-worktree",
		"  --a//b--": "a-b", "中文": "", "": "",
	} {
		if got := WorktreeSlug(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// An ASCII branch keeps its slug; a branch with letters the slug drops, or nothing to slug, gets a folder of its own.
func TestWorktreeDirName(t *testing.T) {
	t.Parallel()
	if got := WorktreeDirName("feat/2431-worktree"); got != "feat-2431-worktree" {
		t.Errorf("an ASCII branch is named %q", got)
	}
	if got := WorktreeDirName("worktree"); got != "worktree" {
		t.Errorf("the word worktree alone is named %q", got)
	}
	seen := map[string]string{}
	for _, b := range []string{"修复登录", "fix/登录", "fix/注册", "_"} {
		got := WorktreeDirName(b)
		if got == "" || seen[got] != "" {
			t.Errorf("%q: %q (also %q)", b, got, seen[got])
		}
		if !strings.HasPrefix(got, "fix-") && !strings.HasPrefix(got, "worktree-") {
			t.Errorf("%q: %q, want a fix- or worktree- prefix", b, got)
		}
		seen[got] = b
	}
}
