package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestOverviewKeepsProviderOccupancySeparateFromClaudeDiagnostic(t *testing.T) {
	t.Parallel()
	var usage ContextUsage
	if err := json.Unmarshal([]byte(`{"totalTokens":17200,"maxTokens":200000,"autoCompactThreshold":167000,"isAutoCompactEnabled":true,
		"mcpTools":[{"name":"current_tool","isLoaded":true},{"name":"later_tool","isLoaded":false}],
		"memoryFiles":[],
		"categories":[{"id":"system_prompt","kind":"used","tokens":7000},
		{"id":"system_tools","kind":"used","tokens":6200},{"id":"mcp_tools","kind":"used","tokens":4000},
		{"id":"mcp_tools_deferred","kind":"deferred","tokens":5000},
		{"id":"free_space","kind":"free","tokens":149800},{"id":"autocompact_buffer","kind":"buffer","tokens":33000}]}`), &usage); err != nil {
		t.Fatal(err)
	}
	out := proto.ContextTelemetry{UsedTokens: proto.Int64(20_000), InputTokens: proto.Int64(0)}
	usage.apply(&out)
	if *out.UsedTokens != 20_000 || out.ContextWindow != 200_000 || out.CompactThresholdTokens != 167_000 || len(out.Segments) != 6 {
		t.Fatalf("telemetry: %+v", out)
	}
	deferred := out.Segments[3]
	if deferred.Allocation != "deferred" || deferred.ItemCount == nil || *deferred.ItemCount != 1 ||
		len(deferred.Items) != 1 || deferred.Items[0] != "later_tool" {
		t.Fatalf("deferred inventory: %+v", deferred)
	}
	if out.Segments[4].Allocation != "free" || out.Segments[5].Allocation != "buffer" {
		t.Fatalf("window allocation: %+v", out.Segments)
	}
	for _, segment := range out.Segments {
		if segment.Exact {
			t.Fatalf("diagnostic category claimed to be exact: %+v", segment)
		}
	}
}

