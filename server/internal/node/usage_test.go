package node

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/noderunner"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/tokenuse"
)

func claudeReply(ts time.Time, id, model string, in, write1h, read, out int) string {
	return fmt.Sprintf(`{"type":"assistant","timestamp":%q,"message":{"id":%q,"model":%q,"content":[],"usage":{"input_tokens":%d,`+
		`"cache_creation_input_tokens":%d,"cache_read_input_tokens":%d,"output_tokens":%d,"cache_creation":{"ephemeral_1h_input_tokens":%d}}}}`+"\n",
		ts.Format(time.RFC3339Nano), id, model, in, write1h, read, out, write1h)
}

// scanFile scans path the way a sweep does, with the stat usageFiles takes of it and its agent's adapter
// (testUsagePath).
func scanFile(t *testing.T, m *usageMeter, path string, cutoff time.Time) {
	t.Helper()
	m.scan(testUsagePath(t, path), cutoff)
}

// testUsagePath is path as usageFiles lists it: a rollout is Codex's, anything else a Claude Code transcript.
func testUsagePath(t *testing.T, path string) usagePath {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return usagePath{path, st, testUsageAdapter(path)}
}

func testUsageAdapter(path string) usageAdapter {
	if strings.HasPrefix(filepath.Base(path), "rollout-") {
		return codexUsage{tokenuse.Codex, (*Node).meteredCodexHomes}
	}
	return claudeUsage{}
}

func TestUsageMeterClaude(t *testing.T) {
	now := time.Date(2026, 10, 29, 12, 0, 30, 0, time.UTC)
	cutoff := now.Add(-usageWindow)
	p := filepath.Join(t.TempDir(), "s.jsonl")
	body := claudeReply(now.Add(-30*time.Hour), "old", "claude-opus-5-5", 1, 1, 1, 1) + // before the window
		claudeReply(now, "m1", "claude-opus-5-5", 2, 100, 1000, 50) +
		claudeReply(now, "m1", "claude-opus-5-5", 2, 100, 1000, 50) + // the same reply's next content block
		`{"type":"user","timestamp":"` + now.Format(time.RFC3339) + `","message":{"content":"usage"}}` + "\n" +
		claudeReply(now, "m2", "<synthetic>", 0, 0, 0, 0) +
		claudeReply(now.Add(time.Minute), "m3", "claude-sonnet-5-5", 5, 0, 10, 7) +
		`{"type":"assistant","timestamp":"` // unfinished line: left for the next scan
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	m := newUsageMeter()
	scanFile(t, m, p, cutoff)
	if len(m.buckets) != 2 {
		t.Fatalf("buckets = %d, want 2: %+v", len(m.buckets), m.buckets)
	}
	b := m.buckets[usageKey{now.Unix() / 60 * 60, "claude-opus-5-5", "", tokenuse.Claude}]
	if b == nil || b.Input != 2 || b.CacheWrite != 100 || b.CacheRead != 1000 || b.Output != 50 || b.Requests != 1 {
		t.Fatalf("opus bucket = %+v", b)
	}
	if want := int64(len(body) - len(`{"type":"assistant","timestamp":"`)); m.files[p].off != want {
		t.Fatalf("offset = %d, want %d (before the unfinished line)", m.files[p].off, want)
	}
	// The line is finished later: only it is read.
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(now.Add(time.Minute).Format(time.RFC3339Nano) + `","message":{"id":"m4","model":"claude-sonnet-5-5","usage":{"output_tokens":3}}}` + "\n")
	f.Close()
	m.dirty = map[usageKey]bool{}
	scanFile(t, m, p, cutoff)
	s := m.buckets[usageKey{now.Unix()/60*60 + 60, "claude-sonnet-5-5", "", tokenuse.Claude}]
	if s == nil || s.Output != 10 || s.Requests != 2 || len(m.dirty) != 1 {
		t.Fatalf("sonnet bucket = %+v, dirty %v", s, m.dirty)
	}
	// Reports: everything first, then only what changed, then nothing.
	params, ok := m.report(now)
	if !ok || !params["full"].(bool) {
		t.Fatalf("first report = %v", params)
	}
	if _, ok := m.report(now.Add(time.Second)); ok {
		t.Fatal("a report without changes")
	}
}

