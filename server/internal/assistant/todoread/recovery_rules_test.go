package todoread

import (
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

func TestRecoveryRulesRedactsPathsAndOrdersNonNegotiableRules(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	policy := &launchpolicy.Rules{
		Default: &launchpolicy.Default{Tier: "fast"},
		Machines: map[string]launchpolicy.Scope{
			"box": {AllowLaunchers: []string{"codex"}, AllowCwd: []string{"/home/alice/code"}},
		},
	}
	homes := map[string]string{"box": "/home/alice"}
	grants := []RecoveryGrant{{
		ID:         "sa_1",
		MachineID:  "box",
		Directory:  "/home/alice/code/app",
		Actions:    []string{"push"},
		Conditions: []string{"only to feature branches"},
	}}
	got := RecoveryRules(now, policy, homes, grants)
	if len(got) != 2 {
		t.Fatalf("got %d entries: %+v", len(got), got)
	}
	if got[0].Source != "settings/launch_policy" || strings.Contains(got[0].Text, "alice") || !strings.Contains(got[0].Text, "~/code") {
		t.Fatalf("launch policy entry = %+v", got[0])
	}
	if got[1].Source != "standing_authorization/sa_1" || strings.Contains(got[1].Text, "alice") || !strings.Contains(got[1].Text, "box:~/code/app") {
		t.Fatalf("grant entry = %+v", got[1])
	}
}

// Newer history may use spare bytes, but cannot displace a whole open choice that needs the second pass.
func TestRecoveryDecisionsSpendSpaceOnOpenWorkFirst(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	closed := now.Add(-time.Hour)
	scope := map[string]*time.Time{"open": nil, "other": nil, "closed": &closed}
	exact := "Keep  <both> & the original layout.\n" + strings.Repeat("é", 180)
	rows := []managerstore.TodoDecisionRow{
		{ID: "old", TodoID: "closed", Source: managerstore.DecisionManual, Choice: "Fold.", CreatedAt: now.Add(-RecentDecision - time.Second)},
		{ID: "recent", TodoID: "closed", Source: managerstore.DecisionManual, Choice: "Recent history.", CreatedAt: now.Add(-RecentDecision)},
		{ID: "a", TodoID: "open", Source: managerstore.DecisionThread, Choice: exact, CreatedAt: now.Add(-48 * time.Hour)},
		{ID: "b", TodoID: "other", Source: managerstore.DecisionManual, Choice: "Other task.", CreatedAt: now.Add(-49 * time.Hour)},
		{ID: "c", TodoID: "open", Source: managerstore.DecisionCard, Choice: "Earlier answer.", CreatedAt: now.Add(-50 * time.Hour)},
		{ID: "past", TodoID: "closed", Source: managerstore.DecisionCard, Choice: "Replaced.", SupersededBy: "recent"},
		{ID: "button", TodoID: "closed", Source: managerstore.DecisionCard, Choice: "Retry"},
	}
	entries, folded := RecoveryDecisionEntries(rows, scope, now, func(s string) bool { return s == "Retry" })
	if len(entries) != 4 || folded != 1 || entries[0].Text != exact || entries[3].Text != "Recent history." {
		t.Fatalf("choices=%+v folded=%d", entries, folded)
	}
	data := prompts.CompactRecovery{ID: "check", Decisions: entries, FoldedDecisions: folded}
	full := prompts.RenderBoundedCompactRecovery(data, 3072)
	group := "[owner decision | todo/open/decision/a] " + exact + "\n[decision/c] Earlier answer."
	if !strings.Contains(full, group) || strings.Count(full, "todo/open/") != 1 || !strings.Contains(full, "todo/other/decision/b") || !strings.Contains(full, "todo/closed/decision/recent") {
		t.Fatalf("choices did not stay with their tasks:\n%s", full)
	}
	open := data
	open.Decisions = entries[:3]
	want := prompts.RenderBoundedCompactRecovery(open, 3072)
	if got := prompts.RenderBoundedCompactRecovery(data, len(want)); got != want {
		t.Fatalf("recent history displaced open work:\n%s", got)
	}
	tight := prompts.RenderBoundedCompactRecovery(data, len(want)-1)
	if len(tight) >= len(want) || strings.Contains(tight, "Keep  <both>") || !strings.Contains(tight, "todo/open/decision/c") {
		t.Fatalf("partial choice or orphaned reference:\n%s", tight)
	}
}
