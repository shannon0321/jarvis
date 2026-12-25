package node

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// An Agent started in a new folder or a new worktree is listed in its space while it starts, not only once Claude is
// ready (which waits for its shell, the folder's trust dialog and its input box): its row said no space until then,
// and the apps' By project put it under no project (or a space named by its bare id) until it was opened.
func TestStartingAgentIsListedInItsSpace(t *testing.T) {
	listedRow := func(t *testing.T, n *Node, id string) proto.Session {
		t.Helper()
		if err := n.refreshHosts(context.Background()); err != nil {
			t.Fatal(err)
		}
		for _, s := range n.sessionList(context.Background(), false) {
			if s.SessionID == id {
				return s
			}
		}
		t.Fatalf("starting session %s is not listed", id)
		return proto.Session{}
	}
	t.Run("a new worktree's workspace, named by the app", func(t *testing.T) {
		n, f, home := herdrNode(t)
		dir := mkdir(t, filepath.Join(home, "worktrees", "feature-x"))
		f.reply("tab.create", map[string]any{"tab": map[string]any{"tab_id": "w1:t2"}, "root_pane": map[string]any{"pane_id": "w1:p2"}})
		startHerdr(f, "w1:p2", proto.StatusUnknown)
		f.reply("session.snapshot", snapshot([]any{map[string]any{"workspace_id": "w1", "label": "feature-x", "number": 3, "cwd": dir}},
			[]any{map[string]any{"tab_id": "w1:t2", "workspace_id": "w1", "label": "agent-1", "number": 2}}, nil, nil))
		s, err := n.startAsync("", dir, "claude", "", "w1", "", "", "")
		if err != nil {
			t.Fatal(err)
		}
		if s.SpaceKind != host.Herdr || s.SpaceID != "w1" || s.WorkspaceID != "w1" || !s.Starting {
			t.Fatalf("the start's answer is not in the workspace it was asked for: %+v", s)
		}
		waitCalls(t, f, "pane.send_input", 1) // the tab is made and the command typed; Claude never gets ready here
		row := listedRow(t, n, s.SessionID)
		if !row.Starting || row.PaneID != "" || row.SpaceID != "w1" || row.SpaceName != "feature-x" || row.SpaceIndex != 3 ||
			row.SlotID != "w1:t2" || row.TabID != "w1:t2" || row.SlotName != "agent-1" {
			t.Fatalf("the starting row is not in its workspace and tab: %+v", row)
		}
	})
	t.Run("a new folder: its own space at once, then the workspace its start made, which the hub hears", func(t *testing.T) {
		n, f, home := herdrNode(t, true) // herdr answers while it is still making the workspace
		hub := &wireRec{}
		n.peer = rpc.New("n", hub)
		dir := mkdir(t, filepath.Join(home, "fresh"))
		folder := projectSpace + n.sessionWorkspaceCwd(dir)
		made := make(chan struct{})
		f.reply("workspace.list", map[string]any{"workspaces": []any{}})
		f.handle("workspace.create", func(map[string]any) any {
			<-made // herdr is still making it
			return map[string]any{"workspace": map[string]any{"workspace_id": "w-new", "label": "fresh"},
				"tab": map[string]any{"tab_id": "w-new:t1"}, "root_pane": map[string]any{"pane_id": "w-new:p1"}}
		})
		startHerdr(f, "w-new:p1", proto.StatusUnknown)
		s, err := n.startAsync("", dir, "claude", "", "", "", "", "")
		if err != nil {
			t.Fatal(err)
		}
		// the answer the app puts in its list, and the row the hub lists, before herdr has the folder's workspace: the
		// folder's own space, which groups with that workspace by the folder (a directory group), never no project
		if s.SpaceID != folder || s.SpaceName != "fresh" || s.WorkspaceCwd != n.sessionWorkspaceCwd(dir) || !s.Starting {
			t.Fatalf("the start's answer is not in its folder's space: %+v", s)
		}
		if row := listedRow(t, n, s.SessionID); row.SpaceID != folder || row.SpaceName != "fresh" || row.WorkspaceCwd != s.WorkspaceCwd {
			t.Fatalf("the starting row is not in its folder's space: %+v", row)
		}
		close(made)
		waitCalls(t, f, "pane.send_input", 1) // the tab is made and the command typed; Claude never gets ready here
		// the hub hears the new workspace now, with no list pass of its own (none runs here) and long before Claude is up
		waitFor(t, "a sessions.changed with the start in the workspace its start made", func() bool {
			for _, line := range hub.changed() {
				if strings.Contains(string(line), `"space_id":"w-new"`) && strings.Contains(string(line), s.SessionID) {
					return true
				}
			}
			return false
		})
		waitFor(t, "the push's list built", func() bool {
			building, _, _ := n.listPush.State()
			return !building
		})
		row := listedRow(t, n, s.SessionID)
		if row.SpaceKind != host.Herdr || row.SpaceID != "w-new" || row.WorkspaceID != "w-new" || row.SlotID != "w-new:t1" || row.WorkspaceCwd != s.WorkspaceCwd {
			t.Fatalf("the starting row is not in the workspace its start made: %+v", row)
		}
		f.reply("session.snapshot", snapshot([]any{map[string]any{"workspace_id": "w-new", "label": "fresh", "cwd": dir}}, nil, nil, nil))
		if row = listedRow(t, n, s.SessionID); row.SpaceID != "w-new" || row.SpaceName != "fresh" || !row.Starting {
			t.Fatalf("the starting row is not named as its workspace once herdr lists it: %+v", row)
		}
	})
}

// A runtime's start (DSH here) is answered with the row the node lists for it, placed as the list places it (the
// folder's space Persona starts it in), not with the runtime's own row, which names no space: the app put that answer
// in its list and drew the Agent under no project until it was opened.
func TestARuntimeStartIsAnsweredWithItsListedRow(t *testing.T) {
	n, _ := runtimeNode(t)
	dir := t.TempDir()
	runtime := dialRuntime(t, n, dshHello())
	runtime.answer = func(method string, _ json.RawMessage) (any, error) {
		if method == "session.start" {
			return map[string]any{"session": map[string]any{"session_id": "session-new", "cwd": dir, "status": "idle"}}, nil
		}
		return map[string]any{"ok": true}, nil
	}
	raw, err := nodeCall(t, n, "session.start", map[string]any{"cwd": dir, "launcher": "dsh", "async": true})
	if err != nil {
		t.Fatal(err)
	}
	var started struct {
		Session proto.Session `json:"session"`
	}
	if err := json.Unmarshal(raw, &started); err != nil {
		t.Fatal(err)
	}
	row, ok := listed(t, n)["session-new"]
	if !ok {
		t.Fatal("not listed right after the start")
	}
	got := started.Session
	if got.SpaceID == "" || got.SpaceID != row.SpaceID || got.SpaceName != row.SpaceName || got.WorkspaceCwd != row.WorkspaceCwd || got.Agent != "dsh" {
		t.Fatalf("the start's answer is not its listed row:\nanswer %+v\nlisted %+v", got, row)
	}
}
