package node

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/claude"

	"github.com/shannon0321/jarvis/server/internal/node/usagewindows"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func usageFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "usagewindows", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestLastCodexSampleTakesTheNewestOfCodexsOwnLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	if err := os.WriteFile(path, usageFixture(t, "codex-rollout.jsonl"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, ok := usagewindows.LastCodexSample(path, usageWindowsTail)
	if !ok {
		t.Fatal("no sample")
	}
	// the 08:20 event is another limit ("premium") and the 08:30 one is the newest of Codex's own
	if want := time.Date(2026, 11, 4, 8, 30, 0, 0, time.UTC); !s.At.Equal(want) {
		t.Errorf("sampled at %v, want %v", s.At, want)
	}
	if s.Plan != "plus" || len(s.Windows) != 2 {
		t.Fatalf("plan %q windows %+v", s.Plan, s.Windows)
	}
	w := s.Windows[0]
	if w.Label != "5h" || w.WindowMinutes != 300 || w.UsedPercent != 42.5 || w.ResetsAt == nil || w.ResetsAt.Unix() != 1793780000 {
		t.Errorf("5h window = %+v", w)
	}
	if w := s.Windows[1]; w.Label != "7d" || w.UsedPercent != 61 {
		t.Errorf("7d window = %+v", w)
	}
}

func TestLastCodexSampleWeeklyOnlyAccount(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	if err := os.WriteFile(path, usageFixture(t, "codex-weekly-only.jsonl"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, ok := usagewindows.LastCodexSample(path, usageWindowsTail)
	if !ok || s.Plan != "pro" || len(s.Windows) != 1 || s.Windows[0].Label != "7d" || s.Windows[0].UsedPercent != 16 {
		t.Fatalf("got %+v %v", s, ok)
	}
}

func TestParseCodexRateLimitsIgnoresWhatIsNotAWindow(t *testing.T) {
	for name, line := range map[string]string{
		"no windows":    string(usageFixture(t, "codex-no-windows.jsonl")),
		"not token":     `{"timestamp":"2026-11-04T09:00:00.000Z","type":"event_msg","payload":{"type":"agent_message","rate_limits":{"limit_id":"codex","primary":{"used_percent":1,"window_minutes":300}}}}`,
		"no length":     `{"timestamp":"2026-11-04T09:00:00.000Z","type":"event_msg","payload":{"type":"token_count","rate_limits":{"limit_id":"codex","primary":{"used_percent":1}}}}`,
		"bad timestamp": `{"timestamp":"yesterday","type":"event_msg","payload":{"type":"token_count","rate_limits":{"limit_id":"codex","primary":{"used_percent":1,"window_minutes":300}}}}`,
		"not json":      `{"rate_limits": nope`,
	} {
		if s, ok := usagewindows.ParseCodexRateLimits([]byte(line)); ok {
			t.Errorf("%s: parsed %+v", name, s)
		}
	}
	// a limit without an id is Codex's own (older Codex versions)
	line := `{"timestamp":"2026-11-04T09:00:00.000Z","type":"event_msg","payload":{"type":"token_count","rate_limits":{"primary":{"used_percent":-3,"window_minutes":300,"resets_at":0}}}}`
	s, ok := usagewindows.ParseCodexRateLimits([]byte(line))
	if !ok || s.Windows[0].UsedPercent != 0 || s.Windows[0].ResetsAt != nil {
		t.Errorf("no id: %+v %v", s, ok)
	}
}

func TestParseCodexRateLimitsCapsOverusedAtAHundred(t *testing.T) {
	line := `{"timestamp":"2026-11-04T09:00:00.000Z","type":"event_msg","payload":{"type":"token_count","rate_limits":{"limit_id":"codex","primary":{"used_percent":130,"window_minutes":300}}}}`
	s, ok := usagewindows.ParseCodexRateLimits([]byte(line))
	if !ok || s.Windows[0].UsedPercent != 100 {
		t.Errorf("got %+v %v", s, ok)
	}
}

func TestLastCodexSampleReadsOnlyTheTailAndSkipsTheCutLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	old := `{"timestamp":"2026-11-03T08:00:00.000Z","type":"event_msg","payload":{"type":"token_count","rate_limits":{"limit_id":"codex","primary":{"used_percent":1,"window_minutes":300}}}}` + "\n"
	pad := `{"timestamp":"2026-11-04T08:00:00.000Z","type":"response_item","payload":{"text":"` + strings.Repeat("x", usageWindowsTail) + `"}}` + "\n"
	if err := os.WriteFile(path, []byte(old+pad), 0o600); err != nil {
		t.Fatal(err)
	}
	if s, ok := usagewindows.LastCodexSample(path, usageWindowsTail); ok {
		t.Errorf("found %+v beyond the tail", s)
	}
	// a sample after the long line is found though the line before the tail's start is cut
	newer := strings.Replace(old, "2026-11-03", "2026-11-04", 1)
	if err := os.WriteFile(path, []byte(old+pad+newer), 0o600); err != nil {
		t.Fatal(err)
	}
	if s, ok := usagewindows.LastCodexSample(path, usageWindowsTail); !ok || s.At.Day() != 4 {
		t.Errorf("got %+v %v", s, ok)
	}
}

func TestParseClaudeStatusLimits(t *testing.T) {
	now := time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC)
	mod := now.Add(-time.Minute)
	a, ok := usagewindows.ParseClaudeStatusLimits(usageFixture(t, "claude-statusline.json"), mod, now.Add(-100*24*time.Hour))
	if !ok || a.Provider != "claude" || a.Name != "Claude" || !a.SampledAt.Equal(mod) || len(a.Windows) != 2 {
		t.Fatalf("got %+v %v", a, ok)
	}
	if w := a.Windows[0]; w.Label != "5h" || w.UsedPercent != 23.5 || w.ResetsAt == nil || w.ResetsAt.Unix() != 1793780000 {
		t.Errorf("5h = %+v", w)
	}
	if w := a.Windows[1]; w.Label != "7d" || w.UsedPercent != 41 {
		t.Errorf("7d = %+v", w)
	}

	// only rate_limits, a string time and milliseconds; the gateway's spend_limit is not a window
	a, ok = usagewindows.ParseClaudeStatusLimits(usageFixture(t, "claude-rate-limits-only.json"), mod, now.Add(-100*24*time.Hour))
	if !ok || len(a.Windows) != 2 {
		t.Fatalf("got %+v %v", a, ok)
	}
	if got := a.Windows[0].ResetsAt; got == nil || !got.Equal(time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)) {
		t.Errorf("RFC 3339 resets_at = %v", got)
	}
	if got := a.Windows[1].ResetsAt; got == nil || got.Unix() != 1794300000 {
		t.Errorf("millisecond resets_at = %v", got)
	}

	for name, in := range map[string]string{
		"no field":   `{"model":{}}`,
		"no percent": `{"rate_limits":{"five_hour":{"resets_at":1793780000}}}`,
		"not json":   `statusline`,
		"empty":      `{"rate_limits":{}}`,
	} {
		if a, ok := usagewindows.ParseClaudeStatusLimits([]byte(in), mod, now); ok {
			t.Errorf("%s: parsed %+v", name, a)
		}
	}
}

