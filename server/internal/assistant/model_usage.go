package assistant

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/ai"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// modelUsageDays: Settings › Models shows each purpose's calls of the last 7 UTC days, today's included
const modelUsageDays = 7

// modelUsageStore keeps the purposes' model calls added up by day (db.DB); without it they are only logged.
type modelUsageStore interface {
	AddModelCall(ctx context.Context, at time.Time, c managerstore.ModelCall) error
	ModelUsageByPurpose(ctx context.Context, now time.Time, days int) (map[string]managerstore.ModelUsage, error)
}

func (s *Service) modelUsageStore() modelUsageStore {
	if s.store == nil {
		return nil
	}
	st, _ := s.store().(modelUsageStore)
	return st
}

// countedClient is c's client, reporting each finished call of purpose on provider: a model_usage log line, and the
// call added to the day's counts. A call that never ran (paused, nothing configured, a launcher run its caller could
// not wait for: runTooSlowError) or was stopped by its caller (shutdown, an abandoned request; as kbCountedModel does)
// is neither.
func (s *Service) countedClient(purpose, operation, provider string, c ai.Config) *ai.Client {
	route := "api"
	if c.RunLauncher != "" {
		route = "cli"
	} else if c.ViaMachine != "" {
		route = "api_via_node"
	}
	return s.aiClient(c).WithResult(func(reply ai.Reply, err error) {
		u := reply.Usage
		paused, _ := modelPaused(err)
		if u == (ai.Usage{}) && (paused || ai.IsNotConfigured(err) || runHeldBack(err) || errors.Is(err, context.Canceled)) {
			return
		}
		result := "ok"
		if err != nil {
			result = "error"
		}
		model := cmp.Or(reply.Model, c.Model)
		s.logf("model_usage purpose=%q operation=%q route=%s provider=%q model=%q result=%s usage_reported=%t input_tokens=%d output_tokens=%d cache_read_input_tokens=%d cache_creation_input_tokens=%d",
			purpose, operation, route, provider, model, result, u != (ai.Usage{}),
			u.InputTokens, u.OutputTokens, u.CacheReadInputTokens, u.CacheCreationInputTokens)
		st := s.modelUsageStore()
		if st == nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if werr := st.AddModelCall(ctx, time.Now(), managerstore.ModelCall{Purpose: purpose, Route: route, Provider: provider, Model: model,
			Failed: err != nil, InputTokens: int64(u.InputTokens), OutputTokens: int64(u.OutputTokens),
			CacheReadInputTokens: int64(u.CacheReadInputTokens), CacheCreationInputTokens: int64(u.CacheCreationInputTokens)}); werr != nil {
			s.logf("model_usage: count: %v", werr)
		}
	})
}

// activeSubPurposeParent returns the parent category ID for an active non-category purpose.
// Retired historical purposes return ("", false) so they never pollute active category totals.
func activeSubPurposeParent(id string) (string, bool) {
	if isTaskPurpose(id) {
		return "assistant", true
	}
	for _, p := range modelPurposes {
		if p.ID == id && p.Parent != "" {
			return p.Parent, true
		}
	}
	return "", false
}

func usagePurposeName(l i18n.Lang, id string) string {
	if isTaskPurpose(id) {
		return purposeName(l, "schedule")
	}
	return purposeName(l, id)
}

// addModelUsage gives each listed purpose what its active calls of the last modelUsageDays added up to,
// plus a per-sub-purpose UsageBreakdown whenever child purposes roll up into a category.
// Retired historical purposes in model_usage are excluded so stats stay accurate.
func (s *Service) addModelUsage(ctx context.Context, purposes []ModelPurpose) {
	st := s.modelUsageStore()
	if st == nil {
		return
	}
	byPurpose, err := st.ModelUsageByPurpose(ctx, time.Now(), modelUsageDays)
	if err != nil {
		s.logf("model_usage: read: %v", err)
		return
	}
	l := s.requestCtxLang(ctx)
	at := map[string]int{}
	for i, p := range purposes {
		at[p.ID] = i
	}
	breakdowns := map[int][]ModelPurposeUsage{}
	for id, u := range byPurpose {
		if u.Calls == 0 {
			continue
		}
		i, ok := at[id]
		if !ok {
			parent, active := activeSubPurposeParent(id)
			if !active {
				continue
			}
			i, ok = at[parent]
		}
		if !ok {
			continue
		}
		sum := purposes[i].Usage
		if sum == nil {
			sum = &managerstore.ModelUsage{}
			purposes[i].Usage = sum
		}
		sum.Calls += u.Calls
		sum.Failures += u.Failures
		sum.InputTokens += u.InputTokens
		sum.OutputTokens += u.OutputTokens
		sum.CacheReadInputTokens += u.CacheReadInputTokens
		sum.CacheCreationInputTokens += u.CacheCreationInputTokens
		name := purposes[i].Name
		if id != purposes[i].ID {
			name = usagePurposeName(l, id)
		}
		breakdowns[i] = append(breakdowns[i], ModelPurposeUsage{
			ID:                       id,
			Name:                     name,
			Calls:                    u.Calls,
			Failures:                 u.Failures,
			InputTokens:              u.InputTokens,
			OutputTokens:             u.OutputTokens,
			CacheReadInputTokens:     u.CacheReadInputTokens,
			CacheCreationInputTokens: u.CacheCreationInputTokens,
		})
	}
	for i, items := range breakdowns {
		if len(items) == 1 && items[0].ID == purposes[i].ID {
			continue
		}
		slices.SortFunc(items, func(a, b ModelPurposeUsage) int {
			if c := cmp.Compare(b.Calls, a.Calls); c != 0 {
				return c
			}
			return cmp.Compare(a.ID, b.ID)
		})
		purposes[i].UsageBreakdown = items
	}
}
