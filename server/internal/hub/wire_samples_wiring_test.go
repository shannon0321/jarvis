package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/wiring"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/db/wiringstore"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/toolpriority"
)

type wiringWireClock struct{ now time.Time }

func (c wiringWireClock) Now() time.Time { return c.now }

// wiringWirePorts are a small made-up manager behind Settings › Wiring.
type wiringWirePorts struct {
	wiring.SourceOperations
	now time.Time
}

func (p wiringWirePorts) AndroidStatuses(context.Context, string) ([]string, map[string]proto.AndroidStatus, error) {
	return []string{"m_example", "m_laptop"}, map[string]proto.AndroidStatus{
		"m_example": {Enabled: true, State: proto.AndroidLocked, Model: "Example Phone", Connection: "usb", Locked: new(true), Authorized: new(true), Note: "Unlock the phone."},
	}, nil
}

func (p wiringWirePorts) Kind(_ context.Context, kind string) (wiring.KindCatalog, error) {
	out := wiring.KindCatalog{Role: kind, PolicyRevision: 2, EagerBytes: 7600, Sources: []wiring.Source{{ID: "github",
		Name: "GitHub", Transport: "connector", RunOn: "manager", Origin: "builtin", Health: "unauthenticated", Coverage: "observed"}}}
	if kind == "main" {
		out.Launcher = "claude"
		out.Tools = []wiring.Tool{{Name: "persona_settings", Source: wiring.PersonaSource, Eager: true, Floor: true, Bytes: 3100},
			{Name: "knowledge_search", Source: wiring.PersonaSource, Eager: true, Bytes: 900},
			{Name: "machine_exec", Source: wiring.PersonaSource, Eager: true, Asks: true, Override: true, Bytes: 1200},
			{Name: "todo_list", Source: wiring.PersonaSource, Bytes: 500}}
	}
	return out, nil
}

func (p wiringWirePorts) Rules(context.Context) ([]wiring.Rule, error) {
	return []wiring.Rule{
		{Config: hookwire.RuleConfig{ID: "demo/confirm", Event: hookwire.PreToolCall, Match: hookwire.Matcher{ToolNames: []string{"Bash"}},
			Handler: hookwire.HandlerConfig{Type: hookwire.Extension, ExtensionID: "demo", ContributionID: "confirm"}},
			From: wiring.FromExtension, Origin: "extension:demo"},
		{Config: hookwire.RuleConfig{ID: "ask-before-push", Event: hookwire.PreToolCall,
			Match: hookwire.Matcher{ToolNames: []string{"Bash"}, CommandRegex: `\bgit\s+push\b`},
			Handler: hookwire.HandlerConfig{Type: hookwire.Declarative, Decision: hookwire.Decision{Action: hookwire.AskOwner,
				Reason: "Pushing needs the owner."}}}, From: wiring.FromFile, Origin: "hooks/demo.json"},
	}, nil
}

func (p wiringWirePorts) Flow(context.Context) (assistantwire.InboxFlowSnapshot, error) {
	return assistantwire.InboxFlowSnapshot{Since: p.now.Add(-24 * time.Hour), Received: 5, Muted: 2, Waiting: 1, Delivered: 1,
		Attention: 1}, nil
}

func (p wiringWirePorts) Facts(context.Context, time.Time) (wiringstore.InboxFacts, error) {
	next := p.now.Add(2 * time.Minute)
	return wiringstore.InboxFacts{
		Recent: []wiringstore.InboxRuleCount{{RuleID: assistantwire.InboxRuleDeliverToMain, Source: "http:ci", State: "delivered", Count: 1},
			{RuleID: "demo/digest", Source: "github", State: "pending", Count: 1}},
		Open:        []wiringstore.InboxRuleCount{{RuleID: assistantwire.InboxRuleDeliverToMain, Source: "http:ci", State: "uncertain", Count: 1}},
		NextFlushAt: &next,
	}, nil
}

