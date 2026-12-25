package gitworktree

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"unicode"
)

// WorktreeSlug turns a branch name into the directory name of its checkout: lower case, every run of
// characters other than ASCII letters and digits collapsed to one "-", none at either end ("Feat/A_b.c" is "feat-a-b-c").
func WorktreeSlug(branch string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(branch) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
			continue
		}
		dash = true
	}
	return b.String()
}

// WorktreeDirName returns the folder name of a branch checkout inside a worktrees directory: its slug, plus a short
// hash of the full branch name (four bytes, eight hex digits) when the slug drops non-ASCII letters or digits or is
// empty. Branches that differ only in case share a folder because WorktreeSlug lowercases ASCII letters.
func WorktreeDirName(branch string) string {
	slug := WorktreeSlug(branch)
	if slug != "" && !hasNonASCIIWord(branch) {
		return slug
	}
	sum := sha256.Sum256([]byte(branch))
	if slug == "" {
		slug = "worktree"
	}
	return slug + "-" + hex.EncodeToString(sum[:4])
}

// hasNonASCIIWord reports whether s contains a non-ASCII letter or digit that WorktreeSlug drops.
func hasNonASCIIWord(s string) bool {
	for _, r := range s {
		if r > unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			return true
		}
	}
	return false
}
