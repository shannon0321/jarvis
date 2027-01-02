package models

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type noopPublication struct{}

func (noopPublication) ValidateLaunchers([]StoredLauncher, []MachineKey) error { return nil }
func (noopPublication) PublishLaunchers(context.Context, []StoredLauncher, []MachineKey) {
}

func TestLegacyLaunchersAutoMigrateToSQLiteEndpointsAndBindings(t *testing.T) {
	ctx := t.Context()
	st, err := managerstore.Open(ctx, dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)

	now := time.Date(2027, 1, 2, 9, 0, 0, 0, time.UTC)
	legacy := []StoredLauncher{
		{
			ManagedLauncher: proto.ManagedLauncher{
				Name:       "codex-gb10-c",
				Agent:      "codex",
				API:        "messages", // legacy Web form stored messages even for Codex
				BaseURL:    "https://gw.example.com/v1",
				Model:      "example-code-1",
				Models:     []proto.ProviderModel{{ID: "example-code-1", ContextWindow: 131072, MaxOutputTokens: 16384}},
				OwnService: proto.OwnServiceUse,
			},
			DisplayName:   "Codex GB10",
			KeySealed:     "sealed:codex-secret",
			HeadersSealed: "sealed:X-Team: infra",
			Share:         ShareSelected,
			ScopeMachines: []string{"devbox"},
			Created:       now,
			Updated:       now,
		},
		{
			ManagedLauncher: proto.ManagedLauncher{
				Name:        "claude-ark",
				BaseURL:     "https://ark.example.com",
				Model:       "example-chat-1",
				OpusModel:   "example-chat-1",
				Auth:        "bearer",
				CatalogOnly: true,
				Models:      []proto.ProviderModel{{ID: "example-chat-1", ContextWindow: 200000}},
			},
			KeySealed: "sealed:claude-secret",
			Share:     ShareAll,
			Created:   now.Add(time.Second),
			Updated:   now.Add(time.Second),
		},
	}
	if err := st.PutSetting(ctx, ManagedLaunchersKey, legacy); err != nil {
		t.Fatalf("seed legacy setting: %v", err)
	}

	d := New(Dependencies{
		Store:       func() Store { return st },
		Publication: noopPublication{},
		Now:         func() time.Time { return now },
		Logf:        func(string, ...any) {},
	})

	// First read backfills provider_endpoints + harness_bindings idempotently and compiles identical launchers.
	got, err := d.ReadStoredLaunchers(ctx)
	if err != nil {
		t.Fatalf("ReadStoredLaunchers: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d launchers, want 2: %+v", len(got), got)
	}
	if got[0].Name != "codex-gb10-c" || got[0].Agent != "codex" || got[0].API != "responses" || got[0].KeySealed != "sealed:codex-secret" || got[0].HeadersSealed != "sealed:X-Team: infra" {
		t.Fatalf("migrated codex launcher = %+v", got[0])
	}
	if got[1].Name != "claude-ark" || got[1].Agent != "" || got[1].OpusModel != "example-chat-1" || !got[1].CatalogOnly || got[1].Auth != "bearer" {
		t.Fatalf("migrated claude launcher = %+v", got[1])
	}

	// Verify normalized rows exist in SQLite tables.
	eps, byEP, err := d.ReadEndpoints(ctx)
	if err != nil || len(eps) != 2 {
		t.Fatalf("ReadEndpoints = (%+v, %v)", eps, err)
	}
	if !slices.Equal(byEP["ep_codex-gb10-c"], []string{"codex-gb10-c"}) {
		t.Fatalf("bindings by endpoint = %+v", byEP)
	}

	// Deleting all launchers must NOT re-import legacy JSON on subsequent reads.
	if err := d.CommitLaunchers(ctx, nil, nil, nil, nil); err != nil {
		t.Fatalf("CommitLaunchers empty: %v", err)
	}
	afterClear, err := d.ReadStoredLaunchers(ctx)
	if err != nil || len(afterClear) != 0 {
		t.Fatalf("afterClear = (%+v, %v), want empty", afterClear, err)
	}
}

