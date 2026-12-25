package node

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/node/interactivetty"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func sessionsByID(list []proto.Session) map[string]proto.Session {
	out := make(map[string]proto.Session, len(list))
	for _, s := range list {
		out[s.SessionID] = s
	}
	return out
}

// #13533, as seen on Linux: an agy Agent runs in a herdr pane in the workspace rooted in a folder, and an agy
// conversation runs on the agy runtime in the same folder. The runtime names its space by the folder's path, which made
// a second project; the conversation is in the herdr workspace's now. The home folder is reached through a link to
// another volume: herdr names the workspace's folder through the link, the runtime by its physical path.
func TestFolderSpaceAgyRuntimeConversationJoinsTheHerdrWorkspace(t *testing.T) {
	n, herdr, home := herdrNode(t)
	volume := mkdir(t, filepath.Join(physicalTempDir(t), "volume"))
	app := mkdir(t, filepath.Join(volume, "code", "app"))
	link := filepath.Join(home, "linked")
	if err := os.Symlink(volume, link); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(link, "code", "app")
	conversation := "agy-" + agyOtherTestID
	opaque := "agy-opaque"
	n.runtimes = newRuntimeRegistry()
	rt := n.runtimes.add(nil)
	rt.ready, rt.hello.Runtime = true, agyAgent
	n.runtimes.setSessions(rt, normalizeRuntimeSessions(rt, []proto.Session{
		{SessionID: conversation, Agent: agyAgent, Cwd: linked, Status: proto.StatusIdle, Title: "on the runtime", SpaceID: "~/linked/code/app", SpaceName: "app"},
		{SessionID: opaque, Agent: agyAgent, Cwd: app, Status: proto.StatusIdle, SpaceID: "companion-project", SpaceName: "app"},
	}))
	herdr.reply("session.snapshot", snapshot(
		[]any{map[string]any{"workspace_id": "w1", "label": "app", "number": 1, "cwd": linked}},
		nil,
		nil,
		nil))

	rows := sessionsByID(listSessions(t, n))
	if s := rows[opaque]; s.SpaceID != "w1" || s.WorkspaceCwd != app || s.Cwd != app {
		t.Fatalf("opaque runtime space did not join the physical workspace: %+v", s)
	}
	s, ok := rows[conversation]
	if !ok {
		t.Fatalf("%s is not listed", conversation)
	}
	if s.WorkspaceCwd != app || s.Cwd != linked || s.SpaceID != "w1" || s.SpaceName != "app" || s.SpaceIndex != 1 || s.SpaceKind != agyAgent || s.SourceKind != proto.SourceRuntime {
		t.Errorf("the runtime's conversation: space %q %q #%d (%s, %s), want w1 app #1 (agy, runtime)",
			s.SpaceID, s.SpaceName, s.SpaceIndex, s.SpaceKind, s.SourceKind)
	}
}

