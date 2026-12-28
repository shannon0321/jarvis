package agy

import (
	"github.com/shannon0321/jarvis/server/internal/conversationlog"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestAgyTranscriptTokenExtractionAndUsage(t *testing.T) {
	t.Parallel()
	// Realistic agy JSONL: exclusive input_tokens + cache_read_tokens, optional cache_write_tokens,
	// in-place step completion (step 1 RUNNING -> DONE), nested usage fallback, checkpoint compaction,
	// and a subsequent reply after compaction.
	const fixture = "" +
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-11-21T10:00:00Z","content":"Inspect files"}` + "\n" +
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"RUNNING","created_at":"2026-11-21T10:00:01Z","model":"gemini-4-neon-high","thinking":"Drafting","input_tokens":100,"output_tokens":50}` + "\n" +
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-21T10:00:01Z","model":"gemini-4-neon-high","thinking":"Reading file first","content":"I will read it.","input_tokens":32396,"cache_read_tokens":0,"output_tokens":862,"tool_calls":[{"name":"read_file","args":{"Path":"/tmp/a.go"}}]}` + "\n" +
		`{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-11-21T10:00:02Z","content":"package main"}` + "\n" +
		`{"step_index":3,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-21T10:00:03Z","model":"claude-opus-5-5-high","content":"All checked.","input_tokens":5727,"cache_read_tokens":32397,"cache_write_tokens":400,"cache_write_1h_tokens":100,"output_tokens":226}` + "\n" +
		`{"step_index":4,"source":"SYSTEM","type":"CHECKPOINT","status":"DONE","created_at":"2026-11-21T10:00:04Z","input_tokens":3201,"cache_read_tokens":509879,"output_tokens":4554}` + "\n" +
		`{"step_index":5,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-11-21T10:00:05Z","content":"Next question"}` + "\n" +
		`{"step_index":6,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-21T10:00:06Z","model":"gemini-4-neon-high","content":"Post-checkpoint answer.","usage":{"input_tokens":12000,"cache_read_input_tokens":3000,"cache_creation_input_tokens":500,"output_tokens":310,"model_context_window":1048576}}` + "\n"

	steps, _ := parseAgySteps([]byte(fixture), agyTestID)
	history := mapAgySteps(steps, time.Time{}, nil)
	projected := conversationlog.ProjectTurnTelemetry(history.items, true)
	if len(projected) != 2 || projected[0].Telemetry.ToolCalls != 1 || projected[0].Telemetry.TokenUsage != "reported" ||
		projected[0].Telemetry.WallSource != "transcript" || *projected[0].Telemetry.OutputTokens != 862+226+4554 {
		t.Fatalf("Antigravity canonical turn telemetry = %+v", projected)
	}

	// Step 1's RUNNING draft was replaced by DONE (output 862, not 50+862).
	// The checkpoint counts the summarizer request once.
	wantOutput := 862 + 226 + 4554 + 310
	wantContext := 12000 + 3000
	if u := history.usage; u.outputTokens != wantOutput || u.contextTokens != wantContext || u.compactions != 1 || u.turns != 2 {
		t.Fatalf("usage = %+v, want output %d and context %d", u, wantOutput, wantContext)
	}

	// Step 1 produced 3 items (thinking, text, tool_use): Usage must appear ONLY on the first item, Model on all 3.
	var step1Items []proto.Item
	var step3Item, step6Item proto.Item
	for _, it := range history.items {
		switch it.Seq {
		case 2:
			step1Items = append(step1Items, it)
		case 4:
			step3Item = it
		case 7:
			step6Item = it
		}
	}
	if len(step1Items) != 3 {
		t.Fatalf("step 1 items = %+v", step1Items)
	}
	wantStep1Usage := []proto.TokenUsage{{Model: "gemini-4-neon-high", Input: 32396, Output: 862}}
	if !reflect.DeepEqual(step1Items[0].Usage, wantStep1Usage) {
		t.Fatalf("step 1 first item usage = %+v, want %+v", step1Items[0].Usage, wantStep1Usage)
	}
	if step1Items[1].Usage != nil || step1Items[2].Usage != nil {
		t.Fatalf("step 1 secondary items must not duplicate usage: %+v, %+v", step1Items[1].Usage, step1Items[2].Usage)
	}
	for i, it := range step1Items {
		if it.Model != "gemini-4-neon-high" {
			t.Errorf("step 1 item %d model = %q, want gemini-4-neon-high", i, it.Model)
		}
	}

	wantStep3Usage := []proto.TokenUsage{{
		Model:        "claude-opus-5-5-high",
		Input:        5727,
		Output:       226,
		CacheRead:    32397,
		CacheWrite:   400,
		CacheWrite1h: 100,
	}}
	if !reflect.DeepEqual(step3Item.Usage, wantStep3Usage) || step3Item.Model != "claude-opus-5-5-high" {
		t.Fatalf("step 3 item = %+v, want usage %+v", step3Item, wantStep3Usage)
	}

	wantStep6Usage := []proto.TokenUsage{{
		Model:      "gemini-4-neon-high",
		Input:      12000,
		Output:     310,
		CacheRead:  3000,
		CacheWrite: 500,
	}}
	if !reflect.DeepEqual(step6Item.Usage, wantStep6Usage) {
		t.Fatalf("step 6 item usage = %+v, want %+v", step6Item.Usage, wantStep6Usage)
	}

	// FoldWork must aggregate a folded work run's usage into Fold.Usage without losing or duplicating tokens.
	const workOnly = "" +
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-11-21T10:00:00Z","content":"Inspect"}` + "\n" +
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-21T10:00:01Z","model":"gemini-4-neon-high","thinking":"Reading","input_tokens":32396,"output_tokens":862,"tool_calls":[{"name":"read_file","args":{"Path":"/tmp/a.go"}}]}` + "\n" +
		`{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-11-21T10:00:02Z","content":"package main"}` + "\n" +
		`{"step_index":3,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-21T10:00:03Z","model":"gemini-4-neon-high","content":"Done."}` + "\n"
	workSteps, _ := parseAgySteps([]byte(workOnly), agyTestID)
	folded := transcript.FoldWork(mapAgySteps(workSteps, time.Time{}, nil).items)
	var foldUsage []proto.TokenUsage
	for _, it := range folded {
		if it.Kind == proto.KindFold && it.Fold != nil {
			foldUsage = append(foldUsage, it.Fold.Usage...)
		}
	}
	wantFoldUsage := []proto.TokenUsage{{Model: "gemini-4-neon-high", Input: 32396, Output: 862,
		ReportedFields: &proto.TokenUsageFields{Input: true, Output: true}}}
	if !reflect.DeepEqual(foldUsage, wantFoldUsage) {
		t.Fatalf("folded work usage = %+v, want %+v", foldUsage, wantFoldUsage)
	}
}

