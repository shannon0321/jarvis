package schedule

import (
	"context"
	"maps"
	"time"
)

func briefFallbackKey(run ScheduleRun) string {
	return run.RefID + "@" + run.Due.UTC().Format(time.RFC3339Nano)
}

// ClaimBriefFallback persists the receipt before any channel is asked to send. A receipt write that fails fails closed:
// no unremembered card goes out, and the next attempt can try the durable claim again. The map is separate from the
// 200-entry display history, so ordinary run trimming cannot forget it.
func (s *Domain) ClaimBriefFallback(ctx context.Context, run ScheduleRun) bool {
	sc, err := s.lockedSchedule(ctx)
	if err != nil {
		return false
	}
	defer sc.mu.Unlock()
	key := briefFallbackKey(run)
	if _, ok := sc.briefFallbacks[key]; ok {
		return false
	}
	next := maps.Clone(sc.briefFallbacks)
	if next == nil {
		next = map[string]time.Time{}
	}
	next[key] = s.deps.Clock.Now().UTC()
	if st := s.deps.Store(); st != nil {
		wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := st.PutSetting(wctx, BriefFallbacksKey, next); err != nil {
			s.deps.Logf("briefing fallback receipt %s: %v", key, err)
			return false
		}
	}
	sc.briefFallbacks = next
	return true
}
