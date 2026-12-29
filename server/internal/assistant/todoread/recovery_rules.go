package todoread

import (
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

func RecoveryRules(now time.Time, policy *launchpolicy.Rules, homes map[string]string) []prompts.RecoveryEntry {
	var out []prompts.RecoveryEntry
	if text := policy.RecoveryRuleText(now, homes); text != "" {
		out = append(out, prompts.RecoveryEntry{Source: "settings/launch_policy", Text: text})
	}
	return out
}

// RecoveryDecisionEntries sorts and filters todo decisions for a recovery, dropping superseded rows and built-in
// turn-recovery card buttons. folded counts the older decisions of closed to-dos it leaves out (StaleDecision).
func RecoveryDecisionEntries(decisions []managerstore.TodoDecisionRow, scope map[string]*time.Time, now time.Time, turnButton func(string) bool) (out []prompts.RecoveryEntry, folded int) {
	slices.SortFunc(decisions, func(a, b managerstore.TodoDecisionRow) int {
		if openA, openB := scope[a.TodoID] == nil, scope[b.TodoID] == nil; openA != openB {
			if openA {
				return -1
			}
			return 1
		}
		if c := b.CreatedAt.Compare(a.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	for _, r := range decisions {
		if r.SupersededBy != "" || r.Source != managerstore.DecisionManual && r.Source != managerstore.DecisionThread && r.Source != managerstore.DecisionCard ||
			r.Source == managerstore.DecisionCard && turnButton != nil && turnButton(r.Choice) {
			continue
		}
		if StaleDecision(scope[r.TodoID], r.CreatedAt, now) {
			folded++
			continue
		}
		// The ledger owns provenance. The task and decision IDs resolve the original row.
		out = append(out, prompts.RecoveryEntry{
			DecisionTask: r.TodoID, Closed: scope[r.TodoID] != nil,
			Source: "decision/" + r.ID, Text: r.Choice,
		})
	}
	return out, folded
}