// The rules of placeInFolders, on rows as the list has them: which space stands for a folder, which workspace a folder's
// sessions join, and the folder's own space when none.
func TestPlaceInFolders(t *testing.T) {
	// /home/me is a link to /vol/me; /gone was removed.
	dirs := map[string]string{
		"/code/app": "/code/app", "/code/site": "/code/site", "/code/docs": "/code/docs", "/code/both": "/code/both",
		"/code/tasks":    "/code/tasks",
		"/home/me/notes": "/vol/me/notes", "/vol/me/notes": "/vol/me/notes",
	}
	physical := func(p string) string { return dirs[p] }
	space := func(kind, id, name string) proto.Session {
		return proto.Session{SpaceKind: kind, SpaceID: id, SpaceName: name}
	}
	runtimeRow := func(runtime, dir string) proto.Session {
		return proto.Session{SourceKind: proto.SourceRuntime, SourceInstanceID: runtime, SpaceKind: runtime, SpaceID: dir, SpaceName: filepath.Base(dir)}
	}
	codexApp := space(codexAppKind, projectSpace+"/code/site", "Website")
	codexApp.SpaceIndex = 2
	assistant := runtimeRow(agyAgent, "/code/app")
	assistant.Assistant = true
	workspaces := []folderWorkspace{
		{host.Herdr, host.Space{ID: "w1", Label: "app", Number: 1, Cwd: "/code/app"}},
		// /code/docs: botmux's topics (a directory group) go after a host's workspace
		{host.Botmux, host.Space{ID: dirSpace + "/code/docs", Label: "docs", Number: 1, Cwd: "/code/docs"}},
		{host.Herdr, host.Space{ID: "w4", Label: "Fix the build", Number: 4, Cwd: "/code/docs"}},
		// /code/both: of two named after the folder, herdr's
		{host.Botmux, host.Space{ID: "sp1", Label: "both", Number: 1, Cwd: "/code/both"}},
		{host.Herdr, host.Space{ID: "w7", Label: "both", Number: 7, Cwd: "/code/both"}},
		{host.Herdr, host.Space{ID: "w2", Label: "Release", Number: 2, Cwd: "/code/both"}},
		// /code/tasks: two task workspaces, neither the folder's
		{host.Herdr, host.Space{ID: "w5", Label: "Task one", Number: 5, Cwd: "/code/tasks"}},
		{host.Herdr, host.Space{ID: "w6", Label: "Task two", Number: 6, Cwd: "/code/tasks"}},
		// a workspace whose folder is gone joins nothing
		{host.Herdr, host.Space{ID: "w9", Label: "gone", Number: 9, Cwd: "/gone"}},
	}
	list := []proto.Session{
		// 0: a host's own: as it is; 1, 2: a desktop app's and a runtime's in its folder join it
		space(host.Herdr, "w1", "app"),
		space(proto.SourceClaudeDesktop, projectSpace+"/code/app", "app"),
		runtimeRow(agyAgent, "/code/app"),
		// 3 to 5: no workspace there: the folder's own space, named and numbered as the Codex App has its project
		codexApp,
		space(proto.SourceClaudeDesktop, projectSpace+"/code/site", "site"),
		runtimeRow("dsh", "/code/site"),
		// 6, 7: the same folder through a link and by its physical path: its own space, by the physical path
		runtimeRow(agyAgent, "/home/me/notes"),
		space(proto.SourceClaudeDesktop, projectSpace+"/vol/me/notes", "notes"),
		// 8: a host's workspace before the directory group; 9: of several, the one named after the folder
		runtimeRow(agyAgent, "/code/docs"),
		space(proto.SourceClaudeDesktop, projectSpace+"/code/both", "both"),
		// 10: several, none named after the folder: which is the folder's is not known, so its own space
		runtimeRow(agyAgent, "/code/tasks"),
		// 11 to 14, as they are: the assistant's (in no project), a folder this computer does not have, no folder, the
		// Codex App's chats in no project
		assistant,
		runtimeRow(agyAgent, "/gone"),
		runtimeRow(agyAgent, "relative"),
		space(codexAppKind, "codex-chats:/home/me/.codex", "Codex chats"),
		// 15: in no space (a claude in an IDE's terminal) in a workspace's folder: it joins the workspace
		{SourceKind: proto.SourceClaudeTerminal, Cwd: "/code/app"},
		// 16 to 21, in no project still: at rest in a folder no workspace is rooted in (through a link), in a folder
		// whose workspace is not known, the assistant's, one under the session that started it, one in the health space,
		// one with no absolute folder
		{Cwd: "/home/me/notes"},
		{Cwd: "/code/tasks"},
		{Assistant: true, Cwd: "/code/app"},
		{ParentSessionID: "parent", Cwd: "/code/app"},
		{Space: "health", Cwd: "/code/app"},
		{Cwd: "relative"},
	}
	want := []struct {
		id, name string
		index    int32
		parent   string
	}{
		{"w1", "app", 0, ""},
		{"w1", "app", 1, ""},
		{"w1", "app", 1, ""},
		{projectSpace + "/code/site", "Website", 2, ""},
		{projectSpace + "/code/site", "Website", 2, ""},
		{projectSpace + "/code/site", "Website", 2, ""},
		{projectSpace + "/vol/me/notes", "notes", 0, ""},
		{projectSpace + "/vol/me/notes", "notes", 0, ""},
		{"w4", "Fix the build", 4, ""},
		{"w7", "both", 7, ""},
		{projectSpace + "/code/tasks", "tasks", 0, ""},
		{"/code/app", "app", 0, ""},
		{"/gone", "gone", 0, ""},
		{"relative", "relative", 0, ""},
		{"codex-chats:/home/me/.codex", "Codex chats", 0, ""},
		{"w1", "app", 1, ""},
		{}, {}, {}, {}, {}, {},
	}
	kinds := make([]string, len(list))
	for i := range list {
		kinds[i] = list[i].SpaceKind
	}
	placeInFolders(list, workspaces, host.Herdr, physical)
	for i, w := range want {
		s := list[i]
		if s.SpaceID != w.id || s.SpaceName != w.name || s.SpaceIndex != w.index || s.ParentSpaceID != w.parent || s.SpaceKind != kinds[i] {
			t.Errorf("row %d: %q %q #%d under %q (%s), want %q %q #%d under %q (%s)", i, s.SpaceID, s.SpaceName, s.SpaceIndex,
				s.ParentSpaceID, s.SpaceKind, w.id, w.name, w.index, w.parent, kinds[i])
		}
	}

	// A list with no session whose space stands for a folder is not looked at: no workspace, no path.
	n, _ := testNode(t)
	quiet := []proto.Session{space(host.Herdr, "w1", "app"), {SessionID: "none"}}
	n.joinFolderSpaces(quiet)
	if quiet[0].SpaceID != "w1" || quiet[1].SpaceID != "" {
		t.Errorf("a list with no folder space changed: %+v", quiet)
	}
}

