package models

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func launcherCaller(t *testing.T, d *Domain, ctrl *LauncherControl) func(string) proto.ToolResult {
	return func(raw string) proto.ToolResult {
		t.Helper()
		return d.ManageLaunchers(t.Context(), assistantwire.ToolCall{Name: "persona_settings", SessionID: "main", MachineID: "box"}, json.RawMessage(raw), *ctrl, i18n.En)
	}
}

// cardAnswers has the harness's card answered with values (nil: denied) and keeps the card it showed.
func cardAnswers(ctrl *LauncherControl, values map[string]string, shown *proto.Interaction) {
	ctrl.Approve = func(ctx context.Context, ix proto.Interaction, op approval.Operation) (approval.Outcome, error) {
		*shown = ix
		allow := values != nil
		text, err := op.Apply(ctx, proto.Resolution{Allow: &allow, Values: values})
		if err != nil {
			return approval.Outcome{}, err
		}
		return approval.Outcome{Text: text}, nil
	}
}

func storedNamed(t *testing.T, read func() []StoredLauncher, name string) StoredLauncher {
	t.Helper()
	list := read()
	i := slices.IndexFunc(list, func(l StoredLauncher) bool { return l.Name == name })
	if i < 0 {
		t.Fatalf("no stored launcher %q in %+v", name, list)
	}
	return list[i]
}

func TestManageLaunchersSetsEditorFieldsDirectly(t *testing.T) {
	t.Parallel()
	d, ctrl, approveCalls, read := testLauncherSettingsHarness(t, "box")
	call := launcherCaller(t, d, &ctrl)
	if res := call(`{"key":"launchers","action":"add","value":{"name":"gw","base_url":"https://example.com","model":"m1","timeout_ms":60000,"opus_model":"m-big"}}`); res.IsError {
		t.Fatalf("add: %s", toolResultText(res))
	}
	added := storedNamed(t, read, "gw")
	if added.TimeoutMS != 60000 || added.OpusModel != "m-big" {
		t.Fatalf("add lost its fields: %+v", added.ManagedLauncher)
	}
	before := *approveCalls
	res := call(`{"key":"launchers","action":"set","value":{"name":"gw",
		"timeout_ms":120000,"compact_window":150000,"max_context":400000,"effort":"high","opus_model":"m-opus","sonnet_model":"m-sonnet",
		"haiku_model":"m-haiku","fable_model":"m-fable","small_model":"m-small","subagent_model":"m-sub","subagent_force":true,
		"models":[{"id":"m1","context_window":200000,"efforts":["low","high"],"default_effort":"high"},{"id":"m2","name":"Second"}]}}`)
	if res.IsError || *approveCalls != before {
		t.Fatalf("set: err=%v cards=%d->%d %s", res.IsError, before, *approveCalls, toolResultText(res))
	}
	l := storedNamed(t, read, "gw")
	got := []any{l.TimeoutMS, l.CompactWindow, l.MaxContext, l.Effort, l.OpusModel, l.SonnetModel, l.HaikuModel, l.FableModel, l.SmallModel, l.SubagentModel, l.SubagentForce}
	want := []any{120000, 150000, 400000, "high", "m-opus", "m-sonnet", "m-haiku", "m-fable", "m-small", "m-sub", true}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("field %d = %v, want %v (%+v)", i, got[i], want[i], l.ManagedLauncher)
		}
	}
	if len(l.Models) != 2 || l.Models[0].ContextWindow != 200000 || l.Models[0].DefaultEffort != "high" || l.Models[1].Name != "Second" {
		t.Fatalf("models = %+v", l.Models)
	}
	var diff struct{ After map[string]any }
	if err := json.Unmarshal([]byte(toolResultText(res)), &diff); err != nil || diff.After["subagent_force"] != true ||
		diff.After["timeout_ms"] != float64(120000) || diff.After["fable_model"] != "m-fable" || diff.After["model_count"] != float64(2) {
		t.Fatalf("set result = %s (%v)", toolResultText(res), err)
	}
	// A listed model keeps what it leaves out; one left out of the list is dropped.
	if res := call(`{"key":"launchers","action":"set","value":{"name":"gw","models":[{"id":"m2"},{"id":"m3","context_window":64000}]}}`); res.IsError {
		t.Fatalf("set models: %s", toolResultText(res))
	}
	l = storedNamed(t, read, "gw")
	if len(l.Models) != 2 || l.Models[0].ID != "m2" || l.Models[0].Name != "Second" || l.Models[1].ContextWindow != 64000 {
		t.Fatalf("models after the second set = %+v", l.Models)
	}
	// Where requests go waits for the owner's card, as an address change does.
	var shown proto.Interaction
	cardAnswers(&ctrl, map[string]string{}, &shown)
	if res := call(`{"key":"launchers","action":"set","value":{"name":"gw","proxy":"http://proxy.example.com:8080","no_proxy":"localhost"}}`); res.IsError ||
		!strings.Contains(shown.Summary, "http://proxy.example.com:8080") || !strings.Contains(shown.Summary, "localhost") || len(shown.Fields) != 0 {
		t.Fatalf("proxy: %s card %q", toolResultText(res), shown.Summary)
	}
	if l := storedNamed(t, read, "gw"); l.Proxy != "http://proxy.example.com:8080" || l.NoProxy != "localhost" || l.TimeoutMS != 120000 {
		t.Fatalf("after the proxy card: %+v", l.ManagedLauncher)
	}
	get := toolResultText(call(`{"key":"launchers","action":"get","value":{"name":"gw"}}`))
	if !strings.Contains(get, `"models":["m2","m3"]`) || !strings.Contains(get, `"proxy":"http://proxy.example.com:8080"`) || !strings.Contains(get, `"headers":"unset"`) || !strings.Contains(get, `"env":"unset"`) {
		t.Fatalf("get = %s", get)
	}
	for _, bad := range []string{`"proxy":"http://user:pass@proxy.example.com"`, `"timeout_ms":-1`, `"effort":"loud"`, `"models":[{"id":"a"},{"id":"a"}]`} {
		if res := call(`{"key":"launchers","action":"set","value":{"name":"gw",` + bad + `}}`); !res.IsError || toolResultText(res) != "invalid_launcher_settings" {
			t.Fatalf("set %s: %v %s", bad, res.IsError, toolResultText(res))
		}
	}
}

