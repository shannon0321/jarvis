package devices

import (
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The samples of one Claude account that several launchers reported (plain claude on one computer, a wrapper around it
// on another) are one row naming every launcher; another account, signed in through a wrapper of its own, keeps its own
// row and names only that wrapper. A sample without launchers (a status line file, an older node) adds none.
func TestMergeUsageAccountsNamesTheLaunchersOfEachAccount(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	h5, d7 := now.Add(2*time.Hour), now.Add(3*24*time.Hour)
	other5, other7 := now.Add(4*time.Hour), now.Add(5*24*time.Hour)
	in := []proto.UsageAccount{
		{Provider: "claude", Name: "Claude", Local: true, Machines: []string{"mac"}, Launchers: []string{"claude"}, SampledAt: now.Add(-time.Minute),
			Windows: []proto.UsageWindow{uw("5h", 300, 10, h5), uw("7d", 10080, 20, d7)}},
		{Provider: "claude", Name: "Claude", Local: true, Machines: []string{"linux"}, Launchers: []string{"wrapped"}, SampledAt: now,
			Windows: []proto.UsageWindow{uw("5h", 300, 12, h5), uw("7d", 10080, 21, d7)}},
		{Provider: "claude", Name: "Claude", Local: true, Machines: []string{"mac"}, SampledAt: now.Add(-2 * time.Minute),
			Windows: []proto.UsageWindow{uw("5h", 300, 11, h5)}},
		{Provider: "claude", Name: "Claude", Local: true, Machines: []string{"mac"}, Launchers: []string{"wrapped-pro"}, SampledAt: now,
			Windows: []proto.UsageWindow{uw("5h", 300, 64, other5), uw("7d", 10080, 33, other7)}},
	}
	got := mergeUsageAccounts(in, now)
	if len(got) != 2 {
		t.Fatalf("accounts: %+v", got)
	}
	byLaunchers := map[string]proto.UsageAccount{}
	for _, a := range got {
		byLaunchers[a.Launchers[len(a.Launchers)-1]] = a
	}
	shared, own := byLaunchers["wrapped"], byLaunchers["wrapped-pro"]
	if !slices.Equal(shared.Launchers, []string{"claude", "wrapped"}) || !slices.Equal(shared.Machines, []string{"linux", "mac"}) || shared.Windows[0].UsedPercent != 12 {
		t.Errorf("the shared account: %+v", shared)
	}
	if !slices.Equal(own.Launchers, []string{"wrapped-pro"}) || own.Windows[0].UsedPercent != 64 {
		t.Errorf("the wrapper's own account: %+v", own)
	}
}

func TestMergeUsageAccountsRejectsConflictingWeeklyResetsAcrossLaunchers(t *testing.T) {
	t.Parallel()
	now := time.Unix(1800000000, 0)
	session := uw("5h", 300, 10, now.Add(time.Hour))
	shared := uw("7d", 10080, 20, now.Add(48*time.Hour))
	other := uw("7d", 10080, 40, now.Add(72*time.Hour))
	model := uw("7d", 10080, 80, now.Add(48*time.Hour))
	model.Model = "Opus 5.5"
	sample := func(machine, launcher string, windows ...proto.UsageWindow) proto.UsageAccount {
		return proto.UsageAccount{Provider: "claude", Name: "Claude", SampledAt: now, Local: true,
			Machines: []string{machine}, Launchers: []string{launcher}, Windows: windows}
	}
	in := []proto.UsageAccount{
		sample("laptop", "default", session, shared),
		sample("desktop", "work", session, shared, model),
		sample("desktop", "other", session, other),
		sample("laptop", "default", session),
	}
	for range len(in) {
		got := mergeUsageAccounts(in, now)
		if len(got) != 2 {
			t.Fatalf("conflicting weekly resets merged: %+v", got)
		}
		for _, a := range got {
			if slices.Contains(a.Launchers, "other") {
				if len(a.Windows) != 2 || a.Windows[1].UsedPercent != 40 || slices.Contains(a.Launchers, "work") {
					t.Errorf("unrelated account acquired the shared model window: %+v", a)
				}
			} else if len(a.Windows) != 3 || a.Windows[2].Model != model.Model || !slices.Equal(a.Machines, []string{"desktop", "laptop"}) {
				t.Errorf("shared subscription lost a computer or a window: %+v", a)
			}
		}
		in = append(in[1:], in[0])
	}
}
