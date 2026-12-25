package assistant

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/modelhttp"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const fakeKey = "sk-test-probe-0123456789"

// launcherTestService is the manager with its launcher routes (it is the handler too).
func launcherTestService(t *testing.T) (*Service, http.Handler) {
	s, _, _ := modelService(t)
	return s, s
}

func launcherCall(t *testing.T, mux http.Handler, method, path, body string) (int, string) {
	t.Helper()
	r := httptest.NewRecorder()
	mux.ServeHTTP(r, httptest.NewRequest(method, path, strings.NewReader(body)))
	return r.Code, r.Body.String()
}

func probeResult(t *testing.T, mux http.Handler, path, body string) map[string]any {
	t.Helper()
	code, raw := launcherCall(t, mux, "POST", path, body)
	if code != 200 {
		t.Fatalf("%s: %d %s", path, code, raw)
	}
	if strings.Contains(raw, fakeKey) || strings.Contains(raw, "hdr-secret-value") {
		t.Fatalf("%s leaked a secret: %s", path, raw)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// Without auth, a stored provider or a preset (an app from before auth was read, typing a gateway) the test request
// carries both credential headers, the version, the custom headers and a 1-token "ping".
func TestProviderTestWithoutAuthSendsBothHeaders(t *testing.T) {
	_, mux := launcherTestService(t)
	var got *http.Request
	var body map[string]any
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, _ = w.Write([]byte(`{"type":"message","content":[]}`))
	}))
	defer gw.Close()
	out := probeResult(t, mux, "/api/v1/launchers/test",
		`{"base_url":"`+gw.URL+`","api_key":"Bearer `+fakeKey+`","headers":"X-Team: hdr-secret-value","model":"glm-5.3"}`)
	if out["ok"] != true || out["model"] != "glm-5.3" {
		t.Fatalf("test failed: %v", out)
	}
	if got.URL.Path != "/v1/messages" || got.Header.Get("x-api-key") != fakeKey || got.Header.Get("Authorization") != "Bearer "+fakeKey ||
		got.Header.Get("anthropic-version") != "2023-06-01" || got.Header.Get("X-Team") != "hdr-secret-value" {
		t.Fatalf("request: %s %v", got.URL.Path, got.Header)
	}
	if body["max_tokens"] != float64(1) || body["model"] != "glm-5.3" || !strings.Contains(jsonText(body["messages"]), "ping") {
		t.Fatalf("body: %v", body)
	}
}

func TestProviderProbesUserAgent(t *testing.T) {
	_, mux := launcherTestService(t)
	for _, operation := range []struct {
		name, route, method, path, response string
	}{
		{"test", "/api/v1/launchers/test", http.MethodPost, "/v1/messages", `{"type":"message","content":[]}`},
		{"discover", "/api/v1/launchers/discover", http.MethodGet, "/v1/models", `{"data":[{"id":"m"}]}`},
	} {
		for _, header := range []struct {
			name, value, want string
		}{
			{"default", "", modelhttp.UserAgent()},
			{"custom", "uSeR-aGeNt: custom-client/1", "custom-client/1"},
		} {
			t.Run(operation.name+"/"+header.name, func(t *testing.T) {
				var sawPrimary atomic.Bool
				gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method != operation.method || r.UserAgent() != header.want {
						t.Errorf("request: %s %s User-Agent %q, want method %s and User-Agent %q", r.Method, r.URL.Path, r.UserAgent(), operation.method, header.want)
					}
					if r.URL.Path == operation.path {
						sawPrimary.Store(true)
					}
					_, _ = w.Write([]byte(operation.response))
				}))
				defer gw.Close()
				body, err := json.Marshal(map[string]string{"base_url": gw.URL, "model": "m", "headers": header.value})
				if err != nil {
					t.Fatal(err)
				}
				out := probeResult(t, mux, operation.route, string(body))
				if out["error"] != nil || (operation.name == "test" && out["ok"] != true) {
					t.Fatalf("probe failed: %v", out)
				}
				if !sawPrimary.Load() {
					t.Fatalf("did not request %s", operation.path)
				}
			})
		}
	}
}