func TestAgyTranscriptCheckpointResetsContextAndRewindExcludesAbandoned(t *testing.T) {
	t.Parallel()
	// Compaction at the tail leaves ContextTokens == 0 until the next reply.
	const compacted = "" +
		`{"step_index":0,"type":"USER_INPUT","created_at":"2026-11-21T10:00:00Z","content":"hi"}` + "\n" +
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-11-21T10:00:01Z","model":"claude-opus-5-5-high","content":"done","input_tokens":50000,"cache_read_tokens":450000,"output_tokens":300}` + "\n" +
		`{"step_index":2,"type":"CHECKPOINT","created_at":"2026-11-21T10:00:02Z","input_tokens":3000,"cache_read_tokens":500000,"output_tokens":4000}` + "\n"
	steps, _ := parseAgySteps([]byte(compacted), agyTestID)
	u := mapAgySteps(steps, time.Time{}, nil).usage
	if u.contextTokens != 0 || u.outputTokens != 4300 || u.compactions != 1 {
		t.Fatalf("after checkpoint: %+v", u)
	}

	// Rewind drops abandoned step 2 and replaces step 1.
	const rewound = "" +
		`{"step_index":0,"type":"USER_INPUT","created_at":"2026-11-21T10:00:00Z","content":"hi"}` + "\n" +
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-11-21T10:00:01Z","model":"gemini-4-neon-high","content":"old","input_tokens":40000,"output_tokens":900}` + "\n" +
		`{"step_index":2,"type":"PLANNER_RESPONSE","created_at":"2026-11-21T10:00:02Z","model":"gemini-4-neon-high","content":"abandoned","input_tokens":60000,"output_tokens":1200}` + "\n" +
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-11-21T10:01:01Z","model":"gemini-4-neon-high","content":"replacement","input_tokens":15000,"cache_read_tokens":2000,"output_tokens":120}` + "\n"
	steps, _ = parseAgySteps([]byte(rewound), agyTestID)
	u = mapAgySteps(steps, time.Time{}, nil).usage
	if u.contextTokens != 17000 || u.outputTokens != 120 {
		t.Fatalf("after rewind: context=%d output=%d, want 17000 / 120", u.contextTokens, u.outputTokens)
	}

	// Missing, zero, negative, and synthetic-model fields degrade honestly.
	const missing = "" +
		`{"step_index":0,"type":"USER_INPUT","created_at":"2026-11-21T10:00:00Z","content":"hi"}` + "\n" +
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-11-21T10:00:01Z","model":"<synthetic>","content":"plain"}` + "\n" +
		`{"step_index":2,"type":"PLANNER_RESPONSE","created_at":"2026-11-21T10:00:02Z","content":"neg","input_tokens":-10,"output_tokens":-5,"cache_read_tokens":-1}` + "\n"
	steps, _ = parseAgySteps([]byte(missing), agyTestID)
	h := mapAgySteps(steps, time.Time{}, nil)
	if h.usage.hasUsage || h.usage.contextTokens != 0 || h.usage.outputTokens != 0 || h.usage.model != "" {
		t.Fatalf("missing/negative usage should stay zero: %+v", h.usage)
	}
	for _, it := range h.items {
		if it.Usage != nil || it.Model != "" {
			t.Fatalf("unexpected usage or model on degraded item: %+v", it)
		}
	}
}

