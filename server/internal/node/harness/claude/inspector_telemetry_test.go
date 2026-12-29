package claude

import (
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

type stepClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *stepClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *stepClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func waitRow(t *testing.T, f fixture, match func(proto.Session) bool) proto.Session {
	t.Helper()
	var matched proto.Session
	f.next(t, "runtime.sessions", func(raw json.RawMessage) bool {
		var payload struct{ Sessions []proto.Session }
		if json.Unmarshal(raw, &payload) != nil {
			return false
		}
		for _, row := range payload.Sessions {
			if row.SessionID == sid && match(row) {
				matched = row
				return true
			}
		}
		return false
	})
	return matched
}

func TestClaudeLiveActivityParallelToolsAndSubagentLastToolSummary(t *testing.T) {
	t.Parallel()
	clk := &stepClock{now: time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)}
	f := connect(t, func(cfg *Config) { cfg.Clock = clk })
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "Run checks", nil)
	_ = take(t, f.ctx, p.received)

	// Streaming tool_use sets Activity immediately and refines it when input JSON completes without resetting ActivityAt.
	clk.Advance(5 * time.Second)
	t1 := clk.Now()
	p.emit(t,
		`{"type":"stream_event","event":{"type":"message_start","message":{"id":"m1","model":"sonnet"}}}`,
		`{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"call-test","name":"Bash","input":{}}}}`)
	row := waitRow(t, f, func(s proto.Session) bool { return s.Activity == "在跑命令" })
	if row.ActivityAt == nil || !row.ActivityAt.Equal(t1) {
		t.Fatalf("initial stream activity_at = %v, want %v", row.ActivityAt, t1)
	}

	clk.Advance(3 * time.Second)
	p.emit(t,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"command\":\"go test ./...\"}"}}}`,
		`{"type":"stream_event","event":{"type":"content_block_stop","index":0}}`)
	row = waitRow(t, f, func(s proto.Session) bool { return s.Activity == "在跑测试" })
	if row.ActivityAt == nil || !row.ActivityAt.Equal(t1) {
		t.Fatalf("refined activity_at = %v, want original %v", row.ActivityAt, t1)
	}

	// Parallel second tool updates Activity; when it ends first, Activity reverts to the still-running first tool.
	clk.Advance(4 * time.Second)
	t2 := clk.Now()
	p.emit(t,
		`{"type":"assistant","message":{"id":"m1","model":"sonnet","content":[`+
			`{"type":"tool_use","id":"call-test","name":"Bash","input":{"command":"go test ./..."}},`+
			`{"type":"tool_use","id":"call-read","name":"Read","input":{"file_path":"/work/decoder.go"}}]}}`)
	row = waitRow(t, f, func(s proto.Session) bool { return s.Activity == "在读 decoder.go" })
	if row.ActivityAt == nil || !row.ActivityAt.Equal(t2) {
		t.Fatalf("parallel tool activity_at = %v, want %v", row.ActivityAt, t2)
	}

	p.emit(t, `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"call-read","content":"ok"}]}}`)
	row = waitRow(t, f, func(s proto.Session) bool { return s.Activity == "在跑测试" })
	if row.ActivityAt == nil || !row.ActivityAt.Equal(t1) {
		t.Fatalf("reverted activity_at = %v, want %v", row.ActivityAt, t1)
	}

	// Subagent tool calls populate LastTool.Summary without clobbering the parent's Activity.
	p.emit(t,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"call-test","content":"ok"}]}}`,
		`{"type":"assistant","message":{"id":"m2","model":"sonnet","content":[{"type":"tool_use","id":"agent-call","name":"Agent","input":{"description":"Inspect code","subagent_type":"Explore"}}]}}`,
		`{"type":"assistant","parent_tool_use_id":"agent-call","message":{"content":[{"type":"tool_use","id":"sub-1","name":"Read","input":{"file_path":"/work/row.go"}}]}}`,
		`{"type":"assistant","parent_tool_use_id":"agent-call","message":{"content":[{"type":"tool_use","id":"sub-2","name":"Bash","input":{"command":"go test ./internal/node"}}]}}`)
	row = waitRow(t, f, func(s proto.Session) bool {
		return len(s.Subagents) == 1 && s.Subagents[0].Steps == 2 && s.Subagents[0].LastTool != nil && s.Subagents[0].LastTool.Summary == "在跑测试"
	})
	sub := row.Subagents[0]
	if sub.LastTool.ID != "sub-2" || sub.LastTool.Name != "Bash" || sub.LastTool.Summary != "在跑测试" {
		t.Fatalf("subagent last tool = %+v", sub.LastTool)
	}
	if row.Activity != "在派子任务 Inspect code" {
		t.Fatalf("parent activity = %q, want %q", row.Activity, "在派子任务 Inspect code")
	}

	// Assistant reply text clears Activity; finishing the turn keeps Activity empty.
	p.emit(t, `{"type":"assistant","message":{"id":"m3","model":"sonnet","content":[{"type":"text","text":"All checked."}]}}`)
	row = waitRow(t, f, func(s proto.Session) bool {
		return s.Status == proto.StatusWorking && s.Activity == "" && s.ActivityAt == nil
	})
	if row.Activity != "" || row.ActivityAt != nil {
		t.Fatalf("activity after reply text = %q / %v", row.Activity, row.ActivityAt)
	}
	p.emit(t,
		`{"type":"assistant","message":{"id":"m4","model":"sonnet","content":[{"type":"tool_use","id":"call-end","name":"Grep","input":{"pattern":"ContextTelemetry"}}]}}`,
		`{"type":"result","subtype":"success","result":"All checked."}`)
	row = waitRow(t, f, func(s proto.Session) bool { return s.Status == proto.StatusIdle })
	if row.Activity != "" || row.ActivityAt != nil {
		t.Fatalf("activity after turn end = %q / %v", row.Activity, row.ActivityAt)
	}
}

