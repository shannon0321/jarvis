package todoread

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// RecoveryGrant carries one active standing authorization in a privacy-safe form for compaction recovery.
type RecoveryGrant struct {
	ID, MachineID, Directory string
	Actions, Conditions      []string
}

// RecoveryRules assembles first-class non-negotiable rules for compaction recovery: active launch policy and
// active standing authorizations (with private home paths abbreviated to ~). It never pulls general profile notes or
// background text.
func RecoveryRules(now time.Time, policy *launchpolicy.Rules, homes map[string]string, grants []RecoveryGrant) []prompts.RecoveryEntry {
	var out []prompts.RecoveryEntry
	if text := policy.RecoveryRuleText(now, homes); text != "" {
		out = append(out, prompts.RecoveryEntry{Source: "settings/launch_policy", Text: text})
	}
	for _, g := range grants {
		if g.ID == "" || len(g.Actions) == 0 {
			continue
		}
		dir := launchpolicy.SanitizePath(g.Directory, homes[g.MachineID])
		scope := dir
		if g.MachineID != "" && dir != "" {
			scope = g.MachineID + ":" + dir
		} else if g.MachineID != "" {
			scope = g.MachineID
		}
		text := fmt.Sprintf("actions=%s scope=%s", strings.Join(g.Actions, ","), scope)
		if len(g.Conditions) > 0 {
			text += " conditions=" + strings.Join(g.Conditions, "; ")
		}
		out = append(out, prompts.RecoveryEntry{Source: "standing_authorization/" + g.ID, Text: text})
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
