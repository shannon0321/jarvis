package assistant

import (
	"context"
)

// Direct Agent routines can limit pushes to reports and final replies. Older
// assistant routines may still carry "asked"; they use normal turn delivery.

// knownMain is the main conversation's id, and whether the settings could be read to say: a read that failed is not
// "no main conversation" (savedSettings' zero value is that).
func (s *Service) knownMain(ctx context.Context) (string, bool) {
	v, ok := s.savedSettings(ctx)
	if !ok {
		return "", false
	}
	return s.effective(ctx, v).Main, true
}

// Recurring runs use their own conversation when the main session is unknown.
func (s *Service) mayBeMain(ctx context.Context, session string) bool {
	return s.mayBeMainNow(ctx)(session)
}

// mayBeMainNow is mayBeMain with the settings read once, for a caller about to hold the schedule's lock.
func (s *Service) mayBeMainNow(ctx context.Context) func(string) bool {
	main, known := s.knownMain(ctx)
	return func(session string) bool { return !known || session == main }
}
