package node

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/node/files"
)

var (
	errOffLimits = files.ErrOffLimits
	errICloud    = files.ErrICloud
)

func fold(p string) string { return strings.ToLower(filepath.ToSlash(p)) }

func (n *Node) realPath(path string) (string, error) { return n.fileService().RealPath(path) }
func (n *Node) offLimits(path string) error          { return n.fileService().OffLimits(path) }
func (n *Node) offLimitsResolved(path string) error  { return n.fileService().OffLimitsResolved(path) }
func (n *Node) statSafe(path string) (string, os.FileInfo, error) {
	return n.fileService().StatSafe(path)
}

func inICloud(path string) bool { return files.InICloud(path) }
