package assistant

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestHiddenDirectoryAmbientExposure(t *testing.T) {
	for _, runtime := range []string{"claude", "codex"} {
		t.Run(runtime, func(t *testing.T) {
			ft := newFleetTest(t)
			hideExposureDirectory(ft.s, "mac", "~/automation")
			rows := []proto.Session{
				{SessionID: "hidden-needs", Agent: runtime, Cwd: "/home/u/automation/a", Title: "Hidden question", Status: proto.StatusBlocked, UpdatedAt: time.Now()},
				{SessionID: "hidden-done", Agent: runtime, Cwd: "/home/u/automation/b", Title: "Hidden completion", Status: proto.StatusDone, LastText: "Complete", UpdatedAt: time.Now()},
				{SessionID: "visible-work", Agent: runtime, Cwd: "/code/app", Title: "Visible work", Status: proto.StatusWorking, UpdatedAt: time.Now()},
			}
			ft.d.setSessions("mac", rows)
			inventory := ft.s.decorated("mac")
			if len(inventory) != 3 || !inventory[0].HiddenByDirectory() || !inventory[1].HiddenByDirectory() || inventory[2].HiddenByDirectory() {
				t.Fatalf("inventory must remain recorded and marked: %+v", inventory)
			}
			for _, state := range []string{"all", "active", "needs_you", "unread", "done", "muted", "archived"} {
				if got := ft.s.describeAgents(context.Background(), state, "", ""); strings.Contains(got, "Hidden") || strings.Contains(got, "hidden-") {
					t.Fatalf("agents_list state=%s leaked hidden session: %s", state, got)
				}
			}
			agents, ixs, told := ft.s.fleetInputs()
			if got := linkAttention(i18n.Default, agents, ixs, told); got.NeedsYou != 0 {
				t.Fatalf("Link needs-you includes hidden: %+v", got)
			}
			if !ft.s.muted("mac", "hidden-done") {
				t.Fatal("hidden completion can notify")
			}
		})
	}
}

func TestHiddenDirectoryStopsAmbientTriageAndReminders(t *testing.T) {
	s, f := workService(t)
	c := stopped("hidden-session", "Please choose whether to continue")
	c.SetHiddenByDirectory(true)
	f.setSessions("box", c)
	triage(t, s, c.SessionID)
	if _, ok := s.workEntry([2]string{"box", c.SessionID}); ok {
		t.Fatal("hidden ambient session was triaged")
	}
	v := s.newWorkView(context.Background())
	if !v.isMuted("box", c.SessionID) {
		t.Fatal("hidden session may create tool-loop card")
	}
	if _, why := s.workGuard(v, managerstore.SessionWork{MachineID: "box", SessionID: c.SessionID, TurnAt: c.UpdatedAt}, false); why != "hidden by directory" {
		t.Fatalf("work guard = %q", why)
	}
	c.State, c.AwaitsReply, c.UpdatedAt = proto.StateIdle, true, time.Now().Add(-time.Hour)
	if s.replyWaits("box", c, time.Now()) {
		t.Fatal("hidden question may remind")
	}
}

func TestHiddenDirectoryFoldDoesNotCountChildren(t *testing.T) {
	list := []proto.Session{
		{SessionID: "parent", State: proto.StateIdle},
		{SessionID: "hidden-child", ParentSessionID: "parent", IsSubagent: true, State: proto.StateNeedsYou, Hierarchy: &proto.SessionHierarchy{HiddenByDirectory: true}},
		{SessionID: "visible-child", ParentSessionID: "parent", IsSubagent: true, State: proto.StateWorking},
	}
	foldSessions(list, nil).Apply(list)
	if got := list[0].Children(); got.Total != 1 || got.Working != 1 || got.NeedsYou != 0 {
		t.Fatalf("hidden child's state leaked into parent: %+v", got)
	}
	if list[1].FoldedUnder() != "" {
		t.Fatal("hidden child still folded")
	}
}

func TestHiddenDirectoryArchiveRowsRemainHidden(t *testing.T) {
	ft, rows := archiveTestService(t)
	for i := range rows {
		rows[i].Cwd = "/code/hidden"
	}
	ft.d.setSessions("mac", rows)
	for _, row := range rows {
		if w := archiveRequest(ft.s, "mac", row.SessionID, roleFull, true); w.Code != 200 {
			t.Fatal(w.Body.String())
		}
	}
	ft.d.setSessions("mac", nil)
	hideExposureDirectory(ft.s, "mac", "/code/hidden")
	inventory := ft.s.decorated("mac")
	if len(inventory) != 2 {
		t.Fatalf("archive inventory lost: %+v", inventory)
	}
	for _, row := range inventory {
		if !row.HiddenByDirectory() {
			t.Fatalf("remembered row exposed: %+v", row)
		}
		if one, ok := ft.s.decoratedSession("mac", row.SessionID); !ok || !one.HiddenByDirectory() {
			t.Fatalf("single archived row exposed: %+v", one)
		}
	}
	if got := archiveRows(t, ft.s); len(got) != 0 {
		t.Fatalf("archive list exposed hidden rows: %+v", got)
	}
}

type visibilityTodoReadFailure struct{ *managerstore.Store }

func (*visibilityTodoReadFailure) ListTodos(context.Context) ([]managerstore.TodoRow, error) {
	return nil, errors.New("task inventory unavailable")
}

func TestHiddenDirectoryKeepsUnknownSupervisionVisible(t *testing.T) {
	ft := newFleetTest(t)
	ft.s.store = func() Store { return &visibilityTodoReadFailure{} }
	if !ft.s.directorySessionSupervised("mac", "agent") {
		t.Fatal("unreadable inventory must not hide potentially supervised work")
	}
}
