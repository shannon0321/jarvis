package hub

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistant"
	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
	"github.com/shannon0321/jarvis/server/internal/assistant/decisions"
	"github.com/shannon0321/jarvis/server/internal/assistant/inbox"
	"github.com/shannon0321/jarvis/server/internal/assistant/inboxview"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/terminalwait"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/conversationlog"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/hub/browserlogin"
	"github.com/shannon0321/jarvis/server/internal/hub/itemframes"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/screen"
	"github.com/shannon0321/jarvis/server/internal/transcript"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

var updateWireSamples = flag.Bool("update", false, "rewrite wire JSON golden fixtures")

// wireUnknownFeature is a flag no client knows: the samples carry it to show that decoders read past one.
const wireUnknownFeature = "example_unknown_feature"

// wireFeatures is the feature list the hello and health samples carry in place of the hub's own (#11022). The real
// list grows with every flag, and exporting it rewrote the shared sample, and conflicted with every other flag in
// flight, each time; TestHelloAndHealthCarryTheHubsFeatures checks the real list instead. A few long-lived flags the
// clients read, from proto.Features and from those the hub adds, then the unknown one.
var wireFeatures = []string{nodeproto.PersonaContracts, "client_ops", proto.FeatureMessageSendState, featureSessionsList, "assistant_views",
	wireUnknownFeature}

type wireExpectation struct {
	Accepted bool           `json:"accepted"`
	Fields   map[string]any `json:"fields"`
}

type wireSample struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Source      []string        `json:"source"`
	FromTest    string          `json:"from_test,omitempty"`
	Derived     bool            `json:"derived,omitempty"`
	Decoder     string          `json:"decoder"`
	HTTPStatus  int             `json:"http_status,omitempty"`
	Input       json.RawMessage `json:"input"`
	Expected    wireExpectation `json:"expected"`
}

// TestWireSamples captures production encoders and handlers, then compares the whole fixture byte for byte.
// Expected fields describe the shared wire fixtures, including the compatibility cases.
func TestWireSamples(t *testing.T) {
	files := wireSamples(t)
	dir := filepath.Join("..", "..", "..", "spec", "fixtures", "wire")
	names := map[string]bool{}
	validName := regexp.MustCompile(`^[a-z][a-z0-9]*(?:_[a-z0-9]+)*$`)
	for file, cases := range files {
		for _, c := range cases {
			if names[c.Name] || !validName.MatchString(c.Name) || len(c.Source) == 0 || c.Description == "" ||
				c.Derived == (c.FromTest != "") || !json.Valid(c.Input) {
				t.Fatalf("invalid fixture metadata: %s", c.Name)
			}
			names[c.Name] = true
		}
		t.Run(file, func(t *testing.T) {
			data, err := json.MarshalIndent(cases, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			data = append(data, '\n')
			path := filepath.Join(dir, file+".json")
			if *updateWireSamples {
				if err := os.MkdirAll(dir, 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, data, 0644); err != nil {
					t.Fatal(err)
				}
			}
			golden, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(golden, data) {
				t.Fatalf("wire golden differs: %s (%v); from server run: go test -count=1 -p 1 ./internal/hub -run '^TestWireSamples$' -update", path, err)
			}
			// Read the committed fixture as consumers do; do not only test the in-memory builders.
			var saved []wireSample
			if err := json.Unmarshal(golden, &saved); err != nil {
				t.Fatal(err)
			}
			for _, c := range saved {
				t.Run(c.Name, func(t *testing.T) { wireDecodeGo(t, c) })
			}
		})
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) == ".json" {
			if _, ok := files[entry.Name()[:len(entry.Name())-5]]; !ok {
				t.Errorf("unregistered wire fixture: %s", entry.Name())
			}
		}
	}
}

func wireDecodeGo(t *testing.T, c wireSample) {
	t.Helper()
	// Compatibility mutations intentionally exercise Swift-only fallback semantics.
	if c.Decoder == "compat_event" || c.Decoder == "compat_session" {
		return
	}
	var target any
	switch c.Decoder {
	case "browser_password_state":
		target = &browserlogin.State{}
	case "browser_credential":
		target = &browserlogin.Credential{}
	case "cli_slash_commands":
		target = &proto.SlashCommandCatalog{}
	case "knowledge_store":
		target = &assistantwire.KnowledgeStoreStatus{}
	case "knowledge_rules":
		target = &assistantwire.KnowledgeRules{}
	case "knowledge_page":
		target = &assistantwire.KnowledgePage{}
	case "wiring":
		target = &assistantwire.Wiring{}
	case "wiring_brick":
		target = &assistantwire.WiringBrick{}
	case "wiring_trace":
		target = &assistantwire.WiringTrace{}
	case "wiring_pause":
		target = &assistantwire.WiringPauseResult{}
	case "wiring_dry_run":
		target = &assistantwire.WiringDryRun{}
	case "wiring_android":
		target = &assistantwire.WiringAndroidStatusResponse{}
	case "inbox_flow":
		target = &assistantwire.InboxFlowSnapshot{}
	case "inbox_flow_runs":
		target = &assistantwire.InboxFlowRuns{}
	case "inbox_view":
		target = &inboxview.Page{}
	case "owner":
		target = &assistantwire.Owner{}
	case "assistant_recovery":
		target = &assistantwire.Recovery{}
	case "assistant_recovery_revert":
		target = &assistantwire.RecoveryRevert{}
	case "todo_decisions":
		target = &struct {
			Decisions []assistant.TodoDecisionView `json:"decisions"`
		}{}
	case "external_decisions":
		target = &struct {
			Decisions []decisions.Decision `json:"decisions"`
		}{}
	case "todo_rows":
		target = &struct {
			Rows []assistantwire.TodoRows `json:"rows_v1"`
		}{}
	case "todo_dependencies":
		target = &assistantwire.TodoSummary{}
	case "todo_supervision_attribution":
		target = &struct {
			Todo struct {
				assistant.Todo
				View assistantwire.TodoSummary `json:"view"`
			} `json:"todo"`
			assistantwire.TodoItemDetail
		}{}
	case "todo_supervision", "todo_relations":
		target = &struct {
			Todos []assistant.Todo `json:"todos"`
		}{}
	case "sessions":
		target = &struct {
			Sessions []proto.Session `json:"sessions"`
		}{}
	case "machines":
		target = &struct {
			Machines []proto.Machine `json:"machines"`
		}{}
	case "items", "items_after", "items_range":
		target = &struct {
			Items []proto.Item `json:"items"`
			itemSpan
		}{}
	case "user_input_index":
		target = &proto.UserInputIndex{}
	case "interactions":
		target = &struct {
			Interactions []proto.Interaction `json:"interactions"`
		}{}
	case "rows_page":
		target = &proto.RowsPage{}
	case "room_row":
		target = &assistantwire.RoomRow{}
	case "room_lines":
		target = &assistantwire.RoomLines{}
	case "room_invitation":
		target = &assistantwire.RoomInvitationText{}
	case "room_create":
		target = &assistantwire.RoomCreate{}
	case "room_invitation_code":
		target = &assistantwire.RoomInvitation{}
	case "room_task_list":
		target = &assistantwire.RoomTaskList{}
	case "room_task_detail":
		target = &assistantwire.RoomTaskDetail{}
	case "room_sync":
		target = &assistantwire.RoomSync{}
	case "queue_edit":
		target = &proto.QueueEdit{}
	case "tier_context":
		target = &assistantwire.TierContextReceipt{}
	case "launcher_models":
		target = &proto.LauncherModels{}
	case "inbox":
		target = &struct {
			Items []inbox.InboxItem `json:"items"`
		}{}
	case "event":
		var event struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(c.Input, &event); err != nil {
			t.Fatalf("%s: %v", c.Name, err)
		}
		switch event.Type {
		case assistantwire.SessionRolloverEvent:
			target = &proto.SessionRolloverWire{}
		case "rows":
			target = &proto.RowsFrame{}
		case "text_patch":
			target = &proto.SessionTextPatch{}
		case "delta":
			target = &proto.SessionTextDelta{}
		case proto.EventTurnStarted, proto.EventTurnEnded:
			target = &proto.TurnBoundary{}
		}
		if target != nil {
			break
		}
		target = &struct {
			Type        string             `json:"type"`
			Items       []proto.Item       `json:"items"`
			Sessions    []proto.Session    `json:"sessions"`
			Machines    []proto.Machine    `json:"machines"`
			Interaction *proto.Interaction `json:"interaction"`
			Revs        map[string]int64   `json:"revs"`
			itemSpan
		}{}
	default:
		target = &map[string]any{}
	}
	if err := json.Unmarshal(c.Input, target); err != nil {
		t.Fatalf("%s: %v", c.Name, err)
	}
}

