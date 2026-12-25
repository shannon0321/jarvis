package node

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/claude"

	"github.com/shannon0321/jarvis/server/internal/proto"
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

func TestClaudeStreamUsageKeepsTheNewestSamplePerLauncher(t *testing.T) {
	n := &Node{home: t.TempDir(), dir: t.TempDir()}
	now := time.Now().Truncate(time.Second)
	n.claudeStreamUsage("claude", "", claudeRateLimitLine(now, 0.12, 0.03), now)
	n.claudeStreamUsage("claude", "", claudeRateLimitLine(now, 0.10, 0.03), now.Add(-time.Minute)) // an older reading
	n.claudeStreamUsage("claude-work", "", claudeRateLimitLine(now, 0.50, 0.40), now)
	n.claudeStreamUsage("claude", "private", claudeRateLimitLine(now, 0.70, 0.60), now)

	used := func(launcher, configDir string) float64 {
		t.Helper()
		n.usageWin.mu.Lock()
		defer n.usageWin.mu.Unlock()
		if configDir == "" {
			configDir = n.defaultClaudeDir()
		}
		a, ok := n.usageWin.accounts[claude.UsageSource(launcher, configDir)]
		if !ok {
			t.Fatalf("no source for %q / %q", launcher, configDir)
		}
		return a.Windows[0].UsedPercent
	}
	if got := used("claude", ""); got != 12 {
		t.Errorf("claude: %v%%, want 12%% (an older reading does not replace a newer one)", got)
	}
	if got, other := used("claude-work", ""), used("claude", "private"); got != 50 || other != 70 {
		t.Errorf("other sources: %v%% and %v%%, want 50%% and 70%%", got, other)
	}
	n.usageWin.mu.Lock()
	wrapper := n.usageWin.accounts[claude.UsageSource("claude-work", n.defaultClaudeDir())].Launchers
	n.usageWin.mu.Unlock()
	if !slices.Equal(wrapper, []string{"claude-work"}) {
		t.Errorf("a wrapper launcher's sample names %v, want itself", wrapper)
	}
	if claude.UsageSource("", "") != claude.UsageSource("claude", "") {
		t.Error("a conversation without a launcher name is not the built-in claude's source")
	}
	if snap := n.usageSnapshot(); !snap.Enabled || len(snap.Accounts) != 3 {
		t.Fatalf("snapshot: %+v", snap)
	}

	later := now.Add(time.Minute)
	n.claudeStreamUsage("claude", "", claudeRateLimitLine(later, 0.14, 0.03), later)
	if got := used("claude", ""); got != 14 {
		t.Errorf("after a newer reply: %v%%, want 14%%", got)
	}
	// A poll finds nothing of its own here (no Codex, no status line file) and keeps the readings, as it keeps any
	// quiet source.
	if got := used("claude", ""); got != 14 {
		t.Errorf("after a poll: %v%%, want 14%%", got)
	}
}

// A reply's quota event names only some windows: the others of the last /usage report stay, saying when they were
// measured, until they reset or the event is another account's. The fixture is what the node then answers its manager,
// and devices replays it (TestUsagePollReplaysAPartialEvent).
func TestClaudeStreamEventKeepsTheWindowsItDoesNotMention(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	week := now.Add(4 * 24 * time.Hour)
	report := fmt.Appendf(nil, `{"type":"assistant","usage_report":{"rate_limits":{"limits":[`+
		`{"kind":"session","percent":40,"resets_at":%q},{"kind":"weekly_all","percent":20,"resets_at":%q},`+
		`{"kind":"weekly_scoped","percent":63,"resets_at":%q,"scope":{"model":{"display_name":"Opus 5.5"}}}]}}}`,
		now.Add(-time.Hour).Format(time.RFC3339), week.Format(time.RFC3339), week.Format(time.RFC3339))
	stored := func(lines ...any) proto.UsageNodeAccount { // a line, then when it came
		t.Helper()
		n := &Node{home: t.TempDir(), dir: t.TempDir()}
		for i := 0; i < len(lines); i += 2 {
			n.claudeStreamUsage("claude", "/profiles/example", lines[i].([]byte), lines[i+1].(time.Time))
		}
		return n.usageWin.accounts[claude.UsageSource("claude", "/profiles/example")]
	}
	got := stored(report, now.Add(-3*time.Hour), claudeRateLimitLine(now, 0.12, 0.29), now)
	var fixture proto.UsageSnapshot
	if err := json.Unmarshal(usageFixture(t, "partial-event.json"), &fixture); err != nil {
		t.Fatal(err)
	}
	got.SourceKey = fixture.Accounts[0].SourceKey
	a, _ := json.Marshal(got)
	b, _ := json.Marshal(fixture.Accounts[0])
	if string(a) != string(b) {
		t.Fatalf("after the event:\n got %s\nwant %s", a, b)
	}

	// One meter alone keeps the other; the report of another account, or a full report, replaces everything.
	single := fmt.Appendf(nil, `{"type":"rate_limit_event","rate_limit_info":{"rateLimitType":"seven_day","utilization":0.31,"resetsAt":%d}}`, week.Unix())
	if got := stored(claudeRateLimitLine(now, 0.12, 0.29), now, single, now.Add(time.Minute)); len(got.Windows) != 2 ||
		got.Windows[0].WindowMinutes != 300 || got.Windows[0].SampledAt == nil || got.Windows[1].UsedPercent != 31 {
		t.Fatalf("a single meter: %+v", got.Windows)
	}
	other := claudeRateLimitLine(now.Add(24*time.Hour), 0.5, 0.5)
	if got := stored(report, now.Add(-3*time.Hour), other, now); len(got.Windows) != 2 || got.Windows[1].Model != "" {
		t.Fatalf("another account's event kept this one's windows: %+v", got.Windows)
	}
	later := now.Add(time.Minute)
	full := []byte(strings.Replace(string(report), `"kind":"weekly_scoped"`, `"kind":"other"`, 1))
	if got := stored(report, now.Add(-3*time.Hour), full, later); len(got.Windows) != 1 {
		t.Fatalf("a full report is not the whole list: %+v", got.Windows)
	}
}

