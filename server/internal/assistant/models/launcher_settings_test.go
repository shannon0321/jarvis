package models

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type noopProbeSource struct{}

func (noopProbeSource) StoredProvider(context.Context, string) (ProbeProvider, error) {
	return ProbeProvider{}, errors.New("probe disabled")
}

func (noopProbeSource) NodeTransport(string) http.RoundTripper { return nil }

func testLauncherSettingsHarness(t *testing.T, knownMachines ...string) (*Domain, LauncherControl, *int, func() []StoredLauncher) {
	t.Helper()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	db := profileTestStore{}
	d := New(Dependencies{
		Store: func() Store { return db },
		Probe: noopProbeSource{},
		Now: func() time.Time {
			now = now.Add(time.Second)
			return now
		},
	})
	var approveCalls int
	read := func() []StoredLauncher {
		list, err := d.ReadStoredLaunchers(t.Context())
		if err != nil {
			t.Fatalf("read stored launchers: %v", err)
		}
		return list
	}
	yes := true
	seal := func(s string) (string, error) { return "sealed:" + s, nil }
	ctrl := LauncherControl{
		Random: func(int) string { return "0123456789abcdef" },
		Taken:  func(context.Context, []StoredLauncher, string) bool { return false },
		Lock:   &sync.Mutex{},
		// A reference stands sealed as itself: the provider extension that would resolve it is not here.
		Seal: func(_ context.Context, in *LauncherInput, _ bool) error {
			if in.APIKeyReference != nil {
				in.KeyRefSealed = "ref:" + *in.APIKeyReference
			}
			for m, ref := range in.MachineKeyReferences {
				if in.MachineRefsSealed == nil {
					in.MachineRefsSealed = map[string]string{}
				}
				in.MachineRefsSealed[m] = "ref:" + *ref
			}
			return nil
		},
		Validate: func(_ context.Context, in LauncherInput) error {
			if err := in.Check(); err != nil {
				return err
			}
			return in.ScopeInput.Check(func(id string) bool { return slices.Contains(knownMachines, id) })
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
			if err := in.CheckContext(saved, nil); err != nil {
				return StoredLauncher{}, err
			}
			keys, err := d.ReadMachineKeys(ctx)
			if err != nil {
				return StoredLauncher{}, err
			}
			if keys, _, err = UpdateMachineKeys(seal, keys, saved.Name, in.MachineKeys, in.MachineKeyReferences, in.MachineRefsSealed); err != nil {
				return StoredLauncher{}, err
			}
			if err := db.PutSetting(ctx, MachineKeysKey, keys); err != nil {
				return StoredLauncher{}, err
			}
			if i := slices.IndexFunc(list, func(x StoredLauncher) bool { return x.Name == saved.Name }); i >= 0 {
				list[i] = saved
			} else {
				list = append(list, saved)
			}
			if err := db.PutSetting(ctx, ManagedLaunchersKey, list); err != nil {
				return StoredLauncher{}, err
			}
			return saved, nil
		},
		Approve: func(ctx context.Context, _ proto.Interaction, op approval.Operation) (approval.Outcome, error) {
			approveCalls++
			text, err := op.Apply(ctx, proto.Resolution{Allow: &yes, Values: map[string]string{"api_key": "example-secret"}})
			if err != nil {
				return approval.Outcome{}, err
			}
			return approval.Outcome{Text: text}, nil
		},
	}
	return d, ctrl, &approveCalls, read
}

func toolResultText(r proto.ToolResult) string {
	if len(r.Content) == 0 {
		return ""
	}
	return r.Content[0].Text
}

func TestLauncherSettingDescribesOwnService(t *testing.T) {
	t.Parallel()
	if got := LauncherSetting().Value; !strings.Contains(got, "own_service?") {
		t.Fatalf("LauncherSetting().Value = %q, want own_service?", got)
	}
}

