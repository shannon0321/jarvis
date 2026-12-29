package assistant

import (
	"context"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// infoUseService is a service with the registry tracks qa-plain (no default categories) and qa-finance (finance), a
// store that keeps information categories, and conversations noted in the main space, both tracks and the health space.
func infoUseService(t *testing.T) (*Service, *fakeHub, *infoCategoryMemStore) {
	t.Helper()
	ctx := context.Background()
	st := &infoCategoryMemStore{trackRegistryStore: &trackRegistryStore{memStore: &memStore{}, rows: []managerstore.Track{
		{Slug: "qa-finance", Kind: trackKindSpace, Template: trackTemplateSpace, DefaultCategories: []string{categoryFinance}},
		{Slug: "qa-plain", Kind: trackKindSpace, Template: trackTemplateSpace},
		testSpaceRow,
	}}}
	f := newFakeHub()
	s := newServiceOn(t, f, st)
	s.noteConversationSpaces(ctx, []managerstore.ConversationSpace{{MachineID: "qa-machine", SessionID: "qa-main", Space: ""},
		{MachineID: "qa-machine", SessionID: "qa-plain-1", Space: "qa-plain"},
		{MachineID: "qa-machine", SessionID: "qa-finance-1", Space: "qa-finance"},
		{MachineID: "qa-machine", SessionID: "qa-health-1", Space: testSpace}})
	return s, f, st
}

// Deterministic exitPolicy uses track floors and explicit conversation tags with zero model calls.
func TestExitUse(t *testing.T) {
	ctx := context.Background()
	s, _, _ := infoUseService(t)
	if got := s.exitPolicy(ctx, "qa: a step count", "qa-health-1", testSpace); got != strictPolicy {
		t.Errorf("health = %+v, want strict", got)
	}
	if got := s.exitPolicy(ctx, "qa: anything", "qa-x", "qa-unknown"); got != strictPolicy {
		t.Errorf("an unknown track = %+v, want strict", got)
	}
	if got := s.exitPolicy(ctx, "qa: the build passed", "qa-plain-1", "qa-plain"); got != (TrackPolicy{}) {
		t.Errorf("plain track = %+v, want all off", got)
	}
	if got := s.exitPolicy(ctx, "qa: monthly balance", "qa-finance-1", "qa-finance"); got != strictPolicy {
		t.Errorf("finance track = %+v, want strict", got)
	}
	if err := s.tagConversation(ctx, "qa-plain-1", []string{categoryFinance}, infoTaggedByUser, ""); err != nil {
		t.Fatal(err)
	}
	if got := s.exitPolicy(ctx, "qa: tagged text", "qa-plain-1", "qa-plain"); got != strictPolicy {
		t.Errorf("user-tagged conversation = %+v, want strict", got)
	}
}

// A conversation as a whole carries its track's floor and explicit user/agent tags.
func TestConversationUse(t *testing.T) {
	ctx := context.Background()
	s, _, _ := infoUseService(t)
	for sid, want := range map[string]TrackPolicy{"qa-main": {}, "qa-plain-1": {}, "qa-finance-1": strictPolicy, "qa-health-1": strictPolicy} {
		if got := s.conversationPolicy(ctx, sid); got != want {
			t.Errorf("%s = %+v, want %+v", sid, got, want)
		}
	}
	if err := s.tagConversation(ctx, "qa-main", []string{categoryEmotion}, infoTaggedByUser, ""); err != nil {
		t.Fatal(err)
	}
	if got := s.conversationPolicy(ctx, "qa-main"); got != strictPolicy {
		t.Errorf("a conversation tagged emotion = %+v, want strict", got)
	}
}

// A connector call says where it comes from (#13246): the conversation's track ("main" for the main track), its
// kind, and its categories as a whole; none for a conversation the manager cannot place.
func TestConnectorCallContext(t *testing.T) {
	ctx := context.Background()
	s, _, _ := infoUseService(t)
	main := s.connectorCallContext(ctx, "qa-main")
	if main.Track != "main" || main.TrackKind != "" || main.Categories == nil || len(main.Categories) != 0 {
		t.Errorf("main: %+v", main)
	}
	fin := s.connectorCallContext(ctx, "qa-finance-1")
	if fin.Track != "qa-finance" || fin.TrackKind != trackKindSpace || len(fin.Categories) != 1 || fin.Categories[0] != categoryFinance {
		t.Errorf("finance track: %+v", fin)
	}
	if got := s.connectorCallContext(ctx, "qa-nowhere"); got.Track != "" || got.Categories != nil {
		t.Errorf("a conversation the manager cannot place: %+v", got)
	}
}

// conversationPolicy is the policy of conversation sid as a whole (conversationUse).
func (s *Service) conversationPolicy(ctx context.Context, sid string) TrackPolicy {
	return policyOf(s.conversationUse(ctx, sid))
}