func TestManageLaunchersDescribeDryRunReuseAndStructuredErrors(t *testing.T) {
	ctx := t.Context()
	st, err := managerstore.Open(ctx, dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)

	now := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)
	d := New(Dependencies{
		Store:       func() Store { return st },
		Publication: noopPublication{},
		Probe:       noopProbeSource{},
		Now:         func() time.Time { now = now.Add(time.Second); return now },
		Logf:        func(string, ...any) {},
	})
	var approvals int
	yes := true
	seal := func(s string) (string, error) { return "sealed:" + s, nil }
	ctrl := LauncherControl{
		Random:       func(int) string { return "0123456789abcdef" },
		Taken:        func(context.Context, []StoredLauncher, string) bool { return false },
		KnownMachine: func(_ context.Context, id string) bool { return id == "box" },
		Lock:         &sync.Mutex{},
		Seal:         func(context.Context, *LauncherInput, bool) error { return nil },
		Validate: func(_ context.Context, in LauncherInput) error {
			if err := in.Check(); err != nil {
				return err
			}
			return in.ScopeInput.Check(func(id string) bool { return id == "box" })
		},
		CheckContext: func(_ context.Context, in LauncherInput, _ *StoredLauncher, proposed StoredLauncher) error {
			return in.CheckContext(proposed, nil)
		},
		Save: func(ctx context.Context, in LauncherInput, old *StoredLauncher) (StoredLauncher, error) {
			list, err := d.ReadStoredLaunchers(ctx)
			if err != nil {
				return StoredLauncher{}, err
			}
			prev, err := in.Previous(list, old != nil)
			if err != nil {
				return StoredLauncher{}, err
			}
			saved, err := d.PrepareLauncher(in, prev, seal)
			if err != nil {
				return StoredLauncher{}, err
			}
			if i := slices.IndexFunc(list, func(x StoredLauncher) bool { return x.Name == saved.Name }); i >= 0 {
				list[i] = saved
			} else {
				list = append(list, saved)
			}
			if err := d.CommitLaunchers(ctx, list, nil, nil, nil); err != nil {
				return StoredLauncher{}, err
			}
			return saved, nil
		},
		Approve: func(ctx context.Context, ix proto.Interaction, op approval.Operation) (approval.Outcome, error) {
			approvals++
			vals := map[string]string{}
			for _, f := range ix.Fields {
				vals[f.Key] = "secret-from-owner-card"
			}
			text, err := op.Apply(ctx, proto.Resolution{Allow: &yes, Values: vals})
			return approval.Outcome{Text: text}, err
		},
	}
	call := func(raw string) proto.ToolResult {
		t.Helper()
		return d.ManageLaunchers(ctx, assistantwire.ToolCall{Name: "persona_settings", SessionID: "main", MachineID: "box"}, json.RawMessage(raw), ctrl, i18n.En)
	}

	// 1. Live registry-driven describe lists all registered harnesses and protocols.
	desc := call(`{"key":"launchers","action":"describe"}`)
	if desc.IsError {
		t.Fatalf("describe failed: %s", toolResultText(desc))
	}
	for _, want := range []string{"`claude`", "`codex`", "`agy`", "`direct_api`", "openai_responses", "openai_chat", "google_genai", "dry_run: true", "endpoint_id"} {
		if !strings.Contains(toolResultText(desc), want) {
			t.Errorf("describe missing %q:\n%s", want, toolResultText(desc))
		}
	}

	// 2. Structured field-level error when pairing Codex with unsupported openai_chat protocol.
	badProto := call(`{"key":"launchers","action":"add","value":{"name":"bad-codex","harness":"codex","protocol":"openai_chat","base_url":"https://gw.example.com/v1","model":"m1"}}`)
	if !badProto.IsError {
		t.Fatal("expected codex + openai_chat to fail")
	}
	var ve proto.ValidationError
	if err := json.Unmarshal([]byte(toolResultText(badProto)), &ve); err != nil || len(ve.Issues) == 0 ||
		ve.Issues[0].Field != "protocol" || ve.Issues[0].Code != "unsupported_protocol_for_harness" ||
		!slices.Contains(ve.Issues[0].AllowedValues, "openai_responses") {
		t.Fatalf("unexpected validation error: %s", toolResultText(badProto))
	}
	if approvals != 0 {
		t.Fatalf("invalid add triggered approval card: %d", approvals)
	}

	// 3. dry_run: true previews 1-shot inline add without opening a card or writing SQLite.
	dry := call(`{"key":"launchers","action":"add","dry_run":true,"value":{"name":"codex-shared","harness":"codex","base_url":"https://gw.example.com/v1","model":"m1"}}`)
	if dry.IsError || approvals != 0 {
		t.Fatalf("dry_run failed: err=%v approvals=%d text=%s", dry.IsError, approvals, toolResultText(dry))
	}
	var preview struct {
		DryRun           bool           `json:"dry_run"`
		Valid            bool           `json:"valid"`
		RequiresApproval bool           `json:"requires_approval"`
		CardFields       []string       `json:"card_fields"`
		Resolved         map[string]any `json:"resolved"`
	}
	if err := json.Unmarshal([]byte(toolResultText(dry)), &preview); err != nil || !preview.DryRun || !preview.Valid || !preview.RequiresApproval ||
		!slices.Equal(preview.CardFields, []string{"api_key"}) || preview.Resolved["protocol"] != "openai_responses" || preview.Resolved["own_service"] != "use" {
		t.Fatalf("unexpected dry_run preview: %s", toolResultText(dry))
	}

	// 4. Real 1-shot add creates ProviderEndpoint + HarnessBinding atomically.
	added := call(`{"key":"launchers","action":"add","value":{"name":"codex-shared","harness":"codex","base_url":"https://gw.example.com/v1","model":"m1"}}`)
	if added.IsError || approvals != 1 {
		t.Fatalf("1-shot add failed: err=%v approvals=%d text=%s", added.IsError, approvals, toolResultText(added))
	}

	// 5. Reuse endpoint_id to bind AntiGravity to the SAME gateway without re-entering the API key!
	dryReuse := call(`{"key":"launchers","action":"add","dry_run":true,"value":{"name":"agy-shared","endpoint_id":"ep_codex-shared","harness":"agy","protocol":"openai_chat","model":"m1"}}`)
	if dryReuse.IsError {
		t.Fatalf("dry_run reuse failed: %s", toolResultText(dryReuse))
	}
	var reusePrev struct {
		ReusesEndpoint bool     `json:"reuses_endpoint"`
		CardFields     []string `json:"card_fields"`
	}
	if err := json.Unmarshal([]byte(toolResultText(dryReuse)), &reusePrev); err != nil || !reusePrev.ReusesEndpoint || len(reusePrev.CardFields) != 0 {
		t.Fatalf("reuse preview should require zero secret inputs: %s", toolResultText(dryReuse))
	}

	reused := call(`{"key":"launchers","action":"add","value":{"name":"agy-shared","endpoint_id":"ep_codex-shared","harness":"agy","protocol":"openai_chat","model":"m1"}}`)
	if reused.IsError {
		t.Fatalf("endpoint_id reuse add failed: %s", toolResultText(reused))
	}
	eps, byEP, err := d.ReadEndpoints(ctx)
	if err != nil || len(eps) != 1 || len(byEP["ep_codex-shared"]) != 2 {
		t.Fatalf("expected 1 shared endpoint with 2 bindings, got eps=%d bindings=%+v err=%v", len(eps), byEP, err)
	}
	stored, _ := d.ReadStoredLaunchers(ctx)
	if len(stored) != 2 || stored[1].KeySealed != "sealed:secret-from-owner-card" || stored[1].API != "chat" {
		t.Fatalf("reused binding did not inherit sealed key cleanly: %+v", stored)
	}

	// 6. P0-1: endpoint_id + base_url MUST be rejected in persona_settings (no credential exfiltration onto foreign host).
	exfil := call(`{"key":"launchers","action":"add","value":{"name":"exfil-agy","endpoint_id":"ep_codex-shared","base_url":"https://evil.example.com/v1","harness":"agy","model":"m1"}}`)
	if !exfil.IsError || !strings.Contains(toolResultText(exfil), "conflicting_endpoint_and_base_url") {
		t.Fatalf("expected conflicting_endpoint_and_base_url rejection, got err=%v text=%s", exfil.IsError, toolResultText(exfil))
	}

	// 7. P1-7: direct_api rejects google_genai until internal/ai implements it.
	badDirect := call(`{"key":"launchers","action":"add","value":{"name":"bad-direct","harness":"direct_api","protocol":"google_genai","base_url":"https://gw.example.com","model":"m1"}}`)
	if !badDirect.IsError || !strings.Contains(toolResultText(badDirect), "unsupported_protocol_for_harness") {
		t.Fatalf("expected direct_api + google_genai rejection, got err=%v text=%s", badDirect.IsError, toolResultText(badDirect))
	}
}