// A 401 reads as an auth failure, and the gateway echoing the key back does not put it in the error.
func TestProviderTest401IsAuthFailureWithoutTheKey(t *testing.T) {
	_, mux := launcherTestService(t)
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		_, _ = w.Write([]byte(`{"error":{"message":"invalid key ` + r.Header.Get("x-api-key") + `"}}`))
	}))
	defer gw.Close()
	out := probeResult(t, mux, "/api/v1/launchers/test", `{"base_url":"`+gw.URL+`/v1","api_key":"`+fakeKey+`","model":"m"}`)
	msg, _ := out["error"].(string)
	if out["ok"] != false || !strings.Contains(msg, "认证失败（401）") || !strings.Contains(msg, "invalid key ***") {
		t.Fatalf("401: %v", out)
	}
}

func TestProviderTestTimesOut(t *testing.T) {
	s, mux := launcherTestService(t)
	release := make(chan struct{})
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer gw.Close()
	defer close(release)
	deps := s.modelsDependencies()
	deps.ProbeTimeout = 200 * time.Millisecond
	s.catalog = models.New(deps)
	out := probeResult(t, mux, "/api/v1/launchers/test", `{"base_url":"`+gw.URL+`","api_key":"`+fakeKey+`","model":"m"}`)
	if msg, _ := out["error"].(string); out["ok"] != false || !strings.Contains(msg, "没有响应") {
		t.Fatalf("timeout: %v", out)
	}
}

// With a name the stored key and headers are used; what the request gives wins.
func TestProviderTestUsesTheStoredProvider(t *testing.T) {
	_, mux := launcherTestService(t)
	var key, team string
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key, team = r.Header.Get("x-api-key"), r.Header.Get("X-Team")
	}))
	defer gw.Close()
	if code, raw := launcherCall(t, mux, "POST", "/api/v1/launchers",
		`{"name":"gw","base_url":"`+gw.URL+`","model":"m1","api_key":"`+fakeKey+`","headers":"X-Team: hdr-secret-value"}`); code != 200 {
		t.Fatal(raw)
	}
	if out := probeResult(t, mux, "/api/v1/launchers/test", `{"name":"gw"}`); out["ok"] != true || out["model"] != "m1" || key != fakeKey || team != "hdr-secret-value" {
		t.Fatalf("stored: %v %q %q", out, key, team)
	}
	probeResult(t, mux, "/api/v1/launchers/test", `{"name":"gw","api_key":"sk-test-other","headers":""}`)
	if key != "sk-test-other" || team != "" {
		t.Fatalf("override: %q %q", key, team)
	}
	// Another address never gets the stored key or headers.
	var otherKey, otherTeam string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		otherKey, otherTeam = r.Header.Get("x-api-key"), r.Header.Get("X-Team")
	}))
	defer other.Close()
	probeResult(t, mux, "/api/v1/launchers/test", `{"name":"gw","base_url":"`+other.URL+`"}`)
	if otherKey != "" || otherTeam != "" {
		t.Fatalf("stored secrets went to another gateway: %q %q", otherKey, otherTeam)
	}
	probeResult(t, mux, "/api/v1/launchers/test", `{"name":"gw","base_url":"`+gw.URL+`/"}`)
	if key != fakeKey || team != "hdr-secret-value" {
		t.Fatalf("same gateway lost the stored secrets: %q %q", key, team)
	}
}

