package node

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/agy"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestAgyRuntimeSessionTokensAndInfo(t *testing.T) {
	n, _, home := herdrNode(t)
	n.runtimes = newRuntimeRegistry()
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", "")
	n.setCatalog([]proto.ManagedLauncher{{
		Name:   "my-agy",
		Agent:  agyAgent,
		Model:  "gemini-4-carbon",
		Models: []proto.ProviderModel{{ID: "gemini-4-carbon", ContextWindow: 1_000_000}},
	}})
	n.state.Put(agyTestRow, sessions.Record{Launcher: "my-agy", Cwd: home, Model: "gemini-4-carbon-high", StartedAt: time.Now()})

	agyTestFile(t, n.agyDataRoot(), agyTestID, ""+
		`{"step_index":0,"type":"USER_INPUT","source":"USER_EXPLICIT","created_at":"2026-11-21T10:00:00Z","content":"Check"}`+"\n"+
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-21T10:00:01Z","model":"gemini-4-carbon-high","thinking":"Looking","content":"Checking now","input_tokens":10000,"cache_read_tokens":20000,"output_tokens":150,"tool_calls":[{"name":"run_command","args":{"CommandLine":"ls"}}]}`+"\n"+
		`{"step_index":2,"type":"GENERIC","status":"DONE","created_at":"2026-11-21T10:00:02Z","content":"ok"}`+"\n"+
		`{"step_index":3,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-21T10:00:03Z","model":"gemini-4-carbon-high","content":"All good.","input_tokens":4500,"cache_read_tokens":30000,"cache_write_tokens":500,"output_tokens":250}`+"\n")

	seedAgyRuntimeRow(n, home, agyTestID, "my-agy", "gemini-4-carbon-high")
	rows := listSessions(t, n)
	var row proto.Session
	for _, r := range rows {
		if r.SessionID == agyTestRow {
			row = r
		}
	}
	if row.Model != "gemini-4-carbon-high" || row.ContextTokens != 34_500 || row.ContextWindow != 1_000_000 || row.OutputTokens != 400 {
		t.Fatalf("runtime row = model:%q ctx:%d/%d out:%d", row.Model, row.ContextTokens, row.ContextWindow, row.OutputTokens)
	}
	if row.ContextBreakdown() != nil || row.Facets.ContextTelemetry == nil ||
		*row.Facets.ContextTelemetry.UsedTokens != 34_500 || len(row.Facets.ContextTelemetry.Segments) != 0 {
		t.Fatalf("runtime row context telemetry = %+v", row.Facets)
	}

	items, _ := agyTestItems(t, n, agyTestRow, nil)
	var withUsage []proto.Item
	for _, it := range items {
		if len(it.Usage) > 0 {
			withUsage = append(withUsage, it)
		}
	}
	if len(withUsage) != 2 {
		t.Fatalf("items with usage = %+v", withUsage)
	}
	if !reflect.DeepEqual(withUsage[0].Usage, []proto.TokenUsage{{Model: "gemini-4-carbon-high", Input: 10000, CacheRead: 20000, Output: 150}}) {
		t.Fatalf("first reply usage = %+v", withUsage[0].Usage)
	}
	if !reflect.DeepEqual(withUsage[1].Usage, []proto.TokenUsage{{Model: "gemini-4-carbon-high", Input: 4500, CacheRead: 30000, CacheWrite: 500, Output: 250}}) {
		t.Fatalf("second reply usage = %+v", withUsage[1].Usage)
	}

	info := agyTestCall(t, n, "session.info", agyTestRow, nil).(map[string]any)
	if info["usage_unknown"] != nil || info["context_tokens"] != 34_500 || info["output_tokens"] != 400 || info["turns"] != 1 || info["compactions"] != 0 || info["model"] != "gemini-4-carbon-high" {
		t.Fatalf("runtime session.info = %+v", info)
	}

	// Unknown model without catalog keeps ContextTokens and OutputTokens while using the same native context window.
	agyTestFile(t, n.agyDataRoot(), agyOtherTestID, ""+
		`{"step_index":0,"type":"USER_INPUT","source":"USER_EXPLICIT","created_at":"2026-11-21T10:00:00Z","content":"Hi"}`+"\n"+
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-21T10:00:01Z","model":"unknown-model-high","content":"Hello","input_tokens":8000,"output_tokens":90}`+"\n")
	otherRow := "agy-" + agyOtherTestID
	seedAgyRuntimeRow(n, home, agyOtherTestID, agyAgent, "unknown-model-high")
	n.state.Put(otherRow, sessions.Record{Launcher: "agy", Cwd: home, StartedAt: time.Now()})
	rows = listSessions(t, n)
	row = proto.Session{}
	for _, r := range rows {
		if r.SessionID == otherRow {
			row = r
		}
	}
	if row.ContextTokens != 8000 || row.ContextWindow != 1_000_000 || row.OutputTokens != 90 {
		t.Fatalf("unknown model row = ctx:%d/%d out:%d, want 8000/1000000 out 90", row.ContextTokens, row.ContextWindow, row.OutputTokens)
	}
}