func (p wiringWirePorts) Runs(context.Context, string, int) ([]assistantwire.InboxDeliverySummary, error) {
	return []assistantwire.InboxDeliverySummary{{RuleID: assistantwire.InboxRuleDeliverToMain,
		ItemID: "http:00112233445566778899aabbccddeeff", Version: "0011223344556677", RunID: "http-inbox-0011",
		State: assistantwire.InboxDeliveryUncertain, NotBefore: p.now, CreatedAt: p.now}}, nil
}

func (p wiringWirePorts) Channels(context.Context) ([]wiring.Channel, error) {
	at := p.now.Add(-5 * time.Minute)
	return []wiring.Channel{
		{Class: wiring.ChatPlugins, ID: "example", Title: "Example Chat", State: "enabled", Coverage: "observed", DirectMain: true,
			Toggle: &assistantwire.WiringToggle{Extension: "example-chat", Point: "channel", ID: "example"}},
		{Class: wiring.Connectors, ID: "github", Title: "GitHub", State: "unauthenticated", Source: "github", Coverage: "observed"},
		{Class: wiring.HTTPPush, ID: "ci", Title: "ci", State: "enabled", Source: "http:ci", Coverage: "unobserved",
			TrustSelfReported: true, Received: 3, LastEventAt: &at},
	}, nil
}

func (p wiringWirePorts) Computers(context.Context) []wiring.Computer {
	return []wiring.Computer{{ID: "m_example", Name: "devbox", Online: true},
		{ID: "m_laptop", Name: "laptop", LastSeen: p.now.Add(-38 * time.Minute)}}
}