// The three shapes of /v1/models all read; the catalog fills in what the gateway left out.
func TestProviderDiscoverParsesThreeShapes(t *testing.T) {
	_, mux := launcherTestService(t)
	for name, body := range map[string]string{
		"data":   `{"data":[{"id":"claude-opus-4-8","display_name":"Opus 4.8"},{"id":"own-model","context_length":64000},{"id":"own-model"}]}`,
		"models": `{"models":[{"slug":"claude-opus-4-8"},{"model_id":"own-model","max_input_tokens":64000}]}`,
		"array":  `["claude-opus-4-8",{"id":"own-model","context_window":64000}]`,
	} {
		var auth string
		gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/models" {
				w.WriteHeader(404)
				return
			}
			auth = r.Header.Get("Authorization") + "|" + r.Header.Get("x-api-key")
			_, _ = w.Write([]byte(body))
		}))
		out := probeResult(t, mux, "/api/v1/launchers/discover", `{"base_url":"`+gw.URL+`","api_key":"`+fakeKey+`"}`)
		gw.Close()
		var models []proto.ProviderModel
		_ = json.Unmarshal([]byte(jsonText(out["models"])), &models)
		if len(models) != 2 || out["error"] != nil {
			t.Fatalf("%s: %v", name, out)
		}
		if auth != "Bearer "+fakeKey+"|"+fakeKey {
			t.Fatalf("%s auth: %q", name, auth)
		}
		opus, own := models[0], models[1]
		if opus.ID != "claude-opus-4-8" || opus.Name != "Opus 4.8" || opus.ContextWindow != 1000000 || opus.DefaultEffort != "medium" || len(opus.Efforts) != 5 {
			t.Fatalf("%s opus: %+v", name, opus)
		}
		if own.ID != "own-model" || own.ContextWindow != 64000 || len(own.Efforts) != 0 {
			t.Fatalf("%s own: %+v", name, own)
		}
	}
}

func TestProviderDiscoverErrors(t *testing.T) {
	_, mux := launcherTestService(t)
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") == fakeKey {
			_, _ = w.Write([]byte(`{"object":"list"}`))
			return
		}
		w.WriteHeader(401)
	}))
	defer gw.Close()
	if out := probeResult(t, mux, "/api/v1/launchers/discover", `{"base_url":"`+gw.URL+`","api_key":"`+fakeKey+`"}`); !strings.Contains(jsonText(out["error"]), "认不出") {
		t.Fatalf("unknown shape: %v", out)
	}
	if out := probeResult(t, mux, "/api/v1/launchers/discover", `{"base_url":"`+gw.URL+`","api_key":"sk-test-wrong"}`); !strings.Contains(jsonText(out["error"]), "401") {
		t.Fatalf("401: %v", out)
	}
	if out := probeResult(t, mux, "/api/v1/launchers/discover", `{"base_url":"ftp://x"}`); !strings.Contains(jsonText(out["error"]), "Base URL") {
		t.Fatalf("bad url: %v", out)
	}
	if out := probeResult(t, mux, "/api/v1/launchers/discover", `{"name":"nope"}`); !strings.Contains(jsonText(out["error"]), "nope") {
		t.Fatalf("no such: %v", out)
	}
}