func TestUsageMeterCodex(t *testing.T) {
	now := time.Now().UTC()
	line := func(kind, payload string) string {
		return fmt.Sprintf(`{"timestamp":%q,"type":%q,"payload":%s}`+"\n", now.Format(time.RFC3339Nano), kind, payload)
	}
	count := func(total, in, cached, out int) string {
		return line("event_msg", fmt.Sprintf(`{"type":"token_count","info":{"total_token_usage":{"total_tokens":%d},`+
			`"last_token_usage":{"input_tokens":%d,"cached_input_tokens":%d,"output_tokens":%d}}}`, total, in, cached, out))
	}
	body := line("turn_context", `{"model":"gpt-6-codex"}`) + count(1000, 900, 800, 100) +
		count(1000, 900, 800, 100) + // repeated with a rate limit update
		line("event_msg", `{"type":"token_count","info":null}`) + count(1500, 450, 400, 50)
	p := filepath.Join(t.TempDir(), "rollout-2026-10-29T10-00-00-0199a213-81c0-7800-8aa1-bbab2a035a53.jsonl")
	os.WriteFile(p, []byte(body), 0o600)
	m := newUsageMeter()
	scanFile(t, m, p, now.Add(-time.Hour))
	b := m.buckets[usageKey{now.Unix() / 60 * 60, "gpt-6-codex", "", tokenuse.Codex}]
	if b == nil || b.Requests != 2 || b.Input != 150 || b.CacheRead != 1200 || b.Output != 150 {
		t.Fatalf("codex bucket = %+v", b)
	}
}

func TestUsageStartOffset(t *testing.T) {
	now := time.Now().UTC()
	cutoff := now.Add(-time.Hour)
	var sb strings.Builder
	pad := strings.Repeat("x", 4000)
	for i := 0; sb.Len() < 12<<20; i++ {
		fmt.Fprintf(&sb, `{"type":"user","timestamp":%q,"pad":%q}`+"\n", now.Add(-5*time.Hour).Format(time.RFC3339Nano), pad)
	}
	old := sb.Len()
	sb.WriteString(claudeReply(now, "m1", "claude-opus-5-5", 1, 0, 0, 9))
	p := filepath.Join(t.TempDir(), "big.jsonl")
	os.WriteFile(p, []byte(sb.String()), 0o600)
	off := testUsagePath(t, p).startOffset(cutoff)
	if off == 0 || off > int64(old) {
		t.Fatalf("start offset = %d, want inside the old part (%d bytes)", off, old)
	}
	m := newUsageMeter()
	scanFile(t, m, p, cutoff)
	if b := m.buckets[usageKey{now.Unix() / 60 * 60, "claude-opus-5-5", "", tokenuse.Claude}]; b == nil || b.Output != 9 {
		t.Fatalf("bucket = %+v", b)
	}
}

func TestEachLineSkipsHugeLines(t *testing.T) {
	huge := strings.Repeat("y", usageMaxLine+10)
	var got []string
	n := eachLine(strings.NewReader("a\n"+huge+"\nb\npartial"), func(l []byte) { got = append(got, string(l)) })
	if strings.Join(got, ",") != "a,b" || n != int64(len("a\n"+huge+"\nb\n")) {
		t.Fatalf("lines = %v, consumed %d", got, n)
	}
}

