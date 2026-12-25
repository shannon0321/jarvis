package node

import (
	"github.com/shannon0321/jarvis/server/internal/node/files"
	"github.com/shannon0321/jarvis/server/internal/node/machine"
)

func realHome(home string) string { return machine.RealHome(home) }

func (n *Node) writable(real string) error { return n.fileService().Writable(real) }
func (n *Node) writableDir(path, cwd string) (string, string, error) {
	return n.fileService().WritableDir(path, cwd)
}
func errExists(name string) error { return files.ExistsError(name) }

var errNoReplaceRename = files.ErrNoReplaceRename

func renameNoReplace(from, to string) error { return files.RenameNoReplace(from, to) }