// A bypass list that is the gateway's host alone (iOS's Proxy › No Proxy, #6238) follows the gateway to a new address,
// as the web form sends it back unchanged; any other list stays as it is.
func TestNoProxyOfTheGatewayFollowsItsAddress(t *testing.T) {
	s, mux := launcherTestService(t)
	ctx := context.Background()
	if code, raw := launcherCall(t, mux, "POST", "/api/v1/launchers", `{"name":"gw","base_url":"https://GW.example.com/anthropic","model":"m1",
		"api_key":"`+fakeKey+`","no_proxy":"gw.example.com"}`); code != 200 {
		t.Fatal(code, raw)
	}
	for _, tc := range []struct{ body, want string }{
		{`{"base_url":"https://other.example.com/anthropic","model":"m1","no_proxy":"gw.example.com"}`, "other.example.com"},
		{`{"base_url":"https://third.example.com","model":"m1"}`, "third.example.com"},                          // a client without the field
		{`{"base_url":"https://third.example.com","model":"m1","no_proxy":"gw.example.com"}`, "gw.example.com"}, // same address
		{`{"base_url":"https://fourth.example.com","model":"m1","no_proxy":"third.example.com, localhost"}`, "third.example.com, localhost"},
		{`{"base_url":"https://fourth.example.com","model":"m1","no_proxy":"FOURTH.example.com,"}`, "FOURTH.example.com,"},
		{`{"base_url":"https://fifth.example.com","model":"m1","no_proxy":"FOURTH.example.com,"}`, "fifth.example.com"},
	} {
		if code, raw := launcherCall(t, mux, "PUT", "/api/v1/launchers/gw", tc.body); code != 200 {
			t.Fatal(code, raw)
		}
		if got := s.storedLaunchers(ctx)[0].NoProxy; got != tc.want {
			t.Errorf("%s: no_proxy %q, want %q", tc.body, got, tc.want)
		}
	}
}

func TestLauncherProviderFieldsAreChecked(t *testing.T) {
	ok := launcherInput{Name: "gw", BaseURL: "https://gw.example.com", Model: "m"}
	if err := ok.Check(); err != nil {
		t.Fatal(err)
	}
	neg, bad, empty := -1, "huge", ""
	header := "no colon here"
	models := func(m ...proto.ProviderModel) *[]proto.ProviderModel { return &m }
	for name, in := range map[string]launcherInput{
		"effort":         {Effort: &bad},
		"model effort":   {Models: models(proto.ProviderModel{ID: "a", Efforts: []string{"low", "turbo"}})},
		"default effort": {Models: models(proto.ProviderModel{ID: "a", Efforts: []string{"low"}, DefaultEffort: "max"})},
		"no id":          {Models: models(proto.ProviderModel{ID: " "})},
		"duplicate":      {Models: models(proto.ProviderModel{ID: "a"}, proto.ProviderModel{ID: "a"})},
		"window":         {Models: models(proto.ProviderModel{ID: "a", ContextWindow: -5})},
		"timeout":        {TimeoutMS: &neg},
		"compact":        {CompactWindow: &neg},
		"max context":    {MaxContext: &neg},
		"proxy":          {Proxy: &bad},
		"proxy password": {Proxy: ptr("http://user:pw-secret@127.0.0.1:7890")},
		"headers":        {Headers: &header},
		"env name":       {Env: ptr("1ST=x")},
		"env line":       {Env: ptr("FOO=1\njust words")},
		"env export":     {Env: ptr("export =1")},
		"reserved name":  {Name: "discover"},
		"url":            {BaseURL: "gw.example.com"},
	} {
		in.Name, in.BaseURL, in.Model = orStr(in.Name, ok.Name), orStr(in.BaseURL, ok.BaseURL), ok.Model
		if in.Check() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := (launcherInput{Name: "gw", BaseURL: ok.BaseURL, Model: "m", Effort: &empty, Headers: &empty, Env: &empty}).Check(); err != nil {
		t.Fatal("empty effort / headers / env rejected:", err)
	}
	if err := (launcherInput{Name: "gw", BaseURL: ok.BaseURL, Model: "m", Env: ptr("# a note\n\nexport HTTP_PROXY=\nno_proxy=*.example.com\nA_1='x y'\nexport\tB=1\n\uFEFFC=2 # c")}).Check(); err != nil {
		t.Fatal("a good environment rejected:", err)
	}
}

func orStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func TestCatalogLookup(t *testing.T) {
	for _, id := range []string{"claude-opus-4-8", "anthropic/claude-opus-4-8", "Claude-Opus-4-8[1m]", "claude-opus-4-8-20260101"} {
		if m, ok := builtinModels.Model(id); !ok || m.ContextWindow != 1000000 {
			t.Errorf("%s: %+v %v", id, m, ok)
		}
	}
	if _, ok := builtinModels.Model("nobody-knows"); ok {
		t.Fatal("unknown model found")
	}
	// What the gateway said wins; a [1m] id unknown to the catalog is 1M.
	if m := builtinModels.Enrich(proto.ProviderModel{ID: "glm-5.3", ContextWindow: 128000}); m.ContextWindow != 128000 || m.DefaultEffort != "high" {
		t.Fatalf("enrich: %+v", m)
	}
	if m := builtinModels.Enrich(proto.ProviderModel{ID: "own[1m]"}); m.ContextWindow != 1000000 {
		t.Fatalf("1m: %+v", m)
	}
	for id, m := range builtinModels.All() {
		if m.ID == "" || m.Name == "" || m.ContextWindow < 0 {
			t.Errorf("catalog %s: %+v", id, m)
		}
		for _, e := range append(append([]string{}, m.Efforts...), m.DefaultEffort) {
			if err := (models.LauncherInput{Effort: &e}).CheckProvider(); err != nil {
				t.Error(err)
			}
		}
	}
}

func ptr[T any](v T) *T { return &v }

// A redirect is not followed: Go would carry x-api-key and the custom headers to the other host.
func TestProviderProbeDoesNotFollowRedirects(t *testing.T) {
	_, mux := launcherTestService(t)
	var leaked string
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked = r.Header.Get("x-api-key") + r.Header.Get("X-Team")
	}))
	defer elsewhere.Close()
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+r.URL.Path, http.StatusFound)
	}))
	defer gw.Close()
	probeResult(t, mux, "/api/v1/launchers/test", `{"base_url":"`+gw.URL+`","api_key":"`+fakeKey+`","headers":"X-Team: hdr-secret-value","model":"m"}`)
	probeResult(t, mux, "/api/v1/launchers/discover", `{"base_url":"`+gw.URL+`","api_key":"`+fakeKey+`","headers":"X-Team: hdr-secret-value"}`)
	if leaked != "" {
		t.Fatalf("followed the redirect with the credentials: %q", leaked)
	}
}