// A fork copies the replies it starts from into the new file (Claude Code's --fork-session, Codex's fork): they are
// counted once; the fork's own replies are counted, under the fork's launcher.
func TestUsageMeterCountsAForkOnce(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Minute).Add(30 * time.Second)
	dir := t.TempDir()
	orig := filepath.Join(dir, "proj", "s-orig.jsonl")
	fork := filepath.Join(dir, "proj", "s-fork.jsonl")
	sub := filepath.Join(dir, "proj", "s-orig", "subagents", "agent-a1.jsonl")
	for _, p := range []string{orig, sub} {
		os.MkdirAll(filepath.Dir(p), 0o700)
	}
	shared := claudeReply(now, "m1", "claude-opus-5-5", 10, 0, 100, 5) + claudeReply(now, "m2", "claude-opus-5-5", 10, 0, 100, 5)
	os.WriteFile(orig, []byte(shared), 0o600)
	os.WriteFile(fork, []byte(shared+claudeReply(now, "m3", "claude-opus-5-5", 10, 0, 100, 5)), 0o600)
	os.WriteFile(sub, []byte(claudeReply(now, "a1", "claude-haiku-5-5", 1, 0, 0, 1)), 0o600)
	m := newUsageMeter()
	m.launcherOf = func(_, s string) string { return map[string]string{"s-orig": "claude", "s-fork": "sonnetcc"}[s] }
	for _, p := range []string{orig, fork, sub} {
		scanFile(t, m, p, now.Add(-time.Hour))
	}
	minute := now.Unix() / 60 * 60
	if b := m.buckets[usageKey{minute, "claude-opus-5-5", "claude", tokenuse.Claude}]; b == nil || b.Requests != 2 || b.Output != 10 {
		t.Fatalf("the original's bucket = %+v", b)
	}
	if b := m.buckets[usageKey{minute, "claude-opus-5-5", "sonnetcc", tokenuse.Claude}]; b == nil || b.Requests != 1 || b.Output != 5 {
		t.Fatalf("the fork's bucket = %+v (its copies of m1, m2 are not counted again)", b)
	}
	if b := m.buckets[usageKey{minute, "claude-haiku-5-5", "claude", tokenuse.Claude}]; b == nil || b.Requests != 1 {
		t.Fatalf("the subagent's bucket = %+v (its session's launcher)", b)
	}
	// Rewritten from the start (the file shrank): read again, nothing counted twice.
	os.WriteFile(orig, []byte(claudeReply(now, "m1", "claude-opus-5-5", 10, 0, 100, 5)), 0o600)
	scanFile(t, m, orig, now.Add(-time.Hour))
	if b := m.buckets[usageKey{minute, "claude-opus-5-5", "claude", tokenuse.Claude}]; b.Requests != 2 {
		t.Fatalf("after the rewrite = %+v", b)
	}
	// The counted replies leave with the window.
	m.prune(now.Add(time.Hour))
	if len(m.counted) != 0 {
		t.Fatalf("counted after the window = %v", m.counted)
	}
	params, _ := m.report(now)
	if params["launchers"] != true {
		t.Fatalf("report = %v: it says its buckets name their launcher", params)
	}
}