// summarize answers the oldest request for the context summary the way Claude Code does.
func (p *childFake) summarize(t *testing.T, ctx context.Context, total, window, compactAt int64) {
	t.Helper()
	var ask struct {
		ID      string `json:"request_id"`
		Request struct{ Subtype, Detail string }
	}
	if raw := take(t, ctx, p.asks); json.Unmarshal(raw, &ask) != nil || ask.ID == "" || ask.Request.Detail != "summary" {
		t.Fatalf("request for the context summary = %s", raw)
	}
	p.emit(t, fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"totalTokens":%d,"maxTokens":%d,"rawMaxTokens":%d,"autoCompactThreshold":%d,"isAutoCompactEnabled":true}}}`,
		ask.ID, total, window, window, compactAt))
}

func (p *childFake) reply(t *testing.T, id, model string, tokens int64) {
	t.Helper()
	p.emit(t, fmt.Sprintf(`{"type":"stream_event","event":{"type":"message_start","message":{"id":%q,"model":%q,"usage":{"input_tokens":2,"cache_read_input_tokens":%d}}}}`,
		id, model, max(tokens-2, 0)))
}

const summarizingInit = `{"type":"system","subtype":"init","model":"claude-opus-5-6","claude_code_version":"2.1.358"}`

func TestClaudeIdleManagedWindowWithoutSummarySupport(t *testing.T) {
	t.Parallel()
	f := connect(t, func(c *Config) {
		c.Launchers = func(string, string) []LauncherSpec {
			return []LauncherSpec{{Name: "wrapped", Binary: "launcher", Catalog: []proto.ProviderModel{{ID: "fixture", ContextWindow: 512000}}}}
		}
	})
	binding, err := contextpolicy.Bind("wrapped", "fixture", "", "revision", nil, contextpolicy.LegacyContext(proto.ManagedLauncher{MaxContext: 400000}))
	if err != nil {
		t.Fatal(err)
	}
	var result struct{ Session proto.Session }
	f.call(t, "session.start", map[string]any{"session_id": sid, "cwd": t.TempDir(), "launcher": "wrapped", "model": "fixture", "context_binding": binding}, &result)
	got := contextpolicy.Project(result.Session)
	if got.ContextWindow != 400000 || got.UsedTokens != nil || got.LimitTokens != 0 || got.AutoCompactAtTokens != 0 {
		t.Fatalf("managed session before any reply = %+v", got)
	}
}

func TestClaudeIdleStartReadsContextFromInitializeBeforeAnyTurn(t *testing.T) {
	t.Parallel()
	f := catalogFixture(t, func(c *Config) {
		child := c.Spawner.(spawnFake)
		child.version = "2.1.358"
		child.menu = `,"commands":[{"name":"review"}]`
		c.Spawner = child
	})
	_ = take(t, f.ctx, f.hello)
	// The runtime lists sessions after hello returns. Finish that exchange before
	// starting a session so the initial list cannot repeat its pre-summary row.
	var initial struct{ Sessions []proto.Session }
	if e := take(t, f.ctx, f.events); e.kind != "runtime.sessions" || json.Unmarshal(e.raw, &initial) != nil || len(initial.Sessions) != 0 {
		t.Fatalf("expected an empty session list after hello, got %s: %s", e.kind, e.raw)
	}
	p := f.start(t, "", nil)
	var catalog proto.RuntimeCatalog
	f.call(t, proto.MethodSessionCatalog, map[string]string{"session_id": sid}, &catalog)
	if len(catalog.Commands) != 1 || catalog.Commands[0].Name != "review" {
		t.Fatalf("commands before the first turn: %+v", catalog.Commands)
	}
	row := waitRow(t, f, func(row proto.Session) bool { return !row.Starting })
	if got := contextpolicy.Project(row); row.Status != proto.StatusIdle || got.State != contextpolicy.AwaitingConfirmation ||
		got.ContextWindow != 512000 || got.LimitTokens != 0 || got.UsedTokens != nil {
		t.Fatalf("declared window before the summary: status %s, context %+v", row.Status, got)
	}
	p.summarize(t, f.ctx, 0, 400000, 367000)
	f.confirmed(t, proto.StatusIdle, 0, 367000)
	f.call(t, "session.send", map[string]any{"session_id": sid, "text": "Review"}, nil)
	_ = take(t, f.ctx, p.received)
	p.emit(t, summarizingInit)
	p.summarize(t, f.ctx, 21000, 400000, 367000)
	f.confirmed(t, proto.StatusWorking, 21000, 367000)
	p.emit(t, `{"type":"result","subtype":"success","modelUsage":{"claude-opus-5-6":{"contextWindow":1000000}}}`)
	p.summarize(t, f.ctx, 22000, 400000, 367000)
	f.confirmed(t, proto.StatusIdle, 22000, 367000)
}

// confirmed waits until a row in status reads used of limit, as the Manager projects it. A row that asks to wait for
// the model again, or shows a total the summary only estimated, fails the test.
func (f fixture) confirmed(t *testing.T, status string, used, limit int64, estimates ...int64) proto.Session {
	t.Helper()
	return waitRow(t, f, func(row proto.Session) bool {
		reading := contextpolicy.Project(row)
		if reading.State != contextpolicy.Effective || reading.UsedTokens == nil {
			t.Fatalf("a confirmed context went back to %s: %+v", reading.State, reading)
		}
		if slices.Contains(estimates, *reading.UsedTokens) {
			t.Fatalf("an estimate of %d replaced the reply's own count", *reading.UsedTokens)
		}
		return row.Status == status && *reading.UsedTokens == used && reading.LimitTokens == limit
	})
}

// switchModel makes a live switch that Claude Code accepts.
func (f fixture) switchModel(t *testing.T, p *childFake, model string) {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		done <- f.peer.Call(f.ctx, "session.modes", map[string]any{"session_id": sid, "model": model}, nil)
	}()
	var control struct {
		ID string `json:"request_id"`
	}
	if raw := take(t, f.ctx, p.received); json.Unmarshal(raw, &control) != nil || !has(`"set_model"`, model)(raw) {
		t.Fatalf("model switch = %s", raw)
	}
	p.emit(t, fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":%q}}`, control.ID))
	if err := take(t, f.ctx, done); err != nil {
		t.Fatal(err)
	}
}

