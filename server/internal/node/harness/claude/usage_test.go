package claude

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// An Agent started through a wrapper launcher (one that runs claude behind its own program and network path) reports
// its subscription windows from the stream alone: each reply's rate_limit_event becomes a usage.windows report that
// names the launcher. The companion adds no proxy setting of its own to the wrapper's environment, so whatever path
// the wrapper chose for its agent stays the only one, and an event without windows (an API key) reports nothing.
func TestRuntimeReportsSubscriptionWindowsUnderTheWrapperLauncher(t *testing.T) {
	t.Parallel()
	const proxy = "HTTPS_PROXY=http://127.0.0.1:9"
	f := connect(t, func(c *Config) {
		c.Launchers = func(string, string) []LauncherSpec {
			return []LauncherSpec{{Name: "wrapped", Binary: "launcher", Args: []string{"--", "claude"}, Env: []string{proxy}}}
		}
	})
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "Check the build", nil)
	_ = take(t, f.ctx, p.received)
	var proxies []string
	for _, kv := range p.spec.Env {
		if k, _, _ := strings.Cut(kv, "="); strings.Contains(strings.ToUpper(k), "PROXY") {
			proxies = append(proxies, kv)
		}
	}
	if !slices.Equal(proxies, []string{proxy}) {
		t.Fatalf("proxy settings of the started wrapper = %v, want only its own %q", proxies, proxy)
	}

	now := fakeClock{}.Now()
	r5, r7 := now.Add(2*time.Hour), now.Add(96*time.Hour)
	p.emit(t,
		`{"type":"system","subtype":"init","model":"sonnet"}`,
		`{"type":"rate_limit_event","uuid":"r-key","rate_limit_info":{"status":"allowed"}}`,
		fmt.Sprintf(`{"type":"rate_limit_event","uuid":"r-sub","rate_limit_info":{"status":"allowed","unifiedWindows":{`+
			`"five_hour":{"utilization":0.42,"resetsAt":%d,"status":"allowed"},"seven_day":{"utilization":0.07,"resetsAt":%d,"status":"allowed"}}}}`,
			r5.Unix(), r7.Unix()),
		`{"type":"result","subtype":"success","result":"Done"}`,
	)
	var got proto.UsageAccount
	f.next(t, "usage.windows", func(raw json.RawMessage) bool { return json.Unmarshal(raw, &got) == nil })
	if got.Provider != "claude" || got.Name != "Claude" || !got.SampledAt.Equal(now) || !slices.Equal(got.Launchers, []string{"wrapped"}) {
		t.Fatalf("usage.windows report: %+v", got)
	}
	if len(got.Windows) != 2 || got.Windows[0].Label != "5h" || got.Windows[0].UsedPercent != 42 || !got.Windows[0].ResetsAt.Equal(r5) ||
		got.Windows[1].Label != "7d" || got.Windows[1].UsedPercent != 7 || !got.Windows[1].ResetsAt.Equal(r7) {
		t.Fatalf("usage.windows windows: %+v", got.Windows)
	}
	f.next(t, "runtime.sessions", has(`"status":"idle"`))
	select {
	case e := <-f.unhandled:
		t.Fatalf("rate_limit_event recorded as unhandled: %+v", e)
	default:
	}
}

func TestRuntimeForwardsStructuredUsageFromAnActiveLauncher(t *testing.T) {
	t.Parallel()
	f := connect(t, func(c *Config) {
		c.Launchers = func(string, string) []LauncherSpec {
			return []LauncherSpec{{Name: "wrapped", Binary: "wrapper"}}
		}
	})
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "/usage", nil)
	_ = take(t, f.ctx, p.received)
	p.emit(t,
		`{"type":"assistant","uuid":"report","message":{"content":[{"type":"text","text":"Usage"}]},"usage_report":{"rate_limits":{"limits":[{"kind":"weekly_scoped","percent":41,"scope":{"model":{"display_name":"Opus 5.5"}}}]}}}`,
		`{"type":"result","subtype":"success","result":"Done"}`,
	)
	var got proto.UsageAccount
	f.next(t, "usage.windows", func(raw json.RawMessage) bool { return json.Unmarshal(raw, &got) == nil })
	if !slices.Equal(got.Launchers, []string{"wrapped"}) || len(got.Windows) != 1 || got.Windows[0].Model != "Opus 5.5" || got.Windows[0].UsedPercent != 41 {
		t.Fatalf("usage report: %+v", got)
	}
}