// A workflow run's agents write <session>/subagents/workflows/<run>/agent-*.jsonl (#9255): the sweep lists them in
// every config directory, their replies count under their session's launcher, and a reply that is also in another
// transcript is counted once.
func TestUsageMeterCountsWorkflowAgents(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	n, home := testNode(t)
	now := time.Now().UTC().Truncate(time.Minute).Add(30 * time.Second)
	session := filepath.Join(home, ".claude", "projects", "-work-app", "s1")
	files := map[string]string{
		session + ".jsonl": claudeReply(now, "m1", "claude-opus-5-5", 2, 100, 1000, 50),
		filepath.Join(session, "subagents", "workflows", "wf_1", "agent-a.jsonl"): claudeReply(now, "m1", "claude-opus-5-5", 2, 100, 1000, 50) +
			claudeReply(now, "w1", "claude-opus-5-5", 3, 10, 2000, 70),
		filepath.Join(session, "subagents", "workflows", "wf_1", "agent-b.jsonl"): claudeReply(now, "w2", "claude-sonnet-5-5", 4, 20, 3000, 90),
		filepath.Join(session, "subagents", "workflows", "wf_1", "journal.jsonl"): claudeReply(now, "j1", "claude-opus-5-5", 9, 9, 9, 9),
	}
	for p, body := range files {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m := newUsageMeter()
	sessions := map[string]bool{}
	m.launcherOf = func(_, s string) string { sessions[s] = true; return "claude" }
	cutoff := now.Add(-usageWindow)
	listed := 0
	for _, f := range n.usageFiles(cutoff) {
		listed++
		m.scan(f, cutoff)
	}
	if listed != 3 {
		t.Fatalf("listed %d transcripts, want the session's and its two workflow agents' (not the run's journal)", listed)
	}
	minute := now.Unix() / 60 * 60
	if b := m.buckets[usageKey{minute, "claude-opus-5-5", "claude", tokenuse.Claude}]; b == nil || b.Requests != 2 || b.Output != 120 || b.CacheRead != 3000 {
		t.Fatalf("opus = %+v, want m1 once and w1", b)
	}
	if b := m.buckets[usageKey{minute, "claude-sonnet-5-5", "claude", tokenuse.Claude}]; b == nil || b.Requests != 1 || b.Output != 90 {
		t.Fatalf("sonnet = %+v, want w2", b)
	}
	if len(sessions) != 1 || !sessions["s1"] {
		t.Fatalf("launchers asked for %v, want the workflow's session s1", sessions)
	}
}

func TestUsageMeterCountsACodexForkOnce(t *testing.T) {
	now := time.Now().UTC()
	line := func(kind, payload string) string {
		return fmt.Sprintf(`{"timestamp":%q,"type":%q,"payload":%s}`+"\n", now.Format(time.RFC3339Nano), kind, payload)
	}
	count := func(total, in, cached, out int) string {
		return line("event_msg", fmt.Sprintf(`{"type":"token_count","info":{"total_token_usage":{"total_tokens":%d},`+
			`"last_token_usage":{"input_tokens":%d,"cached_input_tokens":%d,"output_tokens":%d}}}`, total, in, cached, out))
	}
	dir := t.TempDir()
	a := filepath.Join(dir, "rollout-2026-10-29T10-00-00-0199a213-81c0-7800-8aa1-bbab2a035a53.jsonl")
	b := filepath.Join(dir, "rollout-2026-10-29T11-00-00-0199a213-81c0-7800-8aa1-ccccccccccccc.jsonl")
	history := line("turn_context", `{"model":"gpt-6-codex"}`) + count(1000, 900, 800, 100)
	os.WriteFile(a, []byte(history), 0o600)
	os.WriteFile(b, []byte(history+count(1600, 500, 400, 100)), 0o600)
	m := newUsageMeter()
	sessions := map[string]bool{}
	m.launcherOf = func(_, s string) string { sessions[s] = true; return "codex" }
	scanFile(t, m, a, now.Add(-time.Hour))
	scanFile(t, m, b, now.Add(-time.Hour))
	got := m.buckets[usageKey{now.Unix() / 60 * 60, "gpt-6-codex", "codex", tokenuse.Codex}]
	if got == nil || got.Requests != 2 || got.Output != 200 {
		t.Fatalf("bucket = %+v, want the shared request once and the fork's own", got)
	}
	if !sessions["0199a213-81c0-7800-8aa1-bbab2a035a53"] {
		t.Fatalf("sessions asked = %v, want the rollout's thread id", sessions)
	}
}

func TestUsageSession(t *testing.T) {
	for path, want := range map[string]string{
		"/h/.claude/projects/-p/0f1e.jsonl":                                                                    "0f1e",
		"/h/.claude/projects/-p/0f1e/subagents/agent-a1.jsonl":                                                 "0f1e",
		"/h/.claude/projects/-p/0f1e/subagents/workflows/wf_9c/agent-a2.jsonl":                                 "0f1e",
		"/h/.codex/sessions/2026/10/29/rollout-2026-10-29T10-00-00-0199a213-81c0-7800-8aa1-bbab2a035a53.jsonl": "0199a213-81c0-7800-8aa1-bbab2a035a53",
	} {
		if got := testUsageAdapter(path).session(path); got != want {
			t.Errorf("session(%s) = %q, want %q", path, got, want)
		}
	}
}

// A request's later lines that say more (Claude Code up to 2.1.306 wrote the output so far on each content block) add
// what grew to the request's bucket, not another reply; a copy of the request in another file adds nothing, its later
// lines included; Claude Code's own error replies count none.
func TestUsageMeterCountsARequestAtItsMost(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Minute).Add(30 * time.Second)
	dir := t.TempDir()
	grow := claudeReply(now, "m1", "claude-opus-5-5", 2, 0, 100, 5) + claudeReply(now.Add(31*time.Second), "m1", "claude-opus-5-5", 2, 0, 100, 9)
	orig, fork := filepath.Join(dir, "s1.jsonl"), filepath.Join(dir, "s2.jsonl")
	apiError := strings.Replace(claudeReply(now, "m2", "claude-opus-5-5", 7, 0, 0, 7), `"type":"assistant"`, `"type":"assistant","isApiErrorMessage":true`, 1)
	os.WriteFile(orig, []byte(grow+apiError), 0o600)
	os.WriteFile(fork, []byte(grow), 0o600)
	m := newUsageMeter()
	scanFile(t, m, orig, now.Add(-time.Hour))
	scanFile(t, m, fork, now.Add(-time.Hour))
	if len(m.buckets) != 1 {
		t.Fatalf("buckets %+v, want the request's minute only", m.buckets)
	}
	if b := m.buckets[usageKey{now.Unix() / 60 * 60, "claude-opus-5-5", "", tokenuse.Claude}]; b == nil || b.Requests != 1 || b.Output != 9 || b.Input != 2 || b.CacheRead != 100 {
		t.Fatalf("bucket = %+v, want one request at its most", b)
	}
}