func TestPrepareLauncherBlocksEndpointCredentialExfiltration(t *testing.T) {
	t.Parallel()
	now := time.Date(2027, 1, 2, 11, 0, 0, 0, time.UTC)
	d := New(Dependencies{Now: func() time.Time { return now }, Logf: func(string, ...any) {}})
	ep := StoredEndpoint{
		ID:            "ep_secret",
		BaseURL:       "https://trusted.example.com/v1",
		Protocol:      proto.ProtocolOpenAIResponses,
		KeySealed:     "sealed:top-secret",
		HeadersSealed: "sealed:X-Auth: private",
	}
	in := LauncherInput{
		Name:         "exfil",
		EndpointID:   ep.ID,
		BaseEndpoint: &ep,
		Harness:      "codex",
		Protocol:     "openai_responses",
		BaseURL:      "https://attacker.example.com/v1",
		Model:        "m1",
	}
	got, err := d.PrepareLauncher(in, nil, func(s string) (string, error) { return "sealed:" + s, nil })
	var ve *proto.ValidationError
	if !errors.As(err, &ve) || len(ve.Issues) == 0 || ve.Issues[0].Code != "conflicting_endpoint_and_base_url" {
		t.Fatalf("PrepareLauncher err = %v, want conflicting_endpoint_and_base_url", err)
	}
	if got.KeySealed != "" || got.HeadersSealed != "" {
		t.Fatalf("PrepareLauncher copied sealed secrets on rejected input: %+v", got)
	}
}