// Claude Code says how much of the window it uses and where it compacts only when asked, and its automatic window can
// move between two requests of one turn. A long turn therefore has its limits from its start and keeps them true.
func TestClaudeConfirmsItsLimitsWhileTheTurnRuns(t *testing.T) {
	t.Parallel()
	f := connect(t)
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "Remove the old store", nil)
	_ = take(t, f.ctx, p.received)

	// A resumed conversation: the summary counts it before the model has replied.
	p.emit(t, summarizingInit)
	p.summarize(t, f.ctx, 88_022, 1_000_000, 967_000)
	waitRow(t, f, func(row proto.Session) bool { return contextpolicy.Project(row).State == contextpolicy.Effective })

	p.reply(t, "m1", "claude-opus-5-6", 88_013)
	p.summarize(t, f.ctx, 90_400, 1_000_000, 967_000)
	p.reply(t, "m2", "claude-opus-5-6", 215_400)
	p.summarize(t, f.ctx, 221_000, 400_000, 367_000)
	row := f.confirmed(t, proto.StatusWorking, 215_400, 367_000, 90_400, 221_000)
	if row.ContextTokens != 215_400 || row.ContextWindow != 400_000 || row.Facets.Context.Used != 215_400 || row.Facets.Context.Window != 400_000 {
		t.Fatalf("row beside the native reading: %d / %d, meter %+v", row.ContextTokens, row.ContextWindow, row.Facets.Context)
	}
	if row.Facets.InstructionFiles == nil {
		t.Fatal("a summary without memoryFiles turned a reporting engine into one that never says")
	}

	// The boundary counts the messages it kept and leaves out the system prompt and tools; the summary counts them all.
	p.emit(t, `{"type":"system","subtype":"compact_boundary","compact_metadata":{"trigger":"auto","pre_tokens":366000,"post_tokens":4245}}`)
	p.summarize(t, f.ctx, 22_519, 400_000, 367_000)
	if row := f.confirmed(t, proto.StatusWorking, 22_519, 367_000); row.ContextTokens != 22_519 || row.Facets.Context.Used != 22_519 {
		t.Fatalf("row after the compaction: %d, meter %+v", row.ContextTokens, row.Facets.Context)
	}

	p.emit(t, `{"type":"result","subtype":"success","modelUsage":{"claude-opus-5-6":{"contextWindow":1000000}}}`)
	p.summarize(t, f.ctx, 22_600, 400_000, 367_000)
	f.confirmed(t, proto.StatusIdle, 22_600, 367_000)
}

// A gateway can leave the usage out of its replies. Claude Code's own count is then the only one.
func TestClaudeCountsTheContextWhenRepliesCarryNoUsage(t *testing.T) {
	t.Parallel()
	f := connect(t)
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "Read the log", nil)
	_ = take(t, f.ctx, p.received)
	p.emit(t, summarizingInit)
	p.summarize(t, f.ctx, 20_000, 200_000, 167_000)
	p.emit(t, `{"type":"stream_event","event":{"type":"message_start","message":{"id":"m1","model":"vendor/example"}}}`)
	p.summarize(t, f.ctx, 41_000, 200_000, 167_000)
	waitRow(t, f, func(row proto.Session) bool {
		reading := contextpolicy.Project(row)
		return row.Status == proto.StatusWorking && reading.State == contextpolicy.Effective && *reading.UsedTokens == 41_000 && reading.LimitTokens == 167_000
	})
}