func TestUsageMeterAcrossGenerationsAndReconnect(t *testing.T) {
	now := time.Date(2026, 1, 2, 0, 0, 1, 0, time.UTC)
	cutoff := now.Add(-usageWindow)
	root := t.TempDir()
	path := filepath.Join(root, "s.jsonl")
	archived := filepath.Join(root, "archived.jsonl.zst")
	first := claudeReply(now.Add(-time.Minute), "a", "example", 3, 0, 0, 5)
	second := claudeReply(now, "b", "example", 3, 0, 0, 7)
	meter := newUsageMeter()
	write := func(path string, body []byte) {
		t.Helper()
		if err := os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(path, []byte(first))
	scanFile(t, meter, path, cutoff)
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1))
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	write(archived, enc.EncodeAll([]byte(first+second), nil))
	write(path+".next", []byte(second))
	if err := os.Rename(path+".next", path); err != nil {
		t.Fatal(err)
	}
	scanFile(t, meter, path, cutoff)
	if len(meter.counted) != 2 {
		t.Fatal("lost replacement")
	}
	write(path, nil)
	for _, m := range []*usageMeter{meter, newUsageMeter()} {
		for range 2 {
			scanFile(t, m, path, cutoff)
			scanFile(t, m, archived, cutoff)
		}
		var total int64
		for _, b := range m.buckets {
			total += int64(b.Input + b.Output)
		}
		if total != 18 || len(m.buckets) != 2 {
			t.Fatalf("across midnight, total %d", total)
		}
	}
}

