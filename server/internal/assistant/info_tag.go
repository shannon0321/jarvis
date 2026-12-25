package assistant

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db"
)

// Information categories for tracks and conversations (#13246): a conversation carries its track's default categories
// (a floor nobody takes away) plus any tags explicitly added by the user or an agent in assistant_info_categories.
// Background turn-end and exit model tagging has been retired.

const infoCategoryStoreTimeout = 5 * time.Second

// infoCategoryStore keeps the categories (assistant_info_categories).
type infoCategoryStore interface {
	AddInfoCategories(ctx context.Context, kind, ref string, cats []string, by, model string) error
	RemoveInfoCategories(ctx context.Context, kind, ref string, cats []string) error
	InfoCategories(ctx context.Context, kind string, refs []string) (map[string][]db.InfoCategory, error)
}

var _ infoCategoryStore = (*db.DB)(nil)

// Who tags a category (assistant_info_categories.by): the user is the only one who takes one away.
const (
	infoTaggedByAgent = "agent"
	infoTaggedByRule  = "rule"
	infoTaggedByUser  = db.InfoCategoryByUser
	// infoNoneTagged marks a capture that was sorted without sensitive categories.
	infoNoneTagged = "none"
)

// normalCategories are cats as the manager keeps them: known ones only, each once, in order. ok is false when one was
// not a known category (it is left out).
func normalCategories(cats []string) (out []string, ok bool) {
	ok = true
	for _, c := range cats {
		c = strings.TrimSpace(strings.ToLower(c))
		if !slices.Contains(infoCategories, c) {
			ok = false
			continue
		}
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	slices.Sort(out)
	return out, ok
}

// conversationCategoryState is conversationCategories, and whether the conversation has persisted category rows.
func (s *Service) conversationCategoryState(ctx context.Context, sid string) (cats []string, tagged, ok bool) {
	space, known := s.conversationSpace(ctx, sid)
	return s.categoryStateIn(ctx, sid, space, known)
}

// categoryStateIn is conversationCategoryState of conversation sid of track space, known telling whether its track
// is.
func (s *Service) categoryStateIn(ctx context.Context, sid, space string, known bool) (cats []string, tagged, ok bool) {
	floor, registered := s.trackFloor(ctx, space)
	cats = append(cats, floor...)
	ok = known && registered
	if st, durable := s.store().(infoCategoryStore); durable && sid != "" {
		rctx, cancel := context.WithTimeout(ctx, infoCategoryStoreTimeout)
		rows, err := st.InfoCategories(rctx, db.InfoCategoryConversation, []string{sid})
		cancel()
		if err != nil {
			s.logf("info categories: read %s: %v", sid, err)
			ok = false
		}
		for _, r := range rows[sid] {
			tagged = true
			if !r.RemovedByUser {
				cats = append(cats, r.Category)
			}
		}
	}
	cats, _ = normalCategories(cats)
	return cats, tagged, ok
}
