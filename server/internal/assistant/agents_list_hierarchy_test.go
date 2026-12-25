package assistant

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/readsize"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestAgentListsHideLegacyAgySwarmWorkers(t *testing.T) {
	f := newFakeHub()
	root := proto.Session{SessionID: "coordinator", Title: "Coordinate work", State: proto.StateWorking,
		Agent: "agy", SourceKind: proto.SourceRuntime, SourceInstanceID: "agy"}
	orphan := root
	orphan.SessionID, orphan.Title = "orphan", "Swarm Worker (api)"
	linked := orphan
	linked.SessionID, linked.ParentSessionID = "linked", root.SessionID
	f.setSessions("box", root, orphan, linked)
	s := newStorelessService(t, f)
	ctx := context.Background()
	for _, filter := range []string{"active", "all", "working"} {
		got := s.describeAgents(ctx, filter, "", "")
		if strings.Count(got, "session_id=") != 1 || !strings.Contains(got, "session_id=coordinator ") {
			t.Fatalf("%s: only the coordinator belongs in agents_list:\n%s", filter, got)
		}
	}
	fold := foldSessions([]proto.Session{root, linked, orphan}, nil)
	if fold.Under[linked.SessionID] != root.SessionID || fold.Children[root.SessionID].Total != 1 || fold.Under[orphan.SessionID] != "" {
		t.Fatalf("only native lineage makes a fold: %+v", fold)
	}
}

func TestAgentListsFoldOnlyHelpersWithListedParents(t *testing.T) {
	for _, source := range []string{"codex_history", "codex_app_server"} {
		for _, state := range []string{proto.StateWorking, proto.StateUnread, proto.StateNeedsYou, "done"} {
			t.Run(source+"/"+state, func(t *testing.T) {
				f := newFakeHub()
				now := time.Now()
				status := state
				var work *proto.WorkState
				if state == "done" {
					status = proto.StateIdle
					work = &proto.WorkState{Phase: proto.WorkDone}
				}
				rows := []proto.Session{
					{SessionID: "parent", Title: "Parent conversation", State: status, UpdatedAt: now, Work: work},
					{SessionID: "helper", Title: "Known child", State: status, UpdatedAt: now, Work: work,
						SourceKind: source, IsSubagent: true, ParentSessionID: "parent"},
					{SessionID: "orphan", Title: "Missing parent", State: status, UpdatedAt: now, Work: work,
						SourceKind: source, IsSubagent: true, ParentSessionID: "not-listed"},
					{SessionID: "unknown", Title: "Read-only sidecar in-session helper", State: status, UpdatedAt: now, Work: work,
						SourceKind: source},
				}
				if state == proto.StateWorking || state == proto.StateNeedsYou {
					rows[0].State = proto.StateIdle // The child's live state must remain visible on the parent.
				}
				foldOf(rows)
				f.setSessions("box", rows...)
				s := newStorelessService(t, f)

				for _, filter := range []string{state, "active", "all"} {
					if state == "done" && filter == "active" {
						continue
					}
					// These view-only rows are listed as include_external lists them: folding, not hiding, is under test.
					got := s.describeAgentsFor(context.Background(), false, true, filter, "", "", "", readsize.ListPreview)
					if strings.Contains(got, "session_id=helper ") || strings.Count(got, "session_id=") != 3 {
						t.Fatalf("state=%s must list three roots, not the folded helper:\n%s", filter, got)
					}
					for _, id := range []string{"parent", "orphan", "unknown"} {
						if !strings.Contains(got, "session_id="+id+" ") {
							t.Errorf("state=%s lost root %s:\n%s", filter, id, got)
						}
					}
				}

			})
		}
	}
}

func TestAgentsListKeepsFoldedHelperApprovalOnParent(t *testing.T) {
	f := newFakeHub()
	rows := []proto.Session{
		{SessionID: "parent", Title: "Parent conversation", State: proto.StateIdle},
		{SessionID: "helper", Title: "Known child", State: proto.StateNeedsYou, IsSubagent: true, ParentSessionID: "parent"},
	}
	foldOf(rows)
	f.setSessions("box", rows...)
	f.hubCards = []proto.Interaction{{
		ID: "child-approval", MachineID: "box", SessionID: "helper", FoldedUnder: "parent",
		Kind: proto.IxPermission, ToolName: "shell", Summary: "Read the test fixture",
	}}
	s := newStorelessService(t, f)

	got := s.describeAgents(context.Background(), proto.StateNeedsYou, "", "")
	if strings.Count(got, "session_id=") != 1 || !strings.Contains(got, "session_id=parent ") ||
		!strings.Contains(got, "interaction_id=child-approval") {
		t.Fatalf("the parent must keep the child's answerable approval without a second row:\n%s", got)
	}
}