func TestAgyUsageMeterReconcilesNativeExportsAndAttribution(t *testing.T) {
	n, _ := testNode(t)
	n.dir = t.TempDir()
	at := time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC)
	start, end := at.Truncate(time.Hour), at.Truncate(time.Hour).Add(time.Hour)
	const first = "11111111-2222-4333-8444-000000000001"
	const second = "11111111-2222-4333-8444-000000000002"
	const reply = `{"step_index":5,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-01-02T03:04:00Z","model":"gemini-test","input_tokens":25,"cache_read_tokens":300,"output_tokens":12}` + "\n"
	write := func(id, content string, stamp time.Time) {
		t.Helper()
		path := filepath.Join(noderunner.AgyHistory(n.dir), "brain", id, ".system_generated", "logs", "transcript.jsonl")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	write(first, reply+reply, at)
	write(second, strings.Replace(reply, "DONE", "RUNNING", 1), at)
	if files := n.usageFiles(start); len(files) != 0 {
		t.Fatalf("legacy manager received native agy files: %+v", files)
	}
	n.usageFileWindows.Store(true)
	files := n.usageFiles(start)
	if len(files) != 2 || !files[0].firstTime([]byte(reply)).Equal(at) {
		t.Fatalf("native usage files = %+v", files)
	}

	var meter agyUsageMeter
	check := func(launcher string, requests int, output int64) proto.UsageBucket {
		t.Helper()
		buckets, changed := meter.window(t.Context(), n.usageFiles(start), start, n.usageLauncher())
		if !changed || len(buckets) != 1 || buckets[0].Agent != tokenuse.Agy || buckets[0].Launcher != launcher ||
			buckets[0].Requests != requests || buckets[0].Output != output || buckets[0].Input != int64(requests)*25 ||
			buckets[0].CacheRead != int64(requests)*300 {
			t.Fatalf("agy window = %+v, changed %t", buckets, changed)
		}
		return buckets[0]
	}
	check("", 1, 12)

	// A native UUID differs from its Persona session. The inventory can arrive unchanged after the transcript.
	const saved = `{
		"agy-first": {"session_id":"agy-first","agy_conversation":"11111111-2222-4333-8444-000000000001","launcher":"agy-managed","started_by_persona":true},
		"agy-second": {"session_id":"agy-second","agy_conversation":"11111111-2222-4333-8444-000000000002","launcher":"agy-managed","started_by_persona":true}
	}`
	if err := os.WriteFile(noderunner.AgyStatePath(n.dir), []byte(saved), 0o600); err != nil {
		t.Fatal(err)
	}
	check("agy-managed", 1, 12)

	// The file grows while an earlier step changes to DONE. The matching step in
	// the other native conversation is an independent request.
	write(second, reply+`{"type":"GENERIC"}`+"\n", at.Add(time.Second))
	check("agy-managed", 2, 24)

	// A later version of a step replaces its earlier counters.
	write(first, reply+strings.Replace(reply, `"output_tokens":12`, `"output_tokens":16`, 1), at.Add(2*time.Second))
	want := check("agy-managed", 2, 28)
	if buckets, changed := meter.window(t.Context(), n.usageFiles(start), start, n.usageLauncher()); changed {
		t.Fatalf("unchanged snapshot emitted again: %+v", buckets)
	}

	lim := &readLimiter{rate: 1 << 30, start: time.Now()}
	backfill, err := n.backfillScan(t.Context(), n.backfillFiles(t.Context(), start, lim), start, end, lim)
	want.Minute = start.Unix()
	if err != nil || len(backfill) != 1 || backfill[0] != want {
		t.Fatalf("backfill = %+v, %v, want %+v", backfill, err, want)
	}
}