// rowsWireSamples is one app's story with the pushed rows, in the order its socket has it: web/src/lib/rows replays it.
func rowsWireSamples(t *testing.T, add func(file, name, description, decoder string, input json.RawMessage, fields map[string]any, sources ...string)) {
	t.Helper()
	const sources = "server/internal/hub/syncrows; AGENTS/protocol/protocol.md: Changed rows"
	h := newTestHub(t)
	h.events = &eventLog{stream: "example-stream", seq: 40}
	c := rowsApp(h, true)
	row := func(id, title string) proto.Row {
		raw, _ := json.Marshal(map[string]any{"id": id, "title": title, "created_at": "2026-01-02T03:04:05Z"})
		return proto.Row{ID: id, Row: raw}
	}
	hello := func(c *client, after int64) json.RawMessage {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.helloLocked(c, map[string]any{"type": "hello", "features": []string{proto.FeatureRows}}, "example-stream", after, after > 0)
		return wireReceive(t, c)
	}
	put := func(owner string, p assistantwire.RowsPut) assistantwire.RowsPutResult {
		p.Kind = proto.RowsTodo
		out, err := h.rowRelay().Put(owner, p)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	add("rows", "rows_hello_empty", "The hub just started: no set is complete yet, which says nothing about the rows the app has.", "event",
		hello(c, 0), map[string]any{"/rows/sets": []any{}, "/rows/legacy": []any{}, "/event_seq": 40}, sources)
	first := put("assistant", assistantwire.RowsPut{Full: true, Rows: []proto.Row{row("todo_a", "First"), row("todo_b", "Second")}})
	add("rows", "rows_ready", "A manager reported all of a set: the app compares digests and reads it when they differ.", "event",
		wireReceive(t, c), map[string]any{"/kind": "todo", "/scope": "assistant", "/ready": true, "/digest": first.Digest, "/rows": nil}, sources)
	w := httptest.NewRecorder()
	h.rowsRoute(w, httptest.NewRequest("GET", "/api/v1/rows?set=todo/assistant", nil))
	var page proto.RowsPage
	if err := json.Unmarshal(wireBody(t, w, http.StatusOK), &page); err != nil || len(page.Sets) != 1 {
		t.Fatalf("page: %+v (%v)", page, err)
	}
	slices.SortFunc(page.Sets[0].Rows, func(a, b proto.Row) int { return strings.Compare(a.ID, b.ID) }) // sent in no order
	raw, _ := json.Marshal(page)
	add("rows", "rows_page", "GET /api/v1/rows answers whole sets, as of the event number it names.", "rows_page",
		raw, map[string]any{"/event_seq": 41, "/sets/0/digest": first.Digest, "/sets/0/rows/0/id": "todo_a"}, sources)
	second := put("assistant", assistantwire.RowsPut{Base: first.Digest, Rows: []proto.Row{row("todo_a", "First, edited"), row("todo_c", "Third")}, Gone: []string{"todo_b"}})
	add("rows", "rows_change", "The changed rows themselves, from one digest to the next.", "event",
		wireReceive(t, c), map[string]any{"/base": first.Digest, "/digest": second.Digest, "/gone/0": "todo_b", "/rows/1/row/title": "Third"}, sources)
	third := put("assistant", assistantwire.RowsPut{Base: second.Digest, Gone: []string{"todo_c"}}) // the app is away
	_ = wireReceive(t, c)
	add("rows", "rows_hello_replay", "The app reconnects where it was: what it missed of the set follows.", "event",
		hello(c, 42), map[string]any{"/rows/sets/0/replay": true, "/rows/sets/0/digest": third.Digest, "/event_seq": 43}, sources)
	add("rows", "rows_replay", "What the app missed, without an event number.", "event",
		wireReceive(t, c), map[string]any{"/replay": true, "/digest": third.Digest, "/gone/0": "todo_c", "/event_seq": nil}, sources)
	h.rowRelay().Managers([]string{"older"})
	add("rows", "rows_legacy", "A manager that sends no rows joined: these kinds are read the old way.", "event",
		wireReceive(t, c), map[string]any{"/legacy": []any{"todo", "decision", "pairing", "room", "reaction"}}, sources)
	h.rowRelay().Managers(nil)
	add("rows", "rows_legacy_over", "It left: every kind is pushed again.", "event",
		wireReceive(t, c), map[string]any{"/legacy": []any{}}, sources)
	h.rowRelay().Forget("assistant")
	add("rows", "rows_off", "The owner is gone, and its rows with it.", "event",
		wireReceive(t, c), map[string]any{"/off": true, "/kind": "todo", "/scope": "assistant"}, sources)
}

func wireSamples(t *testing.T) map[string][]wireSample {
	t.Helper()
	files := map[string][]wireSample{}
	add := func(file, name, description, decoder string, input json.RawMessage, fields map[string]any, sources ...string) {
		files[file] = append(files[file], wireSample{Name: name, Description: description, Source: sources,
			Derived: true, Decoder: decoder, Input: input, Expected: wireExpectation{Accepted: true, Fields: fields}})
	}
	httpJSON := func(v any) json.RawMessage {
		w := httptest.NewRecorder()
		writeJSON(w, v)
		return wireBody(t, w, http.StatusOK)
	}
	add("browser_login", "browser_password_state", "Sign-in methods available to a browser.", "browser_password_state",
		httpJSON(browserlogin.State{PasswordLoginEnabled: true}), map[string]any{"/password_login_enabled": true, "/connection_password_enabled": false},
		"server/internal/hub/browserlogin/login.go")
	add("browser_login", "browser_credential", "A browser receives its own device credential.", "browser_credential",
		httpJSON(browserlogin.Credential{ID: "dev_example", Token: "jd_example"}), map[string]any{"/id": "dev_example", "/token": "jd_example"},
		"server/internal/hub/browserlogin/login.go")
	add("knowledge_store", "knowledge_store_status", "A redacted Git knowledge mount reports its mode and index counts.", "knowledge_store",
		httpJSON(assistantwire.KnowledgeStoreStatus{Mode: "remote", Mounted: true, GitRepo: true, Branch: "knowledge", Sync: "up_to_date", Documents: 3, Chunks: 7, Revision: "example-revision"}),
		map[string]any{"/mounted": true, "/mode": "remote", "/documents": 3}, "server/internal/assistantwire/knowledge.go")
	add("knowledge_store", "knowledge_rules", "The owner's standing rules, in force and ended, as Settings lists them.", "knowledge_rules",
		httpJSON(assistantwire.KnowledgeRules{
			Rules: []assistantwire.KnowledgeRule{{Page: "knowledge/entities/decisions/example-rule.md", Rule: "Delete before you add.", Scope: "global",
				Since: "2026-01-02", Quotes: []string{"“delete before you add”"}}},
			Ended: []assistantwire.KnowledgeRule{{Page: "knowledge/entities/decisions/example-repo-rule.md", Rule: "Keep the sidebar grouped.",
				Scope: "repo:example", Since: "2026-01-01", Until: "2026-01-31"}}}),
		map[string]any{"/rules/0/applies_to": "global", "/ended/0/until": "2026-01-31"}, "server/internal/assistantwire/knowledge.go")
	add("knowledge_store", "knowledge_page", "A single knowledge page opened by its logical ref, without repository or filesystem paths.", "knowledge_page",
		httpJSON(assistantwire.KnowledgePage{Ref: "qa:example-memory", Title: "Example memory", Summary: "示例摘要 Example summary.",
			Domain: "tooling", Category: "问答记忆", Kind: "qa", LastConfirmed: "2026-01-02", Text: "# Example memory\n\nBody.\n"}),
		map[string]any{"/ref": "qa:example-memory", "/category": "问答记忆", "/kind": "qa"}, "server/internal/assistantwire/knowledge.go")
	recoveryAt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	onProbation := assistantwire.Recovery{Current: assistantwire.MainSetup{Launcher: "example-new", Model: "example-model", Effort: "high", MachineID: "m_example"},
		LastKnownGood: &assistantwire.MainGoodSetup{MainSetup: assistantwire.MainSetup{Launcher: "example-old", MachineID: "m_example"}, At: recoveryAt},
		Probation:     &assistantwire.MainProbation{Key: "assistant.launcher", Since: recoveryAt.Add(time.Hour)}, CanRevert: true}
	add("assistant_recovery", "assistant_recovery_probation", "The main conversation runs on a changed setup on probation, with a last known good one to go back to.",
		"assistant_recovery", httpJSON(onProbation), map[string]any{"/current/launcher": "example-new", "/current/machine_id": "m_example",
			"/last_known_good/launcher": "example-old", "/last_known_good/at": "2026-01-02T03:04:05Z", "/probation/key": "assistant.launcher",
			"/probation/since": "2026-01-02T04:04:05Z", "/can_revert": true}, "server/internal/assistantwire/recovery.go")
	add("assistant_recovery", "assistant_recovery_none", "A new main conversation: nothing known good yet and nothing on probation.", "assistant_recovery",
		httpJSON(assistantwire.Recovery{Current: assistantwire.MainSetup{Launcher: "example-new", MachineID: "m_example"}}),
		map[string]any{"/last_known_good": nil, "/probation": nil, "/can_revert": false}, "server/internal/assistantwire/recovery.go")
	add("assistant_recovery", "assistant_recovery_reverted", "The owner went back to the last known good setup.", "assistant_recovery_revert",
		httpJSON(assistantwire.RecoveryRevert{Reverted: true, Recovery: assistantwire.Recovery{Current: onProbation.LastKnownGood.MainSetup,
			LastKnownGood: onProbation.LastKnownGood}}), map[string]any{"/reverted": true, "/recovery/current/launcher": "example-old",
			"/recovery/can_revert": false}, "server/internal/assistantwire/recovery.go")
	add("launcher_models", "tier_context_saved", "A tier save confirms only the requested override.", "tier_context",
		httpJSON(assistantwire.TierContextReceipt{Profile: "daily", Tier: "review", Policy: proto.ContextPolicy{AutoCompactTokens: new(200000)}}),
		map[string]any{"/profile": "daily", "/tier": "review", "/context_policy/auto_compact_tokens": 200000}, "server/internal/assistant/models_routes.go: updateTierSettings")
	add("launcher_models", "normalized_effort_catalog", "A node advertises an ordered model catalog with effort choices and compatible native IDs.", "launcher_models",
		httpJSON(proto.LauncherModels{Agent: "example", DisplayName: "Example launcher", CatalogOrder: true, SupportsStartEffort: true, AllowTypedModel: new(false), CatalogFingerprint: "0123456789abcdef0123456789abcdef", Models: []proto.AgentModel{
			{ID: "example-low", Name: "Example model", CompactName: "Example", Family: "example", Speeds: []string{"standard", "fast"}, Efforts: []string{"low", "high"}, DefaultEffort: "low",
				Aliases: []string{"example-high"}, Variants: map[string]string{"low": "example-low", "high": "example-high"}},
			{ID: "secondary", Name: "Secondary", Secondary: true},
		}}),
		map[string]any{"/catalog_order": true, "/display_name": "Example launcher", "/models/0/family": "example", "/models/0/compact_name": "Example",
			"/models/0/speeds/1": "fast", "/models/0/variants/high": "example-high", "/models/1/secondary": true, "/allow_typed_model": false, "/catalog_fingerprint": "0123456789abcdef0123456789abcdef"},
		"server/internal/proto/launcher.go: LauncherModels")
	ws := func(v any) json.RawMessage {
		c := &client{out: make(chan []byte, 1)}
		c.sendJSON(v)
		return wireReceive(t, c)
	}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	wiringWireSamples(t, add, now)
	add("inbox_flow", "inbox_flow_snapshot", "What became of the items that arrived in the last day, each counted in one bucket.", "inbox_flow",
		httpJSON(assistantwire.InboxFlowSnapshot{Since: now.Add(-24 * time.Hour), Received: 6, Muted: 1, Waiting: 1, Delivered: 2, Attention: 1, Unrouted: 1}),
		map[string]any{"/received": 6, "/muted": 1, "/unrouted": 1}, "server/internal/assistantwire/inbox_consumers.go")
	add("inbox_flow", "inbox_flow_runs", "A rule's latest deliveries, newest first: one delivered to the main conversation, one refused.", "inbox_flow_runs",
		httpJSON(assistantwire.InboxFlowRuns{Runs: []assistantwire.InboxDeliverySummary{
			{RuleID: assistantwire.InboxRuleDeliverToMain, ItemID: "http:00112233445566778899aabbccddeeff", Version: "0011223344556677",
				RunID: "http-inbox-00112233445566778899aabbccddeeff", State: assistantwire.InboxDeliveryDelivered,
				Ref: "session:m_example/s_example", NotBefore: now, CreatedAt: now, FinishedAt: &now},
			{RuleID: assistantwire.InboxRuleDeliverToMain, ItemID: "http:ffeeddccbbaa99887766554433221100", Version: "ffeeddccbbaa9988",
				RunID: "http-inbox-ffeeddccbbaa99887766554433221100", State: assistantwire.InboxDeliveryFailed,
				Error: "no main conversation is configured", NotBefore: now, CreatedAt: now, FinishedAt: &now},
		}}),
		map[string]any{"/runs/0/state": "delivered", "/runs/0/ref": "session:m_example/s_example", "/runs/1/state": "failed"},
		"server/internal/assistant/inboxconsumers/view.go")
	add("inbox_flow", "inbox_view_deliveries", "A listed item carries what handled the version it holds, and the flow line while a rule runs or is paused.", "inbox_view",
		httpJSON(inboxview.Page{Items: []inboxview.Item{{ID: "http:00112233445566778899aabbccddeeff", Source: "ci-alerts", Sender: "CI Bot",
			Title: "Build failed", Preview: "Step test exited with code 1.…", More: true, State: inboxview.StateOpen, StartedAt: now, UpdatedAt: now,
			Deliveries: []assistantwire.InboxDeliverySummary{{RuleID: assistantwire.InboxRuleOwnerSend, ItemID: "http:00112233445566778899aabbccddeeff",
				Version: "0011223344556677", RunID: "inbox-run-00112233445566778899aabbccddeeff", State: assistantwire.InboxDeliveryPending,
				Error: "the computer is offline", NotBefore: now.Add(time.Minute), CreatedAt: now}}}},
			Counts:      map[string]int{"open": 1, "handled": 0, "archived": 0, "all": 1},
			FlowSummary: &assistantwire.InboxFlowSummary{ActiveRules: 2, PausedRules: 1, Attention: 1}}),
		map[string]any{"/items/0/more": true, "/items/0/deliveries/0/state": "pending", "/flow_summary/paused_rules": 1},
		"server/internal/assistant/inboxview/domain.go")
	stamp := now.Format(time.RFC3339)
	const checkpoint = "rov_0123456789abcdef"
	brief := &proto.MessageSource{Kind: proto.SourceRollover, TurnID: checkpoint}
	rotation := &proto.SessionHandoff{Checkpoint: checkpoint, At: stamp, Reason: "automatic rollover at 100% (800000/800000 tokens)", ContextPercent: 100, FromSegment: "source", ToSegment: checkpoint, Watermark: 42, Sections: []proto.HandoffSection{{Key: "notes", Text: "Check the result."}}}
	rotationItems := []proto.Item{
		{ID: "segment:source:request", Seq: 41, Role: "user", Kind: proto.KindText, ClientMsgID: "segment-once:" + checkpoint,
			Text: prompts.MessageSourceText(prompts.RenderSessionRolloverRequest(checkpoint, "English"), brief)},
		{ID: "segment:source:confirmation", Seq: 42, Role: "assistant", Kind: proto.KindText, Text: "Handoff saved."},
		{ID: "segment:" + checkpoint + ":resume", Seq: 43, Role: "user", Kind: proto.KindText, ClientMsgID: "segment-once:review",
			Text: prompts.MessageSourceText("Review the result.", &proto.MessageSource{Kind: proto.SourceSupervision, TurnID: "review"}), Receipt: &proto.TranscriptReceipt{Handoff: rotation}},
	}
	add("items", "items_rollover", "The request is private. A queued review carries the committed boundary.", "items",
		httpJSON(itemframes.Page{Items: (&Hub{}).withInjected(rotationItems)}), map[string]any{"/items/0/source/kind": proto.SourceRollover, "/items/0/source/turn_id": checkpoint,
			"/items/2/source/kind": proto.SourceSupervision, "/items/2/receipt/handoff/checkpoint": checkpoint}, "server/internal/assistant/main_handover.go: RequestBrief")
	handoff := &proto.SessionHandoff{Checkpoint: "rov_abc", At: stamp, Reason: "context", ContextPercent: 94, FromSegment: "source", ToSegment: "rov_abc", Watermark: 42, Sections: []proto.HandoffSection{{Key: "notes", Text: "12% remains"}}}
	add("item_events", "session_rollover", "A logical handoff preserves the public address.", "event", ws(proto.SessionRolloverWire{Type: assistantwire.SessionRolloverEvent, MachineID: "m1", Conversation: "s1", FromSessionID: "s1", ToSessionID: "s1", Auto: true, At: stamp, SegmentPending: true, RolloverID: handoff.Checkpoint, Handoff: handoff}), map[string]any{"/handoff/context_percent": 94, "/type": "session_rollover"}, "server/internal/assistant/rollover/domain.go: executeCutover")
	receipt := proto.Item{ID: "segment:rov_abc:resume", Seq: 43, Role: "user", Kind: proto.KindText, FullSize: 9000, Stored: &proto.StoredItem{SourceBytes: 9000, MachineID: "m1", SessionID: "s1", ItemID: "segment:rov_abc:resume", History: "example"}, Receipt: &proto.TranscriptReceipt{Handoff: handoff, Decisions: []proto.ResumedDecision{{ID: "odc_example", Question: "Release?", ActionID: "hold", Answer: "Wait", Note: "Check first", Evidence: []string{"Review pending"}, TodoID: "todo_example", Status: "completed", ResolvedAt: stamp, ClosedAt: stamp}}}, Injected: &proto.Injected{Kind: "system", State: "decision_resumed", Line: "Decision closed"}}
	add("items", "items_continuity", "A clipped prompt has complete positions and independent display metadata.", "items", httpJSON(itemframes.Page{Items: (&Hub{}).withInjected([]proto.Item{receipt})}), map[string]any{"/items/0/injected/decisions/0/answer": "Wait", "/items/0/receipt/handoff/checkpoint": "rov_abc", "/items/0/stored/complete": false, "/partial": nil}, "server/internal/hub/injected.go: withInjected")
	// One answer sent on for Main to act on, taken into its running turn, and two it goes on with; one of them went to an Agent alone.
	answers := []proto.ResumedDecision{{ID: "odc_logs", Question: "Open the logs?", ActionID: "approve", Answer: "Approve for a week", TodoID: "todo_example", ResolvedAt: stamp},
		{ID: "odc_port", Question: "Which port?", ActionID: "o1", Answer: "8080", Note: "Behind the proxy", TodoID: "todo_example", Status: "completed", ResolvedAt: stamp, ClosedAt: stamp},
		{ID: "odc_day", Question: "Which day?", ActionID: "__custom__", Answer: "Friday, after lunch", Status: "completed", ResolvedAt: stamp, ClosedAt: stamp}}
	told := []proto.Item{
		{ID: "entry_pointer#0", Seq: 12, TS: now, Role: "user", Kind: proto.KindText, Queued: true, ClientMsgID: "dcd_example", Receipt: &proto.TranscriptReceipt{Decisions: answers[:1]},
			Text: prompts.RenderDecisionWake(prompts.DecisionDispatchWake, prompts.RenderDecisionDispatch([]prompts.DecisionPointer{{ID: "odc_logs", Action: "approve"}}))},
		{ID: "entry_answer#0", Seq: 20, TS: now, Role: "user", Kind: proto.KindText, ClientMsgID: "dcr_odc_day_1", Receipt: &proto.TranscriptReceipt{Decisions: answers[1:]},
			Text: prompts.RenderDecisionWake(prompts.DecisionResumeWake, prompts.RenderDecisionAnswered(prompts.DecisionAnswered{ID: "odc_day", Question: "Which day?", Answer: "Friday, after lunch", Custom: true}))}}
	add("items", "items_answered_decisions", "What the owner decided, with each question and its answer: the model's text alone names no more than ids.", "items", httpJSON(itemframes.Page{Items: (&Hub{}).withInjected(told)}),
		map[string]any{"/items/0/queued": true, "/items/0/injected/state": "decision", "/items/0/injected/decisions/0/question": "Open the logs?", "/items/0/injected/decisions/0/status": nil,
			"/items/1/injected/state": "decision_resumed", "/items/1/injected/decisions/0/note": "Behind the proxy", "/items/1/injected/decisions/1/answer": "Friday, after lunch"},
		"server/internal/hub/injected.go: withInjected", "server/internal/assistant/decisions/resume.go: answerTo", "AGENTS/protocol/protocol.md: Messages injected by Persona")
	h := &Hub{version: "fixture-version", cfg: &Config{Name: "家里"}} // a fixed name, not this machine's
	h.public.id = "00000000-0000-4000-8000-000000000001"            // fixed, like the times
	hello := h.hello()
	// Replace the random client ID, and the hub's feature list with the samples' fixed one (wireFeatures), leaving
	// every other protocol field from hello intact.
	hello["client_id"] = "000000000001"
	if got, _ := hello["features"].([]string); !slices.Equal(got, h.features()) {
		t.Fatalf("hello no longer carries features() under features: %v", hello["features"])
	}
	hello["features"] = wireFeatures
	add("connection", "hello_features", "The hello lists the hub's features; the sample carries a fixed list with one flag no client knows, which decoders keep reading past.", "event", ws(hello),
		map[string]any{"/type": "hello", "/features": wireFeatures}, "server/internal/hub/hello.go: Hub.hello", "server/internal/hub/hello_features_test.go: TestHelloAndHealthCarryTheHubsFeatures",
		"AGENTS/protocol/protocol.md: Health check and feature flags")
	w := httptest.NewRecorder()
	healthReq := httptest.NewRequest("GET", "/api/v1/health", nil)
	healthReq.RemoteAddr = "127.0.0.1:1234" // from the LAN, where version and features are shown
	h.health(w, healthReq)
	// The same swap in the body /health wrote; the other keys keep the bytes it gave them.
	var health map[string]json.RawMessage
	if err := json.Unmarshal(wireBody(t, w, 200), &health); err != nil {
		t.Fatal(err)
	}
	var healthFeatures []string
	if err := json.Unmarshal(health["features"], &healthFeatures); err != nil || !slices.Equal(healthFeatures, h.features()) {
		t.Fatalf("health no longer carries features() under features: %s", health["features"])
	}
	health["features"], _ = json.Marshal(wireFeatures)
	add("connection", "health_features", "A trusted /health lists the same features as the hello; the sample carries the same fixed list.", "health", httpJSON(health),
		map[string]any{"/ok": true, "/version": "fixture-version", "/features": wireFeatures}, "server/internal/hub/hello.go: Hub.health",
		"server/internal/hub/hello_features_test.go: TestHelloAndHealthCarryTheHubsFeatures", "AGENTS/protocol/protocol.md: Health check and feature flags")
	add("connection", "revs_changed_sessions", "版本事件只携带发生变化的会话及其版本。", "event",
		ws(map[string]any{"type": "revs", "machine_id": "m1", "revs": map[string]int64{"s1": 120, "s2": 7}}),
		map[string]any{"/type": "revs", "/machine_id": "m1", "/revs": map[string]int64{"s1": 120, "s2": 7}},
		"server/internal/hub/machine.go: Machine.onEvent")
	files["connection"][2].Derived = false
	files["connection"][2].FromTest = "SyncEventTests.decodesRevs"

	rowsWireSamples(t, add)
	roomWireSamples(add, httpJSON)
	add("todos", "todo_agent_lifecycle", "Agent activity uses a string revision cursor, carries a coverage gap without a business outcome, and a background run names its turn and activity class.", "todo_lifecycle",
		httpJSON(proto.LifecyclePage{Events: []proto.LifecycleEvent{{
			Revision: 42, Machine: "example-host", Todo: "example-todo", Received: now, Confidence: "observed",
			LifecycleObservation: proto.LifecycleObservation{Kind: proto.LifecycleGap, At: now,
				Source: "coverage", Ref: proto.LifecycleRef("example-stream"), Outcome: "queue_overflow"},
		}, {
			Revision: 41, Machine: "example-host", Todo: "example-todo", Received: now, Confidence: "observed",
			LifecycleObservation: proto.LifecycleObservation{Session: "example-session", Kind: proto.LifecycleBackgroundEnded, At: now,
				Source: "inventory", Ref: proto.LifecycleRef("example-task"), Turn: proto.LifecycleRef("example-turn"),
				Outcome: "failed", Activity: "test"},
		}}, Next: 41}),
		map[string]any{"/events/0/revision": "42", "/events/0/kind": "coverage.gap", "/events/1/turn_id": proto.LifecycleRef("example-turn"),
			"/events/1/activity": "test", "/next": "41"},
		"server/internal/proto/work.go: LifecyclePage", "server/internal/assistant/lifecycle/routes.go: Domain.serve")

	add("todos", "todo_dependency_view", "The view carries task dependencies in both directions and counts subtasks.", "todo_dependencies",
		httpJSON(assistantwire.TodoSummary{
			Phase: assistantwire.TodoPhaseWaiting, Section: assistantwire.TodoListSectionWaiting,
			Reason: assistantwire.TodoReasonQueued, NextActor: assistantwire.TodoNextActorSystem,
			WaitingOn: []assistantwire.TodoDependency{{ID: "todo_a", Title: "Build", Parent: "Example release"}},
			Unblocks:  []assistantwire.TodoDependency{{ID: "todo_c", Title: "Verify rollout"}},
			Steps:     &assistantwire.TodoStepCount{Done: 1, Total: 3, Running: 1, Queued: 1},
		}), map[string]any{"/waiting_on/0/id": "todo_a", "/unblocks/0/id": "todo_c", "/steps/queued": 1},
		"server/internal/assistantwire/todo_view_gen.go: TodoSummary")
	add("todos", "todo_rows_v1", "A manager identifies the ordered rows retained after a delta.", "todo_rows",
		httpJSON(map[string]any{"todos": []assistant.Todo{}, "rows_v1": []assistantwire.TodoRows{{Manager: "assistant", Revision: "rev2", Base: "rev1", Order: []string{"todo_a"}}}}),
		map[string]any{"/rows_v1/0/base": "rev1", "/rows_v1/0/order/0": "todo_a"}, "server/internal/assistantwire/todo_rows.go: TodoRows")
	add("todos", "todo_explicit_relations", "Explicit related to-dos carry reciprocal IDs and older rows can omit the field.", "todo_relations",
		httpJSON(map[string]any{"todos": []assistant.Todo{
			{ID: "todo_a", Title: "Example build", RelatedIDs: []string{"todo_b"}},
			{ID: "todo_b", Title: "Example rollout", RelatedIDs: []string{"todo_a"}},
			{ID: "todo_c", Title: "Independent work"},
		}}), map[string]any{"/todos/0/related_ids": []string{"todo_b"}, "/todos/1/related_ids": []string{"todo_a"}},
		"server/internal/assistant/todos.go: Todo")
	type todoLaunchSample struct {
		assistant.Todo
		assistantwire.TodoLaunchProjection
	}
	add("todos", "todo_prerequisite_launch", "A to-do waiting for dependencies carries their IDs, while a claimed launch is shown as starting only during a live attempt.", "todo_launch",
		httpJSON(map[string]any{"todos": []todoLaunchSample{
			{Todo: assistant.Todo{ID: "todo_verify", Title: "Verify the build", After: []string{"todo_build"}},
				TodoLaunchProjection: assistantwire.TodoLaunchProjection{LaunchState: assistantwire.TodoLaunchWaiting, PrerequisiteBlockers: []string{"todo_build"}}},
			{Todo: assistant.Todo{ID: "todo_package", Title: "Package the build", After: []string{"todo_build"}},
				TodoLaunchProjection: assistantwire.TodoLaunchProjection{LaunchState: assistantwire.TodoLaunchStarting, PrerequisiteBlockers: []string{}}},
		}}), map[string]any{"/todos/0/launch_state": "waiting_prerequisites", "/todos/0/prerequisite_blockers": []string{"todo_build"},
			"/todos/1/launch_state": "starting", "/todos/1/prerequisite_blockers": []string{}}, "server/internal/assistantwire/todo_launch.go: TodoLaunchProjection")
	add("todos", "todo_supervision_runs", "A pinned to-do shows completed supervision runs with a summary and the start of its current run.", "todo_supervision",
		httpJSON(map[string]any{"todos": []assistant.Todo{{ID: "example-todo", Title: "Example to-do", PinnedAt: &now,
			Supervision: &assistant.Supervision{Supervisor: "example-host/example-supervisor", ControlPhase: "waiting_external",
				Runs: []assistant.SupervisionRun{{At: now, DurationMs: 18400, Signals: []string{"worker_stopped", "spec_updated"}, Summary: supervision.RunSummary{Action: "scheduled_check", Detail: "Check the sample build."}}}, RunStartedAt: new(now.Add(time.Minute)), RunStartedSignals: []string{"check_due"}},
		}}}), map[string]any{"/todos/0/supervision/runs/0/at": now, "/todos/0/supervision/runs/0/duration_ms": 18400,
			"/todos/0/supervision/control_phase": "waiting_external", "/todos/0/supervision/run_started_at": now.Add(time.Minute), "/todos/0/supervision/runs/0/signals/1": "spec_updated", "/todos/0/supervision/run_started_signals/0": "check_due",
			"/todos/0/pinned_at": now, "/todos/0/supervision/runs/0/summary/detail": "Check the sample build."}, "server/internal/assistant/supervise.go: Supervision")
	add("todos", "todo_execution_pause", "A task reports an owner-gated pause with its session and generation.", "todo_supervision",
		httpJSON(map[string]any{"todos": []assistant.Todo{{ID: "example-task",
			Supervision: &assistant.Supervision{ControlPhase: "waiting_human", ExecutionPauses: []assistantwire.ExecutionPause{
				{Machine: "example-host", Session: "example-worker", At: now, Count: 8, Limit: 8},
			}},
		}}}), map[string]any{"/todos/0/supervision/execution_pauses/0/session_id": "example-worker",
			"/todos/0/supervision/execution_pauses/0/count": 8}, "server/internal/assistantwire/execution.go: ExecutionPause")
	for _, c := range []struct {
		name string
		by   assistantwire.TodoConversationRef
	}{
		{"todo_main_acceptance", assistantwire.TodoConversationRef{ConversationID: "main", IsMain: true}},
		{"todo_scheduled_acceptance", assistantwire.TodoConversationRef{ConversationID: "scheduled-audit", MachineID: "example-host", Title: "Nightly report audit"}},
	} {
		const criterion = "The report includes a total"
		verdict := assistantwire.TodoVerdict{At: now, Kind: assistantwire.TodoVerdictKindVerified, Final: true, Criteria: []int{1},
			By: assistantwire.TodoActor{Kind: assistantwire.TodoActorKindPersona, Conversation: &c.by}}
		add("todos", c.name, "Task detail names the conversation that accepted the task and checked its criterion.", "todo_supervision_attribution",
			httpJSON(map[string]any{
				"todo": struct {
					assistant.Todo
					View assistantwire.TodoSummary `json:"view"`
				}{
					Todo: assistant.Todo{ID: "todo_audit", Title: "Audit the report", CreatedAt: now.Add(-time.Hour), UpdatedAt: now, DoneAt: &now, DoneBy: "review",
						Agents: []assistant.TodoAgent{{MachineID: "example-host", SessionID: "example-worker", LinkedAt: now.Add(-time.Hour), ReleasedAt: &now}},
						Supervision: &assistant.Supervision{Supervisor: c.by.ConversationID, State: "accepted", DoneWhen: []string{criterion},
							Criteria: []managerstore.TodoCriterion{{Criterion: criterion, State: "met", At: &now, By: "supervisor:" + c.by.ConversationID, Evidence: "The total matches the report."}}}},
					View: assistantwire.TodoSummary{Phase: assistantwire.TodoPhaseDone, Section: assistantwire.TodoListSectionDone, Reason: assistantwire.TodoReasonCompleted, SupervisingConversation: &c.by},
				},
				"supervision": assistantwire.TodoSupervisionLog{Verdict: &verdict, Log: []assistantwire.TodoVerdict{verdict},
					CriterionConversations: map[string]assistantwire.TodoConversationRef{criterion: c.by}},
			}), map[string]any{"/todo/view/supervising_conversation/is_main": c.by.IsMain, "/supervision/verdict/by/conversation/conversation_id": c.by.ConversationID,
				"/supervision/criterion_conversations/The report includes a total/is_main": c.by.IsMain},
			"server/internal/assistantwire/todo_view_gen.go: TodoItemDetail and TodoSummary")
	}
	add("todos", "todo_conditions", "Task cards show safe observations and resource grants in FIFO order.", "todo_conditions",
		httpJSON(map[string]any{"todos": []assistant.Todo{{ID: "todo_build", Title: "Build the example",
			Supervision: &assistant.Supervision{ControlPhase: "waiting_external"},
			Conditions: &assistantwire.TaskConditions{
				Watches: []assistantwire.WatchSummary{{ID: "watch_build", Kind: "event", State: "waiting", Observation: "running", Deadline: now.Add(time.Hour)}},
				Leases: []assistantwire.LeaseSummary{
					{ID: "lease_tests", Key: "test-output", Mode: "shared", State: "held", SessionID: "example-reader", ExpiresAt: now.Add(time.Minute), Fence: 7},
					{ID: "lease_build", Key: "test-output", Mode: "exclusive", State: "waiting", SessionID: "example-builder", TodoID: "todo_build", Position: 1},
				},
			},
		}}}), map[string]any{"/todos/0/conditions/watches/0/observation": "running", "/todos/0/conditions/leases/1/position": 1},
		"server/internal/assistantwire/conditions.go: TaskConditions")
	add("todos", "todo_supervisor_pending", "A Main-routed task awaiting automatic supervision has an optional pending flag.", "todo_supervision",
		httpJSON(map[string]any{"todos": []assistant.Todo{{ID: "example-pending", Title: "Example queued review",
			SupervisorPending: true, Supervision: &assistant.Supervision{Supervisor: "example-main"}},
			{ID: "example-explicit", Title: "Example manual review", Supervision: &assistant.Supervision{Supervisor: "example-main", SupervisorSource: "explicit"}},
			{ID: "example-asked", Title: "Example supervised review", Supervision: &assistant.Supervision{Supervisor: "example-main", AutoSupervisor: true}},
		}}), map[string]any{"/todos/0/supervisor_pending": true, "/todos/1/supervision/supervisor_source": "explicit", "/todos/2/supervision/auto_supervisor": true},
		"server/internal/assistant/todos.go: Todo")
	supervised := func(state string) *assistant.Supervision {
		v := &assistant.Supervision{Supervisor: "example-host/example-supervisor"}
		if state != "" {
			v.State, v.Reviews = state, []assistant.TaskReview{{At: now, Verdict: state, Reviewer: "example-host/example-supervisor"}}
		}
		return v
	}
	add("todos", "todo_supervisor_choice", "A request whose supervisor Agent was chosen: its row carries the choice and the Agent, and each subtask's ledger names who supervises it now.", "todo_supervision",
		httpJSON(map[string]any{"todos": []assistant.Todo{
			{ID: "todo_release", Title: "Example release", SupervisorChoice: "agent",
				Agents: []assistant.TodoAgent{{MachineID: "example-host", SessionID: "example-supervisor", Source: "leader", LinkedAt: now}}},
			{ID: "todo_page", Title: "Example page", PartOf: "todo_release", Supervision: supervised("ready_for_main_closeout")},
			{ID: "todo_docs", Title: "Example docs", PartOf: "todo_release", Supervision: supervised("")},
			{ID: "todo_kept", Title: "Example review", PartOf: "todo_release", SupervisorChoice: "main", Supervision: &assistant.Supervision{Supervisor: "example-main"}},
		}}), map[string]any{"/todos/0/supervisor_choice": "agent", "/todos/0/agents/0/source": "leader",
			"/todos/1/supervision/supervisor": "example-host/example-supervisor", "/todos/3/supervisor_choice": "main"},
		"server/internal/assistant/todos.go: Todo")
	add("todos", "todo_decision_actors", "A historical agent row retains its source while the view names its supervisor actor.", "todo_decisions",
		httpJSON(map[string]any{"decisions": []assistant.TodoDecisionView{
			{TodoDecisionRow: managerstore.TodoDecisionRow{ID: "example-decision", TodoID: "example-todo", Choice: "Wait",
				Source: managerstore.DecisionAgent, SourceSession: "example-supervisor", CreatedAt: now}, Actor: "supervisor"},
			{TodoDecisionRow: managerstore.TodoDecisionRow{ID: "example-answer", TodoID: "example-todo", Choice: "Proceed",
				Source: managerstore.DecisionSupervisor, SourceSession: "example-supervisor", CreatedAt: now}, Actor: "supervisor"},
		}}), map[string]any{"/decisions/0/source": "agent", "/decisions/0/actor": "supervisor", "/decisions/1/source": "supervisor"},
		"server/internal/assistant/todo_decisions.go: TodoDecisionView")

	firstPane := 0
	sessions := []proto.Session{{MachineID: "m1", SessionID: "s1", Title: "示例任务", Cwd: "/home/user/project", Status: proto.StatusBlocked,
		PaneID: "w1:p1", TabID: "w1:t1", WorkspaceID: "w1", Agent: "claude", Launcher: "example", Model: "example-model",
		PermissionMode: "plan", Effort: "high", StartedByPersona: true, SpaceKind: "herdr", SpaceID: "w1", SpaceName: "示例空间", SpaceIndex: 1,
		SlotID: "t1", SlotName: "示例任务", SlotIndex: 1, PaneIndex: &firstPane, UpdatedAt: now, Rev: 120, PendingInteractions: 1,
		Queued: []string{"请补充示例。"}, Suggestion: "继续检查示例", Background: []proto.BackgroundTask{{ID: "task_example", Kind: "shell", Description: "检查示例", Command: "pwd", StartedAt: now}},
		Subagents: []proto.Subagent{{ID: "agent_example", SessionID: "s1@agent_example", Type: "Explore", Running: true, StartedAt: now}},
		Loop:      &proto.LoopInfo{Kind: "wakeup", Prompt: "检查示例状态", NextAt: now.Add(time.Hour), Ticks: 1}},
		{MachineID: "m1", SessionID: "s2", Title: "离线示例", Cwd: "/home/user/project", Status: proto.StatusOffline, UpdatedAt: now},
		{MachineID: "m1", SessionID: "main", Title: "Persona", Assistant: true, OwnerNeedsYou: true, State: proto.StateNeedsYou, UpdatedAt: now},
	}
	// The states as the manager works them out (assistant/fleet.go).
	sessions[0].State, sessions[1].State = proto.StateNeedsYou, proto.StateOffline
	sessions[0].StateSince, sessions[1].StateSince = now, now
	// The snapshot includes an offline row. The same ID later moves to on-demand history.
	sessions[1].SetAliases([]string{"previous"})
	sessions[1].SetChildOnly(false)
	snapshot := sessionsMessage("m1", forDelta(encodeSessions(sessions), nil, true))
	sessions[1].SetOnDemand(true)
	add("sessions", "sessions_list", "会话列表保留状态、模式和后台任务信息。", "sessions", httpJSON(map[string]any{"sessions": sessions}),
		map[string]any{"/sessions/0/state": "needs_you", "/sessions/0/rev": 120, "/sessions/0/permission_mode": "plan", "/sessions/0/background/0/kind": "shell", "/sessions/1/state": "offline", "/sessions/1/on_demand": true, "/sessions/1/child_only": false, "/sessions/2/owner_needs_you": true},
		"server/internal/proto/session.go: Session", "server/internal/hub/http.go: Hub.listSessions")
	add("items", "items_shared_chat", "What Persona brings into a shared chat's conversation carries message source room, the colleague's name its title.", "items",
		httpJSON(itemframes.Page{Items: []proto.Item{{ID: "u1", Seq: 1, Role: "user", Kind: proto.KindText, Text: "New in the shared chat with Bob.",
			Source: &proto.MessageSource{Kind: proto.SourceRoom, Title: "Bob", TurnID: "room:room_0123456789abcdef01234567:0-1",
				Origin: proto.MessageOrigin{Kind: "room", Transport: "relay", Visibility: "internal", Notify: "silent"}}}}}),
		map[string]any{"/items/0/source/kind": "room", "/items/0/source/title": "Bob"}, "server/internal/proto/item.go: SourceRoom")
	add("todos", "todo_shared_chat", "A to-do of a shared chat names the chat and what the others there read on its card.", "todo_supervision",
		httpJSON(map[string]any{"todos": []assistant.Todo{{ID: "example-chat-todo", Title: "Check the export job", CreatedAt: now, UpdatedAt: now,
			RoomID: "room_0123456789abcdef01234567", PublicTitle: "Checking the export"}}}),
		map[string]any{"/todos/0/room_id": "room_0123456789abcdef01234567", "/todos/0/public_title": "Checking the export"},
		"server/internal/assistant/todo/item.go: Todo")
	add("sessions", "sessions_event", "会话事件以信封中的机器标识为准。", "event", snapshot,
		map[string]any{"/type": "sessions", "/machine_id": "m1", "/sessions/0/machine_id": "m1", "/sessions/1/status": "offline"},
		"server/internal/hub/http.go: Hub.serveWS")
	add("sessions", "interactive_terminals_event", "The assistant replaces the list of personad tty-exec terminals that wait for the owner, on every computer.",
		"event", ws(map[string]any{"type": assistantwire.InteractiveTerminalsEvent, "terminals": []terminalwait.Terminal{{
			ID: "run-1", MachineID: "m1", MachineName: "Example laptop", SessionID: "s1", SessionTitle: "Release worker", TodoID: "td-1",
			TodoTitle: "Ship the release", Title: "Sign in to the VPN", Hint: "one-time code", Waiting: true, StartedAt: now,
			TerminalURL: "/s/m1/s1?view=term"}}}),
		map[string]any{"/type": "interactive_terminals", "/terminals/0/machine_id": "m1", "/terminals/0/waiting": true,
			"/terminals/0/terminal_url": "/s/m1/s1?view=term", "/terminals/0/hint": "one-time code"},
		"server/internal/assistant/terminalwait/terminalwait.go: Terminal", "server/internal/assistantwire/interactive_terminals.go")
	typed := proto.Session{MachineID: "m1", SessionID: "typed", UpdatedAt: now, SourceKind: proto.SourceRuntime,
		Capabilities: &proto.SessionCapabilities{Read: true, Send: true, Harness: &proto.HarnessCapabilities{SendWhileBusy: proto.SendWhileBusyNativeSteer, SlashCommands: true, SessionCatalog: true, ModelSwitchPolicy: proto.ModelSwitchPolicyNextTurn}},
		Facets: &proto.SessionFacets{
			TurnPhase: proto.TurnPhaseThinking, TurnThinkingPreview: "Reviewing the example",
			Plan: &proto.SessionPlan{At: now, Entries: []proto.PlanEntry{{ID: "check", Title: "Review the example", Status: proto.PlanEntryStatusCompleted}}},
			Context: &proto.ContextMeter{Used: 250, Window: 1000, AutoCompactAt: 900, Source: proto.ContextSourceReported,
				Compacting: proto.Bool(true), InputTokens: proto.Int64(210), OutputTokens: proto.Int64(12), CacheReadTokens: proto.Int64(40)},
			ContextTelemetry: &proto.ContextTelemetry{UsedTokens: proto.Int64(250), ContextWindow: 1000, CompactThresholdTokens: 900, LimitTokens: 900,
				InputTokens: proto.Int64(210), CachedInputTokens: proto.Int64(30), CacheWriteTokens: proto.Int64(10), OutputTokens: proto.Int64(12), ReasoningTokens: proto.Int64(0),
				Segments: []proto.ContextSegment{
					{Key: "prompt", LabelKind: "system_prompt", Tokens: 100, Exact: true},
					{Key: "mcp_tools_deferred", LabelKind: "mcp_tools_deferred", Tokens: 65, Allocation: "deferred", ItemCount: proto.Int64(1), Items: []string{"example__lookup"}},
				}},
			InstructionFiles: []string{"/work/example/AGENTS.md"},
			BackgroundTasks: &proto.BackgroundTaskSnapshot{Items: []proto.BackgroundTaskItem{
				{ID: "task-example", Kind: proto.BackgroundTaskKindAsyncCommand, Title: "Run example checks", DetailCommand: "go test ./...",
					Status: proto.BackgroundTaskStatusRunning, StartedAt: now, CanStop: true},
			}},
		},
		Subagents: []proto.Subagent{{ID: "example-child", Status: proto.SubagentStatusCompleted}},
	}
	responding := proto.Session{MachineID: "m1", SessionID: "responding", UpdatedAt: now,
		Agent: "claude", PaneID: "w1:p3", Status: proto.StatusWorking,
		Capabilities: &proto.SessionCapabilities{Read: true, Send: true, Terminal: true, Modes: new(true), Ultracode: new(true)},
		Ultracode:    new(false), UltracodePending: true, UltracodeLostAt: &now,
		Facets: &proto.SessionFacets{TurnPhase: proto.TurnPhaseResponding}}
	window, compact := 1000000, 367000
	const nativeModel = "example-model[1m]"
	capability := &proto.ModelContextCapability{Contract: "fixture_context_v1", Version: "1.2.3", Evidence: "fixture",
		Windows:     []proto.ContextWindowChoice{{Tokens: window, NativeModel: nativeModel, UsableTokens: 950000}},
		AutoCompact: &proto.ContextTokenRange{Min: 100000, Max: 950000}, UsablePercent: 95, MeterBasis: contextpolicy.BasisTotal}
	legacy := contextpolicy.LegacyContext(proto.ManagedLauncher{MaxContext: 400000, CompactWindow: 350000})
	binding, err := contextpolicy.Bind("example", "example-model", "high", "example-revision", capability, legacy, contextpolicy.Layer{
		Policy: &proto.ContextPolicy{ContextWindowTokens: &window, AutoCompactTokens: &compact}, Source: contextpolicy.Override,
	})
	if err != nil {
		t.Fatal(err)
	}
	responding.Facets.ContextBinding = binding
	responding.Facets.NativeContext = &proto.NativeObservation{
		NativeThread: "example-thread", Generation: "example-generation", BindingFingerprint: binding.Fingerprint,
		Sequence: 6, Cycle: 2, Basis: contextpolicy.BasisTotal, NativeModel: nativeModel,
		UsedTokens: proto.Int64(128450), SelectedWindowTokens: int64(window),
		UsableWindowTokens: 950000, AutoCompactAtTokens: int64(compact), AutoCompactEnabled: proto.Bool(true),
		CompactBoundary: &proto.ContextBoundary{Source: "fixture", Trigger: "auto", PreTokens: proto.Int64(369000), PostTokens: proto.Int64(120000)},
	}
	reading := contextpolicy.Project(responding)
	responding.Facets.ContextTelemetry = &reading
	add("sessions", "session_turn_facets", "Sessions relay their foreground turn phases, typed checklist, context meter, and subagent state.",
		"sessions", httpJSON(map[string]any{"sessions": []proto.Session{typed, responding}}),
		map[string]any{"/sessions/0/capabilities/harness/session_catalog": true,
			"/sessions/0/facets/plan/entries/0/status": "completed", "/sessions/0/facets/context/used": 250,
			"/sessions/0/facets/context/compacting": true, "/sessions/0/facets/context/cache_read_tokens": 40,
			"/sessions/0/facets/context_telemetry/reasoning_tokens": 0, "/sessions/0/facets/context_telemetry/segments/0/exact": true,
			"/sessions/0/facets/context_telemetry/segments/1/allocation": "deferred", "/sessions/0/facets/context_telemetry/segments/1/item_count": 1,
			"/sessions/0/facets/turn_phase": "thinking", "/sessions/0/facets/turn_thinking_preview": "Reviewing the example",
			"/sessions/0/facets/background_tasks/items/0/can_stop": true, "/sessions/0/subagents/0/status": "completed",
			"/sessions/1/capabilities/ultracode": true, "/sessions/1/ultracode": false, "/sessions/1/ultracode_pending": true,
			"/sessions/1/ultracode_lost_at": now.Format(time.RFC3339),
			"/sessions/1/facets/turn_phase": "responding", "/sessions/1/facets/context_binding/policy/context_window_tokens": 1000000,
			"/sessions/1/facets/context_binding/window_choice/native_model": nativeModel,
			"/sessions/1/facets/native_context/cycle":                       2, "/sessions/1/facets/context_telemetry/state": "effective",
			"/sessions/1/facets/context_telemetry/used_tokens": 128450, "/sessions/1/facets/context_telemetry/limit_tokens": 367000,
			"/sessions/1/facets/context_telemetry/compact_boundary/post_tokens": 120000},
		"server/internal/proto/session.go: Session", "server/internal/proto/turnmodel_gen.go: SessionFacets",
		"server/internal/contextpolicy/observation.go: Project")
	nativeCLI := proto.Session{MachineID: "m1", SessionID: "cli", Agent: "codex", PaneID: "w1:p2",
		Capabilities: &proto.SessionCapabilities{Read: true, Send: true, Terminal: true, NativeSlashCommands: true, Sandbox: "read-only",
			Harness: &proto.HarnessCapabilities{SendWhileBusy: proto.SendWhileBusyNativeSteer, SlashCommands: true, ModelSwitchPolicy: proto.ModelSwitchPolicyNextTurn}}}
	add("sessions", "session_native_slash_commands", "A terminal-backed Codex session advertises native slash-command routing.",
		"sessions", httpJSON(map[string]any{"sessions": []proto.Session{nativeCLI}}),
		map[string]any{"/sessions/0/capabilities/native_slash_commands": true, "/sessions/0/capabilities/sandbox": "read-only",
			"/sessions/0/capabilities/harness/send_while_busy": "native_steer", "/sessions/0/capabilities/harness/slash_commands": true}, "server/internal/proto/codex.go: SessionCapabilities")
	stopped := proto.Session{MachineID: "m1", SessionID: "stopped", Agent: "claude", Status: proto.StatusOffline,
		Capabilities: &proto.SessionCapabilities{Read: true, Send: true, Terminal: true, StopCause: proto.StopExit, DelegatedResume: true,
			ResumeBy: proto.ResumeActors(proto.StopExit, true, true)}}
	add("sessions", "session_resume_by", "A stopped Agent says who may bring it back, so that apps need not derive it.",
		"sessions", httpJSON(map[string]any{"sessions": []proto.Session{stopped}}),
		map[string]any{"/sessions/0/capabilities/resume_by/0": "owner", "/sessions/0/capabilities/resume_by/1": "assistant"},
		"server/internal/proto/stop_cause.go: ResumeActors")
	add("sessions", "cli_slash_commands", "The computer returns native commands with source and description.", "cli_slash_commands",
		httpJSON(proto.SlashCommandCatalog{Commands: []proto.SlashCommand{
			{Name: "/compact", Source: proto.SlashBuiltin, Description: "Summarize the conversation", Execution: proto.SlashExecutionPrompt},
			{Name: "/example-skill", Source: proto.SlashSkill, Description: "Run the example workflow", Execution: proto.SlashExecutionPrompt, ArgumentHint: "<path>"},
			{Name: "/example-terminal", Source: proto.SlashBuiltin, Description: "Run on the native terminal", Execution: proto.SlashExecutionTerminal},
			{Name: "/example-unavailable", Source: proto.SlashBuiltin, Description: "Unavailable on this surface", Execution: proto.SlashExecutionUnavailable},
		}}), map[string]any{"/commands/0/name": "/compact", "/commands/0/execution": "prompt", "/commands/1/source": "skill", "/commands/1/argument_hint": "<path>",
			"/commands/1/execution": "prompt", "/commands/2/execution": "terminal", "/commands/3/execution": "unavailable"},
		"server/internal/devices/slashcommands/routes.go: Serve")
	// A Persona chat's queue: the user's own first, then what the manager holds from other conversations (fleet_sessions.go).
	personaQueue := []proto.Session{{MachineID: "m1", SessionID: "a1", Title: "Persona", Cwd: "/home/user/persona", Status: proto.StatusWorking,
		State: proto.StateWorking, StateSince: now, Assistant: true, UpdatedAt: now,
		Undelivered: &[]proto.UndeliveredMessage{{ID: "example-input", Text: "Follow up", At: now, State: proto.UndeliveredWaiting, Computer: "Laptop", HeldForInteraction: true}},
		Queued:      []string{"请补充示例。", "再检查一遍。", "来自「示例对话」：示例结果已整理好。"}, QueuedRelayed: 1}}
	add("sessions", "sessions_assistant_queue", "Persona 对话的队列先列用户自己的消息，最后 queued_relayed 条来自其他对话或系统。", "sessions",
		httpJSON(map[string]any{"sessions": personaQueue}),
		map[string]any{"/sessions/0/assistant": true, "/sessions/0/queued/0": "请补充示例。", "/sessions/0/queued/2": "来自「示例对话」：示例结果已整理好。", "/sessions/0/queued_relayed": 1},
		"server/internal/proto/session.go: Session.QueuedRelayed", "server/internal/assistant/fleet_sessions.go: Service.decorateInventory")

	// A launcher switch waiting for the next message (#5035) and a Persona chat's own pick (#5033): the complete rows
	// carry both; a summary row keeps the pick and leaves the switch and the launcher out (the apps keep theirs).
	switching := proto.Session{MachineID: "m1", SessionID: "s3", Title: "示例切换", Cwd: "/home/user/project", Status: proto.StatusIdle,
		PaneID: "w1:p2", Agent: "claude", Launcher: "example", Model: "example-model", Effort: "high", UpdatedAt: now,
		PendingSwitch: &proto.PendingSwitch{Launcher: "work", Model: "work-model", Effort: "max", At: now}}
	picked := proto.Session{MachineID: "m1", SessionID: "a1", Title: "示例对话", Status: proto.StatusIdle, Agent: "claude",
		Launcher: "claude", Model: "example-model", Assistant: true, UpdatedAt: now,
		ModelPick: &proto.ModelPick{Launcher: "work", Model: "work-model", Effort: "high"}}
	switching.State, picked.State = proto.StateIdle, proto.StateIdle
	picked.Origin = proto.OriginRoom // a shared chat's conversation: its place is the chat, not a list
	add("sessions", "sessions_model_switch", "完整会话行携带等待下一条消息的服务商切换和 Persona 对话自己选的模型。", "sessions",
		httpJSON(map[string]any{"sessions": []proto.Session{switching, picked}}),
		map[string]any{"/sessions/0/launcher": "example", "/sessions/0/pending_switch/launcher": "work", "/sessions/0/pending_switch/model": "work-model",
			"/sessions/0/pending_switch/effort": "max", "/sessions/1/model_pick/launcher": "work", "/sessions/1/model_pick/model": "work-model",
			"/sessions/1/model_pick/effort": "high", "/sessions/1/pending_switch": nil, "/sessions/1/origin": "room"},
		"server/internal/proto/session.go: PendingSwitch, ModelPick", "AGENTS/protocol/protocol.md: Switching a running Agent to another provider")
	add("sessions", "sessions_summary_model_pick", "摘要行保留 model_pick，省略启动器和等待中的切换。", "sessions",
		httpJSON(map[string]any{"sessions": []runtimeRowSummary{runtimeSummary(switching), runtimeSummary(picked)}}),
		map[string]any{"/sessions/0/waiting": false, "/sessions/0/launcher": nil, "/sessions/0/pending_switch": nil, "/sessions/0/model": "example-model",
			"/sessions/1/model_pick/launcher": "work", "/sessions/1/model_pick/effort": "high", "/sessions/1/launcher": nil},
		"server/internal/hub/sessions_list.go: runtimeSummary", "AGENTS/protocol/protocol.md: Summary rows")
	completed := proto.Session{MachineID: "m1", SessionID: "complete", Status: proto.StatusIdle, State: proto.StateUnread,
		CompletedAt: &now, LastReadSeq: 7, LastReadHistory: "history-a", SeenAt: now.Add(-time.Microsecond), UpdatedAt: now, BackgroundWorking: true}
	add("sessions", "sessions_completed_unread", "The summary retains the foreground completion and its read cursor.", "sessions",
		httpJSON(map[string]any{"sessions": []runtimeRowSummary{runtimeSummary(completed)}}),
		map[string]any{"/sessions/0/status": "idle", "/sessions/0/state": "unread", "/sessions/0/completed_at": now.Format(time.RFC3339Nano),
			"/sessions/0/last_read_seq": 7, "/sessions/0/last_read_history": "history-a", "/sessions/0/seen_at": completed.SeenAt.Format(time.RFC3339Nano), "/sessions/0/background_working": true},
		"server/internal/hub/sessions_list.go: runtimeSummary", "AGENTS/protocol/agent-states.md: Seen")
	wireSessionSummaryState(add, httpJSON, now)
	wireSessionSummaryOwnership(add, httpJSON, now)

	m := newMachine(h, MachineConfig{ID: "m1", Name: "示例电脑", Kind: "ssh", SSHHost: "example.com"})
	m.online = true
	m.lastSeen = now
	m.info = proto.NodeInfo{Hostname: "example.com", OS: "linux", Arch: "arm64", Home: "/home/user", Version: "fixture-version",
		ClaudeVersion: "2.1.283", UltracodeStart: &proto.UltracodeStart{Agent: "claude", Requires: "2.1.284"}}
	offline := newMachine(h, MachineConfig{ID: "m2", Name: "离线电脑", Kind: "ssh", SSHHost: "example.com"})
	machines := []proto.Machine{m.snapshot(), offline.snapshot()}
	// What the machine is comes with the manager's report (its monitoring, internal/devices metrics.go).
	machines[0].System = &proto.System{OS: "linux", Distro: "linux", Name: "示例系统", Version: "1", Kernel: "example", Arch: "arm64", Cores: 2, Memory: 1073741824}
	machines[0].Deploying, machines[0].DeployPhase, machines[0].DeployActiveAgents = true, "pending_reload", new(2)
	add("machines", "machines_list", "机器列表同时包含在线信息和离线机器的零时间。", "machines", httpJSON(map[string]any{"machines": machines}),
		map[string]any{"/machines/0/online": true, "/machines/0/ultracode_start/requires": "2.1.284", "/machines/0/system/arch": "arm64", "/machines/0/deploy_phase": "pending_reload", "/machines/0/deploy_active_agents": 2, "/machines/1/online": false},
		"server/internal/hub/machine.go: Machine.snapshot")
	add("machines", "machines_event", "机器事件使用与列表一致的机器类型。", "event", ws(map[string]any{"type": "machines", "machines": machines}),
		map[string]any{"/type": "machines", "/machines/0/id": "m1", "/machines/1/id": "m2"}, "server/internal/hub/http.go: Hub.serveWS")

	concernMachines := []map[string]any{
		{"id": "pending", "name": "Pending computer", "online": true, "trust": "pending"},
		{"id": "offline", "name": "Offline computer", "online": false, "last_seen": now},
		{"id": "critical", "name": "Critical computer", "online": true},
		{"id": "warning", "name": "Warning computer", "online": true},
		{"id": "needs-you", "name": "Waiting agents computer", "online": true},
		{"id": "mismatch", "name": "Deploying computer", "online": true, "deploying": true, "deploy_phase": "transferring"},
		{"id": "normal", "name": "Normal computer", "online": true, "node_version": "fixture-version"},
	}
	add("machines-concern", "machines_concern_projection",
		"Anonymous machine wire data for Android concern-grid presentation tests.", "machines",
		httpJSON(map[string]any{"machines": concernMachines}),
		map[string]any{"/machines/0/trust": "pending", "/machines/1/online": false, "/machines/5/deploying": true,
			"/machines/5/deploy_phase": "transferring", "/machines/6/online": true},
		"android/feature/machines/src/main/kotlin/persona/feature/machines/MachineConcern.kt",
		"apple/Persona/Views/Machines/MachinesView.swift")
	item := func(id string, seq int, role, kind, text string) proto.Item {
		return proto.Item{ID: id, Seq: seq, TS: now, Role: role, Kind: kind, Text: text}
	}
	text := item("entry_text#0", 1, "user", proto.KindText, "请检查示例。")
	thought := item("entry_thinking#0", 2, "assistant", proto.KindThinking, "先读取示例文件。")
	use := item("entry_tool#0", 3, "assistant", proto.KindToolUse, "")
	use.ToolUseID = "call_example"
	use.ToolName = "Read"
	use.ToolInput = json.RawMessage(`{"file_path":"/home/user/project/example.txt","custom_Key":{"keep_snake_case":true}}`)
	result := item("entry_result#0", 4, "user", proto.KindToolResult, "示例内容")
	result.ToolUseID = use.ToolUseID
	failed := item("entry_failed#0", 5, "user", proto.KindToolResult, "示例文件不存在")
	failed.ToolUseID = "call_missing"
	failed.IsError = true
	notice := item("entry_notice#0", 6, "system", proto.KindNotice, "示例上下文已整理。")
	recap := item("entry_recap#0", 7, "assistant", proto.KindRecap, "已完成示例检查。")
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 2, 1))); err != nil {
		t.Fatal(err)
	}
	img := item("entry_image#0", 8, "user", proto.KindImage, "")
	img.Image = &proto.Image{Mime: "image/png", Data: base64.StdEncoding.EncodeToString(pngData.Bytes())}
	task := item("entry_task#0", 9, "system", proto.KindNotice, "示例后台任务完成。")
	zero := 0
	task.Wake = true
	task.Task = &proto.TaskNote{Kind: "shell", Status: "completed", Title: "检查示例", TaskID: "task_example", ToolUseID: "call_example", ExitCode: &zero, OutputFile: "/home/user/project/output.txt", Detail: "检查完成。"}
	queued := item("entry_queued#0", 10, "user", proto.KindText, "再检查一次。")
	queued.Queued = true
	all := []proto.Item{text, thought, use, result, failed, notice, recap, img, task, queued}
	all = proto.WithoutImageData(all)
	page := map[string]any{"items": all, "has_more": false, "history": "history_example", "to_seq": 10}
	add("items", "items_all_kinds", "历史页覆盖文本、工具、图片占位、通知和任务通知。", "items", httpJSON(page),
		map[string]any{"/items/0/kind": "text", "/items/1/kind": "thinking", "/items/2/tool_input/custom_Key/keep_snake_case": true, "/items/3/tool_use_id": "call_example", "/items/4/is_error": true, "/items/5/kind": "notice", "/items/6/kind": "recap", "/items/7/image/data": "", "/items/7/image/lazy": true, "/items/7/image/width": 2, "/items/8/task/exit_code": 0, "/items/8/wake": true, "/items/9/queued": true},
		"server/internal/proto/item.go: Item, WithoutImageData", "server/internal/hub/http.go: Hub.sessionItems")
	folded := transcript.FoldWork([]proto.Item{text, thought, use, result, recap})
	add("items", "items_folded_work", "折叠条目由真实折叠函数生成计数及范围。", "items", httpJSON(map[string]any{"items": folded, "has_more": true}),
		map[string]any{"/items/1/kind": "fold", "/items/1/fold/items": 3, "/items/1/fold/tools": 1, "/items/1/fold/thoughts": 1, "/items/1/fold/through_seq": 4, "/has_more": true},
		"server/internal/transcript/fold.go: FoldWork", "AGENTS/protocol/protocol.md: 折叠的工作")
	todoUse := use
	todoUse.ToolName = "TodoWrite"
	todoUse.ToolInput = json.RawMessage(`{"todos":[{"content":"检查表单","status":"in_progress","activeForm":"检查中"}]}`)
	todoResult := result
	todoResult.Text = "OK"
	todoFold := transcript.FoldWork([]proto.Item{text, thought, todoUse, todoResult, recap})
	add("items", "items_folded_tasks", "折叠的任务快照保留成功结果与原调用位置，旧 iOS 忽略新增字段。", "items", httpJSON(map[string]any{"items": todoFold, "has_more": true}),
		map[string]any{"/items/1/kind": "fold", "/items/1/fold/items": 3, "/items/1/fold/tools": 1, "/items/1/fold/through_seq": 4},
		"server/internal/transcript/fold.go: FoldWork", "server/internal/proto/item.go: FoldTaskSnapshot", "AGENTS/protocol/protocol.md: 折叠的工作")
	commandUse := use
	commandUse.ToolName = "Bash"
	commandUse.ToolInput = json.RawMessage(`{"command":"cd example && npm test","description":"Run the example tests"}`)
	commandFold := transcript.FoldWork([]proto.Item{text, thought, commandUse, result, recap})
	add("items", "items_folded_command", "A run with one call carries the command it ran, so its line can name it.", "items", httpJSON(map[string]any{"items": commandFold, "has_more": true}),
		map[string]any{"/items/1/kind": "fold", "/items/1/fold/tools": 1, "/items/1/fold/command/line": "cd example && npm test"},
		"server/internal/transcript/fold.go: FoldWork", "server/internal/proto/item.go: Fold.Command", "AGENTS/protocol/protocol.md: 折叠的工作")
	refusedUse := item("entry_refused#0", 11, "assistant", proto.KindToolUse, "")
	refusedUse.ToolUseID, refusedUse.ToolName = "call_refused", "mcp__persona__agent_send"
	refusedUse.ToolInput = json.RawMessage(`{"session_id":"agent_example","text":"Take over the review.","task":{"todo_id":"todo_example","replace_leader":"lead_example"}}`)
	refused := item("entry_refused#1", 12, "user", proto.KindToolResult, "the current leader is still running; stop it with agent_send interrupt before replacing it")
	refused.ToolUseID, refused.IsError = refusedUse.ToolUseID, true
	refused.WorkReceipt = &proto.WorkReceipt{V: 1, Tool: "agent_send", ErrorCode: proto.WorkErrorLeaderBusy}
	add("items", "items_work_refusal", "A refused agent_send keeps only the code of its refusal on its error result.", "items",
		httpJSON(map[string]any{"items": []proto.Item{refusedUse, refused}, "has_more": false}),
		map[string]any{"/items/1/is_error": true, "/items/1/work_receipt/error_code": "leader_busy", "/items/1/work_receipt/delivery": nil},
		"server/internal/proto/item.go: WorkRefusal", "server/internal/turnmodel/work_receipt.go: MCPReceipt.ForTool")
	contextUse := refusedUse
	contextUse.ToolInput = json.RawMessage(`{"session_id":"agent_example","context_policy":{"auto_compact_tokens":0}}`)
	contextRefusal := refused
	contextRefusal.Text = "The requested context policy is outside the supported range."
	contextRefusal.WorkReceipt = &proto.WorkReceipt{V: 1, Tool: "agent_send", ErrorCode: "context_policy_out_of_range",
		ErrorDetails: json.RawMessage(`{"field":"auto_compact_tokens","requested":0}`)}
	add("items", "items_context_policy_refusal", "Context policy refusals identify the rejected field and value.", "items",
		httpJSON(map[string]any{"items": []proto.Item{contextUse, contextRefusal}, "has_more": false}),
		map[string]any{"/items/1/is_error": true, "/items/1/work_receipt/error_details/field": "auto_compact_tokens",
			"/items/1/work_receipt/error_details/requested": 0, "/items/1/work_receipt/delivery": nil},
		"server/internal/proto/item.go: WorkReceipt", "server/internal/assistant/tools.go: withRefusalReceipt")
	waiting := item("entry_queued#1", 12, "user", proto.KindToolResult, "Queued for worker on box.")
	waiting.ToolUseID = refusedUse.ToolUseID
	waiting.WorkReceipt = &proto.WorkReceipt{V: 1, Tool: "agent_send", MachineID: "box", SessionID: "worker", InputID: "input-example",
		At: "input:input-example", Delivery: proto.InputAccepted, TodoID: "todo_queued", QueuedBehind: "todo_example"}
	turnmodel.ProjectWorkOperation(&waiting, turnmodel.WorkReceiptTool(refusedUse.ToolName, refusedUse.ToolInput))
	add("items", "items_work_queued", "A task for a busy Agent is accepted and waits behind its current to-do.",
		"items", httpJSON(map[string]any{"items": []proto.Item{refusedUse, waiting}, "has_more": false}),
		map[string]any{"/items/1/work_receipt/queued_behind": "todo_example", "/items/1/work_receipt/delivery": "accepted",
			"/items/1/work_operation/kind": "task_dispatch"},
		"server/internal/proto/item.go: WorkReceipt")
	answered := item("entry_answered#1", 12, "user", proto.KindToolResult, "Answered the worker question.")
	answered.ToolUseID = "call_refused"
	answered.WorkReceipt = &proto.WorkReceipt{V: 1, Tool: "agent_send", MachineID: "box", SessionID: "worker", InteractionID: "ix_example", Delivery: "delivered"}
	turnmodel.ProjectWorkOperation(&answered, turnmodel.WorkReceiptTool(refusedUse.ToolName, refusedUse.ToolInput))
	add("items", "items_work_interaction_answer", "An interaction answer confirms delivery without a conversation input.",
		"items", httpJSON(map[string]any{"items": []proto.Item{refusedUse, answered}, "has_more": false}),
		map[string]any{"/items/1/work_receipt/interaction_id": "ix_example", "/items/1/work_receipt/input_id": nil,
			"/items/1/work_operation/outcome": "delivered", "/items/1/work_operation/kind": "interaction_answer"},
		"server/internal/turnmodel/work_receipt.go: ProjectWorkOperation")
	for index, variant := range []string{"object", "string", "damaged", "unconfirmed"} {
		const callLine = `{"type":"assistant","uuid":"send-use","message":{"role":"assistant","content":[{"type":"tool_use","id":"work-send","name":"mcp__persona__agent_send","input":{"session_id":"worker","text":"Check the report.","task":{"title":"Review"}}}]}}`
		const resultLine = `{"type":"user","uuid":"send-result","parentUuid":"send-use","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"work-send","content":"The result is ready."}]},"toolUseResult":%s}`
		receipt := `{"structuredContent":{"persona_work_receipt":{"v":1,"tool":"agent_send","machine_id":"box","session_id":"worker","input_id":"input-example","delivery":"delivered","todo_id":"todo_review"}}}`
		switch variant {
		case "string":
			content := strings.TrimSuffix(strings.TrimPrefix(receipt, `{"structuredContent":`), "}")
			wrapped, _ := json.Marshal(content)
			receipt = string(wrapped)
		case "damaged":
			receipt = `{"structuredContent":{"persona_work_receipt":{"v":1,"tool":"agent_send","delivery":"delivered"}}}`
		case "unconfirmed":
			receipt = `{"structuredContent":{"persona_work_receipt":{"v":1,"tool":"agent_send","machine_id":"box","session_id":"worker","input_id":"input-example","delivery":"unconfirmed"}}}`
		}
		var meta transcript.Meta
		rows := transcript.ParseLine(2+index*3, []byte(callLine), &meta)
		rows = append(rows, transcript.ParseLine(3+index*3, []byte(fmt.Sprintf(resultLine, receipt)), &meta)...)
		want := map[string]any{"/items/0/tool_use_id": "work-send"}
		if variant == "damaged" {
			want["/items/1/work_receipt"] = nil
		} else if variant == "unconfirmed" {
			want["/items/1/work_operation/outcome"] = "unconfirmed"
		} else {
			want["/items/1/work_operation/outcome"] = "delivered"
			want["/items/1/work_operation/todo_ids/0"] = "todo_review"
		}
		add("items", "items_work_projection_"+variant, "Claude work receipt at the transcript boundary.", "items",
			httpJSON(map[string]any{"items": rows, "has_more": false}), want,
			"server/internal/transcript/transcript.go", "server/internal/turnmodel/work_receipt.go")
	}
	target := proto.Session{MachineID: "review-box", SessionID: "codex-report-review", Title: "Report reviewer"}
	crossReceipt := agents.AgentSendReceipt(target, "example-input", "delivered", "")
	nativeResult := httpJSON(map[string]any{
		"content":           []proto.Content{{Type: "text", Text: "Sent to Report reviewer on Review workstation."}},
		"structuredContent": map[string]any{"persona_work_receipt": crossReceipt},
	})
	line := fmt.Sprintf(`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"McpToolCall","id":"review-call","server":"persona","tool":"persona_call","arguments":{"name":"agent_send","arguments":{"session_id":"review-box/codex-report-review","text":"Check the sample report."}},"status":"completed","result":%s}}}`, nativeResult)
	crossMachine := transcript.ParseLine(3, []byte(line), &transcript.Meta{})
	add("items", "items_work_cross_machine", "A wrapped send projects the remote target for the card and its link.", "items",
		httpJSON(map[string]any{"items": crossMachine, "has_more": false}),
		map[string]any{"/items/0/tool_name": "mcp__persona__persona_call", "/items/1/work_operation/machine_id": "review-box",
			"/items/1/work_operation/session_id": "codex-report-review", "/items/1/work_operation/session_title": "Report reviewer"},
		"server/internal/transcript/codex_work_receipt.go", "server/internal/turnmodel/work_receipt.go")
	wireFoldActivity(t, add, now)
	add("items", "items_inline_image", "未启用懒加载时图片保留内联数据。", "items", httpJSON(map[string]any{"items": []proto.Item{img}, "has_more": false}),
		map[string]any{"/items/0/image/mime": "image/png", "/items/0/image/data": img.Image.Data, "/items/0/image/lazy": nil},
		"server/internal/proto/item.go: Image")
	// A Persona chat's queue edit (take back, delete, move): the messages that were queued and, for the composer, their photos.
	// The hub writes the node's answer as it is (proxyBody), so the sample is the node's encoding of proto.QueueEdit.
	queueAnswer := func(v proto.QueueEdit) json.RawMessage {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return httpJSON(json.RawMessage(raw))
	}
	add("queue", "queue_edit_images", "取回 Persona 对话的排队消息：应答带每条消息的照片，没有照片的那条为 null。", "queue_edit",
		queueAnswer(proto.QueueEdit{Queue: []string{"请看这张图。", "再检查一遍。"}, Images: [][]proto.Image{{*img.Image}, nil}}),
		map[string]any{"/queue/0": "请看这张图。", "/queue/1": "再检查一遍。", "/images/0/0/mime": "image/png", "/images/0/0/data": img.Image.Data, "/images/1": nil},
		"server/internal/proto/session.go: QueueEdit", "server/internal/node/assistant_queue.go: assistantEditQueue", "AGENTS/protocol/protocol.md: POST /api/v1/sessions/{mid}/{sid}/queue")
	add("queue", "queue_edit_words", "没有一条带照片时，应答省略 images。", "queue_edit",
		queueAnswer(proto.QueueEdit{Queue: []string{"请补充示例。", "再检查一遍。"}}),
		map[string]any{"/queue/0": "请补充示例。", "/queue/1": "再检查一遍。"},
		"server/internal/proto/session.go: QueueEdit", "server/internal/node/assistant_queue.go: assistantEditQueue", "AGENTS/protocol/protocol.md: POST /api/v1/sessions/{mid}/{sid}/queue")
	monitor := task
	monitor.ID, monitor.Seq = "entry_monitor#0", 11
	monitor.Task = &proto.TaskNote{Kind: "monitor", Status: "event", Title: "示例监控", TaskID: "monitor_example", Detail: "示例值 > 0 & < 10"}
	agent := task
	agent.ID, agent.Seq = "entry_agent#0", 12
	agent.Task = &proto.TaskNote{Kind: "agent", Status: "completed", Title: "示例子任务", TaskID: "agent_example", Detail: "子任务已完成。"}
	add("items", "items_task_notifications", "监控事件和子任务结果都作为带 task 的 notice 传输。", "items", httpJSON(map[string]any{"items": []proto.Item{monitor, agent}, "has_more": false}),
		map[string]any{"/items/0/kind": "notice", "/items/0/task/kind": "monitor", "/items/0/task/detail": "示例值 > 0 & < 10", "/items/1/task/kind": "agent"},
		"server/internal/proto/item.go: TaskNote")

	// The model each reply was written by (#5034): the apps mark where it changes.
	first := item("entry_reply_a#0", 1, "assistant", proto.KindText, "示例回答。")
	first.Model = "example-model"
	ask := item("entry_ask#0", 2, "user", proto.KindText, "换个模型再看。")
	call := item("entry_reply_b#0", 3, "assistant", proto.KindToolUse, "")
	call.ToolUseID, call.ToolName, call.ToolInput = "call_model", "Read", json.RawMessage(`{"file_path":"/home/user/project/example.txt"}`)
	call.Model = "work-model"
	add("items", "items_reply_models", "助手条目携带写出它的模型，用户条目没有。", "items", httpJSON(map[string]any{"items": []proto.Item{first, ask, call}, "has_more": false}),
		map[string]any{"/items/0/model": "example-model", "/items/1/model": nil, "/items/2/model": "work-model"},
		"server/internal/proto/item.go: Item.Model", "docs/web/web.md: Model pill and model panel")

	wireItemEvents(t, add, now, []proto.Item{text, img})
	wireHistoryCoverage(t, add, text)
	durations := transcript.ParseLine(9, []byte(`{"type":"system","subtype":"turn_duration","uuid":"duration_example","parentUuid":"entry_text","durationMs":12345,"timestamp":"2026-01-02T03:04:05Z"}`), &transcript.Meta{})
	add("items", "items_recorded_turn_duration", "轮次耗时保留来源及原生关联；旧客户端忽略未知内容类型和可选字段。", "items",
		httpJSON(map[string]any{"items": durations, "has_more": false}),
		map[string]any{"/items/0/id": "duration_example#0", "/items/0/role": "system"},
		"server/internal/transcript/transcript.go: ParseLine", "server/internal/proto/item.go: TurnDuration")
	turnItems := []proto.Item{
		item("input#0", 10, "user", proto.KindText, "Check the result."),
		item("answer#0", 11, "assistant", proto.KindText, "Done."),
		item("end#0", 12, "system", proto.KindTurnDuration, ""),
	}
	turnItems[2].TurnDuration = &proto.TurnDuration{DurationMS: 1200, Source: "app_server"}
	turnItems[2].Usage = []proto.TokenUsage{{Input: 15, Output: 2}}
	conversationlog.AttachTurnTelemetry(turnItems, conversationlog.ProjectTurnTelemetry(turnItems, false))
	add("items", "items_turn_telemetry", "Opted-in history pages carry completed turn measurements on the initiating input.", "items",
		httpJSON(map[string]any{"items": turnItems, "history": "history_example", "has_more": false}),
		map[string]any{"/items/0/turn_telemetry/wall_ms": 1200, "/items/0/turn_telemetry/token_usage": "reported",
			"/items/0/turn_telemetry/cached_tokens": 0, "/items/0/turn_telemetry/output_bytes": 5, "/items/1/turn_telemetry": nil},
		"server/internal/conversationlog/turn_telemetry.go: ProjectTurnTelemetry", "server/internal/proto/item.go: TurnTelemetry")
	durationClient := &client{out: make(chan []byte, 1), subs: map[[2]string]bool{{"m1", "s1"}: true}}
	durationHub := &Hub{clients: map[*client]struct{}{durationClient: {}}}
	durationHub.itemsToSubscribers("m1", "s1", durations, itemSpan{History: "history_example"}, false)
	add("item_events", "items_live_recorded_turn_duration", "轮次耗时沿用订阅 items 事件，不新增事件或顶层字段。", "event", wireReceive(t, durationClient),
		map[string]any{"/type": "items", "/items/0/id": "duration_example#0"},
		"server/internal/hub/http.go: Hub.itemsToSubscribers")

	ixs := []proto.Interaction{}
	for _, kind := range []string{proto.IxQuestion, proto.IxPlan, proto.IxPermission, proto.IxScreen} {
		ix := proto.Interaction{ID: "ix_" + kind, MachineID: "m1", SessionID: "s1", SessionTitle: "示例任务", Cwd: "/home/user/project", Kind: kind, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
		switch kind {
		case proto.IxQuestion:
			ix.ToolName = "AskUserQuestion"
			ix.Resumable = true
			ix.Questions = []proto.Question{{Question: "选择示例颜色", Header: "颜色", Options: []proto.QuestionOption{{Label: "蓝色", Description: "示例选项"}, {Label: "绿色"}}}, {Question: "选择检查项", MultiSelect: true, Options: []proto.QuestionOption{{Label: "格式"}, {Label: "内容"}}}}
		case proto.IxPlan:
			ix.ToolName = "ExitPlanMode"
			ix.Plan = "## 示例计划\n\n读取文件后汇报结果。"
		case proto.IxPermission:
			ix.ToolName = "Bash"
			ix.ToolUseID = "call_permission"
			ix.AlwaysHonored, ix.AlwaysScope = new(true), proto.AlwaysCommands
			ix.Summary = "查看当前目录"
			ix.ToolInput = json.RawMessage(`{"command":"pwd"}`)
		case proto.IxScreen:
			ix.Screen = "请选择示例操作\n❯ 1. Continue\n  2. Type something.\nEnter to confirm · Esc to cancel"
			ix.Dialog = screen.ParseDialog(ix.Screen)
			if ix.Dialog == nil {
				t.Fatal("sample dialog was not parsed")
			}
		}
		ixs = append(ixs, ix)
		fields := map[string]any{"/type": "interaction", "/interaction/kind": kind, "/interaction/id": ix.ID}
		if ix.Dialog != nil {
			fields["/interaction/dialog/options/0/key"] = "1"
			fields["/interaction/dialog/options/1/kind"] = "type_something"
		}
		add("interactions", "interaction_"+kind, "交互卡携带对应类型的提问、计划、权限或屏幕信息。", "event", ws(map[string]any{"type": "interaction", "interaction": ix}), fields,
			"server/internal/proto/interaction.go: Interaction", "server/internal/hub/http.go: Hub.serveWS", "AGENTS/protocol/protocol.md: 终端对话框（screen 交互）")
	}
	deadline, reversible := now.Add(6*time.Hour), true
	supervisedQuestion := proto.Interaction{ID: "ix_supervised", MachineID: "m1", SessionID: "s1", Kind: proto.IxQuestion,
		CreatedAt: now, ExpiresAt: now.Add(time.Hour), Delegating: true, SupervisorPending: true}
	add("interactions", "interaction_supervisor_pending", "A worker question is visible in its chat while its supervisor decides.", "event",
		ws(map[string]any{"type": "interaction", "interaction": supervisedQuestion}),
		map[string]any{"/interaction/supervisor_pending": true}, "server/internal/proto/interaction.go: Interaction")
	hookApproval := proto.Interaction{ID: "ix_hook_approval", AlwaysHonored: new(false), MachineID: "m1", SessionID: "s1", Kind: proto.IxPermission,
		CreatedAt: now, ExpiresAt: now.Add(time.Hour), Delegating: true, SupervisorPending: true, HookRoute: "ask_supervisor"}
	add("interactions", "interaction_hook_approval", "A hook approval waits with the worker's supervisor before escalating to the owner.", "event",
		ws(map[string]any{"type": "interaction", "interaction": hookApproval}),
		map[string]any{"/interaction/hook_route": "ask_supervisor"}, "server/internal/proto/interaction.go: Interaction")
	pairing := proto.Interaction{ID: "ix_pair", MachineID: "m1", SessionID: "s1", Kind: proto.IxPermission, ToolName: proto.ConnectionTool, CreatedAt: now, ExpiresAt: now.Add(10 * time.Minute),
		Connection: &proto.ConnectionApproval{Operation: "pair_1", Digest: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", Issuer: "hub", Manager: "assistant", Action: "register", Peer: "docs", Name: "Docs", Trust: "paired", Binding: "reverse-pull-lease", Credential: "existing"}}
	add("interactions", "interaction_connection", "Only the full native card can approve this connection.", "event", ws(map[string]any{"type": "interaction", "interaction": pairing}), map[string]any{"/interaction/connection/peer": "docs"}, "server/internal/proto/interaction.go: ConnectionApproval")
	native := proto.Interaction{ID: "ix_assistant_question", MachineID: "m1", SessionID: "s1", Kind: proto.IxQuestion,
		CreatedAt: now, ExpiresAt: now.Add(time.Hour), ToolName: "request_user_input", Agent: "codex",
		AssistantQuestion: proto.QuestionLater, Resumable: true, Questions: []proto.Question{{Question: "Which option?"}}}
	add("interactions", "interaction_assistant_question", "The answer to a detached native question returns in a new turn.", "event",
		ws(map[string]any{"type": "interaction", "interaction": native}),
		map[string]any{"/interaction/assistant_question": "later"}, "server/internal/proto/interaction.go: Interaction")

	decision := proto.Interaction{ID: "ix_decision", MachineID: "m1", SessionID: "s1", SessionTitle: "Persona", Kind: proto.IxQuestion,
		ToolName: "ask_user", CreatedAt: now, ExpiresAt: now.Add(time.Hour), Deadline: &deadline, Reversible: &reversible,
		Questions: []proto.Question{{Question: "现在合并示例分支吗", Header: "合并", Recommend: "合并",
			Options: []proto.QuestionOption{{Label: "合并", Description: "推荐"}, {Label: "等一等"}}}}}
	add("interactions", "interaction_question_decision", "助手的提问卡带截止时间、能否撤回和每题的建议项；客户端不认识这几个键，照常读其余字段。", "event",
		ws(map[string]any{"type": "interaction", "interaction": decision}),
		map[string]any{"/type": "interaction", "/interaction/kind": "question", "/interaction/id": "ix_decision", "/interaction/questions/0/options/0/label": "合并"},
		"server/internal/proto/interaction.go: Interaction.Deadline, Interaction.Reversible, Question.Recommend")
	foldedDecision := decision
	foldedDecision.ID, foldedDecision.Manager = "ix_folded_decision", "example-manager"
	foldedDecision.FoldedUnder, foldedDecision.FoldedAs, foldedDecision.FoldedSide = "s_root", proto.FoldedAsSide, "s_side"
	foldedDecision.Reversible = proto.Bool(false)
	add("interactions", "interaction_folded_decision", "A folded assistant question retains its address, deadline, and explicit irreversible choice.", "event",
		ws(map[string]any{"type": "interaction", "interaction": foldedDecision}),
		map[string]any{"/interaction/id": foldedDecision.ID, "/interaction/reversible": false,
			"/interaction/deadline": deadline.Format(time.RFC3339Nano), "/interaction/manager": "example-manager",
			"/interaction/folded_under": "s_root", "/interaction/folded_side": "s_side"},
		"server/internal/proto/interaction.go: Interaction.Deadline, Interaction.Reversible, Question.Recommend")
	secret := ixs[3]
	for _, mode := range []string{"form", "url"} {
		ix := proto.Interaction{ID: "ix_elicitation_" + mode, MachineID: "m1", SessionID: "s1", Kind: proto.IxElicitation,
			CreatedAt: now, ExpiresAt: now.Add(time.Hour), MCPServerName: "example-mcp", AgentID: "agent_example", AgentType: "worker",
			Elicitation: &proto.Elicitation{Mode: mode, Message: "请确认示例请求"}}
		fields := map[string]any{"/interaction/kind": "elicitation", "/interaction/mcp_server_name": "example-mcp", "/interaction/elicitation/mode": mode, "/interaction/tool_use_id": nil}
		if mode == "form" {
			ix.Elicitation.RequestedSchema = json.RawMessage(`{"type":"object","properties":{"choice":{"type":"string","enum":["yes","no"]}},"required":["choice"]}`)
			fields["/interaction/elicitation/requested_schema/properties/choice/type"] = "string"
		} else {
			ix.Elicitation.URL, ix.Elicitation.ID = "https://example.com/confirm", "request_example"
			fields["/interaction/elicitation/url"] = ix.Elicitation.URL
			fields["/interaction/elicitation/elicitation_id"] = ix.Elicitation.ID
		}
		h := newTestHub(t)
		c := &client{out: make(chan []byte, 1), meta: clientMeta{features: map[string]bool{"elicitation": true}}}
		addTestClient(h, c)
		h.broadcast(map[string]any{"type": "interaction", "interaction": ix})
		add("interactions", "interaction_elicitation_"+mode, "仅向声明 elicitation 能力的连接下发，旧 iOS 不接收此样本。", "event", wireReceive(t, c), fields,
			"server/internal/hub/http.go: Hub.broadcast", "server/internal/proto/interaction.go: Elicitation")
	}
	secret.ID = "ix_secret"
	secret.Screen = "Password:"
	secret.Dialog = nil
	secret.Secret = screen.SecretPrompt(secret.Screen)
	add("interactions", "interaction_secret", "密码提示只携带密码框标记，不携带用户输入。", "event", ws(map[string]any{"type": "interaction", "interaction": secret}),
		map[string]any{"/interaction/kind": "screen", "/interaction/secret": true, "/interaction/dialog": nil}, "server/internal/screen/secret.go: SecretPrompt")
	ixs = append(ixs, secret)
	terminal := proto.Interaction{ID: "scr_fixture", MachineID: "m1", SessionID: "s1", Kind: proto.IxScreen,
		Screen: "Continue?", InteractiveTerminalID: "terminal-fixture", Secret: true, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
	add("interactions", "interaction_temporary_terminal", "A screen card identifies one temporary terminal independent of the prompt rendering.", "event",
		ws(map[string]any{"type": "interaction", "interaction": terminal}), map[string]any{"/interaction/interactive_terminal_id": terminal.InteractiveTerminalID},
		"server/internal/proto/interaction.go: Interaction")
	add("interactions", "interactions_list", "待处理列表使用与事件相同的交互类型。", "interactions", httpJSON(map[string]any{"interactions": ixs}),
		map[string]any{"/interactions/0/kind": "question", "/interactions/0/questions/1/multi_select": true, "/interactions/4/secret": true}, "server/internal/hub/http.go: Hub.routes")
	add("interactions", "interaction_resolved", "已处理事件仅用交互标识撤回卡片。", "event", ws(map[string]any{"type": "interaction_resolved", "id": "ix_question"}), map[string]any{"/type": "interaction_resolved", "/id": "ix_question"}, "server/internal/hub/hub.go: Hub.resolve")
	// A question the assistant answered (the manager's fleet.interaction_resolved as the hub passes it on).
	{
		h := newTestHub(t)
		c := &client{out: make(chan []byte, 1)}
		addTestClient(h, c)
		b, _ := json.Marshal(assistantwire.FleetResolved{ID: "ix_question", AnsweredBy: "assistant", Reason: "示例代码只用蓝色",
			Answers: map[string]string{"选择示例颜色": "蓝色", "选择检查项": "格式, 内容"}})
		busEvents[assistantwire.EventFleetResolved](h, nil, b)
		add("interactions", "interaction_resolved_assistant", "助手代答的问题撤回时带上答案和理由。", "event", wireReceive(t, c),
			map[string]any{"/type": "interaction_resolved", "/id": "ix_question", "/answered_by": "assistant", "/reason": "示例代码只用蓝色",
				"/answers/选择示例颜色": "蓝色", "/answers/选择检查项": "格式, 内容"},
			"server/internal/hub/fleet_link.go: EventFleetResolved", "AGENTS/protocol/protocol.md: interaction_resolved")
	}

	working := sessions[0]
	working.SessionID = "s_working"
	working.State = proto.StateWorking
	working.PendingInteractions = 0
	unread := working
	unread.SessionID = "s_unread"
	unread.State = proto.StateUnread
	unread.Loop = nil
	_ = unread

	wireFeed(t, add, httpJSON, now)
	wireExternalDecisionRefs(t, add, now)
	wireErrors(t, add)
	wireCompatibility(t, files, add, ws, httpJSON, now)
	wireUIPrefs(t, add)
	wireOwner(t, add)
	return files
}

func wireBody(t *testing.T, w *httptest.ResponseRecorder, status int) json.RawMessage {
	t.Helper()
	if w.Code != status || !json.Valid(w.Body.Bytes()) {
		t.Fatalf("invalid HTTP sample: status %d, body %s", w.Code, w.Body.String())
	}
	return append(json.RawMessage(nil), w.Body.Bytes()...)
}
func wireReceive(t *testing.T, c *client) json.RawMessage {
	t.Helper()
	select {
	case b := <-c.out:
		if !json.Valid(b) {
			t.Fatal("invalid WS sample")
		}
		return b
	case <-time.After(time.Second):
		t.Fatal("no WS sample produced")
		return nil
	}
}

func wireSessionSummaryState(add wireAdder, httpJSON func(any) json.RawMessage, now time.Time) {
	background := proto.Session{MachineID: "m1", SessionID: "s_summary", Title: "Example", Status: proto.StatusWorking,
		State: proto.StateWorking, StateSince: now, UpdatedAt: now, Rev: 10, Assistant: true, Quiet: true,
		Todo: &proto.TodoRef{ID: "example-todo", Title: "Review"}, BackgroundWorking: true, BackgroundWaiting: true,
		Background: []proto.BackgroundTask{{ID: "example-workflow", Kind: "workflow"}, {ID: "example-task", Kind: "shell"}},
		Subagents:  []proto.Subagent{{ID: "example-agent", Running: true}},
		Workflows: []proto.Workflow{{TaskID: "example-workflow", Name: "Review", Summary: "Check examples", Status: "running",
			Running: true, Phase: "Read", PhaseIndex: 1, PhaseCount: 2, AgentsStarted: 1, AgentsRunning: 1, StartedAt: now,
			Phases: []string{"Read", "Check"}}},
	}
	background.SetTodoRole(proto.TodoRoleLeader)
	cleared := proto.Session{MachineID: "m1", SessionID: "s_summary", Title: "Example", Status: proto.StatusIdle,
		State: proto.StateIdle, UpdatedAt: now, Rev: 11, Assistant: true}
	question := proto.Session{MachineID: "m1", SessionID: "s_question", UpdatedAt: now,
		State: proto.StateNeedsYou, AwaitsReply: true, OwnerNeedsYou: true, PendingInteractions: 1, BypassPending: true}
	starting := proto.Session{MachineID: "m1", SessionID: "s_starting", Starting: true, UpdatedAt: now,
		StartError: "Example start issue", StartErrorCode: "unavailable", StartErrorArgs: map[string]string{"launcher": "example"},
		Facets: &proto.SessionFacets{StartPhase: proto.StartSpawned, TurnPhase: proto.TurnPhaseStarting}}
	failed := proto.Session{MachineID: "m1", SessionID: "s_failed", State: proto.StateUnread, Archived: true, UpdatedAt: now,
		TurnError: "Example rate limit", TurnErrorKind: "usage_limit", TurnErrorCode: "rate_limited", TurnErrorResumes: true,
		TurnErrorResetsAt: new(now.Add(time.Hour))}
	failed.SetCompletedTodo(&proto.TodoRef{ID: "example-completed", Title: "Check results"})
	add("sessions", "sessions_summary_state", "Compact rows carry list-owned state, associations and bounded workflow progress.", "sessions",
		httpJSON(map[string]any{"sessions": []runtimeRowSummary{
			runtimeSummary(background), runtimeSummary(question), runtimeSummary(starting), runtimeSummary(failed),
		}}),
		map[string]any{"/sessions/0/todo/id": "example-todo", "/sessions/0/background_tasks_count": 1,
			"/sessions/0/background_count": 2, "/sessions/0/running_subagents": 1, "/sessions/0/running_workflows": 1,
			"/sessions/0/workflow_progress/agents_done": 0, "/sessions/0/workflow_progress/phases": nil, "/sessions/0/background": nil,
			"/sessions/1/pending_interactions": 1, "/sessions/2/start_error_code": "unavailable", "/sessions/3/completed_todo/id": "example-completed",
			"/sessions/2/facets/turn_phase": "starting", "/sessions/2/facets/start_phase": nil},
		"server/internal/hub/sessions_list.go: runtimeSummary")
	add("sessions", "sessions_summary_cleared", "The next summary explicitly carries zero counts and omits the task link and old progress.", "sessions",
		httpJSON(map[string]any{"sessions": []runtimeRowSummary{runtimeSummary(cleared)}}),
		map[string]any{"/sessions/0/waiting": false, "/sessions/0/background_tasks_count": 0, "/sessions/0/pending_interactions": 0,
			"/sessions/0/background_count": nil, "/sessions/0/running_subagents": nil, "/sessions/0/running_workflows": nil,
			"/sessions/0/workflow_progress": nil, "/sessions/0/todo": nil, "/sessions/0/todo_role": nil},
		"server/internal/hub/sessions_list.go: runtimeSummary")
}

func wireSessionSummaryOwnership(add wireAdder, httpJSON func(any) json.RawMessage, now time.Time) {
	base := proto.Session{MachineID: "m1", SessionID: "s_ownership", Title: "Review", Status: proto.StatusIdle, UpdatedAt: now}
	active := base
	active.State, active.StateSince, active.SeenAt, active.CompletedAt = proto.StateWorking, now, now, &now
	active.LastReadSeq, active.LastReadHistory = 7, "history-a"
	active.Activity, active.ActivityAt = "Reading the change", &now
	active.Rev, active.PendingInteractions, active.Assistant = 10, 1, true
	active.OwnerNeedsYou, active.Quiet, active.AwaitsReply, active.Archived = true, true, true, true
	active.Todo = &proto.TodoRef{ID: "review", Title: "Review changes"}
	active.ModelPick = &proto.ModelPick{Launcher: "example", Model: "example-model"}
	active.BackgroundWorking, active.BackgroundWaiting, active.BypassPending = true, true, true
	active.Background = []proto.BackgroundTask{{ID: "job", Kind: "shell"}}
	active.Subagents = []proto.Subagent{{ID: "worker", Running: true}}
	active.Workflows = []proto.Workflow{{TaskID: "flow", Status: "running", Running: true, StartedAt: now}}
	active.Work = &proto.WorkState{Phase: "working", Line: "Review changes", Artifacts: []proto.WorkArtifact{{Kind: "log", Ref: "example"}}}
	active.Plan = &proto.PlanInfo{Done: 1, Total: 2, Current: "Check examples"}
	active.Goal = &proto.GoalInfo{Objective: "Review changes", Status: proto.GoalActive}
	active.Loop = &proto.LoopInfo{Kind: "wakeup", Prompt: "Check again", IntervalSeconds: 120}
	active.Starting, active.StartError, active.StartErrorCode = true, "Example start issue", "unavailable"
	active.AwaitingFirstMessage = true
	active.StartErrorArgs = map[string]string{"launcher": "example"}
	active.TurnError, active.TurnErrorKind, active.TurnErrorCode = "Example rate limit", "usage_limit", "rate_limited"
	active.TurnErrorResetsAt, active.TurnErrorResumes = new(now.Add(time.Hour)), true
	active.Capabilities = &proto.SessionCapabilities{Read: true}
	active.ParentSessionID, active.RootSessionID, active.IsSubagent = "parent", "root", true
	active.Attached, active.CanFork = true, true
	active.Hierarchy = &proto.SessionHierarchy{
		CompletedTodo: &proto.TodoRef{ID: "previous", Title: "Review examples"}, TodoRole: proto.TodoRoleLeader,
		Children: &proto.SessionChildren{Total: 1}, FoldedUnder: "root", FoldedAs: proto.FoldedAsSide, FoldedSide: "side",
		ParentAgentID: "parent", HiddenByDirectory: true,
	}
	active.Queued = []string{"Next input"}
	active.Wait = &proto.SessionWait{Kind: assistantwire.TodoWaitKindModel, Who: "Example service", What: "Example limit", Until: now.Add(time.Hour), Since: now, More: 1}

	add("sessions", "sessions_summary_ownership", "Populated and sparse compact rows expose the state the chat refresh owns.", "sessions",
		httpJSON(map[string]any{"sessions": []runtimeRowSummary{runtimeSummary(active), runtimeSummary(base)}}),
		map[string]any{"/sessions/0/queued": nil, "/sessions/0/work/artifacts": nil, "/sessions/0/loop/prompt": nil,
			"/sessions/0/waiting": true, "/sessions/1/waiting": false, "/sessions/1/background_tasks_count": 0,
			"/sessions/0/wait/kind": "model", "/sessions/1/capabilities": nil, "/sessions/1/children": nil, "/sessions/1/work": nil, "/sessions/1/wait": nil},
		"server/internal/hub/sessions_list.go: runtimeSummary")
}

func wireExternalDecisionRefs(t *testing.T, add wireAdder, now time.Time) {
	t.Helper()
	store, err := managerstore.Open(t.Context(), dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	card, err := json.Marshal(decisions.Card{Title: "Review the example", Actions: []decisions.Action{{
		ID: "review", Label: "Review", OnPick: decisions.PickRelayMain,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	row := managerstore.ExternalDecision{
		ID: "example-decision", Source: "example-source", DedupeKey: "example-change", StateHash: "example-revision",
		State: decisions.StatePending, Epoch: 1, Card: card, ResumePolicy: decisions.ResumeAuto,
		TodoID: "example-todo", ExternalRef: "https://example.com/changes/1", InboxItemID: "example-inbox",
		Payload: json.RawMessage(`{"private_detail":"example"}`), CreatedAt: now, UpdatedAt: now,
	}
	unlinked := row
	unlinked.ID, unlinked.DedupeKey, unlinked.TodoID, unlinked.ExternalRef, unlinked.InboxItemID =
		"example-unlinked", "example-independent", "", "", ""
	unlinked.UpdatedAt = now.Add(-time.Second)
	err = store.DecisionTransaction(t.Context(), func(tx *managerstore.DecisionTx) error {
		if err := tx.InsertDecision(row); err != nil {
			return err
		}
		return tx.InsertDecision(unlinked)
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	decisions.New(decisions.Dependencies{Store: func() decisions.Store { return store }}).RegisterRoutes(
		func(route string, handler http.HandlerFunc) { mux.Handle(route, handler) })
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/decisions", nil))
	add("interactions", "external_decision_references", "A decision list distinguishes its source key, task, external reference and inbox item.", "external_decisions",
		wireBody(t, w, http.StatusOK),
		map[string]any{"/decisions/0/id": row.ID, "/decisions/0/source": row.Source, "/decisions/0/dedupe_key": row.DedupeKey,
			"/decisions/0/state_hash": row.StateHash, "/decisions/0/todo_id": row.TodoID, "/decisions/0/external_ref": row.ExternalRef,
			"/decisions/0/inbox_item_id": row.InboxItemID, "/decisions/0/payload": nil, "/decisions/1/id": unlinked.ID,
			"/decisions/1/todo_id": nil, "/decisions/1/external_ref": nil, "/decisions/1/inbox_item_id": nil},
		"server/internal/assistant/decisions/http.go: RegisterRoutes")
}

type wireAdder func(string, string, string, string, json.RawMessage, map[string]any, ...string)

// wireNode exercises the real RPC consumer without launching a node or opening a network connection.
func wireNode(t *testing.T, reply func(json.RawMessage) any) *Machine {
	t.Helper()
	return wireNodeRPC(t, func(_ context.Context, method string, p json.RawMessage) (any, error) {
		if method != "session.items" {
			return nil, fmt.Errorf("unexpected method: %s", method)
		}
		return reply(p), nil
	})
}

func wireNodeRPC(t *testing.T, reply rpc.Handler) *Machine {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	h2nR, h2nW := io.Pipe()
	n2hR, n2hW := io.Pipe()
	hp, np := rpc.New("h", h2nW), rpc.New("n", n2hW)
	np.OnRequest = reply
	done := make(chan struct{}, 2)
	go func() { defer func() { done <- struct{}{} }(); _ = hp.Serve(ctx, n2hR) }()
	go func() { defer func() { done <- struct{}{} }(); _ = np.Serve(ctx, h2nR) }()
	t.Cleanup(func() {
		cancel()
		_ = h2nR.Close()
		_ = h2nW.Close()
		_ = n2hR.Close()
		_ = n2hW.Close()
		for range 2 {
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Error("RPC cleanup timed out")
			}
		}
	})
	m := newMachine(&Hub{}, MachineConfig{ID: "m1"})
	m.peer = hp
	return m
}

func wireFoldActivity(t *testing.T, add wireAdder, now time.Time) {
	t.Helper()
	meta := &transcript.Meta{}
	meta.TrackTurnState()
	var items []proto.Item
	for seq, line := range []string{
		`{"type":"user","uuid":"activity-input","message":{"role":"user","content":"Check the project"}}`,
		`{"type":"assistant","uuid":"activity-read","message":{"role":"assistant","content":[{"type":"tool_use","id":"read-example","name":"Read","input":{"file_path":"/work/a.go"}}]}}`,
		`{"type":"user","uuid":"activity-read-result","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"read-example","content":"file contents"}]}}`,
		`{"type":"assistant","uuid":"activity-edit","message":{"role":"assistant","content":[{"type":"tool_use","id":"edit-example","name":"Edit","input":{"file_path":"/work/a.go","old_string":"a","new_string":"b"}}]}}`,
		`{"type":"user","uuid":"activity-edit-result","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"edit-example","content":"OK"}]}}`,
		`{"type":"assistant","uuid":"activity-check","message":{"role":"assistant","content":[{"type":"tool_use","id":"check-example","name":"Bash","input":{"command":"go vet ./...","description":"Check the package"}}]}}`,
		`{"type":"user","uuid":"activity-check-result","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"check-example","content":"OK"}]}}`,
		`{"type":"assistant","uuid":"activity-pending","message":{"role":"assistant","content":[{"type":"tool_use","id":"pending-example","name":"Bash","input":{"command":"go test ./...","description":"Run the suite"}}]}}`,
		`{"type":"user","uuid":"activity-pending-result","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"pending-example","content":"OK"}]}}`,
		`{"type":"assistant","uuid":"activity-next","message":{"role":"assistant","content":[{"type":"tool_use","id":"next-example","name":"Read","input":{"file_path":"/work/review.txt"}}]}}`,
	} {
		line = `{"timestamp":"` + now.Format(time.RFC3339Nano) + `",` + line[1:]
		items = append(items, transcript.ParseLine(seq+1, []byte(line), meta)...)
	}
	first, through, advanced := 8, 7, 10
	const history = "activity-history"
	firstPage := itemframes.Page{Items: transcript.FoldWork(items[:first]), Span: itemSpan{History: history, ToSeq: &first}}
	b, err := itemframes.BoundedPage(firstPage, itemframes.Backward)
	if err != nil {
		t.Fatal(err)
	}
	add("items", "items_folded_activity", "The first page includes an activity summary and the pending raw call.",
		"items", b, map[string]any{"/items/1/fold/activity/read_files": 1, "/items/1/fold/activity/edited_files": 1,
			"/items/1/fold/activity/latest/label": "Check the package", "/items/2/facets/tool/title": "Run the suite", "/to_seq": first},
		"server/internal/transcript/fold.go: FoldWork", "server/internal/hub/itemframes/page.go: BoundedPage")
	address := [2]string{"m1", "s1"}
	update := itemframes.UpdateEvent(address, itemframes.Page{Items: items[first:], Span: itemSpan{
		History: history, FromSeq: &first, ToSeq: &advanced,
	}}, "fixture:4")
	frame := itemframes.Frames(address[0], address[1], update)[0]
	add("item_events", "items_folded_activity_upsert", "The pending call receives its raw result and the next call arrives.",
		"event", frame, map[string]any{"/items/0/tool_use_id": "pending-example", "/items/0/kind": "tool_result",
			"/items/1/facets/tool/kind": "read", "/from_seq": first, "/to_seq": advanced},
		"server/internal/transcript/transcript.go: ParseLine", "server/internal/hub/itemframes/frames.go: UpdateEvent")
	correctedCall := transcript.ParseLine(6, []byte(`{"timestamp":"`+now.Format(time.RFC3339Nano)+`","type":"assistant","uuid":"activity-check","message":{"role":"assistant","content":[{"type":"tool_use","id":"check-example","name":"Bash","input":{"command":"go vet ./...","description":"Recheck the package"}}]}}`), meta)
	historical := itemframes.UpdateEvent(address, itemframes.Page{Items: correctedCall, Span: itemSpan{
		History: history, FromSeq: &first, ToSeq: &first,
	}}, "fixture:5")
	add("item_events", "items_folded_activity_historical_upsert", "A raw upsert changes a tool start inside a closed fold without advancing coverage.",
		"event", itemframes.Frames(address[0], address[1], historical)[0], map[string]any{
			"/items/0/seq": 6, "/items/0/facets/tool/title": "Recheck the package", "/from_seq": first, "/to_seq": first},
		"server/internal/transcript/transcript.go: ParseLine", "server/internal/hub/itemframes/frames.go: UpdateEvent")
	begin := 2
	updated := slices.Clone(items[begin-1 : through])
	updated[6-begin] = correctedCall[0]
	corrected := itemframes.Page{Items: transcript.FoldWork(updated), FoldedRange: true, Span: itemSpan{
		History: history, FromSeq: &begin, ToSeq: &through,
	}}
	b, err = itemframes.BoundedPage(corrected, itemframes.Range)
	if err != nil {
		t.Fatal(err)
	}
	add("items", "items_folded_activity_range", "A negotiated correction page keeps activity and acknowledges the inclusive source range.",
		"items_range", b, map[string]any{"/items/0/fold/activity/latest/kind": "execute", "/folded_range": true,
			"/items/0/fold/activity/latest/label": "Recheck the package", "/from_seq": begin, "/to_seq": through},
		"server/internal/transcript/fold.go: FoldWork", "server/internal/hub/itemframes/page.go: BoundedPage")
}

func wireItemEvents(t *testing.T, add wireAdder, now time.Time, items []proto.Item) {
	from, to := 0, 8
	c := &client{out: make(chan []byte, 1), subs: map[[2]string]bool{{"m1", "s1"}: true}, lazy: true}
	h := &Hub{clients: map[*client]struct{}{c: {}}}
	h.itemsToSubscribers("m1", "s1", items, itemSpan{History: "history_example", FromSeq: &from, ToSeq: &to}, false)
	add("item_events", "items_live_lazy", "实时事件保留起点零值，并按订阅要求移除图片数据。", "event", wireReceive(t, c), map[string]any{"/type": "items", "/from_seq": 0, "/to_seq": 8, "/backlog": false, "/has_more": nil, "/more_after": false, "/items/1/image/lazy": true, "/items/1/image/data": ""}, "server/internal/hub/http.go: Hub.itemsToSubscribers")
	legacy := &client{out: make(chan []byte, 1), subs: c.subs}
	addTestClient(h, legacy)
	c.urlFeatures = map[string]bool{proto.FeatureSessionStream: true}
	anchor := proto.LiveAnchor{Turn: 8, Rev: 1, NativeInputID: "native-input", ClientMessageID: "fixture-input", InputSeq: 21}
	h.publishLiveDelta("m1", proto.SessionTextDelta{SessionID: "s1", Text: "hello", LiveAnchor: anchor})
	add("item_events", "text_patch_snapshot", "A negotiated subscriber first receives a complete live text observation.", "event", wireReceive(t, c),
		map[string]any{"/type": "text_patch", "/offset": 0, "/text": "hello", "/turn": 8, "/rev": 1,
			"/native_input_id": "native-input", "/client_msg_id": "fixture-input", "/input_seq": 21}, "server/internal/proto/live.go")
	add("item_events", "text_delta_legacy", "A subscriber without patches receives complete text without an anchor.", "event", wireReceive(t, legacy),
		map[string]any{"/type": "delta", "/text": "hello", "/turn": nil, "/rev": nil, "/offset": nil}, "server/internal/hub/liveframes/frames.go")
	anchor.Rev = 2
	h.publishLiveDelta("m1", proto.SessionTextDelta{SessionID: "s1", Text: "hello world", LiveAnchor: anchor})
	add("item_events", "text_patch_append", "A growing observation sends only its UTF-8 suffix.", "event", wireReceive(t, c), map[string]any{"/type": "text_patch", "/offset": 5, "/text": " world", "/turn": 8, "/rev": 2}, "server/internal/proto/live.go")
	c.urlFeatures[proto.FeatureSessionThinkingStream] = true
	legacy.urlFeatures = map[string]bool{proto.FeatureSessionThinkingStream: true}
	wireReceive(t, legacy)
	anchor.Rev = 3
	h.publishLiveDelta("m1", proto.SessionTextDelta{SessionID: "s1", Text: "**Checking the result**", Phase: proto.TurnPhaseThinking, LiveAnchor: anchor})
	add("item_events", "text_patch_thinking", "A negotiated thinking observation carries its phase and exchange anchor.", "event", wireReceive(t, c), map[string]any{"/type": "text_patch", "/offset": 0, "/phase": "thinking", "/turn": 8, "/rev": 3}, "server/internal/proto/live.go")
	add("item_events", "text_delta_legacy_thinking", "A legacy whole-text observation retains the negotiated phase.", "event", wireReceive(t, legacy),
		map[string]any{"/type": "delta", "/phase": "thinking", "/text": "**Checking the result**"}, "server/internal/hub/liveframes/frames.go")
	removeTestClient(h, legacy)
	anchor.Rev++
	h.publishLiveDelta("m1", proto.SessionTextDelta{SessionID: "s1", LiveAnchor: anchor})
	add("item_events", "text_patch_clear", "An empty observation clears the previous text while retaining its anchor.", "event", wireReceive(t, c),
		map[string]any{"/type": "text_patch", "/offset": 0, "/text": "", "/turn": 8, "/rev": 4}, "server/internal/proto/live.go")
	textFragment, err := json.Marshal(proto.SessionTextPatch{
		Type: "text_patch", MachineID: "m1", SessionID: "s1", TextPatch: proto.TextPatch{Offset: 0, Text: "hello", More: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	add("item_events", "text_patch_fragment", "A nonfinal fragment carries more and may omit the anchor.", "event", textFragment,
		map[string]any{"/type": "text_patch", "/offset": 0, "/more": true, "/turn": nil, "/rev": nil}, "server/internal/proto/live.go")
	c.urlFeatures[proto.FeatureSessionTurns] = true
	turnMachine := newMachine(h, MachineConfig{ID: "m1"})
	turnMachine.info.Protocol, turnMachine.info.Capabilities = 1, []string{nodeproto.SessionTurns}
	turnMachine.onEvent(proto.EventTurnStarted, json.RawMessage(`{"session_id":"s1","turn":9,"input_seq":21,"client_msg_id":"fixture-input","future_field":true}`))
	add("item_events", "turn_started", "The negotiated boundary names the admitted input.", "event", wireReceive(t, c),
		map[string]any{"/type": "turn.started", "/turn": 9, "/input_seq": 21, "/client_msg_id": "fixture-input"}, "server/internal/proto/live.go")
	turnMachine.onEvent(proto.EventTurnEnded, json.RawMessage(`{"session_id":"s1","turn":9}`))
	add("item_events", "turn_ended", "The negotiated boundary names the completed turn.", "event", wireReceive(t, c),
		map[string]any{"/type": "turn.ended", "/turn": 9}, "server/internal/proto/live.go")

	typed := []proto.Item{
		{ID: "example_call", Role: "assistant", Kind: proto.KindToolUse, Seq: 1, TS: now, ToolName: "Bash", ToolUseID: "check",
			Facets: &proto.ItemFacets{Tool: &proto.ToolFacet{Kind: proto.ToolKindExecute, Name: "Bash"}}},
		{ID: "example_result", Role: "user", Kind: proto.KindToolResult, Seq: 2, TS: now, ToolUseID: "check",
			Outcome: &proto.ToolOutcome{Status: proto.OutcomeOK, ExitCode: new(0), DurationMS: new(int64(125))}},
	}
	h.itemsToSubscribers("m1", "s1", typed, itemSpan{}, false)
	add("item_events", "items_turn_facets", "An item event relays the tool kind and outcome, including an exit code of zero.",
		"event", wireReceive(t, c), map[string]any{"/items/0/facets/tool/kind": "execute", "/items/1/outcome/exit_code": 0,
			"/items/1/outcome/duration_ms": 125}, "server/internal/hub/http.go: Hub.itemsToSubscribers")
	h.itemsToSubscribers("m1", "s1", []proto.Item{
		{ID: "example_collaboration", Role: "user", Kind: proto.KindToolResult, Seq: 3, TS: now, ToolUseID: "send",
			Facets: &proto.ItemFacets{Collaboration: &proto.CollaborationFacet{Kind: "send", Status: proto.InputHeld, Reason: proto.InputReasonBypass,
				TargetMachine: "example-peer-box", TargetSessionID: "codex-peer", InputID: "fixture-input", Text: "Check the package"}}},
		{ID: "example_relay", Role: "user", Kind: proto.KindText, Seq: 4, TS: now, Text: "Check the package",
			Source: &proto.MessageSource{Kind: proto.SourceConversation, MachineID: "example-peer-box", ConversationID: "codex-peer",
				ScheduleRunID: "run-example", Origin: proto.MessageOrigin{Kind: "schedule", Transport: "relay", Visibility: "normal", Notify: "silent"}}},
	}, itemSpan{}, false)
	add("item_events", "items_collaboration", "A collaboration result carries the recipient address and input ID. A relay preserves the sender address.",
		"event", wireReceive(t, c), map[string]any{"/items/0/facets/collaboration/input_id": "fixture-input",
			"/items/0/facets/collaboration/target_session_id": "codex-peer", "/items/0/facets/collaboration/status": "held",
			"/items/0/facets/collaboration/reason": "bypass_permissions", "/items/1/source/machine_id": "example-peer-box", "/items/1/source/origin/kind": "schedule", "/items/1/source/origin/transport": "relay"},
		"server/internal/proto/turnmodel_gen.go")
	from, to = 8, 10
	h.itemsToSubscribers("m1", "s1", nil, itemSpan{History: "history_example", FromSeq: &from, ToSeq: &to}, false)
	add("item_events", "items_empty_advance", "没有内容块的行仍发送空数组和连续性范围。", "event", wireReceive(t, c), map[string]any{"/items": []any{}, "/from_seq": 8, "/to_seq": 10}, "server/internal/hub/http.go: Hub.itemsToSubscribers", "AGENTS/protocol/protocol.md: items 的连续性")
	address := [2]string{"m1", "s1"}
	upsert := itemframes.UpdateEvent(address, itemframes.Page{Items: typed[1:], Span: itemSpan{
		History: "history_example", FromSeq: &to, ToSeq: &to,
	}}, "fixture:3")
	frame := itemframes.Frames(address[0], address[1], upsert)[0]
	add("item_events", "item_upsert_cursor", "A negotiated upsert changes an older row and advances its update cursor while coverage stays put.",
		"event", frame, map[string]any{"/type": "items", "/item_cursor": "fixture:3", "/from_seq": 10, "/to_seq": 10,
			"/items/0/seq": 2}, "server/internal/hub/itemframes/frames.go: UpdateEvent")
	reset := itemframes.Frames(address[0], address[1], itemframes.ResetEvent(address))[0]
	add("item_events", "item_upsert_reset", "An expired update cursor requests a fresh authoritative newest page.",
		"event", reset, map[string]any{"/type": "items", "/item_reset": true, "/items": []any{}, "/item_cursor": nil},
		"server/internal/hub/itemframes/frames.go: ResetEvent")
	part, _ := itemframes.Part(frame, itemframes.Digest(frame), 0, len(frame)/2+1)
	fragment, err := json.Marshal(itemframes.FragmentEnvelope(address[0], address[1], part))
	if err != nil {
		t.Fatal(err)
	}
	add("item_events", "item_upsert_fragment", "A bounded WebSocket fragment has no coverage or update cursor until its item event is assembled.",
		"event", fragment, map[string]any{"/type": "item_fragment", "/item_fragment/index": 0, "/item_fragment/total": 2,
			"/from_seq": nil, "/to_seq": nil, "/item_cursor": nil}, "server/internal/hub/itemframes/frames.go: FragmentEnvelope")
	fragment, err = json.Marshal(itemframes.PageFragment{Part: part})
	if err != nil {
		t.Fatal(err)
	}
	add("items", "items_http_fragment", "An indivisible HTTP item group is returned in byte parts from one verified page revision.",
		"items", fragment, map[string]any{"/item_fragment/index": 0, "/item_fragment/total": 2,
			"/item_fragment/digest": part.Digest, "/items": nil}, "server/internal/hub/http.go: writeBoundedItemPage")
	for _, scenario := range []string{"latest", "catchup", "capped"} {
		calls := 0
		m := wireNode(t, func(p json.RawMessage) any {
			calls++
			var args struct {
				AfterSeq int `json:"after_seq"`
			}
			if err := json.Unmarshal(p, &args); err != nil {
				return nil
			}
			seq := args.AfterSeq + 1
			out := map[string]any{"items": []proto.Item{{ID: fmt.Sprintf("entry_%d#0", seq), Seq: seq, TS: now, Role: "assistant", Kind: proto.KindText, Text: "示例回复。"}}, "history": "history_example", "to_seq": seq, "has_more": true}
			if scenario != "latest" {
				out["from_seq"] = args.AfterSeq
				out["more_after"] = scenario == "capped"
			}
			return out
		})
		c := &client{out: make(chan []byte, backlogPages+1)}
		since := 0
		if scenario != "latest" {
			since = 10
		}
		(&Hub{}).sendBacklog(context.Background(), c, m, "s1", since)
		var raw json.RawMessage
		for len(c.out) > 0 {
			raw = wireReceive(t, c)
		}
		fields := map[string]any{"/backlog": true, "/history": "history_example", "/more_after": false}
		switch scenario {
		case "latest":
			fields["/has_more"] = true
			fields["/from_seq"] = nil
			fields["/to_seq"] = 1
		case "catchup":
			fields["/has_more"] = nil
			fields["/from_seq"] = 10
			fields["/to_seq"] = 11
		case "capped":
			if calls != backlogPages {
				t.Fatalf("expected capped backlog, got %d pages", calls)
			}
			fields["/has_more"] = nil
			fields["/more_after"] = true
			fields["/from_seq"] = 10 + backlogPages - 1
			fields["/to_seq"] = 10 + backlogPages
		}
		add("item_events", "items_backlog_"+scenario, "订阅补发按最新页、接续补发或补发上限设置分页字段。", "event", raw, fields, "server/internal/hub/http.go: Hub.sendBacklog", "AGENTS/protocol/protocol.md: WebSocket / items 的连续性")
	}
	m := wireNode(t, func(json.RawMessage) any {
		return map[string]any{"items": items, "has_more": false, "more_after": true, "history": "history_example", "from_seq": 0, "to_seq": 8}
	})
	req := httptest.NewRequest("GET", "/api/v1/sessions/m1/s1/items?after_seq=0&lazy_images=1", nil)
	req.SetPathValue("sid", "s1")
	w := httptest.NewRecorder()
	(&Hub{}).sessionItems(w, req, m)
	add("items", "items_http_after", "HTTP 增量页保留连续性、后续页标记和图片占位。", "items_after", wireBody(t, w, 200), map[string]any{"/from_seq": 0, "/to_seq": 8, "/more_after": true, "/items/1/image/lazy": true}, "server/internal/hub/http.go: Hub.sessionItems")
	rangeNode := wireNode(t, func(json.RawMessage) any {
		return map[string]any{"items": items[:1], "more": true}
	})
	req = httptest.NewRequest("GET", "/api/v1/sessions/m1/s1/items?from_seq=1&through_seq=8", nil)
	req.SetPathValue("sid", "s1")
	w = httptest.NewRecorder()
	(&Hub{}).sessionItems(w, req, rangeNode)
	add("items", "items_fold_range", "展开折叠的分页使用 more 表示范围尚未读完。", "items_range", wireBody(t, w, 200),
		map[string]any{"/items/0/id": "entry_text#0", "/more": true},
		"server/internal/hub/http.go: Hub.sessionItems")
}

func wireHistoryCoverage(t *testing.T, add wireAdder, input proto.Item) {
	t.Helper()
	const session = "/api/v1/sessions/m1/s1/items"
	read := func(query string, m *Machine) json.RawMessage {
		t.Helper()
		req := httptest.NewRequest("GET", session+query, nil)
		req.SetPathValue("sid", "s1")
		w := httptest.NewRecorder()
		(&Hub{}).sessionItems(w, req, m)
		return wireBody(t, w, http.StatusOK)
	}
	const generation = "history_example"
	page := itemframes.Page{Items: []proto.Item{input}, HasMore: true, Partial: true,
		Span: itemSpan{History: generation, ToSeq: &input.Seq}}
	partial := wireNode(t, func(json.RawMessage) any { return page })
	add("items", "items_http_partial", "The hub preserves incomplete source coverage on a history page.",
		"items", read("?before_seq=2", partial), map[string]any{"/partial": true, "/history": generation, "/has_more": true, "/to_seq": input.Seq},
		"server/internal/hub/http.go: Hub.sessionItems")
	c := &client{out: make(chan []byte, 1)}
	(&Hub{}).sendBacklog(context.Background(), c, partial, "s1", 0)
	add("item_events", "items_backlog_partial", "An incomplete history replay preserves the source's partial marker.",
		"event", wireReceive(t, c), map[string]any{"/type": "items", "/backlog": true, "/partial": true, "/history": generation},
		"server/internal/hub/http.go: Hub.sendBacklog")
	strictPage := page
	strictPage.Partial, strictPage.StrictRead = false, true
	strict := wireNode(t, func(json.RawMessage) any { return strictPage })
	add("items", "items_http_strict", "The hub relays the node's strict read acknowledgement.",
		"items", read("?strict=1", strict), map[string]any{"/strict_read": true, "/partial": nil},
		"server/internal/hub/http.go: Hub.sessionItems")
	positions := transcript.UserInputPositions(page.Items)
	index := wireNode(t, func(json.RawMessage) any {
		return proto.UserInputIndex{LogicalSegments: 2, Inputs: positions, Total: len(positions), History: generation}
	})
	add("items", "items_user_input_index", "The input index carries transcript positions, a preview and a generation.",
		"user_input_index", read("?user_inputs=1", index), map[string]any{"/logical_segments": 2, "/total": 1, "/inputs/0/id": input.ID, "/inputs/0/seq": input.Seq, "/inputs/0/preview": input.Text, "/history": generation},
		"server/internal/hub/http.go: Hub.sessionItems", "server/internal/transcript/user_inputs.go: UserInputPositions")

	var history []proto.Item
	for i := 1; i <= 56; i++ {
		item := proto.Item{ID: fmt.Sprintf("example-input-%d#0", i), Seq: 3 * i, Role: "user", Kind: proto.KindText,
			Text: fmt.Sprintf("Example question %d", i)}
		switch i {
		case 1:
			item.Text = "> Quoted material\nCompare the examples\n<attached_images>\n/work/example.png\n</attached_images>"
		case 2:
			item.Text = "<attached_images>\n/work/example.png\n</attached_images>"
		case 3:
			item.Text = "检查历史记录"
		}
		history = append(history, item)
		if i == 3 {
			history = append(history,
				proto.Item{ID: "example-supervision", Seq: 10, Role: "user", Kind: proto.KindText,
					Text: prompts.RenderSupervise(prompts.Supervise{Entries: []prompts.SuperviseEntry{{ID: "demo-task", Title: "Review examples"}}})},
				proto.Item{ID: "example-resumed", Seq: 11, Role: "user", Kind: proto.KindText,
					Text: prompts.RenderDecisionAnswered(prompts.DecisionAnswered{ID: "odc_example", Question: "Proceed?", Answer: "Yes"})},
			)
		}
	}
	long := transcript.UserInputPositions(history)
	longIndex := wireNode(t, func(json.RawMessage) any {
		return proto.UserInputIndex{LogicalSegments: 2, Inputs: long, Total: len(long), History: generation}
	})
	add("items", "items_main_timeline_index", "An older Main input has a preview without loading its history page.",
		"user_input_index", read("?user_inputs=1", longIndex), map[string]any{
			"/logical_segments": 2, "/total": 56, "/inputs/0/preview": "Compare the examples", "/inputs/1/attachments_only": 1,
			"/inputs/1/image_only": true, "/inputs/2/preview": "检查历史记录", "/inputs/3/seq": 12,
		}, "server/internal/hub/http.go: Hub.sessionItems", "server/internal/transcript/user_inputs.go: UserInputPositions")
}

func wireErrors(t *testing.T, add wireAdder) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/api/v1/sessions", nil)
	r.RemoteAddr = "127.0.0.1:1234" // from the LAN, so the answer is the plain 401 every client sees
	newTestHub(t).auth(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("unauthenticated request reached handler") })).ServeHTTP(w, r)
	add("errors", "unauthorized", "未鉴权响应保持字符串 error 字段。", "error", wireBody(t, w, 401), map[string]any{"/error": "invalid token"}, "server/internal/hub/http.go: Hub.auth")
	for _, code := range []string{"input_draft", "dialog_open", "prompt_changed"} {
		data := json.RawMessage(`{"delivered":"none"}`)
		if code == "input_draft" {
			data = json.RawMessage(`{"delivered":"none","draft":"❯ 示例草稿","clearable":"示例草稿"}`)
		}
		w := httptest.NewRecorder()
		callErr(w, &rpc.Error{Code: code, Message: "请先处理示例终端状态。", Data: data})
		fields := map[string]any{"/error": "请先处理示例终端状态。", "/code": code, "/delivered": "none"}
		if code == "input_draft" {
			fields["/draft"] = "❯ 示例草稿"
			fields["/clearable"] = "示例草稿"
		}
		add("errors", "conflict_"+code, "拒绝操作的错误字段与 error 平铺在同一层。", "error", wireBody(t, w, 409), fields, "server/internal/hub/http.go: callErr", "AGENTS/protocol/protocol.md: 发消息 / 终端对话框")
	}
	w = httptest.NewRecorder()
	apierr.ImagesOverLimit(w, proto.DefaultImageLimits, proto.ImagesPerMessage+1)
	add("errors", "images_over_limit", "A message with more pictures than a message holds: the limits and the count as numbers beside the error, flat like the other fields (#12973).", "error",
		wireBody(t, w, http.StatusRequestEntityTooLarge), map[string]any{"/code": proto.CodeImagesOverLimit, "/delivered": "none", "/limit/per_message": proto.ImagesPerMessage, "/got/images": proto.ImagesPerMessage + 1},
		"server/internal/apierr/images.go: ImagesOverLimit", "AGENTS/protocol/protocol.md: Pictures in a message")
}

func wireCompatibility(t *testing.T, files map[string][]wireSample, add wireAdder, ws, httpJSON func(any) json.RawMessage, now time.Time) {
	add("compatibility", "unknown_event_ignored", "未知事件被当前 iOS 忽略。", "compat_event", ws(map[string]any{"type": "future_event", "extra": true}), map[string]any{}, "AGENTS/protocol/protocol.md")
	files["compatibility"][0].Expected.Accepted = false
	add("compatibility", "hello_unknown_field", "握手中的未知键不会影响已知字段。", "compat_event", ws(map[string]any{"type": "hello", "features": []string{"future_feature"}, "future_field": map[string]any{"enabled": true}}), map[string]any{"/type": "hello", "/features": []string{"future_feature"}}, "AGENTS/protocol/protocol.md")
	add("compatibility", "hello_missing_features", "旧握手缺少能力列表时按空列表处理。", "compat_event", ws(map[string]any{"type": "hello"}), map[string]any{"/features": []any{}}, "AGENTS/protocol/protocol.md")
	add("compatibility", "items_legacy_null", "旧事件的空 items 按空数组处理，连续性字段保持缺省。", "compat_event", ws(map[string]any{"type": "items", "machine_id": "m1", "session_id": "s1", "items": nil}),
		map[string]any{"/items": []any{}, "/history": nil, "/from_seq": nil, "/to_seq": nil, "/backlog": false, "/more_after": false},
		"AGENTS/protocol/protocol.md: items 的连续性")
	add("compatibility", "session_unknown_enums", "未知会话状态降级为 unknown。", "compat_session", httpJSON(proto.Session{SessionID: "s1", Status: "future_status", State: "future_state", UpdatedAt: now}), map[string]any{"/status": "unknown", "/state": "unknown"}, "AGENTS/protocol/protocol.md")
	add("compatibility", "session_missing_fields", "旧会话缺字段时使用当前 iOS 的默认值。", "compat_session", httpJSON(map[string]any{"session_id": "s1", "status": "blocked"}), map[string]any{"/machine_id": "", "/title": "", "/state": "needs_you", "/assistant": false, "/pending_interactions": 0}, "AGENTS/protocol/protocol.md")
	add("compatibility", "item_unknown_kind", "未知内容块类型降级为 unknown。", "compat_event", ws(map[string]any{"type": "items", "machine_id": "m1", "session_id": "s1", "items": []proto.Item{{ID: "entry_future#0", Seq: 1, TS: now, Role: "assistant", Kind: "future_kind"}}}), map[string]any{"/items/0/kind": "unknown"}, "AGENTS/protocol/protocol.md")
	add("compatibility", "item_future_facets", "Unknown facet fields and enum values leave the legacy item readable.",
		"compat_event", ws(map[string]any{"type": "items", "machine_id": "m1", "session_id": "s1", "items": []any{
			map[string]any{"id": "future", "kind": "notice", "role": "system", "seq": 1, "ts": now, "text": "A status update",
				"facets": map[string]any{"future_facet": true, "notice": map[string]any{"code": "future_notice", "severity": "info"},
					"tool": map[string]any{"kind": "future_tool", "name": "Example"}}},
		}}), map[string]any{"/items/0/kind": "notice", "/items/0/text": "A status update"},
		"AGENTS/protocol/protocol.md: Turn model")
	for _, bad := range []struct {
		name, desc string
		body       any
	}{
		{"hello_wrong_known_type", "已知信封键类型错误会让整条握手被丢弃。", map[string]any{"type": "hello", "features": []string{}, "state": map[string]any{"enabled": true}}},
		{"session_bad_optional_field", "当前 iOS 不会单独忽略类型错误的会话增强字段。", map[string]any{"type": "sessions", "machine_id": "m1", "sessions": []any{map[string]any{"session_id": "s1", "background": "invalid"}}}},
		{"interaction_unknown_kind", "当前 iOS 不支持未知交互类型的降级解码。", map[string]any{"type": "interaction", "interaction": proto.Interaction{ID: "ix_future", MachineID: "m1", SessionID: "s1", Kind: "future_kind", CreatedAt: now, ExpiresAt: now}}},
	} {
		add("compatibility", bad.name, bad.desc, "compat_event", ws(bad.body), map[string]any{}, "AGENTS/protocol/protocol.md")
		files["compatibility"][len(files["compatibility"])-1].Expected.Accepted = false
	}
	add("compatibility", "session_zero_time", "Go 零时间能解码，但不算有意义的日期。", "compat_session", httpJSON(proto.Session{SessionID: "s1"}), map[string]any{"/updated_at_meaningful": false, "/seen_at_meaningful": false}, "server/internal/proto/session.go: Session")
	add("compatibility", "date_at_cutoff", "当前 iOS 将 2000 年起点本身也判为无意义日期。", "compat_session", httpJSON(map[string]any{"session_id": "s1", "updated_at": "2000-01-01T00:00:00Z"}), map[string]any{"/updated_at_meaningful": false}, "AGENTS/protocol/protocol.md")
	for i := range files["errors"] {
		switch {
		case i == 0:
			files["errors"][i].HTTPStatus = 401
		case files["errors"][i].Name == "images_over_limit":
			files["errors"][i].HTTPStatus = http.StatusRequestEntityTooLarge
		default:
			files["errors"][i].HTTPStatus = 409
		}
	}
}

// wireFeed: an assistant conversation's feed with an answered record in full (#1231) and one from before it.
func wireFeed(t *testing.T, add func(file, name, description, decoder string, input json.RawMessage, fields map[string]any, sources ...string),
	httpJSON func(any) json.RawMessage, now time.Time) {
	ix := proto.Interaction{ID: "ix_example", Kind: proto.IxQuestion, Questions: []proto.Question{{Question: "第一步放在哪里？"}, {Question: "示例插件叫什么？"}}}
	r := proto.Resolution{Answers: map[string]string{"第一步放在哪里？": "放到独立仓库（推荐）\n先只迁一个", "示例插件叫什么？": "example-plugin"}}
	// The record as the assistant writes it when the user answers a card of a conversation's task's agent.
	h := newTestHub(t)
	connectAssistant(t, h)
	taskIn(t, h, "conv_example")
	ix.MachineID, ix.SessionID = "box", "s1"
	h.asst().InteractionResolved(context.Background(), assistantwire.InteractionResolved{Interaction: ix, Resolution: r, Status: "resolved"})
	settleAssistant(h)
	var written []assistant.FeedItem
	all, _ := feed(h, "conv_example")
	for _, f := range all {
		if f.Kind == "answered" {
			written = append(written, f)
		}
	}
	if len(written) != 1 {
		t.Fatalf("feed = %+v", all)
	}
	full := written[0].Body
	legacy, _ := json.Marshal(map[string]string{"question": "使用 Bash", "answer": "批准了"})
	items := []assistant.FeedItem{
		{ID: "feed_1", Conversation: "conv_example", At: now, Kind: "answered", Ref: "todo_example", Body: full},
		{ID: "feed_2", Conversation: "conv_example", At: now, Kind: "answered", Ref: "todo_example", Body: legacy},
	}
	// what decisions.Keeper is given, as outside_decisions.go writes it
	decided, _ := json.Marshal(map[string]any{"question": "Which port?", "answer": "8080；Friday, after lunch", "items": []map[string]string{
		{"id": "odc_port", "question": "Which port?", "action_id": "o1", "answer": "8080", "note": "Behind the proxy", "todo_id": "todo_example"},
		{"id": "odc_day", "question": "Which day?", "action_id": "__custom__", "answer": "Friday, after lunch"}}})
	items = append(items, assistant.FeedItem{ID: "feed_3", Conversation: "conv_example", At: now, Kind: "answered", Body: decided})
	add("feed", "feed_answered_items", "回答记录带一行摘要，并按问题成对保存完整的问题和回答（保留换行）；一次答复的多项决策是一条记录，各带决策与待办的 id；旧记录只有摘要。", "feed",
		httpJSON(map[string]any{"items": items, "plans": map[string]*assistant.TaskPlan{}}),
		map[string]any{"/items/0/kind": "answered", "/items/0/body/answer": "放到独立仓库（推荐） 先只迁一个；example-plugin",
			"/items/0/body/items/0/answer": "放到独立仓库（推荐）\n先只迁一个", "/items/0/body/items/1/question": "示例插件叫什么？",
			"/items/0/body/items/1/id": "ix_example", "/items/1/body/answer": "批准了", "/items/1/body/items": nil,
			"/items/2/body/items/0/todo_id": "todo_example", "/items/2/body/items/1/action_id": "__custom__", "/items/2/ref": nil},
		"server/internal/assistant/answered.go: answeredBody, answeredItems", "server/internal/assistant/outside_decisions.go: KeepAnswers",
		"AGENTS/protocol/protocol.md: 任务和对话动态")
	memoryBody, _ := json.Marshal(map[string]any{"action": "added", "title": "Example memory", "summary": "Remember the preference.",
		"domain": "tooling", "category": "问答记忆", "kind": "qa", "page": "qa:example-memory"})
	add("feed", "feed_memory_receipt", "Non-rule knowledge writes from the main conversation append a lightweight memory receipt with a path-free logical page reference.", "feed",
		httpJSON(map[string]any{"items": []assistant.FeedItem{{ID: "feed_mem_1", Conversation: "conv_example", At: now, Kind: "memory", Body: memoryBody}}, "plans": map[string]*assistant.TaskPlan{}}),
		map[string]any{"/items/0/kind": "memory", "/items/0/body/action": "added", "/items/0/body/category": "问答记忆", "/items/0/body/page": "qa:example-memory"},
		"server/internal/knowledge/memory.go: MemoryChange", "server/internal/assistant/fleet_tools.go: ruleLines.AddMemory")
}

// roomWireSamples are the shared chats (assistant/rooms): their rows, the owner's pages and the exchange between two
// installations.
func roomWireSamples(add func(file, name, description, decoder string, input json.RawMessage, fields map[string]any, sources ...string),
	httpJSON func(any) json.RawMessage) {
	const (
		room  = "room_000000000000000000000001"
		alice = "side_0000000000000000000000a1"
		bob   = "side_0000000000000000000000b1"
		card  = "card_000000000000000000000001"
		types = "server/internal/assistantwire/rooms.go"
		shape = "server/internal/assistant/rooms"
	)
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	later, leaves := at.Add(24*time.Hour), at.Add(5*time.Second)
	said := func(text string, decided bool) json.RawMessage {
		raw, _ := json.Marshal(assistantwire.RoomSaidBody{Text: text, Decided: decided})
		return raw
	}
	task, _ := json.Marshal(assistantwire.RoomTaskBody{Card: card, Title: "Check the rollout order", State: assistantwire.RoomCardWorking})
	event, _ := json.Marshal(assistantwire.RoomEventBody{What: assistantwire.RoomConnected})
	people := []assistantwire.RoomPerson{
		{Side: alice, Name: "Alice", Assistant: "Friday", Hue: "teal"},
		{Side: bob, Name: "Bob", Assistant: "Kira", Hue: "orange", Look: "persona-glasses", Photo: strings.Repeat("ab", 32)},
	}
	add("rooms", "room_row_invited", "An invitation nobody has taken yet.", "room_row",
		httpJSON(assistantwire.RoomRow{ID: room, State: assistantwire.RoomStateInvited, Me: alice, Host: alice, People: people[:1], ExpiresAt: &later, At: at}),
		map[string]any{"/state": "invited", "/expires_at": "2026-01-03T03:04:05Z"}, types)
	add("rooms", "room_row_comparing", "Both owners compare four words before anything crosses.", "room_row",
		httpJSON(assistantwire.RoomRow{ID: room, State: assistantwire.RoomStateComparing, Me: alice, Host: alice, People: people,
			Words: []string{"acorn", "maple", "otter", "pepper"}, Agreed: []string{bob}, Rev: 2, At: at}),
		map[string]any{"/state": "comparing", "/words/0": "acorn", "/agreed/0": bob}, types)
	people[0].HumanMention, people[1].HumanMention = "@Alice", "@Bob"
	add("rooms", "room_row_open", "An open chat: unread lines, an assistant at work, the other side unreachable.", "room_row",
		httpJSON(assistantwire.RoomRow{ID: room, TasksReady: true, ActiveTasks: 1, State: assistantwire.RoomStateOpen, Me: alice, Host: bob, People: people, Agreed: []string{alice, bob},
			Session: &assistantwire.SessionRef{MachineID: "m_example", SessionID: "s_example"}, Rev: 9, At: at, Unread: 2, LastReadSeq: 5,
			PermissionMode: proto.ModeBypass, DefaultPermissionMode: proto.ModeDefault,
			Attachments: true, Calls: true, Prompts: []assistantwire.RoomPrompt{{Line: "line_000000000000000000000007", Text: "Go ahead?", At: at}}, Paused: "line_000000000000000000000008",
			Now: []assistantwire.RoomNow{{Side: bob, Doing: assistantwire.RoomChecking, Answers: "line_000000000000000000000006"}}, AwaySince: &at, Muted: true, Groups: true}),
		map[string]any{"/tasks_ready": true, "/active_tasks": 1, "/host": bob, "/attachments": true, "/people/0/human_mention": "@Alice", "/people/1/human_mention": "@Bob", "/permission_mode": proto.ModeBypass, "/default_permission_mode": proto.ModeDefault, "/session/machine_id": "m_example", "/unread": 2, "/last_read_seq": 5, "/now/0/doing": "checking", "/muted": true, "/groups": true}, types)
	people[0].HumanMention, people[1].HumanMention = "", ""
	add("rooms", "room_row_closed", "A chat the other side ended stays readable.", "room_row",
		httpJSON(assistantwire.RoomRow{ID: room, State: assistantwire.RoomStateClosed, Me: alice, Host: alice, People: people, ClosedBy: "them", Rev: 11, At: at}),
		map[string]any{"/state": "closed", "/closed_by": "them"}, types)
	add("rooms", "room_lines_page", "A page of lines as the owner reads it: numbered ones, then ours that have not left.", "room_lines",
		httpJSON(assistantwire.RoomLines{More: true, Lines: []assistantwire.RoomLineView{
			{ID: "line_000000000000000000000001", Seq: 1, Kind: assistantwire.RoomKindEvent, Side: alice, At: at, Body: event},
			{ID: "line_000000000000000000000002", Seq: 2, Kind: assistantwire.RoomKindSaid, Side: bob, Assistant: true, At: at, Body: httpJSON(assistantwire.RoomSaidBody{Text: "@Alice Yes, at 22:00.", Decided: true, Answers: "line_000000000000000000000000"}), HumanMentions: []string{alice}},
			{ID: "line_000000000000000000000003", Seq: 3, Kind: assistantwire.RoomKindTask, Side: alice, Assistant: true, At: at, Body: task, TodoID: "todo_example"},
			{ID: "line_000000000000000000000004", Seq: 4, Kind: "poll_v2", Side: bob, At: at, Body: json.RawMessage(`{"question":"Lunch?"}`)},
			{ID: "line_000000000000000000000005", Kind: assistantwire.RoomKindSaid, Side: alice, At: at, Body: httpJSON(assistantwire.RoomSaidBody{Text: "Fine by me.", Attachments: []assistantwire.RoomAttachment{{Name: "notes.txt", Mime: "text/plain; charset=utf-8", Size: 2}}}), ReplyTo: "line_000000000000000000000002",
				Held: assistantwire.RoomHeldFiveSeconds, LeavesAt: &leaves},
		}}),
		map[string]any{"/more": true, "/lines/1/human_mentions/0": alice, "/lines/4/body/attachments/0/name": "notes.txt", "/lines/4/reply_to": "line_000000000000000000000002", "/lines/3/kind": "poll_v2", "/lines/4/held": "five_seconds"}, types, shape)
	addresses := []string{"https://hub.example.com:8443", "https://[2001:db8::7]:8443"}
	pin := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x5a}, 32))
	add("rooms", "room_create", "The page's request for an invitation: the room, the credential it minted, and where its hub says it is reached.", "room_create",
		httpJSON(assistantwire.RoomCreate{ID: room, Credential: "jd_example", Addresses: addresses, Pin: pin}),
		map[string]any{"/addresses/1": addresses[1], "/pin": pin}, types)
	add("rooms", "room_invitation_code", "What the line after persona-connect: carries, as base64url JSON.", "room_invitation_code",
		httpJSON(assistantwire.RoomInvitation{V: assistantwire.RoomVersion, Addresses: addresses, Pin: pin, Room: room, Credential: "jd_example", Manager: "assistant"}),
		map[string]any{"/v": 1, "/u/0": addresses[0], "/p": pin, "/m": "assistant"}, types, shape)
	add("rooms", "room_invitation_text", "The text to send in any messenger; the invitation in it is read out of the whole message.", "room_invitation",
		httpJSON(assistantwire.RoomInvitationText{Invitation: "Paste this whole message into your Persona to connect our assistants:\npersona-connect:eyJ2IjoxfQ"}),
		map[string]any{}, types, shape)
	profile := assistantwire.RoomProfile{Attachments: true, Name: "Bob", Assistant: "Kira", Hue: "orange", Look: "persona-glasses", At: 1784650000000}
	add("rooms", "room_sync_handshake", "The second call of a handshake shows the caller's nonce, side and profile.", "room_sync",
		httpJSON(assistantwire.RoomSync{V: assistantwire.RoomVersion, Hello: &assistantwire.RoomHello{Nonce: strings.Repeat("2a", 32), Side: bob}, Me: &profile}),
		map[string]any{"/v": 1, "/hello/side": bob, "/me/attachments": true}, types, shape)
	add("rooms", "room_sync_request", "A member's waiting call: its key, what it has, its own lines without a number, what its assistant is at.", "room_sync",
		httpJSON(assistantwire.RoomSync{V: assistantwire.RoomVersion, Key: strings.Repeat("9c", 32), Agreed: true, Wait: assistantwire.RoomWaitMax,
			Rooms: []assistantwire.RoomFrame{{ID: room, Have: 2, Now: assistantwire.RoomThinking, Lines: []assistantwire.RoomLine{
				{ID: "line_000000000000000000000006", Kind: assistantwire.RoomKindSaid, Side: bob, At: at, ReplyTo: "line_000000000000000000000002", Attachments: []assistantwire.RoomFile{{Name: "notes.txt", Data: []byte("hi")}}, Body: said("See you then.", false)}}}}}),
		map[string]any{"/wait": 25, "/rooms/0/lines/0/attachments/0/data": "aGk=", "/rooms/0/have": 2, "/rooms/0/now": "thinking"}, types, shape)
	add("rooms", "room_sync_answer", "The host's answer: the numbered lines the member lacks, among them its own, now numbered.", "room_sync",
		httpJSON(assistantwire.RoomSync{V: assistantwire.RoomVersion, Agreed: true, Rooms: []assistantwire.RoomFrame{{ID: room, Have: 6,
			Lines: []assistantwire.RoomLine{{ID: "line_000000000000000000000006", Seq: 6, Kind: assistantwire.RoomKindSaid, Side: bob, At: at,
				ReplyTo: "line_000000000000000000000002", Attachments: []assistantwire.RoomFile{{Name: "notes.txt", Data: []byte("hi")}}, Body: said("See you then.", false)}}}}}),
		map[string]any{"/rooms/0/lines/0/seq": 6, "/rooms/0/lines/0/reply_to": "line_000000000000000000000002"}, types, shape)
	have := int64(3)
	target := "line_000000000000000000000002"
	add("rooms", "room_reaction_sync", "A peer catches up with a removal without writing a line.", "room_sync",
		httpJSON(assistantwire.RoomSync{V: 1, Rooms: []assistantwire.RoomFrame{{ID: room, Have: 7, ReactionHave: &have, Reactions: []assistantwire.RoomReaction{{Revision: 5, TargetID: target, Actor: bob, Emoji: "👍", Active: false}}}}}),
		map[string]any{"/rooms/0/reaction_have": 3, "/rooms/0/reactions/0/active": false}, types)
	reaction := httpJSON(assistantwire.ReactionRow{Reactions: []assistantwire.ReactionGroup{{Emoji: "👍", Actors: []string{alice, bob}}}})
	add("rooms", "message_reaction_row", "Active reactions grouped by emoji on one message.", "rows_page",
		httpJSON(proto.RowsPage{Sets: []proto.RowSet{{Kind: proto.RowsReaction, Scope: "assistant", Digest: "example", Rows: []proto.Row{{ID: room + "\n" + target, Row: reaction}}}}}),
		map[string]any{"/sets/0/rows/0/row/reactions/0/actors/1": bob}, "server/internal/assistantwire/reactions.go")
	add("rooms", "room_sync_newer", "A newer side's half: a field and a kind of line this version does not know are read past.", "room_sync",
		json.RawMessage(`{"v":1,"reactions":[],"rooms":[{"id":"`+room+`","have":0,"lines":[{"id":"line_000000000000000000000007","seq":7,`+
			`"kind":"poll_v2","side":"`+alice+`","at":"2026-01-02T03:04:05Z","body":{"question":"Lunch?"}}]}]}`),
		map[string]any{"/rooms/0/lines/0/kind": "poll_v2"}, types, shape)
	const goal = "line_000000000000000000000021"
	actor := &assistantwire.RoomTaskActor{Side: bob, Kind: assistantwire.RoomActorAssistant}
	create := assistantwire.RoomTaskAction{Op: assistantwire.RoomTaskCreate, RoomTaskID: goal, Title: "Verify rollout", Goal: "Check the release", Acceptance: "Smoke test passes", Text: "@Kira check the release", To: actor}
	step := assistantwire.RoomTaskStep{StepID: card, Version: 1, PublicTitle: "Run smoke test", State: assistantwire.RoomCardWorking}
	history := []assistantwire.RoomLine{
		{ID: goal, Seq: 7, Kind: assistantwire.RoomKindRoomTask, Side: alice, Assistant: true, At: at, Body: httpJSON(create)},
		{ID: "line_000000000000000000000022", Seq: 8, Kind: assistantwire.RoomKindRoomTask, Side: bob, Assistant: true, At: at, Body: httpJSON(assistantwire.RoomTaskAction{Op: assistantwire.RoomTaskJoin, RoomTaskID: goal, Answers: goal, IfRev: 7, Text: "Testing the release"})},
		{ID: "line_000000000000000000000023", Seq: 9, Kind: assistantwire.RoomKindRoomTask, Side: bob, Assistant: true, At: at, Body: httpJSON(assistantwire.RoomTaskAction{Op: assistantwire.RoomTaskStepOp, RoomTaskID: goal, Step: &step})},
	}
	summary := assistantwire.RoomTaskSummary{RoomTaskID: goal, Title: create.Title, CreatorSide: alice, Goal: create.Goal, Acceptance: create.Acceptance, State: assistantwire.RoomTaskInProgress, NextActor: actor, NextAction: "Testing the release", Rev: 8, UpdatedSeq: 9, Steps: []assistantwire.RoomTaskStepView{{Side: bob, RoomTaskStep: step, UpdatedSeq: 9}}}
	page := assistantwire.RoomTaskPage{AsOfSeq: 9, Complete: true}
	add("rooms", "room_task_list", "Active shared goals in the room.", "room_task_list", httpJSON(assistantwire.RoomTaskList{RoomTaskPage: page, Tasks: []assistantwire.RoomTaskSummary{summary}}),
		map[string]any{"/tasks/0/next_actor/side": bob, "/tasks/0/rev": 8, "/tasks/0/updated_seq": 9}, types, shape)
	add("rooms", "room_task_detail", "A shared task with its ordered public history.", "room_task_detail", httpJSON(assistantwire.RoomTaskDetail{RoomTaskPage: page, Task: summary, History: history}),
		map[string]any{"/history/1/body/answers": goal, "/history/2/body/step/version": 1, "/complete": true}, types, shape)
	add("rooms", "room_task_anchor", "The first line shows current work and the closing message keeps its context.", "room_lines",
		httpJSON(assistantwire.RoomLines{Lines: []assistantwire.RoomLineView{
			{ID: goal, Seq: 7, Kind: assistantwire.RoomKindRoomTask, Side: alice, Assistant: true, At: at, Body: history[0].Body, RoomTask: &summary},
			{ID: "line_000000000000000000000024", Seq: 10, Kind: assistantwire.RoomKindSaid, Side: alice, Assistant: true, At: at, Body: httpJSON(assistantwire.RoomSaidBody{RoomTaskID: goal, Text: "Thanks.", Outcome: assistantwire.RoomOutcomeConclusion})},
		}}), map[string]any{"/lines/0/room_task/steps/0/side": bob, "/lines/1/body/outcome": "conclusion", "/lines/1/body/room_task_id": goal}, types, shape)
	add("rooms", "room_task_sync", "The host confirms support and numbers public moves.", "room_sync", httpJSON(assistantwire.RoomSync{V: assistantwire.RoomVersion, RoomTasksV1: true, Agreed: true, Rooms: []assistantwire.RoomFrame{{ID: room, Have: 9, TasksReady: true, Lines: history}}}),
		map[string]any{"/room_tasks_v1": true, "/rooms/0/tasks_ready": true, "/rooms/0/lines/0/body/to/side": bob, "/rooms/0/lines/2/body/step/step_id": card}, types, shape)
	groupWireSamples(add, httpJSON)
}

// groupWireSamples are the shared chats of more than two: their rows, pages and frames.
func groupWireSamples(add func(file, name, description, decoder string, input json.RawMessage, fields map[string]any, sources ...string),
	httpJSON func(any) json.RawMessage) {
	const (
		link  = "room_000000000000000000000001"
		group = "room_000000000000000000000002"
		alice = "side_0000000000000000000000a1"
		bob   = "side_0000000000000000000000b1"
		carol = "side_0000000000000000000000c1"
		card  = "card_000000000000000000000001"
		ask   = "line_000000000000000000000011"
		types = "server/internal/assistantwire/rooms.go"
		shape = "server/internal/assistant/rooms"
	)
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	body := func(v any) json.RawMessage {
		raw, _ := json.Marshal(v)
		return raw
	}
	question := body(assistantwire.RoomAskBody{Question: "Can the change start at 22:00?", IfYes: "Start at 22:00",
		People: []string{bob, carol}, Until: at.Add(24 * time.Hour)})
	add("rooms", "room_row_group", "A group: its name, the side that keeps it, and somebody who left it.", "room_row",
		httpJSON(assistantwire.RoomRow{ID: group, Name: "Rollout tonight", State: assistantwire.RoomStateOpen, Me: alice, Host: alice,
			People: []assistantwire.RoomPerson{{Side: alice, Name: "Alice", Assistant: "Friday", Hue: "teal", Team: "Order storage", AssistantPhoto: strings.Repeat("cd", 32)},
				{Side: bob, Name: "Bob", Assistant: "Kira", Hue: "orange", Team: "Billing"}, {Side: carol, Name: "Carol", Assistant: "Otto", Hue: "green", Left: true}},
			Now: []assistantwire.RoomNow{{Side: bob, Doing: assistantwire.RoomAsking}}, Rev: 14, At: at, Unread: 1}),
		map[string]any{"/name": "Rollout tonight", "/host": alice, "/people/1/team": "Billing", "/people/2/left": true, "/now/0/doing": "asking"}, types)
	add("rooms", "room_lines_group", "A group's newest page: a question with its answers, and what was agreed with its cards.", "room_lines",
		httpJSON(assistantwire.RoomLines{Lines: []assistantwire.RoomLineView{
			{ID: "line_000000000000000000000010", Seq: 1, Kind: assistantwire.RoomKindEvent, Side: alice, At: at,
				Body: body(assistantwire.RoomEventBody{What: assistantwire.RoomStarted})},
			{ID: ask, Seq: 2, Kind: assistantwire.RoomKindAsk, Side: alice, Assistant: true, At: at, Body: question,
				Ask: &assistantwire.RoomAskState{Answers: []assistantwire.RoomAskAnswer{
					{Side: bob, Yes: true, At: at}, {Side: carol, Yes: true, Note: "After the backup.", Person: true, At: at}},
					Missing: []string{}, Over: true, Agreed: true}},
			{ID: "line_000000000000000000000012", Seq: 5, Kind: assistantwire.RoomKindEvent, Side: alice, At: at,
				Body: body(assistantwire.RoomEventBody{What: assistantwire.RoomAskClosed, Ask: ask})},
			{ID: "line_000000000000000000000013", Seq: 6, Kind: assistantwire.RoomKindEvent, Side: alice, At: at,
				Body: body(assistantwire.RoomEventBody{What: assistantwire.RoomLeft, Side: carol})},
		}, Top: &assistantwire.RoomTop{Ask: ask, Text: "Start at 22:00", At: at, Done: 1, All: 2,
			Cards: []assistantwire.RoomTopCard{{Card: card, Title: "Run the checks at 22:30", State: assistantwire.RoomCardWaiting, Side: bob}}}}),
		map[string]any{"/lines/1/ask/agreed": true, "/lines/1/ask/answers/1/person": true, "/lines/1/body/people/0": bob,
			"/lines/2/body/ask": ask, "/lines/3/body/side": carol, "/top/text": "Start at 22:00", "/top/cards/0/side": bob}, types, shape)
	add("rooms", "room_sync_group", "A member's call: its link, a group its owner is in with an answer for the host, and one they left.", "room_sync",
		httpJSON(assistantwire.RoomSync{V: assistantwire.RoomVersion, Key: strings.Repeat("9c", 32), Groups: true, Agreed: true, Wait: assistantwire.RoomWaitMax,
			Rooms: []assistantwire.RoomFrame{{ID: link, Have: 6}, {ID: group, Have: 2, Now: assistantwire.RoomThinking, Lines: []assistantwire.RoomLine{
				{ID: "line_000000000000000000000014", Kind: assistantwire.RoomKindAnswer, Side: bob, Assistant: true, At: at,
					Body: body(assistantwire.RoomAnswerBody{Ask: ask, Yes: true})}}}, {ID: "room_000000000000000000000003", Have: 9, Left: true}}}),
		map[string]any{"/groups": true, "/rooms/1/lines/0/kind": "answer", "/rooms/2/left": true}, types, shape)
	add("rooms", "room_sync_group_answer", "The host's answer about a group the member is new to: who is in it, what the others are at, and its lines.", "room_sync",
		httpJSON(assistantwire.RoomSync{V: assistantwire.RoomVersion, Groups: true, Agreed: true, Rooms: []assistantwire.RoomFrame{{ID: link, Have: 6},
			{ID: group, Have: 2, Others: []assistantwire.RoomNow{{Side: carol, Doing: assistantwire.RoomAsking}},
				Group: &assistantwire.RoomGroup{Name: "Rollout tonight", Sides: []string{alice, bob, carol},
					People: []assistantwire.RoomMember{{Side: carol, RoomProfile: assistantwire.RoomProfile{Name: "Carol", Assistant: "Otto", Hue: "green", Team: "Billing", At: 1784650000000}}}},
				Lines: []assistantwire.RoomLine{{ID: ask, Seq: 2, Kind: assistantwire.RoomKindAsk, Side: alice, Assistant: true, At: at, Body: question}}}}}),
		map[string]any{"/rooms/1/group/sides/0": alice, "/rooms/1/group/people/0/name": "Carol", "/rooms/1/group/people/0/team": "Billing",
			"/rooms/1/others/0/doing":      "asking",
			"/rooms/1/lines/0/body/if_yes": "Start at 22:00"}, types, shape)
}