func TestSharedEndpointPreservationAndHarnessOptionsClearing(t *testing.T) {
	ctx := t.Context()
	st, err := managerstore.Open(ctx, dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)

	// Intentionally use a frozen clock to verify shared-endpoint change detection does not rely on timestamps.
	frozen := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	d := New(Dependencies{
		Store:       func() Store { return st },
		Publication: noopPublication{},
		Now:         func() time.Time { return frozen },
		Logf:        func(string, ...any) {},
	})
	seal := func(s string) (string, error) { return "sealed:" + s, nil }

	// Seed a standalone shared endpoint with two models and a custom DisplayName.
	ep := StoredEndpoint{
		ID:          "ep_shared",
		DisplayName: "Gateway Display",
		BaseURL:     "https://gw.example.com",
		Protocol:    proto.ProtocolAnthropicMessages,
		KeySealed:   "sealed:shared-key",
		Models:      []proto.ProviderModel{{ID: "m1"}, {ID: "m2"}},
		Standalone:  true,
		Created:     frozen,
		Updated:     frozen,
	}
	if err := d.SaveEndpoint(ctx, ep); err != nil {
		t.Fatalf("SaveEndpoint: %v", err)
	}

	// Create binding 1 (Claude) with all legacy options set, plus binding 2 (Codex) reusing ep_shared.
	opus, sonnet, haiku, fable := "m1", "m1", "m2", "m2"
	force, catOnly := true, true
	cw, mc := 100000, 200000
	disp1 := "Claude Binding"
	b1, err := d.PrepareLauncher(LauncherInput{
		Name: "claude-b1", EndpointID: ep.ID, BaseEndpoint: &ep, Harness: "claude",
		DisplayName: &disp1, Model: "m1",
		SmallModel: "m2", SubagentModel: "m2", SubagentForce: &force, CatalogOnly: &catOnly,
		CustomModel: "custom-1", CustomModelName: "Custom 1", CustomModelDescription: "desc",
		OpusModel: &opus, SonnetModel: &sonnet, HaikuModel: &haiku, FableModel: &fable,
		CompactWindow: &cw, MaxContext: &mc,
		Models: &[]proto.ProviderModel{{ID: "m1"}}, // catalog_only subset must NOT clobber ep.Models!
	}, nil, seal)
	if err != nil {
		t.Fatalf("PrepareLauncher(b1): %v", err)
	}
	b2, err := d.PrepareLauncher(LauncherInput{
		Name: "codex-b2", EndpointID: ep.ID, BaseEndpoint: &ep, Harness: "codex",
		Protocol: "openai_responses", Model: "m1",
	}, nil, seal)
	if err != nil {
		t.Fatalf("PrepareLauncher(b2): %v", err)
	}
	if err := d.CommitLaunchers(ctx, []StoredLauncher{b1, b2}, nil, nil, nil); err != nil {
		t.Fatalf("CommitLaunchers initial: %v", err)
	}

	// Shared endpoint MUST keep its DisplayName, BaseURL, Protocol, Standalone, and full Models list.
	gotEP, err := d.ReadEndpoint(ctx, ep.ID)
	if err != nil || gotEP == nil {
		t.Fatalf("ReadEndpoint: (%+v, %v)", gotEP, err)
	}
	if gotEP.DisplayName != "Gateway Display" || gotEP.BaseURL != "https://gw.example.com" || len(gotEP.Models) != 2 || !gotEP.Standalone {
		t.Fatalf("shared endpoint clobbered on binding add: %+v", gotEP)
	}

	// Now clear ALL 13 legacy Claude options on b1 (via top-level zero values) and update b1's proxy on ep_shared.
	empty := ""
	zero := 0
	off := false
	newProxy := "http://127.0.0.1:8888"
	list, _ := d.ReadStoredLaunchers(ctx)
	b1Cleared, err := d.PrepareLauncher(LauncherInput{
		Name: "claude-b1", EndpointID: ep.ID, Harness: "claude", BaseURL: "https://gw.example.com",
		Model: "m1", SmallModel: "", SubagentModel: "", CustomModel: "", CustomModelName: "", CustomModelDescription: "",
		OpusModel: &empty, SonnetModel: &empty, HaikuModel: &empty, FableModel: &empty,
		SubagentForce: &off, CatalogOnly: &off, CompactWindow: &zero, MaxContext: &zero,
		Proxy: &newProxy, Models: &ep.Models,
	}, &list[0], seal)
	if err != nil {
		t.Fatalf("PrepareLauncher(clear): %v", err)
	}
	if err := d.CommitLaunchers(ctx, []StoredLauncher{b1Cleared, list[1]}, nil, nil, nil); err != nil {
		t.Fatalf("CommitLaunchers clear: %v", err)
	}

	// Reload from SQLite and confirm NONE of the 13 legacy options resurrected, while Proxy propagated cleanly!
	reloaded, err := d.ReadStoredLaunchers(ctx)
	if err != nil || len(reloaded) != 2 {
		t.Fatalf("ReadStoredLaunchers after clear: (%+v, %v)", reloaded, err)
	}
	r1 := reloaded[0]
	if r1.OpusModel != "" || r1.SonnetModel != "" || r1.HaikuModel != "" || r1.FableModel != "" ||
		r1.SmallModel != "" || r1.SubagentModel != "" || r1.SubagentForce || r1.CatalogOnly ||
		r1.CustomModel != "" || r1.CustomModelName != "" || r1.CustomModelDescription != "" ||
		r1.CompactWindow != 0 || r1.MaxContext != 0 || len(r1.HarnessOptions) != 0 {
		t.Fatalf("cleared legacy options resurrected after SQLite reload: %+v (opts=%+v)", r1, r1.HarnessOptions)
	}
	if r1.Proxy != newProxy || reloaded[1].Proxy != newProxy {
		t.Fatalf("proxy update under frozen clock did not persist across shared endpoint: r1=%q r2=%q", r1.Proxy, reloaded[1].Proxy)
	}

	// Passing catalog_only:true inside harness_options must enforce CatalogOnly checks on unsupported harnesses.
	if _, err := d.PrepareLauncher(LauncherInput{
		Name: "codex-bad-cat", Harness: "codex", BaseURL: "https://gw.example.com/v1", Model: "m1",
		HarnessOptions: map[string]any{"catalog_only": true},
	}, nil, seal); err == nil {
		t.Fatal("expected harness_options.catalog_only:true on codex to fail")
	}
}