// The hub overwrites the minute it stored with what an Antigravity window says of it. While the window's start moves
// through its oldest minute, a scan each usageEvery, that minute is sent whole or not at all: by a meter that runs, and
// by the one a reconnect starts inside the minute. Then it leaves the window at once.
func TestAgyUsageWindowKeepsItsOldestMinuteWhole(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	synctest.Test(t, func(t *testing.T) {
		n, _ := testNode(t)
		n.dir = t.TempDir()
		n.usageFileWindows.Store(true)
		var out bytes.Buffer
		n.peer = rpc.New("test", &out)

		oldest := time.Now().Add(-usageWindow) // the bubble's clock starts on a whole minute
		write := func(id string, replies ...time.Duration) {
			t.Helper()
			var body strings.Builder
			var last time.Time
			for i, after := range replies {
				last = oldest.Add(after)
				fmt.Fprintf(&body, `{"step_index":%d,"type":"PLANNER_RESPONSE","status":"DONE","created_at":%q,"model":"gemini-test","input_tokens":25,"output_tokens":12}`+"\n",
					i, last.Format(time.RFC3339))
			}
			path := filepath.Join(noderunner.AgyHistory(n.dir), "brain", id, ".system_generated", "logs", "transcript.jsonl")
			if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(body.String()), 0o600),
				os.Chtimes(path, last, last)); err != nil {
				t.Fatal(err)
			}
		}
		write("ended", 5*time.Second, 15*time.Second) // last written in the oldest minute
		write("running", 25*time.Second, 45*time.Second, 65*time.Second)

		connect := func(scans int) {
			ctx, cancel := context.WithCancel(t.Context())
			ready, done := make(chan struct{}), make(chan struct{})
			close(ready)
			go func() { defer close(done); n.meterUsage(ctx, ready) }()
			synctest.Wait()
			for range scans - 1 {
				time.Sleep(usageEvery) // sleep-ok: advances only the synctest virtual clock
				synctest.Wait()
			}
			cancel()
			<-done
		}
		connect(3) // the window starts 0, 10 and 20 s into the minute
		connect(6) // a reconnect: 20 to 50 s, then 0 and 10 s into the next

		var got [][]proto.UsageBucket
		for dec := json.NewDecoder(&out); dec.More(); {
			var event struct{ Params proto.UsageReport }
			if err := dec.Decode(&event); err != nil {
				t.Fatal(err)
			}
			if p := event.Params; slices.Contains(p.FileAgents, tokenuse.Agy) {
				slices.SortFunc(p.Buckets, func(a, b proto.UsageBucket) int { return cmp.Compare(a.Minute, b.Minute) })
				got = append(got, p.Buckets)
			}
		}
		whole := proto.UsageBucket{Minute: oldest.Unix(), Model: "gemini-test", Agent: tokenuse.Agy, Input: 100, Output: 48, Requests: 4}
		next := proto.UsageBucket{Minute: oldest.Unix() + 60, Model: "gemini-test", Agent: tokenuse.Agy, Input: 25, Output: 12, Requests: 1}
		if want := [][]proto.UsageBucket{{whole, next}, {whole, next}, {next}}; !slices.EqualFunc(got, want, slices.Equal[[]proto.UsageBucket]) {
			t.Fatalf("agy windows = %+v, want %+v", got, want)
		}
	})
}

func TestCodexUsageMapsNativeThreadsToLaunchers(t *testing.T) {
	n, _ := testNode(t)
	n.dir = t.TempDir()
	path := noderunner.CodexStatePath(n.dir, tokenuse.Codex)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	const companion = `[
		{"session_id":"codex-retired","thread":"native-gateway","launcher":"codex-old","archived":true,"updated_at":"2026-01-01T00:00:00Z"},
		{"session_id":"codex-personal","thread":"native-personal","launcher":"codex"},
		{"session_id":"codex-work","thread":"native-gateway","launcher":"codex-gateway"},
		{"session_id":"","thread":"native-unmanaged"}
	]`
	if err := os.WriteFile(path, []byte(companion), 0o600); err != nil {
		t.Fatal(err)
	}

	n.state.Put("native-terminal", sessions.Record{Launcher: "terminal-codex"})
	m := newUsageMeter()
	m.launcherOf = n.usageLauncher()

	at := time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC)
	for _, tc := range []struct{ thread, launcher string }{
		{"native-personal", "codex"}, {"native-gateway", "codex-gateway"}, {"native-unmanaged", ""}, {"native-terminal", "terminal-codex"},
	} {
		m.add(&usageFile{session: tc.thread}, tokenuse.Record{Agent: tokenuse.Codex, Time: at, Model: "gpt-test",
			Tokens: tokenuse.Tokens{Input: 2}}, at)
		b := m.buckets[usageKey{at.Unix(), "gpt-test", tc.launcher, tokenuse.Codex}]
		if b == nil || b.Requests != 1 || b.Input != 2 {
			t.Fatalf("%s usage = %+v", tc.launcher, b)
		}
	}
}

func TestEveryRegisteredEngineHasAUsageAdapter(t *testing.T) {
	t.Parallel()
	n, _ := testNode(t)
	n.usageFileWindows.Store(true)
	agents := n.usageAgents()
	for _, engine := range harnesspolicy.EngineIDs() {
		if !slices.Contains(agents, engine) {
			t.Errorf("registered engine %q has no usage adapter in usageAdapters() (%v)", engine, agents)
		}
	}
}
