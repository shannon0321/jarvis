package agy

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParseUsageReadsActiveAndUntouchedWindowsAcrossModelGroups(t *testing.T) {
	t.Parallel()
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	raw := []byte(`{"conversation_id":"","status":"SUCCESS","command":{"name":"usage","data":{"groups":[
		{"name":"Gemini Models","buckets":[
			{"id":"gemini-weekly","window":"weekly","remaining_fraction":0.75,"reset_time":"2030-01-07T00:00:00Z"},
			{"id":"gemini-5h","window":"5h","remaining_fraction":0.95,"reset_time":"2030-01-01T05:00:00Z"},
			{"id":"gemini-5h-missing","window":"5h","reset_time":"2030-01-01T05:00:00Z"},
			{"id":"gemini-5h-expired","window":"5h","remaining_fraction":0.5,"reset_time":"2029-12-31T23:59:59Z"}
		]},
		{"name":"Claude and GPT models","buckets":[
			{"id":"3p-weekly","window":"weekly","remaining_fraction":0,"reset_time":"2030-01-07T00:00:00Z"},
			{"id":"3p-5h","window":"5h","remaining_fraction":1,"reset_time":"1970-01-01T00:00:00Z"}
		]}
	]}}}`)

	account, ok := ParseUsage(raw, now)
	if !ok {
		t.Fatal("expected valid usage account")
	}
	if account.Provider != "agy" || account.Name != "Antigravity" || !account.SampledAt.Equal(now) {
		t.Fatalf("unexpected account header: %+v", account)
	}
	if len(account.Windows) != 4 {
		t.Fatalf("got %d windows, want 4: %+v", len(account.Windows), account.Windows)
	}

	// Sorted shortest window first, then model name ascending.
	w0, w1, w2, w3 := account.Windows[0], account.Windows[1], account.Windows[2], account.Windows[3]
	if w0.Label != "5h" || w0.WindowMinutes != 300 || w0.Model != "Claude and GPT models" || w0.UsedPercent != 0 || w0.ResetsAt != nil {
		t.Fatalf("untouched 5h window = %+v", w0)
	}
	if w1.Label != "5h" || w1.Model != "Gemini Models" || w1.UsedPercent != 5 || w1.ResetsAt == nil || !w1.ResetsAt.Equal(now.Add(5*time.Hour)) {
		t.Fatalf("active 5h window = %+v", w1)
	}
	if w2.Label != "7d" || w2.WindowMinutes != 10080 || w2.Model != "Claude and GPT models" || w2.UsedPercent != 100 || w2.ResetsAt == nil || !w2.ResetsAt.Equal(now.Add(6*24*time.Hour)) {
		t.Fatalf("exhausted 7d window = %+v", w2)
	}
	if w3.Label != "7d" || w3.Model != "Gemini Models" || w3.UsedPercent != 25 || w3.ResetsAt == nil || !w3.ResetsAt.Equal(now.Add(6*24*time.Hour)) {
		t.Fatalf("active 7d window = %+v", w3)
	}
}

func TestParseUsageIgnoresInteractiveShellBannerLines(t *testing.T) {
	t.Parallel()
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	raw := []byte("welcome banner line 1\nenv ready\n" +
		`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Primary","buckets":[{"id":"p-5h","window":"5h","remaining_fraction":0.8,"reset_time":"2030-01-01T04:00:00Z"}]}]}}}` +
		"\ntrailing shell note\n")

	account, ok := ParseUsage(raw, now)
	if !ok || len(account.Windows) != 1 || account.Windows[0].UsedPercent != 20 || account.Windows[0].Model != "Primary" {
		t.Fatalf("usage = %+v, ok = %v", account, ok)
	}
}

func TestParseUsageRetainsFreshAccountWithOnlyEpochZeroWindows(t *testing.T) {
	t.Parallel()
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	raw := []byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[
		{"name":"Primary","buckets":[
			{"id":"p-weekly","window":"weekly","remaining_fraction":1,"reset_time":"1970-01-01T00:00:00Z"},
			{"id":"p-5h","window":"5h","remaining_fraction":1,"reset_time":"1970-01-01T00:00:00Z"}
		]}
	]}}}`)

	account, ok := ParseUsage(raw, now)
	if !ok || len(account.Windows) != 2 {
		t.Fatalf("usage = %+v, ok = %v", account, ok)
	}
	for _, w := range account.Windows {
		if w.UsedPercent != 0 || w.ResetsAt != nil {
			t.Fatalf("expected 0%% and nil ResetsAt, got %+v", w)
		}
	}
}

func TestParseUsageRejectsInvalidPayloadsAndBuckets(t *testing.T) {
	t.Parallel()
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	for name, raw := range map[string]string{
		"empty":         "",
		"not json":      "hello world",
		"error status":  `{"status":"ERROR","command":{"name":"usage","data":{"groups":[{"name":"G","buckets":[{"window":"5h","remaining_fraction":0.5}]}]}}}`,
		"other command": `{"status":"SUCCESS","command":{"name":"models","data":{"groups":[{"name":"G","buckets":[{"window":"5h","remaining_fraction":0.5}]}]}}}`,
		"out of range":  `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"G","buckets":[{"window":"5h","remaining_fraction":1.5},{"window":"weekly","remaining_fraction":-0.1}]}]}}}`,
		"disabled":      `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"G","buckets":[{"window":"5h","remaining_fraction":0.5,"disabled":true}]}]}}}`,
		"expired":       `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"G","buckets":[{"window":"5h","remaining_fraction":0.5,"reset_time":"2030-01-01T00:00:00Z"}]}]}}}`,
		"bad reset":     `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"G","buckets":[{"window":"5h","remaining_fraction":0.5,"reset_time":"tomorrow"}]}]}}}`,
		"empty groups":  `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[]}}}`,
	} {
		if account, ok := ParseUsage([]byte(raw), now); ok {
			t.Errorf("%s: unexpectedly parsed %+v", name, account)
		}
	}
}

func TestBuildUsageArgsAndEnv(t *testing.T) {
	t.Parallel()
	if got := buildUsageArgs(UsageCommand{}); got != nil {
		t.Fatalf("empty binary args = %v, want nil", got)
	}
	direct := buildUsageArgs(UsageCommand{Binary: "/usr/local/bin/personad", Args: []string{"launch", "custom-agy"}})
	wantDirect := []string{"/usr/local/bin/personad", "launch", "custom-agy", "usage", "--json"}
	if !slices.Equal(direct, wantDirect) {
		t.Fatalf("direct args = %v, want %v", direct, wantDirect)
	}
	shell := buildUsageArgs(UsageCommand{Binary: "/bin/bash", Invocation: `exec /usr/local/bin/agy "$@"`})
	wantShell := []string{"/bin/bash", "-ic", `exec /usr/local/bin/agy "$@"`, "persona", "usage", "--json"}
	if !slices.Equal(shell, wantShell) {
		t.Fatalf("shell args = %v, want %v", shell, wantShell)
	}
	env := usageEnv([]string{"PATH=/usr/bin", "AGY_ENABLE_HUB=1"}, "darwin", "/Users/tester")
	if !slices.Contains(env, "AGY_ENABLE_HUB=") {
		t.Fatalf("AGY_ENABLE_HUB was not cleared: %v", env)
	}
	var pathEntry string
	for _, entry := range env {
		if strings.HasPrefix(entry, "PATH=") {
			pathEntry = entry
		}
	}
	if !strings.Contains(pathEntry, ".local/bin") || !strings.Contains(pathEntry, "antigravity-cli") {
		t.Fatalf("darwin PATH missing CLI directories: %q", pathEntry)
	}
}