func TestManageLaunchersOwnServiceReadWriteAndDefaults(t *testing.T) {
	t.Parallel()
	d, ctrl, approveCalls, read := testLauncherSettingsHarness(t, "box")
	call := func(raw string) proto.ToolResult {
		t.Helper()
		return d.ManageLaunchers(t.Context(), assistantwire.ToolCall{Name: "persona_settings", SessionID: "main", MachineID: "box"}, json.RawMessage(raw), ctrl, i18n.Default)
	}

	// Default add without share or own_service defaults to use so explicit custom launchers stay visible.
	res := call(`{"key":"launchers","action":"add","value":{"name":"general","base_url":"https://example.com","model":"m1"}}`)
	if res.IsError || *approveCalls != 1 {
		t.Fatalf("add general: err=%v calls=%d text=%s", res.IsError, *approveCalls, toolResultText(res))
	}
	// Selected-machine add defaults own_service to use when omitted.
	res = call(`{"key":"launchers","action":"add","value":{"name":"targeted","base_url":"https://example.com","model":"m1","share":"selected","scope_machines":["box"]}}`)
	if res.IsError || *approveCalls != 2 {
		t.Fatalf("add targeted: err=%v calls=%d text=%s", res.IsError, *approveCalls, toolResultText(res))
	}
	// Explicit own_service: skip overrides the default on selected scope.
	res = call(`{"key":"launchers","action":"add","value":{"name":"targeted-skip","base_url":"https://example.com","model":"m1","share":"selected","scope_machines":["box"],"own_service":"skip"}}`)
	if res.IsError || *approveCalls != 3 {
		t.Fatalf("add targeted-skip: err=%v calls=%d text=%s", res.IsError, *approveCalls, toolResultText(res))
	}
	// Explicit own_service: skip also applies on general scope.
	res = call(`{"key":"launchers","action":"add","value":{"name":"explicit-skip","base_url":"https://example.com","model":"m1","own_service":"skip"}}`)
	if res.IsError || *approveCalls != 4 {
		t.Fatalf("add explicit-skip: err=%v calls=%d text=%s", res.IsError, *approveCalls, toolResultText(res))
	}

	wantAdd := map[string]string{
		"general":       proto.OwnServiceUse,
		"targeted":      proto.OwnServiceUse,
		"targeted-skip": proto.OwnServiceSkip,
		"explicit-skip": proto.OwnServiceSkip,
	}
	for _, l := range read() {
		if want, ok := wantAdd[l.Name]; ok && l.OwnService != want {
			t.Fatalf("%s own_service = %q, want %q", l.Name, l.OwnService, want)
		}
	}

	// get and list echo own_service.
	getRes := call(`{"key":"launchers","action":"get","value":{"name":"targeted"}}`)
	if getRes.IsError {
		t.Fatalf("get targeted: %s", toolResultText(getRes))
	}
	var one map[string]any
	if err := json.Unmarshal([]byte(toolResultText(getRes)), &one); err != nil || one["own_service"] != proto.OwnServiceUse {
		t.Fatalf("get targeted payload = %s, err = %v", toolResultText(getRes), err)
	}
	listRes := call(`{"key":"launchers","action":"list"}`)
	if listRes.IsError {
		t.Fatalf("list: %s", toolResultText(listRes))
	}
	var listed struct {
		Launchers []map[string]any `json:"launchers"`
	}
	if err := json.Unmarshal([]byte(toolResultText(listRes)), &listed); err != nil || len(listed.Launchers) != 4 {
		t.Fatalf("list payload = %s, err = %v", toolResultText(listRes), err)
	}
	for _, row := range listed.Launchers {
		name, _ := row["name"].(string)
		if row["own_service"] != wantAdd[name] {
			t.Fatalf("list[%s].own_service = %v, want %q", name, row["own_service"], wantAdd[name])
		}
	}

	// set toggles own_service directly without an approval card.
	beforeApprovals := *approveCalls
	setSkip := call(`{"key":"launchers","action":"set","value":{"name":"general","own_service":"skip"}}`)
	if setSkip.IsError || *approveCalls != beforeApprovals {
		t.Fatalf("set general skip: err=%v approvals=%d->%d text=%s", setSkip.IsError, beforeApprovals, *approveCalls, toolResultText(setSkip))
	}
	var diff struct {
		Before map[string]any `json:"before"`
		After  map[string]any `json:"after"`
	}
	if err := json.Unmarshal([]byte(toolResultText(setSkip)), &diff); err != nil ||
		diff.Before["own_service"] != proto.OwnServiceUse || diff.After["own_service"] != proto.OwnServiceSkip {
		t.Fatalf("set general skip diff = %s, err = %v", toolResultText(setSkip), err)
	}

	// Updating another field on set preserves own_service.
	setName := call(`{"key":"launchers","action":"set","value":{"name":"general","display_name":"General"}}`)
	if setName.IsError || *approveCalls != beforeApprovals {
		t.Fatalf("set display_name: err=%v text=%s", setName.IsError, toolResultText(setName))
	}
	if err := json.Unmarshal([]byte(toolResultText(setName)), &diff); err != nil || diff.After["own_service"] != proto.OwnServiceSkip {
		t.Fatalf("set display_name changed own_service: %s", toolResultText(setName))
	}

	// set can also switch back to use directly.
	setUse := call(`{"key":"launchers","action":"set","value":{"name":"general","own_service":"use"}}`)
	if setUse.IsError || *approveCalls != beforeApprovals {
		t.Fatalf("set general use: err=%v text=%s", setUse.IsError, toolResultText(setUse))
	}
	if err := json.Unmarshal([]byte(toolResultText(setUse)), &diff); err != nil ||
		diff.Before["own_service"] != proto.OwnServiceSkip || diff.After["own_service"] != proto.OwnServiceUse {
		t.Fatalf("set general use diff = %s, err = %v", toolResultText(setUse), err)
	}
}

