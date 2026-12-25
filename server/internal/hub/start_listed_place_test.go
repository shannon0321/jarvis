package hub

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A start answered once it ran (not `starting`) is shown as its computer's list has it: where it is too, not only its
// state. The app puts the answer in its complete list at once, and an answer with no space put a new folder's Agent
// under no project (Other agents) until the chat was opened and read the row again.
func TestAStartIsAnsweredInThePlaceItsListGivesIt(t *testing.T) {
	h, _ := modelTestHub(t)
	h.listedWait = 2 * time.Second
	listed := proto.Session{SessionID: "s1", State: "working", Cwd: "/code/fresh", WorkspaceCwd: "/data/code/fresh",
		RepoRoot: "/data/code/app", Worktree: "/data/code/fresh", Branch: "fresh", SpaceKind: "herdr", SpaceID: "w-new",
		SpaceName: "fresh", SpaceIndex: 4, WorkspaceID: "w-new", SlotID: "w-new:t1", SlotName: "agent-1", SlotIndex: 1, TabID: "w-new:t1"}
	modelsNode(t, h, MachineConfig{ID: "box"}, func(method string, _ map[string]any) (any, error) {
		if method != "session.start" {
			return map[string]any{}, nil
		}
		go func() { // listed a moment after the answer, as a manager's list comes
			time.Sleep(50 * time.Millisecond)
			m := h.machineByID("box")
			m.mu.Lock()
			m.sessions = append(m.sessions, listed)
			m.mu.Unlock()
		}()
		return map[string]any{"session": proto.Session{SessionID: "s1", Cwd: "/code/fresh", Status: proto.StatusWorking}}, nil
	})
	connectAssistant(t, h)
	w := modelsRequest(h, "POST", "/api/v1/sessions", `{"machine_id":"box","cwd":"/code/fresh","launcher":"claude"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("start: %d %s", w.Code, w.Body)
	}
	var res struct{ Session proto.Session }
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	got := res.Session
	if got.State != "working" || got.SpaceKind != "herdr" || got.SpaceID != "w-new" || got.SpaceName != "fresh" || got.SpaceIndex != 4 ||
		got.WorkspaceID != "w-new" || got.SlotID != "w-new:t1" || got.SlotName != "agent-1" || got.SlotIndex != 1 || got.TabID != "w-new:t1" ||
		got.WorkspaceCwd != "/data/code/fresh" || got.RepoRoot != "/data/code/app" || got.Worktree != "/data/code/fresh" || got.Branch != "fresh" {
		t.Fatalf("the start's answer is not where its list puts it: %+v", got)
	}
}
