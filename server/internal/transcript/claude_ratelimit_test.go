package transcript

import (
	"fmt"
	"testing"
	"time"
)

// claudeRateLimitLine is a rate_limit_event as Claude Code 2.1.330 printed it after a reply (stream-json, a
// subscription), with placeholder ids and the reset times moved to two hours and four days after now.
func claudeRateLimitLine(now time.Time, fiveHour, week float64) []byte {
	r5, r7 := now.Add(2*time.Hour).Unix(), now.Add(4*24*time.Hour).Unix()
	return fmt.Appendf(nil, `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","resetsAt":%d,`+
		`"rateLimitType":"five_hour","overageStatus":"rejected","isUsingOverage":false,"unifiedWindows":{`+
		`"five_hour":{"utilization":%v,"resetsAt":%d,"status":"allowed"},`+
		`"seven_day":{"utilization":%v,"resetsAt":%d,"status":"allowed"}}},`+
		`"uuid":"00000000-0000-4000-8000-000000000001","session_id":"00000000-0000-4000-8000-000000000002"}`,
		r5, fiveHour, r5, week, r7)
}

func TestClaudeRateLimitAccountReadsBothWindows(t *testing.T) {
	now := time.Date(2026, 11, 22, 4, 0, 0, 0, time.UTC)
	a, ok := ClaudeRateLimitAccount(claudeRateLimitLine(now, 0.12, 0.29), now)
	if !ok {
		t.Fatal("a rate_limit_event with unifiedWindows read as nothing")
	}
	if a.Provider != "claude" || a.Name != "Claude" || !a.SampledAt.Equal(now) || len(a.Windows) != 2 || a.Launchers != nil {
		t.Fatalf("account: %+v", a)
	}
	want := []struct {
		label   string
		minutes int
		used    float64
		resets  time.Time
	}{{"5h", 300, 12, now.Add(2 * time.Hour)}, {"7d", 10080, 29, now.Add(4 * 24 * time.Hour)}}
	for i, w := range want {
		got := a.Windows[i]
		// 0.29 * 100 is 28.999999999999996 in floating point: the reading is rounded, as a gateway's used_ratio is.
		if got.Label != w.label || got.WindowMinutes != w.minutes || got.UsedPercent != w.used ||
			got.ResetsAt == nil || !got.ResetsAt.Equal(w.resets) {
			t.Errorf("window %d: %+v, want %+v", i, got, w)
		}
	}
}

func TestClaudeRateLimitAccountIgnoresWhatIsNotAWindow(t *testing.T) {
	now := time.Date(2026, 11, 22, 4, 0, 0, 0, time.UTC)
	future, past := now.Add(time.Hour).Unix(), now.Add(-time.Minute).Unix()
	for name, line := range map[string]string{
		"another event":                 `{"type":"result","subtype":"success"}`,
		"not JSON":                      `{"type":"rate_limit_event"`,
		"no unified windows (API key)":  `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","rateLimitType":"five_hour"}}`,
		"no utilization":                fmt.Sprintf(`{"type":"rate_limit_event","rate_limit_info":{"unifiedWindows":{"five_hour":{"resetsAt":%d}}}}`, future),
		"only a window it does not map": fmt.Sprintf(`{"type":"rate_limit_event","rate_limit_info":{"unifiedWindows":{"seven_day_overage_included":{"utilization":0.5,"resetsAt":%d}}}}`, future),
		"every window already reset":    fmt.Sprintf(`{"type":"rate_limit_event","rate_limit_info":{"unifiedWindows":{"five_hour":{"utilization":0.5,"resetsAt":%d}}}}`, past),
	} {
		if a, ok := ClaudeRateLimitAccount([]byte(line), now); ok {
			t.Errorf("%s: read as %+v", name, a)
		}
	}
	over := fmt.Sprintf(`{"type":"rate_limit_event","rate_limit_info":{"unifiedWindows":{"five_hour":{"utilization":1.4,"resetsAt":%d},"seven_day":{"utilization":-0.2}}}}`, future)
	a, ok := ClaudeRateLimitAccount([]byte(over), now)
	if !ok || len(a.Windows) != 2 || a.Windows[0].UsedPercent != 100 || a.Windows[1].UsedPercent != 0 || a.Windows[1].ResetsAt != nil {
		t.Errorf("windows past their bounds or without a reset time: %+v %v, want 100%% and 0%% (no reset)", a, ok)
	}
}