func TestParseClaudeStatusLimitsCapsOverusedAtAHundred(t *testing.T) {
	now := time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC)
	in := `{"rate_limits":{"five_hour":{"used_percentage":130},"seven_day":{"used_percentage":100}}}`
	a, ok := usagewindows.ParseClaudeStatusLimits([]byte(in), now.Add(-time.Minute), now)
	if !ok || len(a.Windows) != 2 || a.Windows[0].UsedPercent != 100 || a.Windows[1].UsedPercent != 100 {
		t.Errorf("got %+v %v", a, ok)
	}
}

func TestWindowsThatAlreadyResetAreDropped(t *testing.T) {
	now := time.Unix(1794000000, 0)
	past, future := now.Add(-time.Minute), now.Add(time.Hour)
	got := usagewindows.LiveWindows([]proto.UsageWindow{
		{Label: "7d", WindowMinutes: 10080, UsedPercent: 50, ResetsAt: &future},
		{Label: "5h", WindowMinutes: 300, UsedPercent: 90, ResetsAt: &past},
		{Label: "1h", WindowMinutes: 60, UsedPercent: 5},
	}, now)
	if len(got) != 2 || got[0].Label != "1h" || got[1].Label != "7d" {
		t.Errorf("got %+v", got)
	}
}

// rolloutAt writes a rollout of a Codex home for today, with the given lines.
func rolloutAt(t *testing.T, home string, mtime time.Time, id string, lines ...string) {
	t.Helper()
	dir := filepath.Join(home, "sessions", mtime.Format("2006"), mtime.Format("01"), mtime.Format("02"))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "rollout-"+mtime.Format("2006-01-02T15-04-05")+"-"+id+".jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

func tokenCount(at time.Time, used float64, mins int, resets time.Time) string {
	return fmt.Sprintf(`{"timestamp":%q,"type":"event_msg","payload":{"type":"token_count","rate_limits":{"limit_id":"codex","primary":{"used_percent":%v,"window_minutes":%d,"resets_at":%d},"secondary":null,"plan_type":"plus"}}}`,
		at.UTC().Format(time.RFC3339Nano), used, mins, resets.Unix())
}

func TestCollectUsageWindowsReadsCodexAndTheClaudeDrop(t *testing.T) {
	dir := t.TempDir()
	n := &Node{home: filepath.Join(dir, "home"), dir: filepath.Join(dir, "node")}
	now := time.Now()

	// Codex: the newest rollout has no rate_limits yet, the one before it has
	older := now.Add(-2 * time.Hour)
	rolloutAt(t, n.codexHome(), older, "22222222-2222-4222-8222-222222222222", tokenCount(older, 33, 300, now.Add(time.Hour)))
	rolloutAt(t, n.codexHome(), now.Add(-time.Minute), "33333333-3333-4333-8333-333333333333", `{"type":"session_meta","payload":{}}`)

	// Claude: a wrapper's drop, a file too old to count, and a window that has reset
	if err := os.MkdirAll(filepath.Join(n.dir, "usage"), 0o700); err != nil {
		t.Fatal(err)
	}
	drop := fmt.Sprintf(`{"rate_limits":{"five_hour":{"used_percentage":12,"resets_at":%d},"seven_day":{"used_percentage":40,"resets_at":%d}}}`,
		now.Add(-time.Hour).Unix(), now.Add(48*time.Hour).Unix())
	write := func(name, body string, age time.Duration) {
		p := filepath.Join(n.dir, "usage", name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	write("claude.json", drop, time.Minute)
	write("claude-old.json", drop, usageWindowsMaxAge+time.Hour)
	write("other.json", drop, time.Minute) // not claude*.json

	got := n.collectUsageWindows(now, n.usageWindowCodexHomes())
	if len(got) != 2 {
		t.Fatalf("sources: %+v", got)
	}
	c := got["codex:"+usagewindows.SourceDigest(realPath(n.codexHome()))]
	if c.Name != "Codex Plus" || len(c.Windows) != 1 || c.Windows[0].UsedPercent != 33 || now.Sub(c.SampledAt) < time.Hour {
		t.Errorf("codex = %+v", c)
	}
	cl := got["claude:claude.json"]
	if len(cl.Windows) != 1 || cl.Windows[0].Label != "7d" {
		t.Errorf("claude = %+v (the reset 5h window must be gone)", cl)
	}
}

func TestUsageSnapshotKeepsTheLastSampleAndHonoursTheOffSwitch(t *testing.T) {
	dir := t.TempDir()
	n := &Node{home: filepath.Join(dir, "home"), dir: filepath.Join(dir, "node")}
	now := time.Now()
	rolloutAt(t, n.codexHome(), now.Add(-time.Hour), "44444444-4444-4444-8444-444444444444", tokenCount(now.Add(-time.Hour), 7, 10080, now.Add(24*time.Hour)))

	snap := n.usageSnapshot()
	if !snap.Enabled || len(snap.Accounts) != 1 || snap.Accounts[0].Windows[0].UsedPercent != 7 {
		t.Fatalf("first poll: %+v", snap)
	}

	// the rollout goes away (cleaned up): the last sample stays
	if err := os.RemoveAll(filepath.Join(n.codexHome(), "sessions")); err != nil {
		t.Fatal(err)
	}
	expireRollouts(n.codexHome(), true)
	if snap = n.usageSnapshot(); len(snap.Accounts) != 1 {
		t.Fatalf("the kept sample is gone: %+v", snap)
	}

	// off: nothing is answered, and what was kept is forgotten
	n.setUsageWindows(false)
	if snap = n.usageSnapshot(); snap.Enabled || len(snap.Accounts) != 0 {
		t.Fatalf("off: %+v", snap)
	}
	n.setUsageWindows(true)
	if snap = n.usageSnapshot(); !snap.Enabled || len(snap.Accounts) != 0 {
		t.Fatalf("back on, nothing to read: %+v", snap)
	}
}

func TestMergeUsageForgetsSamplesOlderThanThreeDays(t *testing.T) {
	now := time.Now()
	kept := map[string]proto.UsageNodeAccount{
		"fresh": {UsageAccount: proto.UsageAccount{Name: "a", SampledAt: now.Add(-time.Hour)}},
		"old":   {UsageAccount: proto.UsageAccount{Name: "b", SampledAt: now.Add(-usageWindowsMaxAge - time.Minute)}},
	}
	found := map[string]proto.UsageNodeAccount{"fresh": {UsageAccount: proto.UsageAccount{Name: "a2", SampledAt: now}}}
	got := usagewindows.Merge(kept, found, now, usageWindowsMaxAge)
	if len(got) != 1 || got["fresh"].Name != "a2" {
		t.Errorf("got %+v", got)
	}
}

func TestUsageSnapshotWithNothingToReadAnswersAnEmptyList(t *testing.T) {
	n := &Node{home: t.TempDir(), dir: t.TempDir()}
	if snap := n.usageSnapshot(); !snap.Enabled || snap.Accounts == nil || len(snap.Accounts) != 0 {
		t.Errorf("an empty answer must be [] not null: %+v", snap)
	}
}

func TestUsageSnapshotDistinguishesConfiguredFormerAndBlockedCodexHomes(t *testing.T) {
	n, _ := testNode(t)
	n.codices = newCodexRegistry()
	dir, now := t.TempDir(), time.Now().UTC()
	second := filepath.Join(dir, "other-account")
	blocked := filepath.Join(dir, "blocked-account")
	configure := func(active, blockedPatterns []string) {
		t.Helper()
		// The retained session inventory keeps all homes even after the active list shrinks or blocks one.
		cfg := proto.CodexConfig{Homes: []string{second, blocked}, UsageHomes: &active, Discovery: new(false)}
		params := map[string]any{"codex": cfg}
		if blockedPatterns != nil {
			params["codex_homes_blocked"] = blockedPatterns
		}
		if _, err := request(t, n, "node.configure", params); err != nil {
			t.Fatal(err)
		}
	}
	configure([]string{second, blocked}, []string{})
	for _, home := range []string{n.codexHome(), second, blocked, filepath.Join(dir, "former-home")} {
		source := "codex:" + usagewindows.SourceDigest(realPath(home))
		n.recordUsageSample(source, proto.UsageAccount{
			Provider: "codex", Name: "Codex", Plan: "plus", SampledAt: now.Add(-time.Hour),
			Windows: []proto.UsageWindow{{WindowMinutes: 10080, UsedPercent: 15}},
		}, now)
	}
	if snapshot := n.usageSnapshot(); len(snapshot.Accounts) != 3 {
		t.Fatalf("expected three independent configured homes: %+v", snapshot.Accounts)
	}
	// Blocking a home drops it from usage snapshots even while it stays listed in UsageHomes.
	configure([]string{second, blocked}, []string{blocked})
	if snapshot := n.usageSnapshot(); len(snapshot.Accounts) != 2 {
		t.Fatalf("expected blocked home excluded alongside active UsageHomes: %+v", snapshot.Accounts)
	}
	// Shrinking active UsageHomes leaves only the default home.
	configure([]string{}, []string{blocked})
	if snapshot := n.usageSnapshot(); len(snapshot.Accounts) != 1 || snapshot.Accounts[0].SourceKey != "codex:"+usagewindows.SourceDigest(realPath(n.codexHome())) {
		t.Fatalf("expected only the currently configured home: %+v", snapshot.Accounts)
	}
}

func TestUsageSnapshotTracksDiscoveredHomesAndExcludesBlockedOnes(t *testing.T) {
	n, _ := testNode(t)
	n.codices = newCodexRegistry()
	dir, now := t.TempDir(), time.Now().UTC()
	live := filepath.Join(dir, "discovered-account")
	blocked := filepath.Join(dir, "blocked-discovered")
	active := []string{}
	if _, err := request(t, n, "node.configure", map[string]any{
		"codex":               proto.CodexConfig{UsageHomes: &active, Discovery: new(true)},
		"codex_homes_blocked": []string{blocked},
	}); err != nil {
		t.Fatal(err)
	}
	n.codices.open = func([]codexProcess) map[int][]string { return nil }
	n.codices.checked = func() ([]codexProcess, bool) {
		return []codexProcess{{pid: 101, home: live}, {pid: 102, home: blocked}}, true
	}
	n.discoverCodex()
	for _, home := range []string{live, blocked} {
		source := "codex:" + usagewindows.SourceDigest(realPath(home))
		n.recordUsageSample(source, proto.UsageAccount{
			Provider: "codex", Name: "Codex", Plan: "plus", SampledAt: now.Add(-time.Hour),
			Windows: []proto.UsageWindow{{WindowMinutes: 10080, UsedPercent: 20}},
		}, now)
	}
	if snapshot := n.usageSnapshot(); len(snapshot.Accounts) != 1 || snapshot.Accounts[0].SourceKey != "codex:"+usagewindows.SourceDigest(realPath(live)) {
		t.Fatalf("expected only unblocked discovered home: %+v", snapshot.Accounts)
	}
	n.codices.checked = func() ([]codexProcess, bool) { return nil, true }
	n.discoverCodex()
	if snapshot := n.usageSnapshot(); len(snapshot.Accounts) != 0 {
		t.Fatalf("expected discovered home dropped once process exits: %+v", snapshot.Accounts)
	}
}

func TestUsageWindowsReloadsThreeProvidersWithoutRestamping(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC().Truncate(time.Second)
	first := &Node{dir: dir, home: filepath.Join(dir, "home")}
	first.loadUsageWindows(now)
	for _, provider := range []string{"codex", "claude", "agy"} {
		key := provider + ":example"
		if provider == "codex" {
			key = "codex:" + usagewindows.SourceDigest(realPath(first.codexHome()))
		}
		first.recordUsageSample(key, proto.UsageAccount{
			Provider: provider, Name: provider, SampledAt: now.Add(-time.Hour),
			Windows: []proto.UsageWindow{{WindowMinutes: 10080, UsedPercent: 22}},
		}, now)
	}
	restarted := &Node{dir: dir, home: first.home}
	restarted.loadUsageWindows(now.Add(time.Minute))
	snapshot := restarted.usageSnapshot()
	if len(snapshot.Accounts) != 3 {
		t.Fatalf("reloaded %+v", snapshot)
	}
	for _, account := range snapshot.Accounts {
		if !account.SampledAt.Equal(now.Add(-time.Hour)) {
			t.Errorf("sample time changed for %s: %v", account.Provider, account.SampledAt)
		}
	}
	expired := &Node{dir: dir}
	expired.loadUsageWindows(now.Add(usageWindowsMaxAge))
	if len(expired.usageWin.accounts) != 0 {
		t.Errorf("expired samples reloaded: %+v", expired.usageWin.accounts)
	}
	restarted.setUsageWindows(false)
	last := &Node{dir: dir}
	last.loadUsageWindows(now)
	if len(last.usageWin.accounts) != 0 {
		t.Errorf("disabled samples reloaded: %+v", last.usageWin.accounts)
	}
}

func TestUsageSourcesDeduplicatePhysicalPaths(t *testing.T) {
	dir := t.TempDir()
	physical := filepath.Join(dir, "profiles")
	if err := os.Mkdir(physical, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(dir, "alias")
	if err := os.Symlink(physical, alias); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if got := physicalUsagePaths([]string{alias, physical}); len(got) != 1 || got[0] != alias {
		t.Fatalf("paths = %v", got)
	}
	if claude.UsageSource("claude", alias) != claude.UsageSource("claude", physical) {
		t.Fatal("Claude sources with the same physical directory were split")
	}
}

func TestRefreshAgyUsageCachesSampleAndHonorsDisableSwitch(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC().Truncate(time.Second)
	reset := now.Add(4 * time.Hour)
	n := &Node{home: filepath.Join(dir, "home"), dir: filepath.Join(dir, "node")}
	n.loadUsageWindows(now)
	done := make(chan struct{})
	n.usageWin.agyRead = func(_ context.Context, launcher string) (proto.UsageAccount, bool) {
		defer close(done)
		if launcher != "agy" {
			t.Errorf("launcher = %q, want agy", launcher)
		}
		return proto.UsageAccount{
			Provider:  "agy",
			Name:      "Antigravity",
			SampledAt: now,
			Windows: []proto.UsageWindow{
				{Label: "5h", WindowMinutes: 300, UsedPercent: 18, ResetsAt: &reset, Model: "Gemini Models"},
				{Label: "5h", WindowMinutes: 300, UsedPercent: 0, Model: "Claude and GPT models"},
			},
		}, true
	}

	n.refreshAgyUsage(t.Context(), "agy", agyUsagePollCooldown)
	<-done
	n.agySampler().Wait()

	snap := n.usageSnapshot()
	if len(snap.Accounts) != 1 || snap.Accounts[0].Provider != "agy" || snap.Accounts[0].SourceKey != agyUsageSource || len(snap.Accounts[0].Windows) != 2 {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}

	reloaded := &Node{home: n.home, dir: n.dir}
	reloaded.loadUsageWindows(now.Add(time.Minute))
	if got := reloaded.usageSnapshot(); len(got.Accounts) != 1 || got.Accounts[0].Provider != "agy" {
		t.Fatalf("reloaded cache lost agy sample: %+v", got)
	}

	n.setUsageWindows(false)
	if got := n.usageSnapshot(); got.Enabled || len(got.Accounts) != 0 {
		t.Fatalf("off switch kept sample: %+v", got)
	}
}

func TestClaudeDropsKeepLaunchersAndScopedWindowsWithoutProfilePaths(t *testing.T) {
	n := &Node{home: t.TempDir(), dir: t.TempDir()}
	now := time.Now().UTC().Truncate(time.Second)
	dir := filepath.Join(n.dir, "usage")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{
		"claude-a.json": `{"launcher":"wrapped","rate_limits":{"seven_day_opus":{"used_percentage":45}}}`,
		"claude-b.json": `{"launcher":"other","usage_report":{"rate_limits":{"limits":[{"kind":"weekly_all","percent":21},{"kind":"weekly_scoped","percent":63,"scope":{"model":{"display_name":"Opus 5.5"}}}]}}}`,
		"claude-c.json": `{"launcher":"/private/profile","rate_limits":{"five_hour":{"used_percentage":1}}}`,
	} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, now, now); err != nil {
			t.Fatal(err)
		}
	}
	got := n.collectUsageWindows(now, nil)
	a, b := got["claude:claude-a.json"], got["claude:claude-b.json"]
	if len(got) != 2 || strings.Join(a.Launchers, ",") != "wrapped" || strings.Join(b.Launchers, ",") != "other" || !b.SampledAt.Equal(now) {
		t.Fatalf("sources: %+v", got)
	}
	if len(a.Windows) != 1 || a.Windows[0].Model != "Opus" || a.Windows[0].UsedPercent != 45 ||
		len(b.Windows) != 2 || b.Windows[0].UsedPercent != 21 || b.Windows[1].Model != "Opus 5.5" || b.Windows[1].UsedPercent != 63 {
		t.Fatalf("windows: %+v %+v", a.Windows, b.Windows)
	}
}

// The account is what the newest sample says, whichever file was written last: a session that only talks touches its
// rollout without a new token_count.
func TestCodexUsageTakesTheNewestSampleOfTheRollouts(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	home := t.TempDir()
	dir := filepath.Join(home, "sessions", now.Format("2006"), now.Format("01"), now.Format("02"))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name string, used float64, sampled, touched time.Time) {
		t.Helper()
		line := fmt.Sprintf(`{"timestamp":%q,"type":"event_msg","payload":{"type":"token_count","rate_limits":{"primary":{"used_percent":%v,"window_minutes":300,"resets_at":%d}}}}`,
			sampled.UTC().Format(time.RFC3339Nano), used, now.Add(time.Hour).Unix())
		p := filepath.Join(dir, "rollout-"+now.Format("2006-01-02T15-04-05")+"-"+name+".jsonl")
		if err := os.WriteFile(p, []byte(line+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, touched, touched); err != nil {
			t.Fatal(err)
		}
	}
	write("10000000-0000-0000-0000-000000000001", 20, now.Add(-20*time.Minute), now)
	write("10000000-0000-0000-0000-000000000002", 35, now.Add(-time.Minute), now.Add(-time.Minute))
	a, ok := codexUsageAccount(home, now)
	if !ok || len(a.Windows) != 1 || a.Windows[0].UsedPercent != 35 {
		t.Fatalf("got %+v, %v; want the sample of a minute ago", a, ok)
	}
}

func TestCodexRuntimeUsageUnifiesDefaultLauncherAndKeepsCustomLauncherSeparate(t *testing.T) {
	n, _ := testNode(t)
	n.runtimes = newRuntimeRegistry()
	h := n.runtimes.add(nil)
	h.ready = true
	h.builtin = "codex"
	h.hello.Runtime = "codex"
	host := &RuntimeHost{reg: n.runtimes, node: n}
	now := time.Now().UTC().Truncate(time.Second)
	reset := now.Add(3 * time.Hour)

	// Seed a rollout sample for default ~/.codex
	rolloutAt(t, n.codexHome(), now.Add(-5*time.Minute), "55555555-5555-4555-8555-555555555555", tokenCount(now.Add(-5*time.Minute), 20, 300, reset))
	rolloutSnap := n.usageSnapshot()
	if len(rolloutSnap.Accounts) != 1 {
		t.Fatalf("rollout snapshot = %+v, want 1", rolloutSnap.Accounts)
	}
	bareDigest := usagewindows.SourceDigest(realPath(n.codexHome()))
	if rolloutSnap.Accounts[0].SourceKey != bareDigest {
		t.Fatalf("rollout SourceKey = %q, want %q", rolloutSnap.Accounts[0].SourceKey, bareDigest)
	}

	push := func(at time.Time, used float64, sourceKey string, launchers ...string) {
		t.Helper()
		raw, _ := json.Marshal(proto.UsageNodeAccount{
			SourceKey: sourceKey,
			UsageAccount: proto.UsageAccount{
				Provider: "codex", Name: "Codex Pro", Plan: "pro", SampledAt: at, Launchers: launchers,
				Windows: []proto.UsageWindow{{Label: "5h", WindowMinutes: 300, UsedPercent: used, ResetsAt: &reset}},
			},
		})
		host.event(h, "usage.windows", raw)
	}

	// Malformed launcher name must still be rejected even when SourceKey is valid.
	push(now.Add(time.Second), 99, bareDigest, "bad\nlauncher")
	// Built-in runtime notification declaring the bare home digest replaces the older rollout sample cleanly and
	// preserves the exact wire SourceKey so devices computes the identical sidebar UsageAccount.ID.
	push(now, 45, bareDigest, "codex")
	// Custom launcher without a home source key stays separate under runtime:codex/codex-work.
	push(now, 80, "", "codex-work")

	snap := n.usageSnapshot()
	if len(snap.Accounts) != 2 {
		t.Fatalf("accounts = %+v, want 2 (unified default codex + separate codex-work)", snap.Accounts)
	}
	byKey := map[string]proto.UsageNodeAccount{}
	for _, a := range snap.Accounts {
		byKey[a.SourceKey] = a
	}
	if got := byKey[bareDigest]; len(got.Windows) != 1 || got.Windows[0].UsedPercent != 45 || got.SourceKey != rolloutSnap.Accounts[0].SourceKey {
		t.Errorf("default codex = %+v, want 45%% with identical SourceKey %q", got, bareDigest)
	}
	if got := byKey["runtime:codex/codex-work"]; len(got.Windows) != 1 || got.Windows[0].UsedPercent != 80 {
		t.Errorf("codex-work = %+v, want 80%%", got)
	}
}