func TestClaudeSetContextPreservesSegmentsAndCompactThresholdAcrossTurns(t *testing.T) {
	t.Parallel()
	f := connect(t, func(cfg *Config) {
		cfg.Launchers = func(string, string) []LauncherSpec {
			return []LauncherSpec{{Name: "wrapped", Binary: "launcher", CatalogOnly: true,
				Catalog: []proto.ProviderModel{{ID: "sonnet", ContextWindow: 900000, Efforts: []string{"high"}}}}}
		}
	})
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "Turn one", nil)
	_ = take(t, f.ctx, p.received)

	p.emit(t,
		`{"type":"system","subtype":"init","model":"sonnet","claude_code_version":"2.1.330"}`,
		`{"type":"stream_event","event":{"type":"message_start","message":{"id":"m1","model":"sonnet","usage":{"input_tokens":1000,"cache_read_input_tokens":4000,"cache_creation_input_tokens":500,"output_tokens":10}}}}`,
		`{"type":"assistant","message":{"id":"m1","model":"sonnet","usage":{"input_tokens":1000,"cache_read_input_tokens":4000,"cache_creation_input_tokens":500,"output_tokens":80},"content":[{"type":"text","text":"Done 1"}]}}`,
		`{"type":"result","subtype":"success","modelUsage":{"sonnet":{"outputTokens":80,"contextWindow":200000}}}`)

	// Answer the request for the context summary.
	var ctl struct {
		ID      string `json:"request_id"`
		Request struct{ Subtype string }
	}
	raw := take(t, f.ctx, p.asks)
	if err := json.Unmarshal(raw, &ctl); err != nil || ctl.Request.Subtype != "get_context_usage" {
		t.Fatalf("expected get_context_usage control request, got %s (%v)", raw, err)
	}
	p.emit(t, fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"maxTokens":200000,"autoCompactThreshold":167000,"isAutoCompactEnabled":true,"categories":[{"id":"system_prompt","kind":"used","tokens":3000},{"id":"messages","kind":"used","tokens":2500},{"id":"free_space","kind":"free","tokens":161500}],"memoryFiles":[{"path":"/r/AGENTS.md","type":"Project"},{"path":"/m/MEMORY.md","type":"AutoMem"}]}}}`, ctl.ID))

	idleRow := waitRow(t, f, func(s proto.Session) bool {
		return s.Status == proto.StatusIdle && s.Facets != nil && s.Facets.ContextTelemetry != nil &&
			s.Facets.ContextTelemetry.CompactThresholdTokens == 167000 && len(s.Facets.ContextTelemetry.Segments) == 3
	})
	if idleRow.Facets.ContextTelemetry.CacheWriteTokens == nil || *idleRow.Facets.ContextTelemetry.CacheWriteTokens != 500 {
		t.Fatalf("turn 1 overview lost cache write tokens: %+v", idleRow.Facets.ContextTelemetry)
	}
	if reading := contextpolicy.Project(idleRow); reading.UsableWindowTokens != 200000 || reading.LimitTokens != 167000 ||
		reading.State != contextpolicy.Effective {
		t.Fatalf("launcher's 900K declaration replaced the native summary: %+v", reading)
	}

	// Turn 2 starts: message_start & assistant setContext must preserve Segments and CompactThresholdTokens while refreshing live usage.
	f.call(t, "session.send", map[string]any{"session_id": sid, "text": "Turn two", "client_msg_id": "second"}, nil)
	_ = take(t, f.ctx, p.received)
	p.emit(t,
		`{"type":"stream_event","event":{"type":"message_start","message":{"id":"m2","model":"sonnet","usage":{"input_tokens":2000,"cache_read_input_tokens":8000,"cache_creation_input_tokens":300,"output_tokens":5}}}}`,
		`{"type":"assistant","message":{"id":"m2","model":"sonnet","usage":{"input_tokens":2000,"cache_read_input_tokens":8000,"cache_creation_input_tokens":300,"output_tokens":40},"content":[{"type":"tool_use","id":"call-2","name":"Bash","input":{"command":"go test"}}]}}`)

	workingRow := waitRow(t, f, func(s proto.Session) bool {
		return s.Status == proto.StatusWorking && s.ContextTokens == 10300 && s.Activity == "在跑测试"
	})
	if workingRow.Facets == nil || workingRow.Facets.ContextTelemetry == nil {
		t.Fatalf("missing context telemetry during turn 2: %+v", workingRow.Facets)
	}
	tel := workingRow.Facets.ContextTelemetry
	if tel.CompactThresholdTokens != 167000 || len(tel.Segments) != 3 {
		t.Fatalf("turn 2 cleared prior threshold or segments: %+v", tel)
	}
	if tel.CacheWriteTokens == nil || *tel.CacheWriteTokens != 300 {
		t.Fatalf("turn 2 cache write = %v, want 300", tel.CacheWriteTokens)
	}
	turnmodel.ApplyOverview(&workingRow)
	afterOverview := workingRow.Facets.ContextTelemetry
	if afterOverview.UsedTokens == nil || *afterOverview.UsedTokens != 10300 ||
		afterOverview.CompactThresholdTokens != 167000 || len(afterOverview.Segments) != 3 ||
		afterOverview.ContextWindow != 200000 {
		t.Fatalf("after ApplyOverview during turn 2 = %+v", afterOverview)
	}

	// Compaction boundary clears stale pre-compaction segments while keeping CompactThresholdTokens.
	p.emit(t, `{"type":"system","subtype":"compact_boundary","compact_metadata":{"trigger":"auto","pre_tokens":168000,"post_tokens":24000}}`)
	compactedRow := waitRow(t, f, func(s proto.Session) bool { return s.ContextTokens == 24000 })
	if loaded := []string{"/r/AGENTS.md"}; !slices.Equal(workingRow.Facets.InstructionFiles, loaded) || !slices.Equal(compactedRow.Facets.InstructionFiles, loaded) {
		t.Fatalf("instruction files = %q, then %q, want what Claude Code reported", workingRow.Facets.InstructionFiles, compactedRow.Facets.InstructionFiles)
	}
	if compactedRow.Facets == nil || compactedRow.Facets.ContextTelemetry == nil ||
		compactedRow.Facets.ContextTelemetry.CompactThresholdTokens != 167000 ||
		len(compactedRow.Facets.ContextTelemetry.Segments) != 0 {
		t.Fatalf("after compact_boundary telemetry = %+v", compactedRow.Facets)
	}

	// Switching to a different context window drops the previous window's CompactThresholdTokens.
	p.emit(t, `{"type":"result","subtype":"success","modelUsage":{"sonnet":{"outputTokens":40,"contextWindow":1000000}}}`,
		fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"maxTokens":1000000,"memoryFiles":[{"path":"/r/AGENTS.md","type":"Project"}]}}}`, ctl.ID))
	switchedRow := waitRow(t, f, func(s proto.Session) bool { return s.Status == proto.StatusIdle && s.ContextWindow == 1000000 })
	if switchedRow.Facets != nil && switchedRow.Facets.ContextTelemetry != nil && switchedRow.Facets.ContextTelemetry.CompactThresholdTokens != 0 {
		t.Fatalf("window switch kept stale threshold: %+v", switchedRow.Facets.ContextTelemetry)
	}
	if !slices.Contains([]int32{1000000}, switchedRow.ContextWindow) {
		t.Fatalf("context window = %d", switchedRow.ContextWindow)
	}

	// What the next process loaded is not known until it says so.
	f.call(t, "session.close", map[string]any{"session_id": sid}, nil)
	if row := waitRow(t, f, func(s proto.Session) bool { return s.Status == proto.StatusOffline }); len(row.Facets.InstructionFiles) != 1 {
		t.Fatalf("a session at rest lost its instruction files: %q", row.Facets.InstructionFiles)
	}
	f.call(t, "session.resume", map[string]any{"resume_session_id": sid, "prompt": "Turn three", "client_msg_id": "third"}, nil)
	_ = take(t, f.ctx, f.process)
	if row := waitRow(t, f, func(s proto.Session) bool { return s.Status == proto.StatusWorking }); row.Facets.InstructionFiles == nil || len(row.Facets.InstructionFiles) != 0 {
		t.Fatalf("a new process's instruction files: %#v, want none, and not an engine that never says", row.Facets.InstructionFiles)
	}
}