func assertStructuredValidationError(t *testing.T, label string, res proto.ToolResult, wantCode string) {
	t.Helper()
	if !res.IsError {
		t.Fatalf("%s: expected error result, got %s", label, toolResultText(res))
	}
	var ve proto.ValidationError
	if err := json.Unmarshal([]byte(toolResultText(res)), &ve); err != nil || ve.Code != wantCode || len(ve.Issues) == 0 {
		t.Fatalf("%s: got %q, want structured ValidationError{code:%q, issues:[...]}", label, toolResultText(res), wantCode)
	}
}

func TestManageLaunchersRejectsInvalidOwnService(t *testing.T) {
	t.Parallel()
	d, ctrl, approveCalls, read := testLauncherSettingsHarness(t, "box")
	call := func(raw string) proto.ToolResult {
		t.Helper()
		return d.ManageLaunchers(t.Context(), assistantwire.ToolCall{Name: "persona_settings", SessionID: "main", MachineID: "box"}, json.RawMessage(raw), ctrl, i18n.Default)
	}

	for _, tc := range []struct {
		name string
		raw  string
		want string
	}{
		{name: "add unknown string", raw: `{"key":"launchers","action":"add","value":{"name":"bad","base_url":"https://example.com","model":"m1","own_service":"always"}}`, want: "validation_failed"},
		{name: "add empty string", raw: `{"key":"launchers","action":"add","value":{"name":"bad","base_url":"https://example.com","model":"m1","own_service":""}}`, want: "validation_failed"},
		{name: "add selected with invalid own_service", raw: `{"key":"launchers","action":"add","value":{"name":"bad","base_url":"https://example.com","model":"m1","share":"selected","scope_machines":["box"],"own_service":"always"}}`, want: "validation_failed"},
		{name: "add null", raw: `{"key":"launchers","action":"add","value":{"name":"bad","base_url":"https://example.com","model":"m1","own_service":null}}`, want: "invalid_request"},
		{name: "add non-string", raw: `{"key":"launchers","action":"add","value":{"name":"bad","base_url":"https://example.com","model":"m1","own_service":true}}`, want: "invalid_request"},
	} {
		assertStructuredValidationError(t, tc.name, call(tc.raw), tc.want)
	}
	if *approveCalls != 0 || len(read()) != 0 {
		t.Fatalf("invalid add reached approval or storage: calls=%d stored=%d", *approveCalls, len(read()))
	}

	// Seed a valid launcher and verify invalid set values are rejected cleanly.
	if res := call(`{"key":"launchers","action":"add","value":{"name":"sample","base_url":"https://example.com","model":"m1"}}`); res.IsError {
		t.Fatalf("seed add failed: %s", toolResultText(res))
	}
	for _, tc := range []struct {
		name string
		raw  string
		want string
	}{
		{name: "set unknown string", raw: `{"key":"launchers","action":"set","value":{"name":"sample","own_service":"maybe"}}`, want: "validation_failed"},
		{name: "set empty string", raw: `{"key":"launchers","action":"set","value":{"name":"sample","own_service":""}}`, want: "validation_failed"},
		{name: "set null", raw: `{"key":"launchers","action":"set","value":{"name":"sample","own_service":null}}`, want: "invalid_request"},
		{name: "set non-string", raw: `{"key":"launchers","action":"set","value":{"name":"sample","own_service":123}}`, want: "invalid_request"},
	} {
		assertStructuredValidationError(t, tc.name, call(tc.raw), tc.want)
	}
	if stored := read(); len(stored) != 1 || stored[0].OwnService != proto.OwnServiceUse {
		t.Fatalf("stored launcher mutated by invalid set: %+v", stored)
	}
}