func TestAgyExportDoesNotAssignThePreviousModelsUsageToTheCurrentModel(t *testing.T) {
	t.Parallel()
	const fixture = `{"step_index":0,"type":"PLANNER_RESPONSE","status":"DONE","model":"fixture-model","input_tokens":132000,"model_context_window":512000}` + "\n" +
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","model":"fixture-next"}` + "\n"
	steps, _ := parseAgySteps([]byte(fixture), agyTestID)
	snapshot := mapAgySteps(steps, time.Time{}, nil).NativeContext()
	if snapshot.Model != "fixture-next" || snapshot.Used != 0 || snapshot.Window != 0 {
		t.Fatalf("switched model export = %+v", snapshot)
	}
}

func TestAgyContextWindowAndPolicyParsing(t *testing.T) {
	t.Parallel()
	// Transcript with explicit model_context_window uses it as native window.
	const withWindow = "" +
		`{"step_index":0,"type":"USER_INPUT","created_at":"2026-11-28T10:00:00Z","content":"hi"}` + "\n" +
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-28T10:00:01Z","model":"gemini-4-neon-xhigh","content":"ok","usage":{"input_tokens":50000,"cache_read_input_tokens":150000,"output_tokens":200,"model_context_window":1048576}}` + "\n"
	steps, _ := parseAgySteps([]byte(withWindow), agyTestID)
	h := mapAgySteps(steps, time.Time{}, nil)
	if h.ContextWindow() != 1_048_576 {
		t.Fatalf("ContextWindow() = %d, want 1048576", h.ContextWindow())
	}
	// A threshold only Persona's configuration names is not what the CLI confirmed: the meter keeps the
	// reported window and real usage, and the telemetry names no compaction threshold.
	var s proto.Session
	h.ApplyWithPolicy(&s, false, ContextUsagePolicy{AutoCompactAt: 1_000_000})
	if s.ContextWindow != 1_048_576 || s.Facets.Context.Window != 1_048_576 || s.Facets.Context.AutoCompactAt != 1_048_576 ||
		s.Facets.Context.Used != 200_000 || s.Facets.Context.Source != proto.ContextSourceReported {
		t.Fatalf("ApplyWithPolicy native = window:%d facets:%+v", s.ContextWindow, s.Facets.Context)
	}
	if r := s.Facets.ContextTelemetry; r == nil || r.CompactThresholdTokens != 0 || r.ContextWindow != 1_048_576 ||
		r.UsedTokens == nil || *r.UsedTokens != 200_000 || len(r.Segments) != 0 {
		t.Fatalf("unconfirmed threshold telemetry = %+v", r)
	}
	turnmodel.ApplyOverview(&s)
	if r := s.Facets.ContextTelemetry; r == nil || r.CompactThresholdTokens != 0 || r.ContextWindow != 1_048_576 {
		t.Fatalf("overview copied an unconfirmed threshold: %+v", r)
	}
	// Once the runtime reads the threshold back, it is the meter's and the telemetry's.
	s = proto.Session{}
	h.ApplyWithPolicy(&s, false, ContextUsagePolicy{AutoCompactAt: 1_000_000, AutoCompactConfirmed: true})
	if s.Facets.Context.AutoCompactAt != 1_000_000 || s.Facets.Context.Window != 1_048_576 {
		t.Fatalf("confirmed threshold meter = %+v", s.Facets.Context)
	}
	if r := s.Facets.ContextTelemetry; r == nil || r.CompactThresholdTokens != 1_000_000 || len(r.Segments) != 0 {
		t.Fatalf("confirmed threshold telemetry = %+v", r)
	}

	// Without recorded window, Gemini 4 defaults to 1M and GPT-OSS 120B defaults to 131072.
	if got := WindowForModel("gemini-4-carbon-high", 0); got != 1_000_000 {
		t.Fatalf("WindowForModel(gemini-4-carbon-high) = %d, want 1000000", got)
	}
	if got := WindowForModel("gpt-oss-120b-medium", 0); got != 131_072 {
		t.Fatalf("WindowForModel(gpt-oss-120b-medium) = %d, want 131072", got)
	}

	for _, tc := range []struct {
		raw  string
		max  int
		want int
	}{
		{"1000000", 1_048_576, 1_000_000},
		{"1M", 1_048_576, 1_000_000},
		{"900K", 1_048_576, 900_000},
		{"0.5M", 1_048_576, 500_000},
		{"80%", 1_000_000, 800_000},
		{"2M", 1_048_576, 0},
		{"101%", 1_000_000, 0},
		{"bad", 1_000_000, 0},
	} {
		if got := ParseAutoCompactOverride(tc.raw, tc.max); got != tc.want {
			t.Errorf("ParseAutoCompactOverride(%q, %d) = %d, want %d", tc.raw, tc.max, got, tc.want)
		}
	}
	if got := ParseContextWindowPreset("900K"); got != 900_000 {
		t.Errorf("ParseContextWindowPreset(900K) = %d, want 900000", got)
	}
	if got := ParseContextWindowPreset("80%"); got != 0 {
		t.Errorf("ParseContextWindowPreset(80%%) = %d, want 0", got)
	}
}

