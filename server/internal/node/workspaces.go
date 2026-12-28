package node

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/pathutil"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const workspaceDirectoryCacheTTL = 30 * time.Second

type workspaceDirectoryEntry struct {
	cwd string
	at  time.Time
}

type workspaceDirectoryCache struct {
	sync.Mutex
	entries map[string]workspaceDirectoryEntry
}

// sessionWorkspaceCwd verifies physical directory identity without changing the
// runtime's original cwd. Cache both successful and failed lookups: offline
// transcripts and live sessions are listed every second, often sharing a cwd.
func (n *Node) sessionWorkspaceCwd(cwd string) string {
	path := pathutil.Resolve(cwd, "", n.home)
	if path == "" || inICloud(path) {
		return ""
	}
	c := &n.workspaceDirs
	c.Lock()
	defer c.Unlock()
	if entry, ok := c.entries[path]; ok && time.Since(entry.at) < workspaceDirectoryCacheTTL {
		return entry.cwd
	}
	real := n.discoverWorkspaceCwd(path)
	// The catalog of recent session directories is bounded; discard old entries
	// if a long-lived node has visited more paths than the recent inventory holds.
	if c.entries == nil || len(c.entries) >= 512 {
		c.entries = map[string]workspaceDirectoryEntry{}
	}
	c.entries[path] = workspaceDirectoryEntry{cwd: real, at: time.Now()}
	return real
}

func (n *Node) discoverWorkspaceCwd(path string) string {
	if n.discovery != nil {
		return n.fileService().DiscoveredDirectory(path)
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil || inICloud(real) {
		return ""
	}
	if st, err := os.Stat(real); err != nil || !st.IsDir() {
		return ""
	}
	return real
}

func fillSpaceDirectories(spaces []host.Space, panes []host.Agent) {
	harness.FillSpaceDirectories(spaces, panes)
}

// listWorkspaces is the machine's workspace catalog: native desktop projects and each terminal host's workspaces, with
// or without sessions.
func (n *Node) listWorkspaces(ctx context.Context) (proto.WorkspacesResponse, error) {
	out := proto.WorkspacesResponse{Workspaces: []proto.Workspace{}}
	desktop, desktopSources, desktopErrors := n.desktopWorkspaces()
	out.Workspaces = append(out.Workspaces, desktop...)
	out.Errors = append(out.Errors, desktopErrors...)
	hs := n.hosts.All()
	if len(hs) == 0 && desktopSources == 0 && len(desktopErrors) == 0 {
		return out, fmt.Errorf("unsupported: this node has no workspace host")
	}
	var failures []error
	for _, failure := range desktopErrors {
		failures = append(failures, fmt.Errorf("%s workspaces: %s", failure.Source, failure.Error))
	}
	succeeded := desktopSources
	for _, h := range hs {
		var spaces []host.Space
		var err error
		// Classic herdr's launcher listing predates snapshot support. Prefer the
		// full layout for its pane directories, keeping workspace.list as fallback.
		if classic, ok := h.(*herdrHost); ok {
			if l, e := h.Snapshot(ctx); e == nil && l != nil {
				spaces = l.Spaces
			} else {
				spaces, err = classic.Spaces(ctx)
			}
		} else if lister, ok := h.(host.SpaceLister); ok {
			spaces, err = lister.Spaces(ctx)
		} else {
			var l *host.Layout
			l, err = h.Snapshot(ctx)
			if err == nil && l != nil {
				spaces = l.Spaces
			} else if err == nil {
				err = fmt.Errorf("unsupported: host returned no workspace layout")
			}
		}
		if errors.Is(err, host.ErrNotRunning) {
			// Not running on this computer: it has no workspaces, as in the agents list. Not a source
			// error the board should show.
			continue
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("%s workspaces: %w", h.Kind(), err))
			out.Errors = append(out.Errors, proto.WorkspaceSourceError{Source: h.Kind(), Error: err.Error()})
			continue
		}
		succeeded++
		seen := map[string]bool{}
		for _, s := range spaces {
			if s.ID == "" || seen[s.ID] {
				continue
			}
			seen[s.ID] = true
			out.Workspaces = append(out.Workspaces, proto.Workspace{ID: s.ID, Source: h.Kind(), SourceID: s.ID,
				Title: firstOf(s.DisplayName, s.Label), Cwd: n.catalogDir(s.Cwd), Branch: s.Branch, Online: true, Available: true,
				ParentSourceID: s.ParentID, Index: s.Number,
				ProjectID: s.ProjectID, ProjectName: s.ProjectName, ProjectPath: s.ProjectPath, IsMain: s.IsMain,
				Unread: s.Unread, SidebarStatus: s.SidebarStatus, WorkspaceKind: s.WorkspaceKind, Head: s.Head})
		}
	}
	if succeeded == 0 && len(failures) > 0 {
		// Every source that runs here failed: an error, not an empty catalog.
		return proto.WorkspacesResponse{}, errors.Join(failures...)
	}
	return out, nil
}

// catalogDir is a workspace's folder as the catalog names it: its physical directory (symbolic links resolved), as
// the node names a session's working tree; as written when it cannot be resolved (gone, or in iCloud Drive).
func (n *Node) catalogDir(cwd string) string {
	if path := pathutil.Resolve(cwd, "", n.home); path != "" && !inICloud(path) {
		if real, err := n.discoverDirectoryPath(path); err == nil && !inICloud(real) {
			return real
		}
	}
	return cwd
}

func (n *Node) discoverDirectoryPath(path string) (string, error) {
	if n.discovery != nil {
		return n.fileService().DiscoveryPath("", path)
	}
	return filepath.EvalSymlinks(path)
}

// resolveWorkspace validates a directory binding on the machine that owns it.
// It performs no host, terminal, agent, or Git operations. The id is the physical path; so is the cwd, unless terminal
// asks for the spelling an Agent is started in: the home's own spelling of that directory when the home is a link
// (visiblePath), since a terminal in a container that mounts the home at $HOME has no directory under the home's real
// path (#10365). The hub compares task folders with the home's two spellings folded (node.info home_real), so either
// names the same folder there. For a terminal it also makes the git links of the linked worktree the directory is in
// portable (portableWorktreeLinks: files only, no git run), as a checkout made before, or by git on the host, still
// names the real path.
func (n *Node) resolveWorkspace(asked string, terminal bool) (proto.Workspace, error) {
	path := pathutil.Resolve(asked, "", n.home)
	if path == "" {
		return proto.Workspace{}, fmt.Errorf("workspace path must be an absolute directory or ~/ path")
	}
	real, err := n.fileService().WorkspacePath(path)
	if err != nil {
		if os.IsNotExist(err) {
			return proto.Workspace{}, harness.MissingDirectoryError(i18n.Default, path, false)
		}
		return proto.Workspace{}, fmt.Errorf("resolve workspace directory: %w", err)
	}
	st, err := os.Stat(real)
	if err != nil {
		if os.IsNotExist(err) {
			return proto.Workspace{}, harness.MissingDirectoryError(i18n.Default, path, false)
		}
		return proto.Workspace{}, fmt.Errorf("stat workspace directory: %w", err)
	}
	if !st.IsDir() {
		return proto.Workspace{}, harness.MissingDirectoryError(i18n.Default, path, false)
	}
	cwd := real
	if terminal {
		cwd = n.visiblePath(real)
		if top := worktreeTop(real); top != "" {
			n.portableWorktreeLinks(top)
		}
	}
	return proto.Workspace{ID: real, Source: "directory", SourceID: real, Title: filepath.Base(real),
		Cwd: cwd, Online: true, Available: true}, nil
}