func seedAgyRuntimeRow(n *Node, home, conv, launcher, model string) {
	h := n.runtimes.add(nil)
	h.ready, h.hello.Runtime, h.hello.Agent = true, agyRuntimeID, agyAgent
	id := "agy-" + conv
	n.runtimes.setSessions(h, []proto.Session{{SessionID: id, Agent: agyAgent, Cwd: home, Launcher: launcher, Model: model, Status: proto.StatusIdle}})
	raw, _ := json.Marshal(conv)
	h.setAgyRefs(map[string]runtimeAgyFields{id: {Conversation: raw}}, home)
}

func TestAgyMainCompactWindowAndRuntimeUsageWindow(t *testing.T) {
	t.Setenv("AGY_CLI_AUTO_COMPACT_OVERRIDE", "")
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", "")
	n, hub := runtimeNode(t)
	hub.mu.Lock()
	hub.answer = func(method string, _ json.RawMessage) (any, error, bool) {
		return map[string]string{"text": "- Example snapshot"}, nil, method == "assistant.context"
	}
	hub.mu.Unlock()
	hello := assistantRuntimeHello()
	hello["runtime"], hello["name"], hello["launcher"] = agyRuntimeID, "Antigravity", agyAgent
	host := dialRuntime(t, n, hello)
	const convID = "22222222-3333-4444-8555-666666666666"
	const sid = "agy-" + convID
	cwd := filepath.Join(n.home, ".persona", "assistant")
	host.mu.Lock()
	host.answer = func(method string, _ json.RawMessage) (any, error) {
		if method == "session.start" {
			return map[string]any{"session": map[string]any{
				"session_id": sid, "agy_conversation": convID, "cwd": cwd, "status": proto.StatusIdle,
				"model": "gemini-4-neon-xhigh", "launcher": agyAgent, "context_window": 1_048_576,
			}}, nil
		}
		return nil, nil
	}
	host.mu.Unlock()

	if _, err := nodeCall(t, n, "assistant.send", map[string]any{
		"launcher": agyAgent, "cwd": cwd, "text": "hello", "is_main": true, "main_compact_window": 1_000_000,
		"idle_compaction": map[string]any{"release_minutes": 45},
	}); err != nil {
		t.Fatal(err)
	}
	// The main conversation's window reaches the runtime as configured: the runtime, not the node, bounds it by
	// the model's window (1048576 here, big enough for it).
	starts := host.got("session.start")
	var startReq map[string]any
	if len(starts) != 1 || json.Unmarshal(starts[0], &startReq) != nil || startReq["is_main"] != true || startReq["main_compact_window"] != float64(1_000_000) {
		t.Fatalf("runtime session.start = %s, want is_main=true main_compact_window=1000000", starts)
	}
	sends := host.got("session.send")
	var sendReq map[string]any
	if len(sends) != 1 || json.Unmarshal(sends[0], &sendReq) != nil || sendReq["is_main"] != true || sendReq["main_compact_window"] != float64(1_000_000) {
		t.Fatalf("runtime session.send = %s, want is_main=true main_compact_window=1000000", sends)
	}
	for _, params := range []map[string]any{startReq, sendReq} {
		policy, _ := params["idle_compaction"].(map[string]any)
		if policy["release_minutes"] != float64(45) {
			t.Fatalf("runtime idle policy = %v", policy)
		}
	}
	if st, ok := n.state.Get(sid); !ok || !st.IsMain || st.MainCompactWindow != 1_000_000 {
		t.Fatalf("state = %+v (ok=%v), want IsMain=true MainCompactWindow=1000000", st, ok)
	}
	if known := (&RuntimeHost{node: n}).knownAgySessions(); len(known) != 1 || !known[0].Main || known[0].Window != 1_000_000 {
		t.Fatalf("known agy sessions = %+v, want the main conversation with its 1000000 window", known)
	}

	agyTestFile(t, n.agyDataRoot(), convID, ""+
		`{"step_index":0,"type":"USER_INPUT","source":"USER_EXPLICIT","created_at":"2026-11-28T10:00:00Z","content":"hello"}`+"\n"+
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-11-28T10:00:01Z","model":"gemini-4-neon-xhigh","content":"hi","input_tokens":50000,"cache_read_tokens":200000,"output_tokens":300}`+"\n")
	if err := host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{
		"session_id": sid, "agy_conversation": convID, "cwd": cwd, "status": proto.StatusDone,
		"model": "gemini-4-neon-xhigh", "launcher": agyAgent, "context_window": 1_048_576,
	}}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "runtime publishes its completed row with the native context window", func() bool {
		got, _, ok := n.runtimes.rowOf(sid)
		return ok && got.Status == proto.StatusDone && got.ContextWindow == 1_048_576
	})

	row := listed(t, n)[sid]
	if row.ContextTokens != 250_000 || row.ContextWindow != 1_048_576 {
		t.Fatalf("listed row = %d/%d, want 250000/1048576", row.ContextTokens, row.ContextWindow)
	}
	// The configured window is only what Persona asked agy for; nothing read it back over ACP, so the policy names no
	// threshold and the meter reports the window and real usage.
	if policy := n.agyContextUsagePolicy(sid, "", "gemini-4-neon-xhigh", 1_048_576); policy != (agy.ContextUsagePolicy{Window: 1_048_576, WindowNative: true}) {
		t.Fatalf("main context policy = %+v, want the reported window and no threshold", policy)
	}
	if row.Facets == nil || row.Facets.Context == nil || row.Facets.Context.Window != 1_048_576 || row.Facets.Context.Used != 250_000 ||
		row.Facets.Context.AutoCompactAt != 1_048_576 || row.Facets.Context.Source != proto.ContextSourceReported {
		t.Fatalf("listed facets.context = %+v", row.Facets)
	}
	if r := row.Facets.ContextTelemetry; r == nil || r.CompactThresholdTokens != 0 || r.ContextWindow != 1_048_576 || len(r.Segments) != 0 {
		t.Fatalf("listed telemetry = %+v", r)
	}

	rawInfo, err := nodeCall(t, n, "session.info", map[string]any{"session_id": sid})
	if err != nil {
		t.Fatal(err)
	}
	var info map[string]any
	if err := json.Unmarshal(rawInfo, &info); err != nil {
		t.Fatal(err)
	}
	if info["context_window"] != float64(1_048_576) {
		t.Fatalf("session.info context_window = %v, want 1048576", info["context_window"])
	}

	// Neither settings.json's contextWindow nor AGY_CLI_AUTO_COMPACT_OVERRIDE becomes a threshold of a non-main session.
	n.state.Put(sid, sessions.Record{Cwd: cwd, Launcher: agyAgent})
	if err := os.WriteFile(filepath.Join(n.agyDataRoot(), "settings.json"), []byte(`{"contextWindow":"900K"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if policy := n.agyContextUsagePolicy(sid, "", "gemini-4-neon-xhigh", 1_048_576); policy.AutoCompactAt != 0 || policy.AutoCompactConfirmed {
		t.Fatalf("settings.json contextWindow became a threshold: %+v", policy)
	}
	row = listed(t, n)[sid]
	if row.Facets.Context.AutoCompactAt != 1_048_576 || row.Facets.ContextTelemetry.CompactThresholdTokens != 0 {
		t.Fatalf("settings.json contextWindow reached the meter: %+v %+v", row.Facets.Context, row.Facets.ContextTelemetry)
	}
	t.Setenv("AGY_CLI_AUTO_COMPACT_OVERRIDE", "800K")
	if policy := n.agyContextUsagePolicy(sid, "", "gemini-4-neon-xhigh", 0); policy.AutoCompactAt != 0 || policy.AutoCompactConfirmed {
		t.Fatalf("AGY_CLI_AUTO_COMPACT_OVERRIDE became a threshold: %+v", policy)
	}
	row = listed(t, n)[sid]
	if row.Facets.Context.AutoCompactAt != 1_048_576 || row.Facets.ContextTelemetry.CompactThresholdTokens != 0 {
		t.Fatalf("env override reached the meter: %+v %+v", row.Facets.Context, row.Facets.ContextTelemetry)
	}

	// Existing main conversation with empty saved launcher still preserves main_compact_window on session.send.
	n.state.Put(sid, sessions.Record{Cwd: cwd, Launcher: ""})
	if _, err := nodeCall(t, n, "session.send", map[string]any{
		"session_id": sid, "text": "follow up", "is_main": true, "main_compact_window": 1_000_000,
		"idle_compaction": map[string]any{"release_minutes": 35},
	}); err != nil {
		t.Fatal(err)
	}
	sends = host.got("session.send")
	var lastSend map[string]any
	if len(sends) < 2 || json.Unmarshal(sends[len(sends)-1], &lastSend) != nil || lastSend["is_main"] != true || lastSend["main_compact_window"] != float64(1_000_000) {
		t.Fatalf("existing main session.send = %s, want is_main=true main_compact_window=1000000", sends[len(sends)-1])
	}
	if policy, _ := lastSend["idle_compaction"].(map[string]any); policy["release_minutes"] != float64(35) {
		t.Fatalf("updated idle policy = %v", policy)
	}
	if st, ok := n.state.Get(sid); !ok || !st.IsMain || st.MainCompactWindow != 1_000_000 {
		t.Fatalf("existing main state = %+v (ok=%v), want IsMain=true MainCompactWindow=1000000", st, ok)
	}
}