func TestPrefixMissingNativeCacheCountRemainsUnknown(t *testing.T) {
	t.Parallel()
	for _, cache := range []string{"", `,"cache_read_tokens":0`} {
		steps, _ := parseAgySteps([]byte(`{"step_index":0,"type":"PLANNER_RESPONSE","status":"DONE","input_tokens":12000,"output_tokens":50`+cache+"}\n"), agyTestID)
		h := mapAgySteps(steps, time.Time{}, nil)
		var s proto.Session
		h.Apply(&s, false)
		for _, counter := range []*int64{s.Facets.Context.CacheReadTokens, s.Facets.ContextTelemetry.CachedInputTokens} {
			if (counter == nil) != (cache == "") || counter != nil && *counter != 0 {
				t.Fatalf("cache count presence = %v, reported = %t", counter != nil, cache != "")
			}
		}
	}
}

func TestNativeRuntimeAgySummaryPropagatesTranscriptTurnError(t *testing.T) {
	t.Parallel()
	const failedTurn = "" +
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-14T10:00:00Z","content":"Run tests"}` + "\n" +
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-14T10:00:01Z","tool_calls":[{"name":"run_command","args":{"CommandLine":"go test"}}]}` + "\n" +
		`{"step_index":2,"source":"MODEL","type":"ERROR_MESSAGE","status":"DONE","created_at":"2026-12-14T10:00:02Z","content":"API Error: 503 Service Unavailable"}` + "\n"
	steps, _ := parseAgySteps([]byte(failedTurn), agyTestID)
	proj := reduced(mapAgySteps(steps, time.Time{}, nil))
	s := proto.Session{SessionID: "agy-1", Agent: "agy", Status: proto.StatusIdle}
	proj.Apply(&s, false)
	if !strings.Contains(s.TurnError, "503 Service Unavailable") {
		t.Fatalf("native runtime Apply(pane=false) TurnError = %q, want 503 Service Unavailable", s.TurnError)
	}
}