// An oversized probe body is refused with 413 before anything is sent.
func TestProviderProbeBodyTooLarge(t *testing.T) {
	_, mux := launcherTestService(t)
	big := `{"base_url":"https://gw.example.com","model":"` + strings.Repeat("m", 2<<20) + `"}`
	if code, _ := launcherCall(t, mux, "POST", "/api/v1/launchers/test", big); code != http.StatusRequestEntityTooLarge {
		t.Fatalf("code %d", code)
	}
}

// Recorded 403 bodies (#4482). Anthropic's region block comes before the key is looked at; the rest are a key that
// lacks access, at Anthropic and at other vendors, and keep the plain 403 text.
const (
	anthropicRegionBlocked = `{"type":"error","error":{"type":"forbidden","message":"Request not allowed"}}`
	anthropicPermission    = `{"type":"error","error":{"type":"permission_error","message":"Your API key does not have permission to use the specified resource."}}`
	openAIStyleForbidden   = `{"error":{"message":"The API key doesn't have permission to access this model","type":"permission_denied_error"}}`
	plainForbidden         = `<html><body>403 Forbidden</body></html>`
)

func forbiddenGateway(t *testing.T, body string) *httptest.Server {
	t.Helper()
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(gw.Close)
	return gw
}

// Anthropic's region block reads as the network's region, not the key, names vendors that open here, and carries a
// code; test and discover alike.
func TestProviderProbeRegionBlocked(t *testing.T) {
	_, mux := launcherTestService(t)
	gw := forbiddenGateway(t, anthropicRegionBlocked)
	for _, path := range []string{"/api/v1/launchers/test", "/api/v1/launchers/discover"} {
		out := probeResult(t, mux, path, `{"base_url":"`+gw.URL+`","api_key":"`+fakeKey+`","model":"claude-sonnet-5-5"}`)
		msg := jsonText(out["error"])
		if out["code"] != probeCodeRegionBlocked || !strings.Contains(msg, "地区") || !strings.Contains(msg, "DeepSeek") ||
			!strings.Contains(msg, "智谱 GLM") || strings.Contains(msg, "Anthropic 官方、") || strings.Contains(msg, "国际版") ||
			strings.Contains(msg, "没有权限") || strings.Contains(msg, "Request not allowed") {
			t.Fatalf("%s: %v", path, out)
		}
	}
}