// wiringWireSamples are Settings › Wiring's answers from the manager's own handlers over the made-up ports.
func wiringWireSamples(t *testing.T, add wireAdder, now time.Time) {
	t.Helper()
	const source = "server/internal/assistantwire/wiring.go"
	store, err := managerstore.Open(t.Context(), dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	if _, err := store.CommitExtensionBrick(t.Context(), managerstore.BrickSource, "demo",
		`{"transport":"streamable-http","meta":{"title":"Demo tracker"}}`, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := store.StageExtensionBrick(t.Context(), managerstore.BrickSource, "demo",
		`{"transport":"streamable-http","allowed_hosts":["api.example.com"]}`, "ix_demo", 1); err != nil {
		t.Fatal(err)
	}
	ports := wiringWirePorts{now: now}
	trace := wiring.NewTrace(wiringWireClock{now.Add(-14 * time.Hour)})
	d := wiring.New(wiring.Dependencies{Clock: wiringWireClock{now}, Catalog: ports, Rules: ports, Inbox: ports, Fleet: ports,
		Store: func() wiring.Store { return wiringstore.Store{Database: store} }, CardLive: func(_, card string) bool { return card == "ix_demo" }, Trace: trace,
		InboxRetry: true})
	mux := http.NewServeMux()
	d.RegisterRoutes(func(pattern string, fn http.HandlerFunc) { mux.HandleFunc(pattern, fn) })
	serve := func(method, target, body string) json.RawMessage {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		r.Header.Set(assistantwire.RoleHeader, "full")
		mux.ServeHTTP(w, r)
		return wireBody(t, w, http.StatusOK)
	}
	for _, row := range []assistantwire.WiringTraceRow{
		{Domain: assistantwire.WiringDomainHook, Event: "PreToolCall", Plane: "node", Stage: "run", RuleID: "demo/confirm",
			Session: "s_example", InvocationID: "hk_example", Outcome: assistantwire.WiringOutcomeDenied, DurationMS: 12},
		{Domain: assistantwire.WiringDomainTool, SourceID: "machine_exec", Event: "PreToolCall", Plane: "manager", Stage: "policy",
			PolicyRevision: 2, Session: "s_example", Outcome: assistantwire.WiringOutcomeAllowed, DurationMS: 4200},
	} {
		trace.Publish(row)
	}
	add("wiring", "wiring_tools", "The Tools section: the header's alerts and one kind's budget with its sources, one of them down and one waiting on the owner's card.",
		"wiring", serve(http.MethodGet, "/api/v1/assistant/wiring", ""), map[string]any{"/section": "tools",
			"/tools/roles/0/budget_bytes": toolpriority.AgyDeclareBytes, "/tools/roles/0/server_summaries/0/server_id": "demo",
			"/tools/roles/0/server_summaries/0/activation_state": "awaiting_approval", "/alerts/awaiting_approval": 1,
			"/alerts/offline_nodes": 1, "/alerts/tripped_hooks": nil, "/capabilities/inbox_retry": true}, source)
	add("wiring", "wiring_pause", "Holding back one extension rule.", "wiring_pause",
		serve(http.MethodPost, "/api/v1/assistant/wiring/pause", `{"target":"hook","id":"h_ZGVtby9jb25maXJt","paused":true}`),
		map[string]any{"/target": "hook", "/paused": true, "/all_hooks_paused": false}, source)
	add("wiring", "wiring_hooks", "The Hooks section: a paused extension rule with its recorded counts and a rule of a hook file.",
		"wiring", serve(http.MethodGet, "/api/v1/assistant/wiring?section=hooks", ""), map[string]any{"/section": "hooks",
			"/hooks/phase_counts/tools": 2, "/list/counts/total": 2}, source)
	add("wiring", "wiring_inbox", "The Channels and inbox section: the last day's flow, the rules and the ways in.", "wiring",
		serve(http.MethodGet, "/api/v1/assistant/wiring?section=inbox", ""), map[string]any{"/inbox/flow/received": 5,
			"/inbox/flows/0/rule_id": "builtin/deliver-to-main", "/inbox/flows/0/uncertain": 1, "/inbox/channels/0/partition": "exception"}, source)
	add("wiring", "wiring_brick_rule", "A rule of a hook file opened: its declaration as far as it may be shown.", "wiring_brick",
		serve(http.MethodGet, "/api/v1/assistant/wiring/bricks/h_YXNrLWJlZm9yZS1wdXNo", ""), map[string]any{"/hook/event": "PreToolCall",
			"/hook/origin_file": "hooks/demo.json"}, source)
	add("wiring", "wiring_brick_flow", "An inbox rule opened: its latest receipts.", "wiring_brick",
		serve(http.MethodGet, "/api/v1/assistant/wiring/bricks/f_YnVpbHRpbi9kZWxpdmVyLXRvLW1haW4", ""),
		map[string]any{"/flow/runs/0/state": "uncertain"}, source)
	add("wiring", "wiring_trace", "The record: newest first, and what it does not cover.", "wiring_trace",
		serve(http.MethodGet, "/api/v1/assistant/wiring/trace", ""), map[string]any{"/items/0/domain": "wiring",
			"/items/1/outcome": "allowed", "/coverage/offline_count": 1, "/coverage/ring_wrapped": false}, source)
	add("wiring", "wiring_dry_run", "A dry run: which rules would take a push in; nothing runs.", "wiring_dry_run",
		serve(http.MethodPost, "/api/v1/assistant/wiring/dry-run", `{"event":"PreToolCall","tool_name":"Bash","command":"git push"}`),
		map[string]any{"/executed": false, "/matches/1/action": "ask_owner"}, source)
	add("wiring", "wiring_android", "Enabled computers and the live Android status of the computer queried.", "wiring_android",
		serve(http.MethodGet, "/api/v1/assistant/wiring/android?machine_id=m_example", ""),
		map[string]any{"/source_id": "s_YW5kcm9pZA", "/machines/1": "m_laptop", "/statuses/m_example/state": "locked",
			"/statuses/m_example/ready": false, "/statuses/m_laptop": nil}, source)
}
