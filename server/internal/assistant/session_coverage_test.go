package assistant

import (
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/turnpush"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	runtimeadapter "github.com/shannon0321/jarvis/server/internal/node/harness/runtime"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestLegacyChildCompletionOwnership(t *testing.T) {
	worker := proto.Session{SessionID: "worker", Agent: "agy", SourceKind: proto.SourceRuntime, SourceInstanceID: "agy", Title: "Swarm Worker (test)", Status: proto.StatusDone}
	at := time.Unix(1000, 0)
	check := func(row proto.Session, want turnpush.Verdict) {
		t.Helper()
		tracker := newTurnTracker()
		tracker.Working("box/worker", at)
		gen := tracker.Ended("box/worker", at.Add(time.Minute), false)
		got, _ := tracker.Settle("box/worker", gen, row, false, false, false, at.Add(2*time.Minute), time.Hour)
		if got != want {
			t.Fatalf("completion for %q: %v, want %v", row.Title, got, want)
		}
	}
	check(worker, turnpush.Drop)
	other := worker
	other.SourceInstanceID = "another"
	check(other, turnpush.Push)
	named := worker
	named.TitleManual = true
	check(named, turnpush.Push)
	worker.SetChildOnly(false)
	check(worker, turnpush.Push)
}

func TestInventoryProjectionFromSourceThroughManager(t *testing.T) {
	ft := newFleetTestNoStore(t)
	at := time.Unix(1000, 0)
	p := runtimeadapter.Profile{Runtime: "agy", Agent: "agy", AgyRuntime: "agy", SubagentSeparator: "@", ValidID: proto.ValidLifecycleSession,
		AgyStopped: func(string) bool { return false }, Now: func() time.Time { return at }}
	worker := proto.Session{SessionID: "worker", Status: proto.StatusBlocked, ParentSessionID: "lead"}
	rows, _ := p.Normalize([]proto.Session{worker})
	if len(rows) != 1 || !rows[0].IsSubagent || rows[0].Hierarchy == nil || rows[0].Hierarchy.ChildOnly == nil || !*rows[0].Hierarchy.ChildOnly {
		t.Fatal("worker must ask through the coordinator")
	}
	p.Runtime, p.Agent = "other", "other"
	worker.SessionID = "question"
	asks, _ := p.Normalize([]proto.Session{worker})
	if len(asks) != 1 || asks[0].IsSubagent || asks[0].AskingParentSessionID() != "lead" {
		t.Fatal("lost the child's direct question")
	}
	history := proto.Session{SessionID: "old", Agent: "codex", SourceKind: "codex_history", Status: proto.StatusOffline}
	for _, profile := range harness.Profiles() {
		if profile.ID == history.Agent {
			harness.New(profile, harness.NativeDisplay{}).ProjectSession(&history)
		}
	}
	if history.Hierarchy == nil || history.Hierarchy.OnDemand == nil || !*history.Hierarchy.OnDemand {
		t.Fatal("adapter omitted on-demand inventory")
	}
	legacy := proto.Session{SessionID: "legacy", SourceKind: proto.SourceRuntime, SourceInstanceID: "agy", Title: "Swarm Worker (review)"}
	lead := legacy
	lead.SessionID, lead.Title = "lead", "Coordinate"
	rows = ft.s.decorateInventory("mac", []proto.Session{rows[0], asks[0], history, legacy, lead}, true)
	lead = *rowNamed(rows, "lead")
	lead.Title = "Swarm Worker (review)"
	if completionChild(lead) {
		t.Fatal("a display title changed the coordinator's role")
	}
	if rowNamed(rows, "question").IsSubagent || rowNamed(rows, "question").AskingParentSessionID() != "lead" ||
		!*rowNamed(rows, "old").Hierarchy.OnDemand || !*rowNamed(rows, "worker").Hierarchy.ChildOnly || !*rowNamed(rows, "legacy").Hierarchy.ChildOnly {
		t.Fatal("manager changed inventory or question ownership")
	}
}