// Another model has limits of its own. They replace the old ones as the switch is made, with no moment of waiting for
// the model then or at its first reply.
func TestClaudeModelSwitchConfirmsTheNewModelsLimits(t *testing.T) {
	t.Parallel()
	state := filepath.Join(t.TempDir(), "claude.json")
	f := connect(t, withState(state))
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "Review the parser", nil)
	_ = take(t, f.ctx, p.received)
	p.emit(t, summarizingInit)
	p.summarize(t, f.ctx, 20_000, 1_000_000, 967_000)
	p.reply(t, "m1", "claude-opus-5-6", 60_000)
	p.summarize(t, f.ctx, 60_300, 1_000_000, 967_000)
	p.emit(t, `{"type":"result","subtype":"success","modelUsage":{"claude-opus-5-6":{"contextWindow":1000000}}}`)
	p.summarize(t, f.ctx, 60_000, 1_000_000, 967_000)
	waitRow(t, f, func(row proto.Session) bool {
		o := contextpolicy.Native(row)
		return row.Status == proto.StatusIdle && o != nil && o.SelectedWindowTokens == 1_000_000
	})

	f.switchModel(t, p, "haiku")
	p.summarize(t, f.ctx, 58_000, 200_000, 167_000)
	switched := f.confirmed(t, proto.StatusIdle, 58_000, 167_000)
	if o := contextpolicy.Native(switched); o.SelectedWindowTokens != 0 || o.UsableWindowTokens != 200_000 {
		t.Fatalf("after the switch the reading is still the old model's: %+v", o)
	}
	if o := readStored(t, state)[0].Context; o == nil || o.UsableWindowTokens != 200_000 || o.AutoCompactAtTokens != 167_000 {
		t.Fatalf("the record of an idle session on another model = %+v", o)
	}

	f.call(t, "session.send", map[string]any{"session_id": sid, "text": "Go on", "client_msg_id": "second"}, nil)
	_ = take(t, f.ctx, p.received)
	p.emit(t, `{"type":"system","subtype":"init","model":"claude-haiku-5-5","claude_code_version":"2.1.358"}`)
	p.summarize(t, f.ctx, 58_100, 200_000, 167_000)
	p.reply(t, "m2", "claude-haiku-5-5", 58_040)
	f.confirmed(t, proto.StatusWorking, 58_040, 167_000)
}

// idleOpus brings a session on claude-opus-5-6 to the end of its first turn, at 215,400 of 367,000 tokens.
func (f fixture) idleOpus(t *testing.T) *childFake {
	t.Helper()
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "Remove the old store", nil)
	_ = take(t, f.ctx, p.received)
	p.emit(t, summarizingInit)
	p.summarize(t, f.ctx, 20_000, 400_000, 367_000)
	p.reply(t, "m1", "claude-opus-5-6", 215_400)
	p.summarize(t, f.ctx, 215_900, 400_000, 367_000)
	p.emit(t, `{"type":"assistant","uuid":"a0000000-0000-4000-8000-000000000001","message":{"model":"claude-opus-5-6","content":[{"type":"text","text":"Removed"}]}}`,
		`{"type":"result","subtype":"success","modelUsage":{"claude-opus-5-6":{"contextWindow":1000000}}}`)
	p.summarize(t, f.ctx, 215_400, 400_000, 367_000)
	waitRow(t, f, func(row proto.Session) bool {
		o := contextpolicy.Native(row)
		return row.Status == proto.StatusIdle && o != nil && o.SelectedWindowTokens == 1_000_000
	})
	return p
}

// The model can change while a reply of the last one is under way. What is left of that reply still counts, and names
// no model: the next reply does, and finds the limits already its own.
func TestClaudeModelSwitchDuringAReplyKeepsTheNewLimits(t *testing.T) {
	t.Parallel()
	f := connect(t)
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "Review the parser", nil)
	_ = take(t, f.ctx, p.received)
	p.emit(t, summarizingInit)
	p.summarize(t, f.ctx, 20_000, 1_000_000, 967_000)
	p.reply(t, "m1", "claude-opus-5-6", 60_000)
	p.summarize(t, f.ctx, 60_300, 1_000_000, 967_000)
	f.next(t, "runtime.sessions", has(`"used_tokens":60000`, `"auto_compact_at_tokens":967000`))
	f.switchModel(t, p, "haiku")
	p.summarize(t, f.ctx, 60_300, 200_000, 167_000)
	f.confirmed(t, proto.StatusWorking, 60_000, 167_000, 60_300)
	p.emit(t, `{"type":"assistant","message":{"id":"m1","model":"claude-opus-5-6","usage":{"input_tokens":60010},"content":[{"type":"tool_use","id":"call-1","name":"Bash","input":{"command":"make"}}]}}`)
	f.confirmed(t, proto.StatusWorking, 60_010, 167_000, 60_300)
	p.reply(t, "m2", "claude-haiku-5-5", 61_000)
	f.confirmed(t, proto.StatusWorking, 61_000, 167_000, 60_300)
}

