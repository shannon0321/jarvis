package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/assistant/models/importenv"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// Fake aliases only: no real gateway, key or header.
const (
	importKeyA   = "sk-test-import-a"
	importKeyB   = "sk-test-import-b"
	importHeader = "X-Test-Secret: hdr-test-value"
)

func importTestHub(t *testing.T, aliases []zshrcAlias, err error) (*Service, http.Handler) {
	s, _, _ := modelService(t)
	old := zshrcAliases
	zshrcAliases = func(context.Context, *Service, string) ([]zshrcAlias, error) { return aliases, err }
	t.Cleanup(func() { zshrcAliases = old })
	return s, s
}

func importRequest(mux http.Handler, method, body string) *httptest.ResponseRecorder {
	r := httptest.NewRecorder()
	mux.ServeHTTP(r, httptest.NewRequest(method, "/api/v1/launchers/import?machine=m1", strings.NewReader(body)))
	return r
}

// Values only an import's secrets hold: none may reach a preview or an answer.
const (
	importEnvSecret   = "env-test-secret-value"
	importProxySecret = "proxy-test-password"
)

var importAliases = []zshrcAlias{
	{Alias: "gcc", Command: "claude", File: "~/.bashrc", Env: map[string]string{"ANTHROPIC_BASE_URL": "https://gw.example.com", "ANTHROPIC_API_KEY": importKeyA,
		"ANTHROPIC_MODEL": "glm-5", "ANTHROPIC_CUSTOM_HEADERS": importHeader, "DISABLE_TELEMETRY": "1",
		"CLAUDE_CODE_MAX_OUTPUT_TOKENS": "64000", "GATEWAY_LABEL": "team blue", "AWS_SECRET_ACCESS_KEY": importEnvSecret,
		"HTTPS_PROXY": "http://user:" + importProxySecret + "@proxy.example.com:8080", "EXTRA_MARK": importEnvSecret + "-kept"}},
	{Alias: "gcc2", Command: "claude", Env: map[string]string{"ANTHROPIC_BASE_URL": "https://gw.example.com", "ANTHROPIC_API_KEY": importKeyA,
		"ANTHROPIC_MODEL": "glm-air"}},
	{Alias: "kcc", Command: "claude", Env: map[string]string{"ANTHROPIC_BASE_URL": "https://k.example.com", "ANTHROPIC_AUTH_TOKEN": importKeyB,
		"ANTHROPIC_MODEL": "kimi-k3[1m]"}},
}

func TestLauncherImportPreviewHasNoSecrets(t *testing.T) {
	_, mux := importTestHub(t, importAliases, nil)
	r := importRequest(mux, "GET", "")
	if r.Code != 200 {
		t.Fatalf("%d %s", r.Code, r.Body.String())
	}
	body := r.Body.String()
	for _, secret := range []string{importKeyA, importKeyB, "hdr-test-value", importEnvSecret, importProxySecret, "team blue", "64000",
		`"api_key":`, `"headers":`, `"env":`} {
		if strings.Contains(body, secret) {
			t.Fatalf("the preview carries %q: %s", secret, body)
		}
	}
	var out struct {
		Machine   string             `json:"machine"`
		Providers []importedProvider `json:"providers"`
	}
	_ = json.Unmarshal(r.Body.Bytes(), &out)
	if out.Machine != "m1" || len(out.Providers) != 2 || !out.Providers[0].HasKey || !out.Providers[0].HasHeaders ||
		len(out.Providers[0].Models) != 2 || out.Providers[1].Models[0].ContextWindow != 1000000 {
		t.Fatalf("%+v", out)
	}
	g := out.Providers[0]
	wantSkipped := []importenv.Skipped{{Name: "AWS_SECRET_ACCESS_KEY", Reason: "credential"}, {Name: "HTTPS_PROXY", Reason: "credential"}}
	if !g.HasEnv || !slices.Equal(g.EnvNames, []string{"CLAUDE_CODE_MAX_OUTPUT_TOKENS", "DISABLE_TELEMETRY", "EXTRA_MARK", "GATEWAY_LABEL"}) ||
		!reflect.DeepEqual(g.SkippedEnv, wantSkipped) || g.Proxy != "" || g.OwnService != proto.OwnServiceUse {
		t.Fatalf("env: %+v", g)
	}
	// gcc and gcc2 share the gateway and key: each is also a provider of its own; headers and env differ (the proxy
	// with a password is left out, so neither has one).
	if !slices.Equal(g.Differs, []string{"headers", "env"}) || len(g.Variants) != 2 || g.Variants[1].Name != "gcc2" ||
		g.Variants[1].HasEnv || len(g.Variants[1].Models) != 1 || g.Variants[0].Variants != nil || g.Variants[0].Differs != nil {
		t.Fatalf("variants: %+v", g)
	}
	if len(g.Sources) != 2 || g.Sources[0].File != "~/.bashrc" || g.Sources[1].File != "~/.zshrc" || g.Sources[0].Hide != "none" {
		t.Fatalf("sources: %+v", g.Sources)
	}
	// A provider without env still says so (has_env false), and the fields the web reads are there.
	for _, field := range []string{`"has_env":false`, `"own_service":"use"`, `"sources":[`, `"differs":["headers","env"]`, `"variants":[`,
		`"skipped_env":[{"name":"AWS_SECRET_ACCESS_KEY","reason":"credential"}`} {
		if !strings.Contains(body, field) {
			t.Fatalf("no %s in %s", field, body)
		}
	}
}

