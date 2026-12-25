package assistantrt

import "github.com/shannon0321/jarvis/server/internal/proto"

// RecoveryBudget limits continuation and model switches for one failed turn, across process replacements.
// The binding serializes reservations and changes to the current process.
type RecoveryBudget struct {
	retried    map[string]bool
	excluded   map[string]bool
	tried      []string
	toolSearch bool
}

// SkipRetry exhausts the same-model retry when it was already spent or the native agent retried.
func (b *RecoveryBudget) SkipRetry(key string) {
	if b.retried == nil {
		b.retried = make(map[string]bool)
	}
	b.retried[key] = true
}

func (b *RecoveryBudget) RetrySpent(key string) bool { return b.retried[key] }
func (b *RecoveryBudget) Excluded(model string) bool { return b.excluded[model] }

func (b *RecoveryBudget) Exclude(model string) {
	if b.excluded == nil {
		b.excluded = make(map[string]bool)
	}
	b.excluded[model] = true
}

func (b *RecoveryBudget) RecordModel(model string) {
	b.Exclude(model)
	b.tried = append(b.tried, model)
}

func (b *RecoveryBudget) Tried() []string { return b.tried }

// ReserveModelRetry chooses a same-model continuation or authorizes a fallback.
func (b *RecoveryBudget) ReserveModelRetry(key, current, reply string, skipSame, sameOnly bool) (same, allowed bool) {
	if skipSame {
		b.SkipRetry(key)
	}
	same = !b.RetrySpent(key)
	if !same && sameOnly {
		return false, false
	}
	if same {
		b.SkipRetry(key)
	}
	if current != "" {
		b.RecordModel(current)
	}
	if reply != "" && reply != current {
		b.RecordModel(reply)
	}
	return same, true
}

// ReserveToolSearchRetry spends the single settings-only restart independently of model recovery.
func (b *RecoveryBudget) ReserveToolSearchRetry() bool {
	if b.toolSearch {
		return false
	}
	b.toolSearch = true
	return true
}

func (b *RecoveryBudget) Next(list proto.LauncherModels, current string, fit ModelFit) (string, bool) {
	return NextModel(list, current, b.excluded, fit)
}

func (b *RecoveryBudget) ShowsExhaustion(switched bool) bool {
	return !b.toolSearch || switched || len(b.retried) > 0
}