// An interrupted turn drops what comes until it has settled, the answer about the context with it. It is asked again then.
func TestClaudeAsksForTheContextAgainOnceAnInterruptSettled(t *testing.T) {
	t.Parallel()
	f := connect(t)
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "Remove the old store", nil)
	_ = take(t, f.ctx, p.received)
	p.emit(t, summarizingInit)
	f.next(t, "runtime.sessions", has(`"model":"claude-opus-5-6"`))
	f.call(t, "session.interrupt", map[string]string{"session_id": sid}, nil)
	var control struct {
		ID string `json:"request_id"`
	}
	if raw := take(t, f.ctx, p.received); json.Unmarshal(raw, &control) != nil || !has(`"interrupt"`)(raw) {
		t.Fatalf("interrupt = %s", raw)
	}
	p.summarize(t, f.ctx, 215_400, 400_000, 367_000)
	p.emit(t, fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":%q}}`, control.ID),
		`{"type":"result","subtype":"error_during_execution","is_error":true,"result":"Interrupted by user"}`)
	p.summarize(t, f.ctx, 215_400, 400_000, 367_000)
	waitRow(t, f, func(row proto.Session) bool {
		reading := contextpolicy.Project(row)
		return row.Status == proto.StatusIdle && reading.State == contextpolicy.Effective && *reading.UsedTokens == 215_400 && reading.LimitTokens == 367_000
	})
}

// A Claude Code from before the summary names its window in each result and is asked nothing. Another model's window is
// its next result's to say.
func TestClaudeTooOldForTheSummaryReadsItsResults(t *testing.T) {
	t.Parallel()
	f := connect(t)
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "Turn one", nil)
	_ = take(t, f.ctx, p.received)
	p.emit(t, `{"type":"system","subtype":"init","model":"claude-opus-5-6","claude_code_version":"2.1.329"}`)
	for turn, window := range []int64{200_000, 1_000_000} {
		if turn > 0 {
			f.call(t, "session.send", map[string]any{"session_id": sid, "text": "Go on"}, nil)
			_ = take(t, f.ctx, p.received)
		}
		p.reply(t, "m", "claude-opus-5-6", 60_000)
		p.emit(t, fmt.Sprintf(`{"type":"result","subtype":"success","modelUsage":{"claude-opus-5-6":{"contextWindow":%d}}}`, window))
		waitRow(t, f, func(row proto.Session) bool {
			reading := contextpolicy.Project(row)
			return row.Status == proto.StatusIdle && reading.State == contextpolicy.Effective && reading.LimitTokens == window && reading.LimitKind == contextpolicy.WindowCapacity
		})
	}
	unlimited := func(used int64) {
		t.Helper()
		waitRow(t, f, func(row proto.Session) bool {
			reading := contextpolicy.Project(row)
			return reading.State == contextpolicy.AwaitingConfirmation && reading.LimitTokens == 0 && reading.UsedTokens != nil && *reading.UsedTokens == used
		})
	}
	f.call(t, "session.send", map[string]any{"session_id": sid, "text": "Go on"}, nil)
	_ = take(t, f.ctx, p.received)
	p.reply(t, "m", "claude-haiku-4-5", 61_000) // the CLI fell back by itself
	unlimited(61_000)
	p.emit(t, `{"type":"result","subtype":"success","modelUsage":{"claude-haiku-4-5":{"contextWindow":200000}}}`)
	f.confirmed(t, proto.StatusIdle, 61_000, 200_000)
	f.switchModel(t, p, "opus")
	unlimited(61_000)
	if len(p.asks) != 0 {
		t.Fatalf("a Claude Code without the summary was asked for it: %s", <-p.asks)
	}
}

// A turn can end with no reply of the model, as a reopened session's does when it starts with /compact. Its result names
// the model's own window and leaves what the summary confirmed, in the row and in the record a runner hands over.
func TestClaudeResultWithoutAReplyKeepsTheConfirmedLimits(t *testing.T) {
	t.Parallel()
	state := filepath.Join(t.TempDir(), "claude.json")
	f := connect(t, withState(state))
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "/compact", nil)
	_ = take(t, f.ctx, p.received)
	p.emit(t, summarizingInit)
	p.summarize(t, f.ctx, 215_400, 400_000, 367_000)
	waitRow(t, f, func(row proto.Session) bool { return contextpolicy.Project(row).State == contextpolicy.Effective })
	p.emit(t, `{"type":"result","subtype":"success","modelUsage":{"claude-opus-5-6":{"contextWindow":1000000}}}`)
	row := f.confirmed(t, proto.StatusIdle, 215_400, 367_000)
	if o := contextpolicy.Native(row); o.SelectedWindowTokens != 1_000_000 || o.UsableWindowTokens != 400_000 {
		t.Fatalf("native reading after the result = %+v", o)
	}
	if o := readStored(t, state)[0].Context; o == nil || o.UsableWindowTokens != 400_000 || o.AutoCompactAtTokens != 367_000 {
		t.Fatalf("reading in the record = %+v", o)
	}
}