func TestLauncherImportCommitSealsAndMergesExisting(t *testing.T) {
	s, mux := importTestHub(t, importAliases, nil)
	ctx := context.Background()
	sealed, err := s.sealKey(importKeyB)
	if err != nil {
		t.Fatal(err)
	}
	existing := storedLauncher{KeySealed: sealed, ManagedLauncher: proto.ManagedLauncher{Name: "kimi", BaseURL: "https://k.example.com",
		Model: "kept", Effort: "low", Models: []proto.ProviderModel{{ID: "kept"}}}}
	taken := storedLauncher{ManagedLauncher: proto.ManagedLauncher{Name: "gcc", BaseURL: "https://elsewhere.example.com", Model: "x"}}
	if err := s.putSetting(ctx, launchersManagedKey, []storedLauncher{existing, taken}); err != nil {
		t.Fatal(err)
	}
	r := importRequest(mux, "POST", `{"machine":"m1","providers":["gcc","kcc"]}`)
	if r.Code != 200 {
		t.Fatalf("%d %s", r.Code, r.Body.String())
	}
	if want := `{"created":["gcc-2"],"updated":["kimi"],"hidden":[],"kept":[]}`; strings.TrimSpace(r.Body.String()) != want {
		t.Fatalf("%s", r.Body.String())
	}
	for _, s := range []string{importKeyA, importKeyB, "hdr-test-value", importEnvSecret, importProxySecret} {
		if strings.Contains(r.Body.String(), s) {
			t.Fatal("the answer carries a secret")
		}
	}
	list := s.storedLaunchers(ctx)
	if len(list) != 3 {
		t.Fatalf("%+v", list)
	}
	kimi, gcc := list[0], list[2]
	if kimi.Model != "kept" || kimi.Effort != "low" || kimi.KeySealed != sealed ||
		!reflect.DeepEqual(kimi.Models, []proto.ProviderModel{{ID: "kept"}, {ID: "kimi-k3", ContextWindow: 1000000}}) {
		t.Fatalf("an existing provider changed beyond its models: %+v", kimi)
	}
	if gcc.Name != "gcc-2" || gcc.Source != "zshrc:gcc@m1" || gcc.Auth != "" || gcc.APIKey != "" || gcc.Headers != "" || gcc.Env != "" ||
		gcc.HasEnv || len(gcc.Models) != 2 || gcc.OwnService != proto.OwnServiceUse || gcc.Share != shareAll ||
		gcc.Delivery != proto.DeliveryOnDemand {
		t.Fatalf("%+v", gcc)
	}
	raw, _ := json.Marshal(list)
	for _, secret := range []string{importKeyA, "hdr-test-value", importEnvSecret, "team blue"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("%s stored in the clear", secret)
		}
	}
	env, err := s.openKey(gcc.EnvSealed)
	if want := "CLAUDE_CODE_MAX_OUTPUT_TOKENS=64000\nDISABLE_TELEMETRY=1\nEXTRA_MARK=" + importEnvSecret + "-kept\nGATEWAY_LABEL=\"team blue\""; err != nil || env != want {
		t.Fatalf("env %q %v, want %q", env, err, want)
	}
	if err := models.CheckEnv(env); err != nil {
		t.Fatalf("the imported env does not pass checkEnv: %v", err)
	}
	if key, err := s.openKey(gcc.KeySealed); err != nil || key != importKeyA {
		t.Fatalf("key not sealed: %v", err)
	}
	if hd, err := s.openKey(gcc.HeadersSealed); err != nil || !strings.Contains(hd, "hdr-test-value") {
		t.Fatalf("headers not sealed: %v", err)
	}
	if r := importRequest(mux, "POST", `{"machine":"m1","providers":["nope"]}`); r.Code != 400 {
		t.Fatalf("an unknown provider: %d", r.Code)
	}
}

