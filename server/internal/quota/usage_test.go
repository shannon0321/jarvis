package quota

import (
	"slices"
	"testing"
	"time"
)

func f64(v float64) *float64 { return &v }

func TestReportToUsageAccountsConvertsBudgetPoolsAndModelWindows(t *testing.T) {
	t.Parallel()
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	future := now.Add(4 * time.Hour)
	week := now.Add(5 * 24 * time.Hour)
	past := now.Add(-time.Minute)

	report := Report{
		Gateway:     "team-relay",
		GatewayName: "Team Relay",
		KeyName:     "dev-key",
		CheckedAt:   now.Add(-30 * time.Second),
		Budget: []Window{
			{Label: "Monthly budget", Used: f64(49.6), Limit: f64(80), Unit: "usd", ResetsAt: &week},
			{Label: "5h", UsedRatio: f64(0.9), ResetsAt: &past}, // expired: dropped
		},
		Pools: []Pool{
			{
				Name:   "Anthropic Pool",
				State:  "available",
				Detail: "3 seats active",
				Windows: []Window{
					{Label: "5小时额度", UsedRatio: f64(0.35), ResetsAt: &future},
				},
				Models: []ModelWindows{
					{
						Model: "claude-opus-5-5",
						Windows: []Window{
							{Label: "本周", Used: f64(6400), Limit: f64(10000), Unit: "requests", ResetsAt: &week},
						},
					},
				},
			},
			{
				Name:   "Backup Pool",
				State:  "cooldown",
				Detail: "cooling down 10m",
				Windows: []Window{
					{Label: "Daily limit", Exhausted: true, ResetsAt: &future},
				},
			},
		},
	}

	got := ReportToUsageAccounts("work-claude", "Work Relay", "claude", report, now)
	if len(got) != 1 {
		t.Fatalf("accounts = %+v, want 1", got)
	}
	a := got[0]
	if a.Provider != "team-relay" || a.Name != "Work Relay" || a.Plan != "dev-key" || !a.Pass {
		t.Fatalf("account header = %+v", a)
	}
	if !slices.Equal(a.Launchers, []string{"work-claude"}) || !slices.Equal(a.Sources, []string{"Team Relay"}) {
		t.Fatalf("launchers=%v sources=%v", a.Launchers, a.Sources)
	}
	if a.Origin != "launcher-quota:work-claude" {
		t.Fatalf("origin = %q", a.Origin)
	}
	if a.Headline != "Backup Pool: cooling down 10m" {
		t.Fatalf("headline = %q", a.Headline)
	}
	if len(a.Windows) != 4 {
		t.Fatalf("windows = %+v, want 4", a.Windows)
	}
	// Budget monthly USD window
	if a.Windows[0].Label != "30d" || a.Windows[0].WindowMinutes != 43200 || a.Windows[0].UsedPercent != 62 || a.Windows[0].Title != "Monthly budget" || a.Windows[0].Note != "$49.60 / $80.00" {
		t.Errorf("w0 = %+v", a.Windows[0])
	}
	// Pool 5h window
	if a.Windows[1].Label != "5h" || a.Windows[1].WindowMinutes != 300 || a.Windows[1].UsedPercent != 35 || a.Windows[1].Group != "Anthropic Pool" || a.Windows[1].Note != "3 seats active" {
		t.Errorf("w1 = %+v", a.Windows[1])
	}
	// Pool model 7d window
	if a.Windows[2].Label != "7d" || a.Windows[2].WindowMinutes != 10080 || a.Windows[2].UsedPercent != 64 || a.Windows[2].Model != "claude-opus-5-5" || a.Windows[2].Note != "6400 / 10K req" {
		t.Errorf("w2 = %+v", a.Windows[2])
	}
	// Exhausted daily window
	if a.Windows[3].Label != "1d" || a.Windows[3].WindowMinutes != 1440 || a.Windows[3].UsedPercent != 100 || a.Windows[3].Group != "Backup Pool" {
		t.Errorf("w3 = %+v", a.Windows[3])
	}
}

func TestReportToUsageAccountsKeepsNoticeOnlyAndUsageSummaryReports(t *testing.T) {
	t.Parallel()
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

	cost := 12.5
	withUsage := ReportToUsageAccounts("my-gw", "My Gateway", "claude", Report{
		Gateway: "my-gw",
		Usage:   []Usage{{Label: "Today", Requests: 42, Tokens: 120_000, CostUSD: &cost}},
	}, now)
	if len(withUsage) != 1 || len(withUsage[0].Windows) != 0 || withUsage[0].Notice != "Today · 42 req · 120K tokens · $12.50" {
		t.Fatalf("usage summary = %+v", withUsage)
	}

	withNote := ReportToUsageAccounts("unlim", "", "claude", Report{
		Gateway: "corp-gw",
		Note:    "Unlimited key",
	}, now)
	if len(withNote) != 1 || withNote[0].Notice != "Unlimited key" || withNote[0].Headline != "" {
		t.Fatalf("note = %+v", withNote)
	}

	empty := ReportToUsageAccounts("empty", "", "claude", Report{Gateway: "empty"}, now)
	if len(empty) != 0 {
		t.Fatalf("empty report = %+v, want nil", empty)
	}

	// Non-ASCII gateway id falls back to launcher / agentType slug instead of dropping the report.
	nonASCII := ReportToUsageAccounts("work-relay", "Work Relay", "claude", Report{
		Gateway:     "中文网关", // i18n-ignore: test fixture for non-ASCII upstream gateway id
		GatewayName: "Work Relay",
		Note:        "Unlimited key",
	}, now)
	if len(nonASCII) != 1 || nonASCII[0].Provider != "work-relay" || nonASCII[0].Notice != "Unlimited key" {
		t.Fatalf("non-ASCII gateway fallback = %+v", nonASCII)
	}
}
