package models

import (
	"context"
	"encoding/json"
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
}