// A Claude Code too old to say what it loaded is an engine that never says: its row has no list, not an empty one.
func TestClaudeTooOldToSayItsInstructionFiles(t *testing.T) {
	t.Parallel()
	f := connect(t)
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "Turn one", nil)
	_ = take(t, f.ctx, p.received)
	p.emit(t, `{"type":"system","subtype":"init","model":"sonnet","claude_code_version":"2.1.329"}`, `{"type":"result","subtype":"success"}`)
	_ = waitRow(t, f, func(s proto.Session) bool { return s.Facets != nil && s.Facets.InstructionFiles == nil })
}

func TestClaudeNativeCompactionDenominatorSurvivesResultModelAliases(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, streamModel, resultModel string
		window, threshold              int64
	}{
		{"400K", "gateway/example", "example", 400000, 367000},
		{"1M", "example[1m]", "example", 1000000, 967000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := connect(t)
			_ = take(t, f.ctx, f.hello)
			p := f.start(t, "Inspect usage", nil)
			_ = take(t, f.ctx, p.received)
			p.emit(t, `{"type":"system","subtype":"init","claude_code_version":"2.1.330"}`)

			for turn := 1; turn <= 2; turn++ {
				streamModel, resultModel := tc.streamModel, tc.resultModel
				if turn == 2 {
					f.call(t, "session.send", map[string]string{"session_id": sid, "text": "Inspect again"}, nil)
					_ = take(t, f.ctx, p.received)
					streamModel, resultModel = resultModel, streamModel
				}
				input := int64(1000 * turn)
				p.emit(t,
					fmt.Sprintf(`{"type":"stream_event","event":{"type":"message_start","message":{"id":"message-%d","model":%q,"usage":{"input_tokens":%d}}}}`,
						turn, streamModel, input),
					fmt.Sprintf(`{"type":"result","subtype":"success","modelUsage":{%q:{"contextWindow":%d},"side-model":{"contextWindow":64000}}}`,
						resultModel, tc.window))

				var control struct {
					ID      string `json:"request_id"`
					Request struct{ Subtype string }
				}
				raw := take(t, f.ctx, p.asks)
				if err := json.Unmarshal(raw, &control); err != nil || control.Request.Subtype != "get_context_usage" {
					t.Fatalf("get_context_usage request = %s (%v)", raw, err)
				}
				before := waitRow(t, f, func(row proto.Session) bool {
					o := contextpolicy.Native(row)
					return row.Status == proto.StatusIdle && o != nil && o.UsedTokens != nil && *o.UsedTokens == input
				})
				if o := contextpolicy.Native(before); o.SelectedWindowTokens != tc.window || o.NativeModel != tc.streamModel {
					t.Fatalf("turn %d result lost the active model or window: %+v", turn, o)
				}
				if got := contextpolicy.Project(before); turn == 2 && (got.LimitTokens != tc.threshold || got.LimitKind != contextpolicy.RegularCompaction) {
					t.Fatalf("the second result changed the confirmed denominator: %+v", got)
				}

				summary := input + 200
				p.emit(t, fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"totalTokens":%d,"rawMaxTokens":%d,"maxTokens":%d,"autoCompactThreshold":%d,"isAutoCompactEnabled":true}}}`,
					control.ID, summary, tc.window, tc.window, tc.threshold))
				row := waitRow(t, f, func(row proto.Session) bool {
					o := contextpolicy.Native(row)
					return o != nil && o.UsedTokens != nil && *o.UsedTokens == summary
				})
				got := contextpolicy.Project(row)
				if got.UsableWindowTokens != tc.window || got.LimitTokens != tc.threshold ||
					got.LimitKind != contextpolicy.RegularCompaction || got.State != contextpolicy.Effective {
					t.Fatalf("turn %d native usage = %+v, want window %d and limit %d", turn, got, tc.window, tc.threshold)
				}
			}
		})
	}
}
