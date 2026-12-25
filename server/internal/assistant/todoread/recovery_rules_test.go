package todoread

import (
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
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
