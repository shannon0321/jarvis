package desktop

import (
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"
	"github.com/shannon0321/jarvis/server/internal/pathutil"
)

const sidebarMax = 2000

// Sidebar joins the App's legacy sidebar state with its native project catalog and thread assignments.
// Projects and memberships migrate independently, so both sources remain readable until that migration finishes.
type Sidebar struct {
	unread      map[string]bool
	projectless map[string]bool
	assigned    map[string]string // thread → project id
	projects    map[string]Project
	sidebar     []string // the threads of both lists that are valid ids, sorted: what codexAppThreads looks up

	order []string // the App's projects in its sidebar's order (project-order)

	namesOnce sync.Once
	names     map[string]string // a project's folder (real path) → the App's name for it; see folderName
	places    map[string]int    // a project's folder (real path) → its place in order, from 1; see folderPlace
}

type Project struct {
	Name      string   `json:"name"`
	RootPaths []string `json:"rootPaths"`
}

type stateCache struct {
	stamp    string
	revision uint64
	state    *Sidebar
}

func (d *Catalog) State(home string) *Sidebar {
	snapshot, snapshotErr := d.Snapshot(home)
	if v, ok := d.states.Load(home); ok {
		c := v.(stateCache)
		if snapshotErr != nil || c.stamp == snapshot.Stamp && c.revision == snapshot.Revision {
			return c.state
		}
	}
	if snapshot.Projects == nil {
		return nil
	}
	raw, ok := codex.ReadDesktopSidebar(filepath.Join(home, ".codex-global-state.json"))
	if !ok {
		return nil
	}
	s := &Sidebar{unread: raw.Unread, projectless: map[string]bool{}, assigned: map[string]string{}, projects: snapshot.Projects, order: snapshot.Order}
	for _, id := range raw.Projectless {
		s.projectless[id] = true
	}
	for id, a := range raw.Assignments {
		pid := a
		if canonical := snapshot.NativeProjectIDs[pid]; canonical != "" {
			pid = canonical
		}
		s.assigned[id] = pid
	}
	for id, pid := range snapshot.ThreadProjects {
		if pid == "" {
			delete(s.assigned, id)
			s.projectless[id] = true
			continue
		}
		s.assigned[id] = pid
		delete(s.projectless, id)
	}
	add := func(id string) {
		if nodeclient.ValidSessionID(id) && len(s.sidebar) < sidebarMax {
			s.sidebar = append(s.sidebar, id)
		}
	}
	for id := range s.projectless {
		add(id)
	}
	for id := range s.assigned {
		add(id)
	}
	slices.Sort(s.sidebar)
	s.sidebar = slices.Compact(s.sidebar)
	d.states.Store(home, stateCache{stamp: snapshot.Stamp, revision: snapshot.Revision, state: s})
	return s
}

// project: the App project a thread is listed under — the one it was put in, else the one whose root holds its cwd.
func (a *Sidebar) ProjectFor(thread, cwd string) (id, name string) {
	if a == nil {
		return "", ""
	}
	if pid := a.assigned[thread]; pid != "" {
		if p, ok := a.projects[pid]; ok && p.Name != "" {
			return pid, p.Name
		}
	}
	best := ""
	for pid, p := range a.projects {
		for _, root := range p.RootPaths {
			root = filepath.Clean(root)
			if pathutil.WithinFolder(cwd, root) && len(root) > len(best) {
				best, id, name = root, pid, p.Name
			}
		}
	}
	return id, name
}

// FolderPlacement returns the saved project name and its one-based sidebar position.
func (a *Sidebar) FolderPlacement(root string, resolve func(string) string) (string, int) {
	if a == nil || root == "" {
		return "", 0
	}
	a.folders(resolve)
	key := pathutil.FolderKey(root)
	return a.names[key], a.places[key]
}

// folders reads the projects' folders once: real paths, as codexProjectRoot gives a repository's root.
func (a *Sidebar) folders(resolve func(string) string) {
	a.namesOnce.Do(func() {
		a.names, a.places = map[string]string{}, map[string]int{}
		place := map[string]int{}
		for i, id := range a.order {
			if _, ok := place[id]; !ok {
				place[id] = i + 1
			}
		}
		for id, p := range a.projects {
			name := strings.TrimSpace(p.Name)
			for _, r := range p.RootPaths {
				if !filepath.IsAbs(r) {
					continue
				}
				k := pathutil.FolderKey(resolve(filepath.Clean(r)))
				if old, ok := a.names[k]; name != "" && (!ok || name < old) {
					a.names[k] = name
				}
				if i := place[id]; i > 0 && (a.places[k] == 0 || i < a.places[k]) {
					a.places[k] = i
				}
			}
		}
	})
}

// inNoProject: the App keeps chat thread in no project (its sidebar's chats outside every project).
func (a *Sidebar) InNoProject(thread string) bool { return a != nil && a.projectless[thread] }

// listed: the thread is one of the App's sidebar chats (put in a project, or a chat without one). Other tools that
// run the App's own codex binary write "Codex Desktop" rollouts too; the App does not list those.
func (a *Sidebar) Listed(thread string) bool {
	return a != nil && (a.assigned[thread] != "" || a.projectless[thread])
}

// Project looks up a native or legacy project by its canonical catalog ID.
func (a *Sidebar) Project(id string) (Project, bool) {
	p, ok := a.projects[id]
	return p, ok
}

func (a *Sidebar) Unread(thread string) bool { return a != nil && a.unread[thread] }

// ThreadIDs returns the sorted IDs used for reading the desktop's thread rows.
func (a *Sidebar) ThreadIDs() []string { return slices.Clone(a.sidebar) }

// AssignedProject reports the explicit desktop sidebar assignment and position.
func (a *Sidebar) AssignedProject(thread string) (string, Project, int, bool) {
	if a == nil || a.InNoProject(thread) {
		return "", Project{}, 0, false
	}
	id := a.assigned[thread]
	if id == "" {
		return "", Project{}, 0, false
	}
	project, ok := a.projects[id]
	return id, project, slices.Index(a.order, id) + 1, ok
}