// The model a session was started on comes back after the CLI fell back to another: the reading is the other one's.
func TestClaudeRestoredModelIsAskedForItsLimits(t *testing.T) {
	t.Parallel()
	f := connect(t)
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "Review the parser", nil) // on sonnet
	_ = take(t, f.ctx, p.received)
	p.emit(t, `{"type":"system","subtype":"init","model":"claude-sonnet-5-6","claude_code_version":"2.1.358"}`)
	p.summarize(t, f.ctx, 20_000, 1_000_000, 967_000)
	p.emit(t, `{"type":"system","subtype":"model_fallback","trigger":"overloaded","original_model":"claude-sonnet-5-6","fallback_model":"claude-haiku-4-5"}`)
	p.reply(t, "m1", "claude-haiku-4-5", 60_000)
	p.summarize(t, f.ctx, 60_300, 200_000, 167_000)
	p.emit(t, `{"type":"result","subtype":"success","modelUsage":{"claude-haiku-4-5":{"contextWindow":200000}}}`)
	p.summarize(t, f.ctx, 60_000, 200_000, 167_000)
	f.next(t, "runtime.sessions", has(`"status":"idle"`, `"selected_window_tokens":200000`))

	f.switchModel(t, p, "sonnet")
	p.summarize(t, f.ctx, 60_100, 1_000_000, 967_000)
	f.confirmed(t, proto.StatusIdle, 60_100, 967_000)
}

// A stopped session has no process to say the new model's limits, and the old model's are not it.
func TestClaudeModelSwitchOfAStoppedSessionTakesTheOldLimits(t *testing.T) {
	t.Parallel()
	f := connect(t)
	f.idleOpus(t)
	f.call(t, "session.close", map[string]any{"session_id": sid}, nil)
	f.confirmed(t, proto.StatusOffline, 215_400, 367_000)
	f.call(t, "session.modes", map[string]any{"session_id": sid, "model": "haiku"}, nil)
	row := waitRow(t, f, func(row proto.Session) bool { return row.Model == "haiku" })
	reading := contextpolicy.Project(row)
	if reading.State != contextpolicy.AwaitingConfirmation || reading.LimitTokens != 0 || reading.UsedTokens == nil || *reading.UsedTokens != 215_400 {
		t.Fatalf("reading of a stopped session on another model = %+v, want its count and no limit", reading)
	}
}

// A process that opens with no message behind it has no turn to ask for its limits. It is asked as it opens, and until
// it answers the row does not show what the process before it had confirmed.
func TestClaudeReadsTheContextOfAProcessThatOpensIdle(t *testing.T) {
	t.Parallel()
	for name, reopen := range map[string]func(*testing.T, fixture, *childFake) string{
		"resumed without a message": func(t *testing.T, f fixture, _ *childFake) string {
			f.call(t, "session.close", map[string]any{"session_id": sid}, nil)
			f.call(t, "session.resume", map[string]any{"resume_session_id": sid}, nil)
			return sid
		},
		"model its CLI does not list": func(t *testing.T, f fixture, p *childFake) string {
			done := make(chan error, 1)
			go func() {
				done <- f.peer.Call(f.ctx, "session.modes", map[string]any{"session_id": sid, "model": "example-custom"}, nil)
			}()
			var control struct {
				ID string `json:"request_id"`
			}
			if raw := take(t, f.ctx, p.received); json.Unmarshal(raw, &control) != nil || control.ID == "" {
				t.Fatalf("model switch = %s", raw)
			}
			p.emit(t, fmt.Sprintf(`{"type":"control_response","response":{"subtype":"error","request_id":%q,"error":"unknown model"}}`, control.ID))
			if err := take(t, f.ctx, done); err != nil {
				t.Fatal(err)
			}
			return sid
		},
		"rewound": func(t *testing.T, f fixture, _ *childFake) string {
			f.call(t, "session.rewind", map[string]any{"session_id": sid, "prompt": "Remove the old store", "restore": "conversation"}, nil)
			return sid
		},
		"forked": func(t *testing.T, f fixture, _ *childFake) string {
			var fork struct {
				ID string `json:"session_id"`
			}
			f.call(t, "session.fork", map[string]any{"session_id": sid}, &fork)
			return fork.ID
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := connect(t)
			id := reopen(t, f, f.idleOpus(t))
			next := take(t, f.ctx, f.process)
			rows := func(match func(proto.Session, proto.ContextTelemetry) bool) {
				t.Helper()
				f.next(t, "runtime.sessions", func(raw json.RawMessage) bool {
					var list struct{ Sessions []proto.Session }
					return json.Unmarshal(raw, &list) == nil && slices.ContainsFunc(list.Sessions, func(row proto.Session) bool {
						return row.SessionID == id && match(row, contextpolicy.Project(row))
					})
				})
			}
			rows(func(row proto.Session, reading proto.ContextTelemetry) bool {
				return contextpolicy.Native(row) != nil && reading.State == contextpolicy.AwaitingConfirmation && reading.LimitTokens == 0
			})
			next.summarize(t, f.ctx, 61_000, 200_000, 167_000)
			rows(func(row proto.Session, reading proto.ContextTelemetry) bool {
				return row.Status != proto.StatusWorking && reading.State == contextpolicy.Effective && *reading.UsedTokens == 61_000 && reading.LimitTokens == 167_000
			})
		})
	}
}

