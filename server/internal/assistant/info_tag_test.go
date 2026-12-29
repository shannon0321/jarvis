package assistant

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// infoCategoryMemStore is a registry store that keeps information categories as assistant_info_categories does: a
// tagger only adds, and a category the user took away comes back only when the user adds it.
type infoCategoryMemStore struct {
	*trackRegistryStore
	mu      sync.Mutex
	rows    map[string]map[string]managerstore.InfoCategory // ref → category → row
	readErr error
}

func (st *infoCategoryMemStore) AddInfoCategories(_ context.Context, kind, ref string, cats []string, by, model string) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.rows == nil {
		st.rows = map[string]map[string]managerstore.InfoCategory{}
	}
	if st.rows[kind+"/"+ref] == nil {
		st.rows[kind+"/"+ref] = map[string]managerstore.InfoCategory{}
	}
	for _, c := range cats {
		was, ok := st.rows[kind+"/"+ref][c]
		if ok && !(was.RemovedByUser && by == managerstore.InfoCategoryByUser) {
			continue
		}
		st.rows[kind+"/"+ref][c] = managerstore.InfoCategory{Ref: ref, Category: c, By: by, Model: model}
	}
	return nil
}

func (st *infoCategoryMemStore) RemoveInfoCategories(_ context.Context, kind, ref string, cats []string) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.rows == nil {
		st.rows = map[string]map[string]managerstore.InfoCategory{}
	}
	if st.rows[kind+"/"+ref] == nil {
		st.rows[kind+"/"+ref] = map[string]managerstore.InfoCategory{}
	}
	for _, c := range cats {
		st.rows[kind+"/"+ref][c] = managerstore.InfoCategory{Ref: ref, Category: c, By: managerstore.InfoCategoryByUser, RemovedByUser: true}
	}
	return nil
}

func (st *infoCategoryMemStore) InfoCategories(_ context.Context, kind string, refs []string) (map[string][]managerstore.InfoCategory, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.readErr != nil {
		return nil, st.readErr
	}
	out := map[string][]managerstore.InfoCategory{}
	for _, ref := range refs {
		for _, c := range st.rows[kind+"/"+ref] {
			out[ref] = append(out[ref], c)
		}
	}
	return out, nil
}

// A conversation's categories (#13246): its track's default categories, which nobody takes away, and what was tagged
// since by an agent or the user; the user takes one away for good unless they add it back; a store that cannot be read
// says the categories are not all known.
func TestConversationCategories(t *testing.T) {
	ctx := context.Background()
	st := &infoCategoryMemStore{trackRegistryStore: &trackRegistryStore{memStore: &memStore{}, rows: []managerstore.Track{
		{Slug: "qa-finance", Kind: trackKindSpace, Template: trackTemplateSpace, DefaultCategories: []string{categoryFinance}},
		{Slug: "qa-plain", Kind: trackKindSpace, Template: trackTemplateSpace},
		testSpaceRow,
	}}}
	s := newServiceOn(t, newFakeHub(), st)
	s.noteConversationSpaces(ctx, []managerstore.ConversationSpace{{MachineID: "qa-machine", SessionID: "qa-main", Space: ""},
		{MachineID: "qa-machine", SessionID: "qa-plain-1", Space: "qa-plain"},
		{MachineID: "qa-machine", SessionID: "qa-finance-1", Space: "qa-finance"},
		{MachineID: "qa-machine", SessionID: "qa-health-1", Space: testSpace}})
	cats := func(sid string) []string {
		t.Helper()
		got, ok := s.conversationCategories(ctx, sid)
		if !ok {
			t.Fatalf("%s: categories not known", sid)
		}
		return got
	}
	for sid, want := range map[string][]string{"qa-main": nil, "qa-plain-1": nil, "qa-finance-1": {categoryFinance},
		"qa-health-1": {categoryHealth}} {
		if got := cats(sid); !slices.Equal(got, want) {
			t.Errorf("%s = %v, want %v", sid, got, want)
		}
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.tagConversation(ctx, "qa-plain-1", []string{categoryFinance, "someday"}, infoTaggedByAgent, ""))
	must(s.tagConversation(ctx, "qa-health-1", []string{categoryEmotion}, infoTaggedByAgent, ""))
	if got := cats("qa-plain-1"); !slices.Equal(got, []string{categoryFinance}) {
		t.Errorf("tagged plain = %v", got)
	}
	if got := cats("qa-health-1"); !slices.Equal(got, []string{categoryEmotion, categoryHealth}) {
		t.Errorf("tagged health = %v", got)
	}
	// The user takes finance away from the plain conversation and health from the health one: the first stays away
	// whatever an agent tags again; the second is the track's floor and stays.
	must(st.RemoveInfoCategories(ctx, managerstore.InfoCategoryConversation, "qa-plain-1", []string{categoryFinance}))
	must(st.RemoveInfoCategories(ctx, managerstore.InfoCategoryConversation, "qa-health-1", []string{categoryHealth}))
	must(s.tagConversation(ctx, "qa-plain-1", []string{categoryFinance}, infoTaggedByAgent, ""))
	if got := cats("qa-plain-1"); len(got) != 0 {
		t.Errorf("a category the user took away came back: %v", got)
	}
	if got := cats("qa-health-1"); !slices.Contains(got, categoryHealth) {
		t.Errorf("the health space's floor went away: %v", got)
	}
	must(s.tagConversation(ctx, "qa-plain-1", []string{categoryFinance}, infoTaggedByUser, ""))
	if got := cats("qa-plain-1"); !slices.Equal(got, []string{categoryFinance}) {
		t.Errorf("the user added it back: %v", got)
	}
	st.readErr = errors.New("qa: store down")
	if got, ok := s.conversationCategories(ctx, "qa-finance-1"); ok || !slices.Equal(got, []string{categoryFinance}) {
		t.Errorf("unreadable store = %v (%v), want the floor and not known", got, ok)
	}
}

// conversationCategories are the information categories of conversation sid (a session id, on whichever computer it
// runs): its track's default categories and the ones tagged and not taken away by the user. ok is false when they
// could not all be told (its track or the store could not be read): a use outside its track takes it then for
// sensitive.
func (s *Service) conversationCategories(ctx context.Context, sid string) (cats []string, ok bool) {
	cats, _, ok = s.conversationCategoryState(ctx, sid)
	return cats, ok
}

// tagConversation adds cats to conversation sid's categories, by a tagger: a category the user took away is not added
// back unless by is the user. Unknown categories are left out.
func (s *Service) tagConversation(ctx context.Context, sid string, cats []string, by, model string) error {
	cats, _ = normalCategories(cats)
	st, durable := s.store().(infoCategoryStore)
	if !durable || sid == "" || len(cats) == 0 {
		return nil
	}
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), infoCategoryStoreTimeout)
	defer cancel()
	return st.AddInfoCategories(wctx, managerstore.InfoCategoryConversation, sid, cats, by, model)
}