func TestAgyDiskExportDoesNotRegressLiveACPContextOrActivity(t *testing.T) {
	t.Parallel()
	const turn1 = "" +
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-25T10:00:00Z","content":"Check"}` + "\n" +
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-25T10:00:01Z","model":"gemini-4-neon-xhigh","content":"Turn 1 done.","input_tokens":10000,"cache_read_tokens":40000,"output_tokens":200}` + "\n"
	steps, _ := parseAgySteps([]byte(turn1), agyTestID)
	proj := mapAgySteps(steps, time.Time{}, nil)

	liveAt := time.Date(2026, 12, 25, 10, 0, 5, 0, time.UTC)
	s := proto.Session{
		SessionID:     "agy-1",
		Agent:         "agy",
		Status:        proto.StatusWorking,
		ContextTokens: 120_000,
		ContextWindow: 1_000_000,
		Activity:      "在跑测试",
		ActivityAt:    &liveAt,
		UpdatedAt:     liveAt,
	}
	proj.ApplyWithPolicy(&s, false, ContextUsagePolicy{Window: 1_000_000, WindowNative: true})
	if s.ContextTokens != 120_000 || s.Facets.Context.Used != 120_000 ||
		s.Facets.ContextTelemetry.UsedTokens == nil || *s.Facets.ContextTelemetry.UsedTokens != 120_000 {
		t.Fatalf("lagging disk export regressed live context: tokens=%d meter=%+v tel=%+v",
			s.ContextTokens, s.Facets.Context, s.Facets.ContextTelemetry)
	}
	if s.Facets.Context.InputTokens != nil || s.Facets.ContextTelemetry.InputTokens != nil {
		t.Fatalf("lagging disk export mixed stale request counters with live used tokens: %+v", s.Facets.ContextTelemetry)
	}
	if s.Activity != "在跑测试" || s.ActivityAt == nil || !s.ActivityAt.Equal(liveAt) {
		t.Fatalf("lagging disk export wiped live activity: %q / %v", s.Activity, s.ActivityAt)
	}

	// Once disk catches up past the live reading, disk context and detailed request counters apply.
	const turn2 = turn1 +
		`{"step_index":2,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-25T10:00:04Z","content":"Next"}` + "\n" +
		`{"step_index":3,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-25T10:00:06Z","model":"gemini-4-neon-xhigh","content":"Turn 2 done.","input_tokens":30000,"cache_read_tokens":120000,"output_tokens":300}` + "\n"
	steps2, _ := parseAgySteps([]byte(turn2), agyTestID)
	proj2 := mapAgySteps(steps2, time.Time{}, nil)
	proj2.ApplyWithPolicy(&s, false, ContextUsagePolicy{Window: 1_000_000, WindowNative: true})
	if s.ContextTokens != 150_000 || s.Facets.Context.Used != 150_000 ||
		s.Facets.ContextTelemetry.InputTokens == nil || *s.Facets.ContextTelemetry.InputTokens != 30_000 {
		t.Fatalf("caught-up disk export did not apply: tokens=%d tel=%+v", s.ContextTokens, s.Facets.ContextTelemetry)
	}
	if s.Activity != "" || s.ActivityAt != nil {
		t.Fatalf("caught-up disk export reply did not clear older activity: %q / %v", s.Activity, s.ActivityAt)
	}

	// After a disk CHECKPOINT, stale pre-compaction context drops to 0 while fresh post-compaction ACP usage is kept.
	const compacted = "" +
		`{"step_index":0,"type":"USER_INPUT","created_at":"2026-12-25T10:00:00Z","content":"hi"}` + "\n" +
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-25T10:00:01Z","model":"gemini-4-neon-xhigh","content":"done","input_tokens":50000,"cache_read_tokens":450000,"output_tokens":300}` + "\n" +
		`{"step_index":2,"type":"CHECKPOINT","created_at":"2026-12-25T10:00:02Z","input_tokens":3000,"cache_read_tokens":500000,"output_tokens":4000}` + "\n"
	compSteps, _ := parseAgySteps([]byte(compacted), agyTestID)
	compProj := mapAgySteps(compSteps, time.Time{}, nil)

	stalePre := proto.Session{
		SessionID:     "agy-2",
		Status:        proto.StatusIdle,
		ContextTokens: 500_000,
		UpdatedAt:     time.Date(2026, 12, 25, 10, 0, 1, 0, time.UTC),
	}
	compProj.ApplyWithPolicy(&stalePre, false, ContextUsagePolicy{Window: 1_000_000, WindowNative: true})
	if stalePre.ContextTokens != 0 {
		t.Fatalf("stale pre-compaction context was not cleared after checkpoint: %d", stalePre.ContextTokens)
	}

	freshPost := proto.Session{
		SessionID:     "agy-3",
		Status:        proto.StatusWorking,
		ContextTokens: 32_000,
		UpdatedAt:     time.Date(2026, 12, 25, 10, 0, 4, 0, time.UTC),
	}
	compProj.ApplyWithPolicy(&freshPost, false, ContextUsagePolicy{Window: 1_000_000, WindowNative: true})
	if freshPost.ContextTokens != 32_000 || freshPost.Facets.Context.Used != 32_000 {
		t.Fatalf("post-compaction live ACP context regressed to %d", freshPost.ContextTokens)
	}
}

