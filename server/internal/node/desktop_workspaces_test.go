package node

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/desktop"
)

func desktopCatalogJSON(t *testing.T, path string, value any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDesktopWorkspacesWithoutTerminalOrSessions(t *testing.T) {
	home := physicalTempDir(t)
	root := filepath.Join(home, "code", "app")
	other := filepath.Join(home, "code", "other")
	for _, dir := range []string{root, other} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	desktopCatalogJSON(t, filepath.Join(home, ".codex", ".codex-global-state.json"), map[string]any{
		"local-projects": map[string]desktop.Project{
			"first": {Name: "Renamed project", RootPaths: []string{root}},
			"multi": {Name: "Two directories", RootPaths: []string{other, root, other}},
			"empty": {Name: "No directory yet"},
		},
		"project-order": []string{"empty", "first", "multi"},
	})
	n := &Node{home: home}
	got, err := n.listWorkspaces(context.Background())
	if err != nil || len(got.Workspaces) != 4 || len(got.Errors) != 0 {
		t.Fatalf("desktop-only catalog = %+v, %v", got, err)
	}
	if empty := got.Workspaces[0]; empty.Title != "No directory yet" || empty.Index != 1 || empty.Cwd != "" || empty.Available {
		t.Fatalf("empty project = %+v", empty)
	}
	first := got.Workspaces[1]
	if first.Title != "Renamed project" || first.Source != "codex_app" || first.SourceID != first.ProjectID ||
		first.Cwd != root || !first.Online || !first.Available || first.Index != 2 {
		t.Fatalf("saved project = %+v", first)
	}
	if got.Workspaces[2].ProjectID != got.Workspaces[3].ProjectID || got.Workspaces[2].ID == got.Workspaces[3].ID {
		t.Fatalf("multi-root identity = %+v", got.Workspaces[2:])
	}
}

func TestDesktopWorkspacesKeepPartialSourcesAndEmptyCatalog(t *testing.T) {
	home := t.TempDir()
	state := filepath.Join(home, ".codex", ".codex-global-state.json")
	desktopCatalogJSON(t, state, map[string]any{"local-projects": map[string]any{}})
	failed := &workspaceHost{bareHost: bareHost{kind: host.Herdr}, err: errors.New("snapshot failed")}
	n := &Node{home: home, hosts: host.NewRegistry(failed)}
	got, err := n.listWorkspaces(context.Background())
	if err != nil || got.Workspaces == nil || len(got.Workspaces) != 0 || len(got.Errors) != 1 || got.Errors[0].Source != host.Herdr {
		t.Fatalf("valid empty desktop source with failed host = %+v, %v", got, err)
	}
	if err := os.Remove(state); err != nil {
		t.Fatal(err)
	}
	// With neither a saved desktop source nor a successful host, a failure remains a failure.
	if _, err := n.listWorkspaces(context.Background()); err == nil || !strings.Contains(err.Error(), "snapshot failed") {
		t.Fatalf("failed source without desktop = %v", err)
	}
}

func TestDesktopWorkspacesRespectScopeAndBlockedDirectories(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, "private")
	desktopCatalogJSON(t, filepath.Join(home, ".codex", ".codex-global-state.json"), map[string]any{
		"local-projects": map[string]desktop.Project{"p": {Name: "Project", RootPaths: []string{root}}},
	})
	n := &Node{home: home, sessionScope: &nodeSessionScope{dir: root}}
	if projects, sources, errs := n.desktopWorkspaces(); len(projects) != 0 || sources != 0 || len(errs) != 0 {
		t.Fatalf("scoped node discovered desktop projects: %+v %d %+v", projects, sources, errs)
	}
	n.sessionScope = nil
	n.cdirs = &claudeDirs{blocked: []string{root}}
	if projects, sources, errs := n.desktopWorkspaces(); len(projects) != 0 || sources != 1 || len(errs) != 0 {
		t.Fatalf("blocked directory listed: %+v %d %+v", projects, sources, errs)
	}
}