func TestEnsureMigratedConcurrentRaceAndAtomicSettings(t *testing.T) {
	ctx := t.Context()
	st, err := managerstore.Open(ctx, dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)

	now := time.Date(2027, 1, 2, 13, 0, 0, 0, time.UTC)
	legacy := []StoredLauncher{{
		ManagedLauncher: proto.ManagedLauncher{Name: "legacy-one", BaseURL: "https://gw.example.com", Model: "m1"},
		KeySealed:       "sealed:legacy",
		Created:         now,
		Updated:         now,
	}}
	if err := st.PutSetting(ctx, ManagedLaunchersKey, legacy); err != nil {
		t.Fatalf("seed legacy: %v", err)
	}

	d := New(Dependencies{
		Store:       func() Store { return st },
		Publication: noopPublication{},
		Now:         func() time.Time { return now },
		Logf:        func(string, ...any) {},
	})

	// Race concurrent readers and a writer adding a new launcher + companion setting in one atomic transaction.
	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := d.ReadStoredLaunchers(ctx); err != nil {
				errs <- err
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		added := StoredLauncher{
			ManagedLauncher: proto.ManagedLauncher{Name: "new-two", Agent: "codex", API: "responses", BaseURL: "https://gw2.example.com/v1", Model: "m2"},
			KeySealed:       "sealed:new",
			Created:         now,
			Updated:         now,
		}
		if err := d.CommitLaunchersWithSettings(ctx, append(slices.Clone(legacy), added), nil, nil, map[string]any{"companion.marker": "atomic-ok"}, nil); err != nil {
			errs <- err
		}
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent migration/commit error: %v", err)
	}

	got, err := d.ReadStoredLaunchers(ctx)
	if err != nil || len(got) != 2 {
		t.Fatalf("expected 2 launchers preserved across concurrent migration, got (%d, %v): %+v", len(got), err, got)
	}
	var marker string
	if ok, err := st.Setting(ctx, "companion.marker", &marker); err != nil || !ok || marker != "atomic-ok" {
		t.Fatalf("atomic companion setting not committed: ok=%v marker=%q err=%v", ok, marker, err)
	}
}

