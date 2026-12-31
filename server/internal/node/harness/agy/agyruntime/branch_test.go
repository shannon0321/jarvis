package agyruntime

import (
	"path/filepath"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/node/harness/agy"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestForkStartsOnlyFromTheLatestReply(t *testing.T) {
	items := []proto.Item{
		{ID: "first-input", Seq: 1, Role: "user", Kind: proto.KindText},
		{ID: "first-reply", Seq: 2, Role: "assistant", Kind: proto.KindText},
		{ID: "second-input", Seq: 4, Role: "user", Kind: proto.KindText},
		{ID: "second-reply", Seq: 5, Role: "assistant", Kind: proto.KindText},
	}
	index, err := branchStep(items, parameters{At: "first-reply"})
	if err != nil || index != 1 {
		t.Fatalf("first reply native index: %d, %v", index, err)
	}
	if latestTurn(items, index) {
		t.Fatal("an earlier reply was accepted as the latest turn")
	}
	if index, err = branchStep(items, parameters{At: "second-reply"}); err != nil || !latestTurn(items, index) {
		t.Fatalf("latest reply %d rejected: %v", index, err)
	}
	if index, err = branchStep(items, parameters{}); err != nil || index != -1 || !latestTurn(items, index) {
		t.Fatalf("whole conversation: %d, %v", index, err)
	}
	if _, err := branchStep(items, parameters{At: "second-input"}); err == nil {
		t.Fatal("accepted a user message as a reply")
	}
}

func TestForkRemembersNativeSubagentHistoryAcrossRestarts(t *testing.T) {
	reads := 0
	cfg := RuntimeConfig{State: filepath.Join(t.TempDir(), "sessions.json"), Logf: t.Logf, History: func(string) (*agy.Projection, error) {
		reads++
		return new(agy.Projection).WithItems([]proto.Item{{Kind: proto.KindToolUse, Facets: &proto.ItemFacets{Native: &proto.NativeRef{Name: "invoke_subagent"}}}}), nil
	}}
	r := newTestRuntime(t, cfg)
	s := row{nativeRow: nativeRow{Conversation: "native-id"}, sessionRow: sessionRow{SessionID: "session", StartedByPersona: true}}
	if err := r.update(s); err != nil {
		t.Fatal(err)
	}
	r.loadForkHistory(t.Context())
	if err := r.syncState(); err != nil {
		t.Fatal(err)
	}
	reopened := newTestRuntime(t, cfg)
	if err := reopened.load(); err != nil {
		t.Fatal(err)
	}
	reopened.loadForkHistory(t.Context())
	kept := reopened.sessions[s.SessionID]
	got := reopened.listRow(kept)
	if reads != 1 || kept.ForkHistory != forkInvokedSubagents || got.CanFork || got.Capabilities.Harness.SupportsFork {
		t.Fatalf("native history reads=%d, history state=%d, fork=%t", reads, kept.ForkHistory, got.CanFork)
	}
}
