package gitworktree

import (
	"strconv"
	"strings"
)

// CountPorcelainDirty counts non-empty lines in `git status --porcelain` output.
// Returns -1 when git failed so callers fail safe instead of mistaking errors for a clean tree.
func CountPorcelainDirty(out string, err error) int {
	if err != nil {
		return -1
	}
	n := 0
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) != "" {
			n++
		}
	}
	return n
}

// ParseRevListCount parses `git rev-list --count` output.
// Returns -1 when git failed or output is not a valid integer so callers fail safe.
func ParseRevListCount(out string, err error) int {
	if err != nil {
		return -1
	}
	n, convErr := strconv.Atoi(strings.TrimSpace(out))
	if convErr != nil {
		return -1
	}
	return n
}

// MainWorktreeRoot extracts the first worktree path from `git worktree list --porcelain`.
func MainWorktreeRoot(out string) string {
	for _, line := range strings.Split(out, "\n") {
		if p, ok := strings.CutPrefix(line, "worktree "); ok {
			return strings.TrimSpace(p)
		}
	}
	return ""
}