// Other 403s keep the gateway's explanation and use the authorization code.
func TestProviderTestOtherForbiddenUnchanged(t *testing.T) {
	_, mux := launcherTestService(t)
	for name, c := range map[string]struct{ body, said string }{
		"anthropic permission": {anthropicPermission, "does not have permission"},
		"other vendor":         {openAIStyleForbidden, "access this model"},
		"html":                 {plainForbidden, "403 Forbidden"},
	} {
		gw := forbiddenGateway(t, c.body)
		out := probeResult(t, mux, "/api/v1/launchers/test", `{"base_url":"`+gw.URL+`","api_key":"`+fakeKey+`","model":"m"}`)
		msg := jsonText(out["error"])
		if out["code"] != "auth" || !strings.Contains(msg, "没有权限（403）") || !strings.Contains(msg, c.said) {
			t.Fatalf("%s: %v", name, out)
		}
	}
}

// The region block is said in the request's language, the vendors' names too.
func TestProviderTestRegionBlockedEnglish(t *testing.T) {
	s, _ := launcherTestService(t)
	gw := forbiddenGateway(t, anthropicRegionBlocked)
	out := s.providerTest(i18n.With(context.Background(), i18n.En), models.ProbeInput{BaseURL: gw.URL, APIKey: fakeKey, Model: "m"})
	msg := jsonText(out["error"])
	if out["code"] != probeCodeRegionBlocked || !strings.Contains(msg, "region") || !strings.Contains(msg, "DeepSeek, ") {
		t.Fatalf("en: %v", out)
	}
}

func TestProviderTestGenericNotAllowedElsewhere(t *testing.T) {
	_, mux := launcherTestService(t)
	gw := forbiddenGateway(t, `{"error":{"message":"Request not allowed"}}`)
	out := probeResult(t, mux, "/api/v1/launchers/test", `{"base_url":"`+gw.URL+`","api_key":"`+fakeKey+`","model":"m"}`)
	msg := jsonText(out["error"])
	if out["code"] != "auth" || !strings.Contains(msg, "没有权限（403）") || !strings.Contains(msg, "Request not allowed") {
		t.Fatalf("%v", out)
	}
}

// These helpers retain the route result shape for integration assertions on programmatic probe calls.
func (s *Service) providerTest(ctx context.Context, in models.ProbeInput) map[string]any {
	result := s.catalog.TestProvider(ctx, in)
	out := map[string]any{"ok": result.OK, "ms": result.MS, "model": result.Model}
	if result.Error != "" {
		out["error"] = result.Error
	}
	if result.Code != "" {
		out["code"] = result.Code
	}
	if result.Auth != "" {
		out["auth"] = result.Auth
	}
	if result.Effort != nil {
		out["effort"] = *result.Effort
	}
	return out
}

func (s *Service) providerDiscover(ctx context.Context, in models.ProbeInput) map[string]any {
	result := s.catalog.DiscoverProvider(ctx, in)
	out := map[string]any{"models": result.Models}
	if result.Error != "" {
		out["error"] = result.Error
	}
	if result.Code != "" {
		out["code"] = result.Code
	}
	return out
}

const (
	probeAuthAPIKey        = "api_key"
	probeAuthBearer        = "bearer"
	probeAuthAuto          = "auto"
	probeCodeRegionBlocked = "region_blocked"
)
