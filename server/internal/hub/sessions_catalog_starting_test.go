package hub

import (
	"encoding/json"
	"net/http/httptest"
	neturl "net/url"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// An Agent starting in a new folder is listed by its node in the folder's own space until its host has made the
// folder's workspace, then in that workspace (node: sessionplace.Starting, joinFolderSpaces). By directory both are
// the one folder: never the computer's sessions in no space (No project), and the folder's filter lists it either way.
func TestSessionCatalogKeepsAStartingAgentInItsFolder(t *testing.T) {
	const dir = "/code/fresh"
	for _, row := range []proto.Session{
		{SessionID: "new", Cwd: dir, WorkspaceCwd: dir, Starting: true, StartedByPersona: true, SpaceID: "codex-project:" + dir, SpaceName: "fresh"},
		{SessionID: "new", Cwd: dir, WorkspaceCwd: dir, Starting: true, StartedByPersona: true, SpaceKind: "herdr", SpaceID: "w-new", WorkspaceID: "w-new", SpaceName: "fresh", SlotID: "w-new:t1"},
	} {
		t.Run(row.SpaceID, func(t *testing.T) {
			h := newTestHub(t)
			catalogMachine(h, "box", nil, proto.Session{SessionID: "old", Cwd: "/code/app", SpaceID: "w1", SpaceName: "app"}, row)
			var folder *catalogSpace
			for _, space := range readCatalog(t, h, "&directory_groups=1").Spaces {
				if space.ID == "" {
					t.Fatalf("a starting Agent counted in no space: %+v", space)
				}
				if space.ID == row.SpaceID {
					folder = &space
				}
			}
			if folder == nil || folder.Path != dir || folder.Name != "fresh" || folder.Total != 1 {
				t.Fatalf("the starting Agent's space is not its folder: %+v", folder)
			}
			w := httptest.NewRecorder()
			h.listSessions(w, httptest.NewRequest("GET", "/api/v1/sessions?limit=20&machine_id=box&directory="+neturl.QueryEscape(dir), nil))
			var page struct{ Sessions []proto.Session }
			if err := json.Unmarshal(w.Body.Bytes(), &page); w.Code != 200 || err != nil || len(page.Sessions) != 1 || page.Sessions[0].SessionID != "new" {
				t.Fatalf("the folder's filter: %d %s (%v)", w.Code, w.Body, err)
			}
		})
	}
}