func TestManageLaunchersRejectsSecretsInArguments(t *testing.T) {
	t.Parallel()
	d, ctrl, approveCalls, read := testLauncherSettingsHarness(t, "box")
	call := launcherCaller(t, d, &ctrl)
	if res := call(`{"key":"launchers","action":"add","value":{"name":"gw","base_url":"https://example.com","model":"m1"}}`); res.IsError {
		t.Fatalf("add: %s", toolResultText(res))
	}
	before, revision := *approveCalls, storedNamed(t, read, "gw").Revision()
	for _, value := range []string{`"api_key":"example-secret"`, `"API_KEY":"example-secret"`, `"api_key_reference":"example-secret"`,
		`"headers":"X-Team: example-secret"`, `"env":"TOKEN=example-secret"`, `"machine_keys":{"box":"example-secret"}`,
		`"machine_key_references":{"box":"example-secret"}`, `"header_names":["X-Team: example-secret"]`, `"env_names":["TOKEN=example-secret"]`,
		`"machine_key_modes":{"box":"example-secret"}`} {
		for _, action := range []string{"add", "set"} {
			res := call(`{"key":"launchers","action":"` + action + `","value":{"name":"gw","base_url":"https://example.com","model":"m1",` + value + `}}`)
			if !res.IsError || toolResultText(res) != "secret_in_arguments" {
				t.Fatalf("%s %s: %v %s", action, value, res.IsError, toolResultText(res))
			}
		}
	}
	if *approveCalls != before || storedNamed(t, read, "gw").Revision() != revision {
		t.Fatal("a call with a secret reached the card or the store")
	}
}