func TestLauncherImportMachineErrors(t *testing.T) {
	cases := []struct {
		err  error
		code int
		body string
	}{
		{fmt.Errorf("m1: %w", apierr.ErrOffline), 503, `"code":"offline"`},
		{&rpc.Error{Message: "unknown method launchers.zshrc"}, 409, `"code":"node_outdated"`},
		{errNoSuchMachine, 404, ""},
	}
	for _, c := range cases {
		_, mux := importTestHub(t, nil, c.err)
		for _, method := range []string{"GET", "POST"} {
			r := importRequest(mux, method, `{"machine":"m1","providers":["x"]}`)
			if r.Code != c.code || !strings.Contains(r.Body.String(), c.body) {
				t.Fatalf("%v %s: %d %s", c.err, method, r.Code, r.Body.String())
			}
		}
	}
}

func TestUnsetNewAgentUsesTheCurrentDefaultLauncher(t *testing.T) {
	s, _, st := modelService(t)
	ctx := t.Context()
	if err := st.PutSetting(ctx, settingsKey, Settings{Launcher: "codex"}); err != nil {
		t.Fatal(err)
	}
	def := s.launcherDefault(ctx, "agent.new")
	if def["provider"] != "codex" || def["effort"] != "" {
		t.Fatalf("inherited picker default = %v", def)
	}
	setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.agy", Effort: "medium"})
	def = s.launcherDefault(ctx, "agent.new")
	if def["provider"] != "agy" || def["effort"] != "medium" {
		t.Fatalf("explicit picker default = %v", def)
	}
}

func TestLauncherPickerDefault(t *testing.T) {
	s, _, _ := modelService(t)
	ctx := context.Background()
	if err := s.saveModelRecord(ctx, "agent.new", 0, ModelBinding{Provider: "launcher.gw", Model: "m1", Effort: "high"}); err != nil {
		t.Fatal(err)
	}
	// The main chat's record as an older hub stored it, on the Agent SDK: its default names no runtime.
	if err := s.store().PutSetting(ctx, modelRecordKey("assistant"), json.RawMessage(`{"revision":1,"binding":{"runtime":"agentsdk"}}`)); err != nil {
		t.Fatal(err)
	}
	if got := s.launcherDefault(ctx, "agent.new"); !reflect.DeepEqual(got, map[string]any{"provider": "gw", "model": "m1", "effort": "high"}) {
		t.Fatalf("agent.new: %+v", got)
	}
	if got := s.launcherDefault(ctx, "assistant"); got["provider"] != "claude" || got["runtime"] != nil {
		t.Fatalf("assistant: %+v", got)
	}
	if got := s.launcherDefault(ctx, "kb"); got != nil {
		t.Fatalf("an API use has no launcher default: %+v", got)
	}
	r := httptest.NewRequest("GET", "/api/v1/machines/m1/launchers?purpose=assistant", nil)
	if got := s.pickerDefault(ctx, r, nil); got["provider"] != "claude" {
		t.Fatalf("?purpose= ignored: %+v", got)
	}
}

// A proxy with a password is not imported: the proxy is stored and returned in the clear. The preview names it.