func TestClaudeStreamUsageHonoursTheOffSwitch(t *testing.T) {
	n := &Node{home: t.TempDir(), dir: t.TempDir()}
	now := time.Now().Truncate(time.Second)
	n.setUsageWindows(false)
	n.claudeStreamUsage("claude", "", claudeRateLimitLine(now, 0.12, 0.03), now)
	if snap := n.usageSnapshot(); snap.Enabled || len(snap.Accounts) != 0 {
		t.Fatalf("collection off: %+v", snap)
	}
	n.usageWin.mu.Lock()
	kept := n.usageWin.accounts
	n.usageWin.mu.Unlock()
	if kept != nil {
		t.Fatalf("collection off kept %+v", kept)
	}
	n.setUsageWindows(true)
	n.claudeStreamUsage("claude", "", claudeRateLimitLine(now, 0.12, 0.03), now)
	if snap := n.usageSnapshot(); !snap.Enabled || len(snap.Accounts) != 1 || snap.Accounts[0].Windows[0].UsedPercent != 12 {
		t.Fatalf("collection on: %+v", snap)
	}
}

// The conversation reader hands a rate_limit_event among the stream's other lines to the usage collector: a reply in a
// Claude assistant conversation updates the windows of its launcher and config directory choice (#12855).
func TestReadAssistantFeedsClaudeStreamUsage(t *testing.T) {
	n := assistantNode(t)
	n.dir = t.TempDir()
	now := time.Now().Truncate(time.Second)
	p := &assistantProc{id: "11111111-2222-3333-4444-555555555555", launcher: "claude-work", model: modelExecution{ConfigDir: "private"}}
	n.readAssistant(p, strings.NewReader(strings.Join([]string{
		`{"type":"stream_event","event":{"type":"message_start"}}`,
		string(claudeRateLimitLine(now, 0.42, 0.07)),
		`{"type":"result","subtype":"success"}`,
	}, "\n")+"\n"))
	n.usageWin.mu.Lock()
	a, ok := n.usageWin.accounts[claude.UsageSource("claude-work", "private")]
	n.usageWin.mu.Unlock()
	if !ok || len(a.Windows) != 2 || a.Windows[0].UsedPercent != 42 || a.Windows[1].UsedPercent != 7 {
		t.Fatalf("the stream's rate_limit_event did not reach the usage windows: %+v %v", a, ok)
	}
	if snap := n.usageSnapshot(); !snap.Enabled || len(snap.Accounts) != 1 {
		t.Fatalf("snapshot: %+v", snap)
	}
}

func TestReadAssistantKeepsClaudeReportsPerConfigDirectory(t *testing.T) {
	n := assistantNode(t)
	n.dir = t.TempDir()
	for i, dir := range []string{t.TempDir(), t.TempDir()} {
		p := &assistantProc{launcher: "wrapped", model: modelExecution{ConfigDir: dir}}
		input := fmt.Sprintf(`{"type":"assistant","usage_report":{"rate_limits":{"limits":[{"kind":"weekly_scoped","scope":{"model":{"display_name":"Opus 5.5"}},"percent":%d}]}}}`, 20+i)
		n.readAssistant(p, strings.NewReader(input+"\n"))
	}
	snap := n.usageSnapshot()
	if len(snap.Accounts) != 2 || snap.Accounts[0].SourceKey == snap.Accounts[1].SourceKey {
		t.Fatalf("distinct profiles: %+v", snap.Accounts)
	}
	for _, a := range snap.Accounts {
		if !slices.Equal(a.Launchers, []string{"wrapped"}) || len(a.Windows) != 1 || a.Windows[0].Model != "Opus 5.5" {
			t.Fatalf("profile: %+v", a)
		}
	}
}