func TestManageLaunchersOwnerTypesHeaderEnvAndComputerKeysOnTheCard(t *testing.T) {
	t.Parallel()
	d, ctrl, _, read := testLauncherSettingsHarness(t, "box", "lab")
	call := launcherCaller(t, d, &ctrl)
	if res := call(`{"key":"launchers","action":"add","value":{"name":"gw","base_url":"https://example.com","model":"m1"}}`); res.IsError {
		t.Fatalf("add: %s", toolResultText(res))
	}
	if err := d.store().PutSetting(t.Context(), MachineKeysKey, []MachineKey{{Launcher: "gw", Machine: "lab", KeySealed: "sealed:lab-key"}}); err != nil {
		t.Fatal(err)
	}
	const change = `{"key":"launchers","action":"set","value":{"name":"gw","header_names":["X-Team","X-Org"],"env_names":["EXTRA_TOKEN"],"machine_key_modes":{"box":"owner","lab":"clear"}}}`
	var shown proto.Interaction
	cardAnswers(&ctrl, nil, &shown)
	if res := call(change); !res.IsError {
		t.Fatalf("a denied card applied: %s", toolResultText(res))
	}
	var keys []string
	for _, f := range shown.Fields {
		if !f.Secret || f.Label == "" {
			t.Fatalf("unprotected field %+v", f)
		}
		keys = append(keys, f.Key)
	}
	if !slices.Equal(keys, []string{"header:X-Team", "header:X-Org", "env:EXTRA_TOKEN", "machine_key:box"}) || !shown.Private {
		t.Fatalf("card fields = %v", keys)
	}
	for _, want := range []string{"X-Team, X-Org", "EXTRA_TOKEN", "box", "lab"} {
		if !strings.Contains(shown.Summary, want) {
			t.Fatalf("card summary %q lacks %q", shown.Summary, want)
		}
	}
	if l := storedNamed(t, read, "gw"); l.HeadersSealed != "" || l.EnvSealed != "" {
		t.Fatal("stored before approval")
	}
	// A value left empty applies nothing.
	cardAnswers(&ctrl, map[string]string{"header:X-Team": "team-value", "header:X-Org": " ", "env:EXTRA_TOKEN": "env-value", "machine_key:box": "box-key"}, &shown)
	if res := call(change); !res.IsError || storedNamed(t, read, "gw").HeadersSealed != "" {
		t.Fatalf("an incomplete card applied: %s", toolResultText(res))
	}
	cardAnswers(&ctrl, map[string]string{"header:X-Team": "team-value", "header:X-Org": "org-value", "env:EXTRA_TOKEN": "env-value", "machine_key:box": "box-key"}, &shown)
	res := call(change)
	text := toolResultText(res)
	if res.IsError || !strings.Contains(text, `"headers":"set"`) || !strings.Contains(text, `"env":"set"`) {
		t.Fatalf("approved change: %s", text)
	}
	if get := toolResultText(call(`{"key":"launchers","action":"get","id":"gw"}`)); !strings.Contains(get, `"key_machines":["box"]`) || strings.Contains(get, "box-key") {
		t.Fatalf("get after the change: %s", get)
	}
	for _, secret := range []string{"team-value", "org-value", "env-value", "box-key", "sealed:"} {
		if strings.Contains(text, secret) {
			t.Fatalf("result carries %q: %s", secret, text)
		}
	}
	l := storedNamed(t, read, "gw")
	if l.HeadersSealed != "sealed:X-Team: team-value\nX-Org: org-value" || l.EnvSealed != "sealed:EXTRA_TOKEN=env-value" || l.KeySealed != "sealed:example-secret" {
		t.Fatalf("stored headers %q env %q key %q", l.HeadersSealed, l.EnvSealed, l.KeySealed)
	}
	stored, _ := d.ReadMachineKeys(t.Context())
	if len(stored) != 1 || stored[0].Machine != "box" || stored[0].KeySealed != "sealed:box-key" {
		t.Fatalf("computer keys = %+v", stored)
	}
	// An empty list clears on the card, with nothing to type; a secret reference replaces the key there.
	cardAnswers(&ctrl, map[string]string{"api_key_reference": "vault://example/item"}, &shown)
	res = call(`{"key":"launchers","action":"set","value":{"name":"gw","header_names":[],"key_mode":"reference"}}`)
	if res.IsError || len(shown.Fields) != 1 || shown.Fields[0].Key != "api_key_reference" || !shown.Fields[0].Secret {
		t.Fatalf("clear with a reference: %s fields=%+v", toolResultText(res), shown.Fields)
	}
	if l := storedNamed(t, read, "gw"); l.HeadersSealed != "" || l.EnvSealed == "" || l.KeySealed != "ref:vault://example/item" {
		t.Fatalf("after clearing: headers %q env %q key %q", l.HeadersSealed, l.EnvSealed, l.KeySealed)
	}
	// Names are checked before any card: a reserved header, a bad variable name, an unknown computer.
	shown = proto.Interaction{}
	for _, bad := range []string{`"header_names":["Authorization"]`, `"env_names":["1BAD"]`, `"machine_key_modes":{"elsewhere":"owner"}`} {
		if res := call(`{"key":"launchers","action":"set","value":{"name":"gw",` + bad + `}}`); toolResultText(res) != "invalid_launcher_settings" || shown.ID != "" {
			t.Fatalf("%s: %s", bad, toolResultText(res))
		}
	}
	for _, bad := range []string{`"header_names":["X-A","x-a"]`, `"env_names":["A","A"]`} {
		if res := call(`{"key":"launchers","action":"set","value":{"name":"gw",` + bad + `}}`); toolResultText(res) != "invalid_launcher_request" || shown.ID != "" {
			t.Fatalf("%s: %s", bad, toolResultText(res))
		}
	}
}

