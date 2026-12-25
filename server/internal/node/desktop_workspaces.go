package node

import (
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/desktop"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// desktopWorkspaces lists saved desktop projects independently of running terminals and conversations. A scoped
// assistant node must not discover the user's desktop projects, even if its process inherited that user's home.
func (n *Node) desktopWorkspaces() ([]proto.Workspace, int, []proto.WorkspaceSourceError) {
	if n.sessionScope != nil || !filepath.IsAbs(n.home) {
		return nil, 0, nil
	}
	var out []proto.Workspace
	var failures []proto.WorkspaceSourceError
	sources := 0
	homes := append([]string{n.codexHome()}, n.codexInventory().Homes...)
	seenHomes := map[string]bool{}
	for _, home := range homes {
		home = codex.CanonicalHome(home, n.home)
		if home == "" || seenHomes[folderKey(home)] {
			continue
		}
		seenHomes[folderKey(home)] = true
		projects, order, err := codexDesktopProjects(home)
		if err != nil {
			failures = append(failures, proto.WorkspaceSourceError{Source: "codex_app", Error: err.Error()})
		}
		if projects == nil {
			continue // No saved desktop project source, rather than a successful empty terminal inventory.
		}
		sources++
		ids := slices.Clone(order)
		seenIDs := map[string]bool{}
		ids = slices.DeleteFunc(ids, func(id string) bool {
			_, exists := projects[id]
			if !exists || seenIDs[id] {
				return true
			}
			seenIDs[id] = true
			return false
		})
		var rest []string
		for id := range projects {
			if !seenIDs[id] {
				rest = append(rest, id)
			}
		}
		sort.Strings(rest)
		ids = append(ids, rest...)
		for i, id := range ids {
			p := projects[id]
			projectID := desktop.ProjectID(home, id)
			roots := p.RootPaths
			if len(roots) == 0 {
				out = append(out, proto.Workspace{ID: projectID, Source: "codex_app", SourceID: projectID,
					Title: p.Name, ProjectID: projectID, ProjectName: p.Name, Index: i + 1, Online: true})
				continue
			}
			seenRoots := map[string]bool{}
			for _, root := range roots {
				if !filepath.IsAbs(root) || inICloud(root) || n.cwdBlocked(root) {
					continue
				}
				cwd := filepath.Clean(root)
				real := n.sessionWorkspaceCwd(cwd)
				if real != "" {
					cwd = real
				}
				if seenRoots[folderKey(cwd)] {
					continue
				}
				seenRoots[folderKey(cwd)] = true
				// Saved project identity distinguishes projects sharing a directory. Root-specific row IDs keep
				// every directory of one project independently selectable.
				out = append(out, proto.Workspace{ID: projectID + ":" + folderKey(cwd), Source: "codex_app", SourceID: projectID,
					Title: firstNonEmpty(strings.TrimSpace(p.Name), filepath.Base(cwd)), Cwd: cwd,
					ProjectID: projectID, ProjectName: p.Name, ProjectPath: cwd, Index: i + 1, Online: true, Available: real != ""})
			}
		}
	}
	return out, sources, failures
}
