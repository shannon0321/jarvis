package node

import (
	"time"

	"github.com/shannon0321/jarvis/server/internal/sqlitecli"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/desktop"
	"github.com/shannon0321/jarvis/server/internal/stampcache"
)

var codexAppDBs = stampcache.New[map[string]codex.AppThread](agyClock{}, codex.NativeDBRefresh)
var desktopCatalog = desktop.NewCatalog(time.Now, codexAppDBPath, sqlitecli.JSON, codexAppDBs)

func codexDesktopProjectSnapshot(home string) (desktop.ProjectSnapshot, error) {
	return desktopCatalog.Snapshot(home)
}

func codexDesktopProjects(home string) (map[string]desktop.Project, []string, error) {
	snapshot, err := desktopCatalog.Snapshot(home)
	return snapshot.Projects, snapshot.Order, err
}

func loadCodexAppState(home string) *desktop.Sidebar { return desktopCatalog.State(home) }

// readCodexProjectSelection is a read-only snapshot seam for selection tests.
var readCodexProjectSelection = codexDesktopProjectSnapshot

func parseCodexDesktopProjectID(home, sourceID string) (string, error) {
	return desktop.ResolveProjectID(home, sourceID, readCodexProjectSelection)
}
