package desktop

import (
	"os"
	"testing"
)

func TestCodexAppStateFindsNativeProjectsWhenSQLiteBecomesAvailable(t *testing.T) {
	home := t.TempDir()
	projectState(t, home, map[string]any{
		"local-projects": map[string]Project{"legacy": {Name: "Old name"}},
		"app-server-project-id-by-legacy-project-id-by-host": map[string]any{"local:" + home: map[string]string{"legacy": "native"}},
	})
	projectSQL(t, home, nativeProjectSchema+`INSERT INTO projects VALUES ('native', 'Current name', 0);`)
	previousPath := os.Getenv("PATH")
	t.Setenv("PATH", t.TempDir())
	if first := desktopCatalog.State(home); first == nil || first.projects["legacy"].Name != "Old name" {
		t.Fatalf("legacy state without SQLite = %+v", first)
	}
	t.Setenv("PATH", previousPath)
	expireProjectCatalog(home)
	if recovered := desktopCatalog.State(home); recovered == nil || recovered.projects["legacy"].Name != "Current name" {
		t.Fatalf("reader recovery with unchanged files = %+v", recovered)
	}
}

func TestCodexAppStateClearsOnlyMigratedNativeUnassignments(t *testing.T) {
	home := t.TempDir()
	projectState(t, home, map[string]any{
		"local-projects": map[string]Project{"legacy": {Name: "Saved project"}},
		"thread-project-assignments": map[string]any{
			fixtureChat: map[string]string{"projectId": "legacy"},
			fixtureOld:  map[string]string{"projectId": "legacy"},
		},
		"app-server-project-id-by-legacy-project-id-by-host": map[string]any{"local:" + home: map[string]string{"legacy": "native"}},
		"app-server-projects-migration-by-host": map[string]any{"local:" + home: map[string]any{
			"threadAssignmentsMigrated": true, "threadAssignmentsReadMigrated": true, "pendingThreadAssignmentIds": []string{fixtureOld},
		}},
	})
	projectSQL(t, home, nativeProjectSchema+
		`INSERT INTO projects VALUES ('native', 'Saved project', 0);`+
		`CREATE TABLE threads (id TEXT PRIMARY KEY, project_id TEXT, archived INTEGER);`+
		`INSERT INTO threads VALUES ('`+fixtureChat+`', NULL, 0), ('`+fixtureOld+`', NULL, 0), ('`+fixtureExec+`', NULL, 0);`)
	state := desktopCatalog.State(home)
	if state == nil || state.assigned[fixtureChat] != "" || !state.InNoProject(fixtureChat) ||
		state.assigned[fixtureOld] != "legacy" || state.InNoProject(fixtureOld) || state.Listed(fixtureExec) {
		t.Fatalf("migration-aware unassignment = %+v", state)
	}
}

const fixtureChat = "019a0000-0000-7000-8000-000000000001"

const fixtureOld = "019a0000-0000-7000-8000-000000000002"

const fixtureExec = "019a0000-0000-7000-8000-000000000005"