func TestUsageParser(t *testing.T) {
	p := UsageParser{}
	const reply = `{"type":"PLANNER_RESPONSE","step_index":0,"created_at":"2026-01-02T03:04:05Z","model":"gemini-test","input_tokens":9,"cache_read_tokens":40,"output_tokens":4}`
	r, ok := p.Line([]byte(reply))
	if !ok || r.Agent != "agy" || r.Model != "gemini-test" || r.Key == "" || r.Time.Format(time.RFC3339) != "2026-01-02T03:04:05Z" ||
		r.Input != 9 || r.CacheRead != 40 || r.Output != 4 {
		t.Fatalf("usage = %+v, %t", r, ok)
	}
	partial, ok := p.Line([]byte(`{"type":"PLANNER_RESPONSE","step_index":1,"created_at":"2026-01-02T03:04:05Z","output_tokens":3}`))
	if !ok || partial.Key == r.Key || partial.Model != "" || partial.Output != 3 || partial.Input != 0 || partial.CacheRead != 0 {
		t.Fatalf("partial usage = %+v, %t", partial, ok)
	}
	for _, line := range []string{
		`{"type":"PLANNER_RESPONSE","step_index":0,"output_tokens":4}`,
		`{"type":"PLANNER_RESPONSE","created_at":"2026-01-02T03:04:05Z","output_tokens":4}`,
		`{"type":"PLANNER_RESPONSE","step_index":0,"created_at":"2026-01-02T03:04:05Z"}`,
		`{"type":"CHECKPOINT","step_index":0,"created_at":"2026-01-02T03:04:05Z","input_tokens":9}`,
		`{"type":"PLANNER_RESPONSE"`,
	} {
		if r, ok := p.Line([]byte(line)); ok {
			t.Errorf("counted %s: %+v", line, r)
		}
	}
}