// A space action names its host by a session's space_kind; one that is no host's goes to the workspace's.
func TestSpaceHostKind(t *testing.T) {
	for kind, want := range map[string]string{
		"": "", host.Herdr: host.Herdr, host.Botmux: host.Botmux, host.Tmux: host.Tmux, "orca": "", "paseo": "",
		proto.SourceClaudeDesktop: "", codexAppKind: "", agyAgent: "", "dsh": "",
	} {
		if got := spaceHostKind(kind); got != want {
			t.Errorf("spaceHostKind(%q) = %q, want %q", kind, got, want)
		}
	}
}

func TestRuntimeWorktreeJoinsDeepestRegisteredAncestor(t *testing.T) {
	const project = "/work/workspace"
	const repo = project + "/repos/app"
	list := []proto.Session{
		{SourceKind: proto.SourceRuntime, Cwd: repo + "/.worktrees/task/src"},
		{SourceKind: proto.SourceRuntime, Cwd: "/elsewhere/linked/src", RepoRoot: repo},
		{SourceKind: proto.SourceRuntime, Cwd: project + "/repos/.worktrees/other/task"},
		{SourceKind: proto.SourceRuntime, Cwd: project + "-other/repos"},
	}
	registered := []folderWorkspace{
		{host.Herdr, host.Space{ID: "root", Label: "Workspace", Cwd: project}},
		{host.Herdr, host.Space{ID: "app", Label: "App", Cwd: repo}},
	}
	placeInFolders(list, registered, host.Herdr, func(dir string) string { return dir })
	for i, want := range []string{"app", "app", "root", ""} {
		if list[i].SpaceID != want {
			t.Fatalf("%s grouped as %q, want %q", list[i].Cwd, list[i].SpaceID, want)
		}
	}
}