func TestClaudeRateLimitAccountKeepsPlanAndModelMetersSeparate(t *testing.T) {
	t.Parallel()
	now := time.Unix(1800000000, 0).UTC()
	event := []byte(`{"type":"rate_limit_event","rate_limit_info":{
		"rateLimitType":"seven_day_opus","utilization":0.95,"resetsAt":1800000001,
		"unifiedWindows":{"seven_day":{"utilization":0.1},"seven_day_opus":{"utilization":0.37,"resetsAt":1800000020},
		"seven_day_sonnet":{"utilization":0.4,"resetsAt":1799999999}}}}`)
	a, ok := ClaudeRateLimitAccount(event, now)
	if !ok || len(a.Windows) != 2 || a.Windows[0].Model != "" || a.Windows[0].UsedPercent != 10 {
		t.Fatalf("plan: %+v", a)
	}
	if w := a.Windows[1]; w.Model != "Opus" || w.UsedPercent != 37 || w.WindowMinutes != 10080 || w.ResetsAt.Unix() != 1800000020 {
		t.Fatalf("model: %+v", w)
	}
	for _, tc := range []struct {
		key, model string
		minutes    int
	}{{"five_hour", "", 300}, {"seven_day", "", 10080}, {"seven_day_opus", "Opus", 10080}, {"seven_day_sonnet", "Sonnet", 10080}} {
		line := fmt.Appendf(nil, `{"type":"rate_limit_event","rate_limit_info":{"rateLimitType":%q,"utilization":0.29,"resetsAt":1800000001}}`, tc.key)
		a, ok := ClaudeRateLimitAccount(line, now)
		if !ok || len(a.Windows) != 1 || a.Windows[0].UsedPercent != 29 || a.Windows[0].Model != tc.model || a.Windows[0].WindowMinutes != tc.minutes {
			t.Errorf("active %s: %+v", tc.key, a)
		}
	}
}

func TestClaudeRateLimitAccountReadsOnlyCurrentReportMeters(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	const report = `"usage_report":{"rate_limits":{"limits":[
		{"kind":"weekly_scoped","scope":{"model":{"display_name":"Opus 5.5"}},"percent":37.5,"resets_at":"2026-01-01T23:59:59.980Z"},
		{"kind":"session","percent":0},{"kind":"session","percent":98},
		{"kind":"weekly_scoped","percent":90,"scope":{"surface":{"display_name":"Other"}}},
		{"kind":"weekly_all","percent":null},{"kind":"other","percent":23},
		{"kind":"weekly_all","percent":1,"resets_at":"2025-12-31T00:00:00Z"}
	]}}`
	a, ok := ClaudeRateLimitAccount([]byte(`{"type":"assistant",`+report+`}`), now)
	if !ok || len(a.Windows) != 2 || a.Windows[0].UsedPercent != 0 || a.Windows[0].WindowMinutes != 300 {
		t.Fatalf("report: %+v", a)
	}
	if w := a.Windows[1]; w.Model != "Opus 5.5" || w.UsedPercent != 37.5 || !w.ResetsAt.Equal(now.Add(24*time.Hour)) {
		t.Errorf("scoped row: %+v", w)
	}
	for _, prefix := range []string{`{"type":"assistant","isReplay":true,`, `{"type":"user",`} {
		if a, ok := ClaudeRateLimitAccount([]byte(prefix+report+`}`), now); ok {
			t.Errorf("unexpected report from %s: %+v", prefix, a)
		}
	}
}