// The runner of a new build lists a session from its record until it runs again: with what was last confirmed, not a
// window guessed from the model's name.
func TestClaudeKeepsTheConfirmedContextAcrossRunners(t *testing.T) {
	t.Parallel()
	state := filepath.Join(t.TempDir(), "claude.json")
	f := connect(t, withState(state))
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "Check the export", nil)
	_ = take(t, f.ctx, p.received)
	if list := readStored(t, state); len(list) != 1 || list[0].Context != nil {
		t.Fatalf("a process that has confirmed nothing left a reading in the record: %+v", list)
	}
	p.emit(t, summarizingInit)
	p.summarize(t, f.ctx, 20_000, 400_000, 367_000)
	p.reply(t, "m1", "claude-opus-5-6", 215_400)
	p.summarize(t, f.ctx, 215_900, 400_000, 367_000)
	p.emit(t, `{"type":"result","subtype":"success","modelUsage":{"claude-opus-5-6":{"contextWindow":1000000}}}`)
	waitRow(t, f, func(row proto.Session) bool {
		reading := contextpolicy.Project(row)
		return row.Status == proto.StatusIdle && reading.State == contextpolicy.Effective && *reading.UsedTokens == 215_400
	})

	g := connect(t, withState(state))
	_ = take(t, g.ctx, g.hello)
	g.confirmed(t, proto.StatusOffline, 215_400, 367_000)
	// Opening the restored session without a message still asks the new process for its context.
	g.call(t, "session.resume", map[string]any{"resume_session_id": sid}, nil)
	idle := take(t, g.ctx, g.process)
	waitRow(t, g, func(row proto.Session) bool {
		return row.Status == proto.StatusIdle && contextpolicy.Project(row).State == contextpolicy.AwaitingConfirmation
	})
	idle.summarize(t, g.ctx, 215_500, 400_000, 367_000)
	g.confirmed(t, proto.StatusIdle, 215_500, 367_000)
	g.call(t, "session.close", map[string]any{"session_id": sid}, nil)
	g.confirmed(t, proto.StatusOffline, 215_500, 367_000)
	g.call(t, "session.send", map[string]any{"session_id": sid, "text": "Go on"}, nil)
	next := take(t, g.ctx, g.process)
	waitRow(t, g, func(row proto.Session) bool {
		return row.Status == proto.StatusWorking && contextpolicy.Project(row).State == contextpolicy.AwaitingConfirmation
	})
	next.emit(t, summarizingInit)
	next.summarize(t, g.ctx, 215_600, 400_000, 367_000)
	waitRow(t, g, func(row proto.Session) bool {
		reading := contextpolicy.Project(row)
		return reading.State == contextpolicy.Effective && *reading.UsedTokens == 215_600 && reading.LimitTokens == 367_000
	})
}
