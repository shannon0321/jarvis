package codex

import (
	"encoding/json"
	"slices"
	"testing"
	"time"
)

func TestParseRateLimitsNotificationCamelAndSnakeCase(t *testing.T) {
	t.Parallel()
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	reset5 := now.Add(3 * time.Hour).Unix()
	reset7 := now.Add(4 * 24 * time.Hour).Unix()

	camel := json.RawMessage(`{"rateLimits":{"limitId":"codex","planType":"Pro","primary":{"usedPercent":42.5,"windowDurationMins":300,"resetsAt":` +
		jsonUnix(reset5) + `},"secondary":{"usedPercent":61,"windowDurationMins":10080,"resetsAt":` + jsonUnix(reset7) + `}}}`)
	got, ok := ParseRateLimitsNotification(camel, "codex-work", now)
	if !ok {
		t.Fatal("expected camelCase rateLimits to parse")
	}
	if got.Provider != "codex" || got.Name != "Codex Pro" || got.Plan != "pro" || !slices.Equal(got.Launchers, []string{"codex-work"}) {
		t.Fatalf("header = %+v", got)
	}
	if len(got.Windows) != 2 || got.Windows[0].Label != "5h" || got.Windows[0].UsedPercent != 42.5 || got.Windows[1].Label != "7d" || got.Windows[1].UsedPercent != 61 {
		t.Fatalf("windows = %+v", got.Windows)
	}

	snake := json.RawMessage(`{"rate_limits":{"limit_id":"","plan_type":"plus","primary":{"used_percent":120,"window_minutes":10080,"resets_at":` + jsonUnix(reset7) + `}}}`)
	got, ok = ParseRateLimitsNotification(snake, "", now)
	if !ok || got.Name != "Codex Plus" || len(got.Launchers) != 0 || len(got.Windows) != 1 || got.Windows[0].UsedPercent != 100 {
		t.Fatalf("snake_case = %+v ok=%v", got, ok)
	}

	for name, raw := range map[string]string{
		"empty":        `{}`,
		"empty block":  `{"rateLimits":{}}`,
		"other limit":  `{"rateLimits":{"limitId":"premium","primary":{"usedPercent":99,"windowDurationMins":60}}}`,
		"expired only": `{"rateLimits":{"limitId":"codex","primary":{"usedPercent":50,"windowDurationMins":300,"resetsAt":1}}}`,
	} {
		if acct, ok := ParseRateLimitsNotification(json.RawMessage(raw), "codex", now); ok {
			t.Errorf("%s: unexpectedly parsed %+v", name, acct)
		}
	}
}

func jsonUnix(sec int64) string {
	b, _ := json.Marshal(sec)
	return string(b)
}