func TestInteractiveTemporaryWorkspaceNeverHijacksFolderSpace(t *testing.T) {
	n, herdr, _ := herdrNode(t)
	root := physicalTempDir(t)
	project := mkdir(t, filepath.Join(root, "project"))
	foreign := mkdir(t, filepath.Join(root, "scratch"))

	convID := "agy-" + agyOtherTestID
	n.runtimes = newRuntimeRegistry()
	rt := n.runtimes.add(nil)
	rt.ready, rt.hello.Runtime = true, agyAgent
	n.runtimes.setSessions(rt, normalizeRuntimeSessions(rt, []proto.Session{
		{SessionID: convID, Agent: agyAgent, Cwd: project, Status: proto.StatusIdle, Title: "runtime task", SpaceID: project, SpaceName: "project"},
	}))

	// Case 1: Main workspace has mixed foreign-dir panes (3 in project, 1 in scratch) while a temporary interactive
	// workspace and a renamed active interactive workspace both point to the same project folder.
	n.interactivePanes.Store("holder-session", &interactivetty.ActiveTerminal{
		ID: "tty-1", SessionID: "holder-session", SpaceID: "wOwned", PaneID: "wOwned:p1", Command: "sh", Title: "sh",
	})
	t.Cleanup(func() { n.interactivePanes.Delete("holder-session") })

	herdr.reply("session.snapshot", snapshot(
		[]any{
			map[string]any{"workspace_id": "wMain", "label": "project", "number": 1},
			map[string]any{"workspace_id": "wLegacy", "label": interactivetty.SpaceLabelPrefix + "shell", "number": 2, "cwd": project},
			map[string]any{"workspace_id": "wOwned", "label": "project", "number": 3, "cwd": project},
		},
		nil,
		nil,
		[]any{
			map[string]any{"pane_id": "wMain:p1", "workspace_id": "wMain", "cwd": project},
			map[string]any{"pane_id": "wMain:p2", "workspace_id": "wMain", "cwd": project},
			map[string]any{"pane_id": "wMain:p3", "workspace_id": "wMain", "cwd": project},
			map[string]any{"pane_id": "wMain:p4", "workspace_id": "wMain", "cwd": foreign},
			map[string]any{"pane_id": "wLegacy:p1", "workspace_id": "wLegacy", "cwd": project},
			map[string]any{"pane_id": "wOwned:p1", "workspace_id": "wOwned", "cwd": project},
		},
	))

	rows := sessionsByID(listSessions(t, n))
	got, ok := rows[convID]
	if !ok {
		t.Fatalf("runtime session %s missing", convID)
	}
	if got.SpaceID != "wMain" || got.SpaceName != "project" || got.SpaceIndex != 1 {
		t.Fatalf("session hijacked or ungrouped: got SpaceID=%q SpaceName=%q #%d, want wMain project #1", got.SpaceID, got.SpaceName, got.SpaceIndex)
	}

	// Case 2: Even if no main workspace has a resolvable Cwd, temporary interactive workspaces alone must never
	// claim the folder space; sessions fall back to the folder's own projectSpace with the folder basename.
	herdr.reply("session.snapshot", snapshot(
		[]any{
			map[string]any{"workspace_id": "wMixed", "number": 1},
			map[string]any{"workspace_id": "wLegacy", "label": interactivetty.SpaceLabelPrefix + "cli", "number": 2, "cwd": project},
			map[string]any{"workspace_id": "wOwned", "label": "project", "number": 3, "cwd": project},
		},
		nil,
		nil,
		[]any{
			map[string]any{"pane_id": "wMixed:p1", "workspace_id": "wMixed", "cwd": project},
			map[string]any{"pane_id": "wMixed:p2", "workspace_id": "wMixed", "cwd": foreign},
			map[string]any{"pane_id": "wLegacy:p1", "workspace_id": "wLegacy", "cwd": project},
			map[string]any{"pane_id": "wOwned:p1", "workspace_id": "wOwned", "cwd": project},
		},
	))
	rows = sessionsByID(listSessions(t, n))
	got = rows[convID]
	if got.SpaceID != projectSpace+project || got.SpaceName != "project" {
		t.Fatalf("temporary workspace claimed folder fallback: got SpaceID=%q SpaceName=%q, want %q project", got.SpaceID, got.SpaceName, projectSpace+project)
	}

	// Direct folderWorkspaces / placeInFolders calls also ignore structured SpaceKind and legacy labels.
	direct := []proto.Session{{SourceKind: proto.SourceRuntime, SourceInstanceID: agyAgent, SpaceKind: agyAgent, SpaceID: project, SpaceName: "project"}}
	placeInFolders(direct, []folderWorkspace{
		{host.Herdr, host.Space{ID: "wKind", Label: "custom", WorkspaceKind: interactivetty.SpaceKind, Cwd: project}},
		{host.Herdr, host.Space{ID: "wPrefix", Label: interactivetty.SpaceLabelPrefix + "tool", Cwd: project}},
	}, host.Herdr, func(dir string) string { return dir })
	if direct[0].SpaceID != projectSpace+project || direct[0].SpaceName != "project" {
		t.Fatalf("placeInFolders let temporary workspace claim folder: %+v", direct[0])
	}

	// workspaceFor must not reuse an owned temporary interactive workspace even if its label matches the folder basename.
	herdr.reply("workspace.list", map[string]any{"workspaces": []any{
		map[string]any{"workspace_id": "wOwned", "label": "project", "cwd": project},
		map[string]any{"workspace_id": "wReal", "label": "project", "cwd": project},
	}})
	wsID, err := n.workspaceFor(context.Background(), n.hosts.Get(host.Herdr).(host.Launcher), project)
	if err != nil || wsID != "wReal" {
		t.Fatalf("workspaceFor = %q, %v; want wReal", wsID, err)
	}
}

