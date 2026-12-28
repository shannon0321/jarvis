package node

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/files"
	"github.com/shannon0321/jarvis/server/internal/pathutil"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func (n *Node) dirs(ctx context.Context, path string) (*proto.DirList, error) {
	if path == "" {
		path = n.home
	}
	path = filepath.Clean(proto.ExpandHome(path, n.home))
	fs := n.fileService()
	real, err := fs.RealPath(pathutil.Abs(path))
	if err != nil {
		return nil, err
	}
	if err := n.folderReadable(ctx, real); err != nil {
		return nil, err
	}
	ents, err := os.ReadDir(real)
	if err != nil {
		return nil, err
	}
	res := &proto.DirList{Path: path, Parent: directoryParent(path), Entries: []proto.DirEntry{}, Recent: n.recentDirs()}
	for _, e := range ents {
		name := e.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		full := filepath.Join(real, name)
		if files.InICloud(full) {
			continue
		}
		if !e.IsDir() {
			if e.Type()&os.ModeSymlink == 0 {
				continue
			}
			if _, st, err := fs.DiscoveryStat(real, full); err != nil || !st.IsDir() {
				continue
			}
		}
		_, _, gerr := fs.DiscoveryStat(real, filepath.Join(full, ".git"))
		res.Entries = append(res.Entries, proto.DirEntry{Name: name, Path: filepath.Join(path, name), IsGit: gerr == nil})
	}
	sort.Slice(res.Entries, func(i, j int) bool {
		return strings.ToLower(res.Entries[i].Name) < strings.ToLower(res.Entries[j].Name)
	})
	return res, nil
}

// directoryParent stops browsing at a filesystem root, including Windows drives and UNC shares.
func directoryParent(path string) string {
	path = filepath.Clean(path)
	parent := filepath.Dir(path)
	if parent == path {
		return ""
	}
	return parent
}

// dirsByUse is every working directory a session on this node is known to have run in, with when it was last used
// (its newest transcript, deleted ones included); a running agent's without a transcript yet has the zero time.
// Nothing is read from disk.
func (n *Node) dirsByUse() map[string]time.Time {
	n.mu.Lock()
	defer n.mu.Unlock()
	last := map[string]time.Time{}
	for _, m := range n.metas {
		if m.cwd != "" && m.mtime.After(last[m.cwd]) {
			last[m.cwd] = m.mtime
		}
	}
	for dir, at := range n.goneDirs { // transcripts pruned since they were deleted (meta_prune.go)
		if at.After(last[dir]) {
			last[dir] = at
		}
	}
	for _, a := range n.agents {
		if _, ok := last[a.Cwd]; a.Cwd != "" && !ok {
			last[a.Cwd] = time.Time{} // running but no transcript yet: listed, oldest
		}
	}
	return last
}

// recentDirs lists previously used folders, including protected folders whose
// current availability can only be checked when the owner selects them.
func (n *Node) recentDirs() []proto.RecentDir {
	last := n.dirsByUse()
	paths := make([]string, 0, len(last))
	for p := range last {
		if !identity.IsAssistantDir(p) {
			paths = append(paths, p)
		}
	}
	slices.SortFunc(paths, func(a, b string) int {
		if c := last[b].Compare(last[a]); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	var out []proto.RecentDir
	var kept []os.FileInfo
	for _, p := range paths {
		_, st, err := n.fileService().DiscoveryStat("", p)
		if errors.Is(err, files.ErrDiscoveryProtected) {
			if slices.ContainsFunc(out, func(dir proto.RecentDir) bool { return strings.EqualFold(dir.Path, p) }) {
				continue
			}
		} else {
			if err != nil || !st.IsDir() || slices.ContainsFunc(kept, func(k os.FileInfo) bool { return os.SameFile(k, st) }) {
				continue
			}
			kept = append(kept, st)
		}
		out = append(out, proto.RecentDir{Path: p, Name: filepath.Base(p), LastUsed: last[p].UTC()})
		if len(out) == 15 {
			break
		}
	}
	return out
}