func TestManageLaunchersRestoresAHiddenLauncher(t *testing.T) {
	t.Parallel()
	d, ctrl, _, _ := testLauncherSettingsHarness(t, "box")
	call := launcherCaller(t, d, &ctrl)
	if err := d.store().PutSetting(t.Context(), HiddenLaunchersKey, []string{"fast", "slow"}); err != nil {
		t.Fatal(err)
	}
	if got := toolResultText(call(`{"key":"launchers","action":"list"}`)); !strings.Contains(got, `"hidden":["fast","slow"]`) {
		t.Fatalf("list = %s", got)
	}
	if res := call(`{"key":"launchers","action":"restore","value":{"name":"fast"}}`); res.IsError || toolResultText(res) != `{"restored":"fast"}` {
		t.Fatalf("restore: %s", toolResultText(res))
	}
	if res := call(`{"key":"launchers","action":"restore","id":"fast"}`); toolResultText(res) != "launcher_not_hidden" {
		t.Fatalf("restore again: %s", toolResultText(res))
	}
	if res := call(`{"key":"launchers","action":"restore","id":"slow"}`); res.IsError {
		t.Fatalf("restore by id: %s", toolResultText(res))
	}
	if hidden, err := d.ReadHiddenLaunchers(t.Context()); err != nil || len(hidden) != 0 {
		t.Fatalf("hidden = %v, %v", hidden, err)
	}
	if err := d.HideLauncher(t.Context(), "fast"); err != nil {
		t.Fatal(err)
	}
	if hidden, _ := d.ReadHiddenLaunchers(t.Context()); !slices.Equal(hidden, []string{"fast"}) {
		t.Fatalf("hidden after hiding = %v", hidden)
	}
	for _, bad := range []string{`{"key":"launchers","action":"restore"}`, `{"key":"launchers","action":"restore","value":{"name":"fast","display_name":"x"}}`} {
		if res := call(bad); toolResultText(res) != "invalid_launcher_request" {
			t.Fatalf("%s: %s", bad, toolResultText(res))
		}
	}
}

