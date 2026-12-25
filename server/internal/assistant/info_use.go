package assistant

import "context"

// Track information usage policy (#13246): determined purely from track default categories (trackFloor), track rules,
// and persisted manual/agent tags in assistant_info_categories without invoking any background classifier model.

// trackFloor is what everything from track space carries at least: its default categories (none for the main
// space), and whether the track is one the registry knows (one it does not is taken for sensitive).
func (s *Service) trackFloor(ctx context.Context, space string) ([]string, bool) {
	if space == "" {
		return nil, true
	}
	e, ok := s.trackEntryOf(ctx, space)
	return e.DefaultCategories, ok
}

// conversationUse is conversation sid's information as a whole, for an extension reading it or a recall elsewhere.
func (s *Service) conversationUse(ctx context.Context, sid string) infoUse {
	space, _ := s.conversationSpace(ctx, sid)
	cats, _, ok := s.conversationCategoryState(ctx, sid)
	return infoUse{Categories: cats, Known: ok, SourceTrack: space, Rules: s.trackRules(ctx, space)}
}

// exitUse is text's information on its way out of conversation sid of track space: its track's default categories,
// persisted manual/agent conversation tags, and track rules, with zero background model calls.
func (s *Service) exitUse(ctx context.Context, _ string, sid, space string) infoUse {
	cats, _, ok := s.categoryStateIn(ctx, sid, space, true)
	return infoUse{Categories: cats, Known: ok, SourceTrack: space, Rules: s.trackRules(ctx, space)}
}

// exitPolicy is the policy of text leaving conversation sid of track space (exitUse).
func (s *Service) exitPolicy(ctx context.Context, text, sid, space string) TrackPolicy {
	return policyOf(s.exitUse(ctx, text, sid, space))
}