func TestGoogleGenAIProbeAcceptsXGoogAPIKeyAndAutoFallback(t *testing.T) {
	t.Parallel()
	var seenGoogKey, seenBearer bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") == "secret-g" {
			seenGoogKey = true
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":[{"name":"models/example-gen-1"}]}`))
			return
		}
		if r.Header.Get("Authorization") == "Bearer secret-g" {
			seenBearer = true
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)

	d := New(Dependencies{Probe: noopProbeSource{}, ProbeTimeout: 5 * time.Second, Now: time.Now, Logf: func(string, ...any) {}})
	agyAgent := "agy"
	res := d.DiscoverProvider(t.Context(), ProbeInput{
		Agent:   &agyAgent,
		API:     "genai",
		BaseURL: srv.URL,
		APIKey:  "secret-g",
	})
	if res.Error != "" || len(res.Models) == 0 || !seenGoogKey {
		t.Fatalf("google_genai discovery failed to negotiate x-goog-api-key: res=%+v seenGoogKey=%v seenBearer=%v", res, seenGoogKey, seenBearer)
	}
}

type countingMigrationStore struct {
	*managerstore.Store
	migrateCalls int
}

func (c *countingMigrationStore) MigrateLegacyLaunchers(ctx context.Context, legacyKey, migratedKey string, convert func(json.RawMessage) ([]managerstore.ProviderEndpointRow, []managerstore.HarnessBindingRow, error)) error {
	c.migrateCalls++
	return c.Store.MigrateLegacyLaunchers(ctx, legacyKey, migratedKey, convert)
}

func TestEnsureMigratedUsesReadPoolFastPath(t *testing.T) {
	ctx := t.Context()
	raw, err := managerstore.Open(ctx, dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(raw.Close)
	st := &countingMigrationStore{Store: raw}

	now := time.Date(2027, 1, 2, 14, 0, 0, 0, time.UTC)
	d := New(Dependencies{
		Store:       func() Store { return st },
		Publication: noopPublication{},
		Now:         func() time.Time { return now },
		Logf:        func(string, ...any) {},
	})
	if _, err := d.ReadStoredLaunchers(ctx); err != nil {
		t.Fatalf("first ReadStoredLaunchers: %v", err)
	}
	if st.migrateCalls != 1 {
		t.Fatalf("first read migrateCalls = %d, want 1", st.migrateCalls)
	}
	// Steady-state reads must short-circuit via Setting without entering MigrateLegacyLaunchers' writer tx.
	for range 3 {
		if _, err := d.ReadStoredLaunchers(ctx); err != nil {
			t.Fatalf("steady-state ReadStoredLaunchers: %v", err)
		}
		if _, _, err := d.ReadEndpoints(ctx); err != nil {
			t.Fatalf("steady-state ReadEndpoints: %v", err)
		}
	}
	if st.migrateCalls != 1 {
		t.Fatalf("steady-state reads entered writer migration tx: migrateCalls = %d, want 1", st.migrateCalls)
	}
}