func TestManageLaunchersImportsAShellAliasOnTheOwnersCard(t *testing.T) {
	t.Parallel()
	d, ctrl, _, _ := testLauncherSettingsHarness(t, "box")
	call := launcherCaller(t, d, &ctrl)
	glm := ImportedProvider{ManagedLauncher: proto.ManagedLauncher{Name: "glm", BaseURL: "https://gw.example.com", Model: "glm-5", Models: []proto.ProviderModel{{ID: "glm-5"}}},
		HasKey: true, EnvNames: []string{"DISABLE_TELEMETRY"}, Aliases: []string{"glm"}, Sources: []ImportSource{{Alias: "glm", Hide: "ok"}}}
	kimi := ImportedProvider{ManagedLauncher: proto.ManagedLauncher{Name: "kimi", BaseURL: "https://k.example.com", Model: "kimi-k3"},
		Aliases: []string{"kimi"}, Existing: "kimi-saved", Sources: []ImportSource{{Alias: "kimi", Hide: "in_use"}}}
	var asked []string
	var imported []ImportRequest
	unavailable := false
	ctrl.ImportPreview = func(_ context.Context, machine, alias string) ([]ImportedProvider, error) {
		asked = append(asked, machine+"/"+alias)
		if unavailable {
			return nil, errors.New("offline")
		}
		all := []ImportedProvider{glm, kimi}
		if alias != "" {
			all = slices.DeleteFunc(all, func(p ImportedProvider) bool { return !slices.Contains(p.Aliases, alias) })
		}
		return all, nil
	}
	ctrl.Import = func(_ context.Context, in ImportRequest) (ImportResult, error) {
		imported = append(imported, in)
		return ImportResult{Created: []string{"glm"}, Updated: []string{}, Hidden: []string{"glm"}, Kept: []ImportSource{}}, nil
	}
	res := call(`{"key":"launchers","action":"import","value":{"machine":"box"}}`)
	text := toolResultText(res)
	if res.IsError || !strings.Contains(text, `"name":"glm"`) || !strings.Contains(text, `"api_key":"set"`) || !strings.Contains(text, `"env_names":["DISABLE_TELEMETRY"]`) ||
		!strings.Contains(text, `"existing":"kimi-saved"`) || !strings.Contains(text, `"hide":{"kimi":"in_use"}`) || len(imported) != 0 {
		t.Fatalf("import list: %s", text)
	}
	var shown proto.Interaction
	cardAnswers(&ctrl, nil, &shown)
	if res := call(`{"key":"launchers","action":"import","value":{"machine":"box","alias":"glm","hide_aliases":true}}`); !res.IsError || len(imported) != 0 {
		t.Fatalf("a denied import ran: %s", toolResultText(res))
	}
	if len(shown.Fields) != 0 || !shown.Private || shown.ToolName != approval.LauncherTool {
		t.Fatalf("import card = %+v", shown)
	}
	for _, want := range []string{"glm", "box", "https://gw.example.com", "read from the alias", "hides the alias"} {
		if !strings.Contains(shown.Summary, want) {
			t.Fatalf("import card %q lacks %q", shown.Summary, want)
		}
	}
	cardAnswers(&ctrl, map[string]string{}, &shown)
	res = call(`{"key":"launchers","action":"import","value":{"machine":"box","alias":"glm","hide_aliases":true}}`)
	if res.IsError || len(imported) != 1 || !strings.Contains(toolResultText(res), `"created":["glm"]`) {
		t.Fatalf("import: %s (%+v)", toolResultText(res), imported)
	}
	if in := imported[0]; in.Machine != "box" || in.Alias != "glm" || !slices.Equal(in.Providers, []string{"glm"}) || !in.HideAliases {
		t.Fatalf("import request = %+v", in)
	}
	res = call(`{"key":"launchers","action":"import","value":{"machine":"box","alias":"kimi"}}`)
	if res.IsError || len(imported) != 2 || !strings.Contains(shown.Summary, "kimi-saved") || imported[1].HideAliases {
		t.Fatalf("import into a saved provider: %s %q", toolResultText(res), shown.Summary)
	}
	for raw, want := range map[string]string{
		`{"key":"launchers","action":"import","value":{"machine":"box","alias":"plain"}}`:         "import_alias_not_found",
		`{"key":"launchers","action":"import","value":{"machine":"box","hide_aliases":true}}`:     "invalid_launcher_request",
		`{"key":"launchers","action":"import","value":{"alias":"glm"}}`:                           "invalid_launcher_request",
		`{"key":"launchers","action":"import","value":{"machine":"box","providers":["glm"]}}`:     "invalid_launcher_request",
		`{"key":"launchers","action":"import","value":{"machine":"box","api_key":"example-key"}}`: "secret_in_arguments",
	} {
		if res := call(raw); !res.IsError || toolResultText(res) != want {
			t.Fatalf("%s: %s, want %s", raw, toolResultText(res), want)
		}
	}
	unavailable = true
	if res := call(`{"key":"launchers","action":"import","value":{"machine":"box"}}`); toolResultText(res) != "launcher_import_unavailable" {
		t.Fatalf("offline: %s", toolResultText(res))
	}
	if len(imported) != 2 {
		t.Fatalf("imports = %+v", imported)
	}
}

