package node

import (
	"context"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"time"
)

const maxGitWatchStat = 300

// gitSignature is a hash of `git status` for cwd plus the times of the files it lists. Not a repository, or git
// failing, is a signature of its own ("none" / "err") rather than an empty one, which would read as "not looked at".
func (n *Node) gitSignature(ctx context.Context, cwd string) string {
	root, err := n.gitStatusRoot(ctx, cwd, 5*time.Second)
	if err != nil {
		return "err"
	}
	if root == "" {
		return "none"
	}
	out, err := gitTimed(ctx, root, 8*time.Second, "status", "--porcelain=v2", "--branch", "-z", "--untracked-files=all")
	if err != nil {
		return "err"
	}
	h := fnv.New64a()
	h.Write([]byte(out))
	var st GitStatus
	for i, f := range parseStatusV2(out, &st) {
		if i >= maxGitWatchStat {
			break
		}
		path := filepath.Join(root, f.Path)
		if n.discovery != nil {
			parent, err := n.fileService().DiscoveryPath(root, filepath.Dir(path))
			if err != nil {
				continue
			}
			path = filepath.Join(parent, filepath.Base(path))
			if !n.discovery.Allows(root, path) || inICloud(path) {
				continue
			}
		}
		if info, err := os.Lstat(path); err == nil {
			fmt.Fprintf(h, "%s\x00%d\x00%d\x00", f.Path, info.Size(), info.ModTime().UnixNano())
		}
	}
	return fmt.Sprintf("%x", h.Sum64())
}
