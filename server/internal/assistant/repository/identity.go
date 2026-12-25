// Package repository checks repository metadata for the assistant. Its shared
// identity and task binding contract remains available through type aliases.
package repository

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/repositorywire"
)

type Identity = repositorywire.Identity

var ErrRemote = repositorywire.ErrRemote

func Parse(remote, provider string) (Identity, error) { return repositorywire.Parse(remote, provider) }

// StatusNames reports whether a lookup also describes the requested machine and folder.
func StatusNames(st proto.WorktreeStatus, of, want string) bool {
	if of == want {
		return true
	}
	machine, _, _ := strings.Cut(of, "\x00")
	return st.Path != "" && proto.NodeAbs(st.Path) && machine+"\x00"+proto.NodeClean(st.Path) == want
}

// RootOfStatus takes the main checkout of a worktree or the repository's own top level.
func RootOfStatus(st proto.WorktreeStatus) string {
	dir := st.Path
	if st.Worktree {
		dir = st.Root
	}
	if dir == "" || !proto.NodeAbs(dir) {
		return ""
	}
	return proto.NodeClean(dir)
}