func TestLauncherDescribeNamesTheEditorFieldsAndActions(t *testing.T) {
	t.Parallel()
	d, ctrl, _, _ := testLauncherSettingsHarness(t)
	text := toolResultText(launcherCaller(t, d, &ctrl)(`{"key":"launchers","action":"describe"}`))
	for _, want := range []string{"models?", "opus_model", "fable_model", "small_model", "proxy", "timeout_ms", "header_names", "env_names",
		"machine_key_modes", "key_mode?: owner|placeholder|reference", "restore", "import {machine}", "secret_in_arguments", "Never send an API key"} {
		if !strings.Contains(text, want) {
			t.Errorf("describe lacks %q", want)
		}
	}
	if actions := LauncherSetting().Actions; !slices.Contains(actions, "restore") || !slices.Contains(actions, "import") {
		t.Errorf("actions = %v", actions)
	}
}

func TestManageLaunchersSpeedRoundTrip(t *testing.T) {
	t.Parallel()
	d, ctrl, _, read := testLauncherSettingsHarness(t, "box")
	call := launcherCaller(t, d, &ctrl)
	var rev string
	for _, args := range []string{
		`{"action":"add","key":"launchers","value":{"name":"relay","agent":"codex","model":"m","base_url":"https://example.com","speed":"standard"}}`,
		`{"action":"set","key":"launchers","value":{"name":"relay","speed":"fast"}}`,
		`{"action":"get","key":"launchers","value":{"name":"relay"}}`,
	} {
		r := call(args)
		if r.IsError || !strings.Contains(toolResultText(r), `"speed"`) {
			t.Fatalf("speed settings: %s", toolResultText(r))
		}
		row := storedNamed(t, read, "relay")
		if rev != "" && row.Revision() != rev {
			t.Fatal("speed edit changed the execution revision")
		}
		rev = row.Revision()
	}
	if got := storedNamed(t, read, "relay"); got.Speed != "fast" || got.Model != "m" {
		t.Fatalf("saved launcher: %+v", got)
	}
	for _, scope := range []ScopeInput{
		{MachineKeys: map[string]*string{"box": new("replacement")}},
		{MachineKeyReferences: map[string]*string{"box": nil}},
	} {
		old := storedNamed(t, read, "relay")
		in := SpeedInput(old, "standard")
		in.ScopeInput = scope
		next, err := d.PrepareLauncher(in, &old, pendingSeal)
		if err != nil || next.Revision() == old.Revision() {
			t.Fatalf("mixed key and speed change must advance the node revision: %v", err)
		}
	}
	if r := call(`{"action":"set","key":"launchers","value":{"name":"relay","speed":"typo"}}`); !r.IsError {
		t.Fatal("accepted an invalid speed")
	}
}

func TestSpeedDefaultsOnlyApplyToMatchingCapableRows(t *testing.T) {
	t.Parallel()
	rows := []proto.AgentModel{{ID: "a", Default: true, Speeds: []string{"standard", "fast"}}, {ID: "b", Speeds: []string{"standard", "fast"}}, {ID: "c"}}
	binding := assistantwire.ModelBinding{Speed: "fast"}
	for model, want := range map[string]string{"": "fast", "a": "fast", "b": "standard", "c": ""} {
		if got := InheritedSpeed(rows, model, binding, "standard"); got != want {
			t.Errorf("model %q: speed %q, want %q", model, got, want)
		}
	}
}