func TestPersonaRuntimeWithoutGitUsesPhysicalFolderOrRegisteredProject(t *testing.T) {
	const root = "/work/registered"
	const folder = "/work/operations"
	list := []proto.Session{
		{SourceKind: proto.SourceRuntime, StartedByPersona: true, Cwd: "/link/operations"},
		{SourceKind: proto.SourceRuntime, StartedByPersona: true, Cwd: root + "/.worktrees/task"},
		{SourceKind: proto.SourceRuntime, StartedByPersona: true, Cwd: folder, Assistant: true},
		{SourceKind: proto.SourceRuntime, Cwd: folder},
		{SourceKind: proto.SourceRuntime, StartedByPersona: true, Cwd: "/missing"},
		{SourceKind: proto.SourceRuntime, StartedByPersona: true, Cwd: "relative"},
		{SourceKind: proto.SourceRuntime, StartedByPersona: true, Cwd: folder, ParentSessionID: "parent"},
		{SourceKind: proto.SourceRuntime, StartedByPersona: true, Cwd: "/work/existing", SpaceID: "custom"},
		{SourceKind: proto.SourceRuntime, Cwd: root, SpaceID: projectSpace + root},
	}
	placeInFolders(list, nil, host.Herdr, func(path string) string {
		switch path {
		case "/link/operations":
			return folder
		case "/missing":
			return ""
		default:
			return path
		}
	})
	for i, want := range []string{projectSpace + folder, projectSpace + root, "", "", "", "", "", "custom", projectSpace + root} {
		if list[i].SpaceID != want {
			t.Errorf("%s: space = %q, want %q", list[i].Cwd, list[i].SpaceID, want)
		}
	}
	if list[0].SpaceName != "operations" || list[1].SpaceName != "registered" {
		t.Fatalf("project names: %q, %q", list[0].SpaceName, list[1].SpaceName)
	}
}
