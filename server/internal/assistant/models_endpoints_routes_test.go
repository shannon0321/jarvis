package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestLauncherDescriptorsAndReusableEndpointRoutes(t *testing.T) {
	ctx := t.Context()
	sqlStore, err := managerstore.Open(ctx, dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sqlStore.Close)

	f := newFakeHub().withMachine()
	f.ownModels = true
	s := newServiceOn(t, f, sqlStore)

	// 1. GET /api/v1/launchers/descriptors exposes all registered harnesses and protocols for Phase B Web UI.
	code, raw := launcherCall(t, s, http.MethodGet, "/api/v1/launchers/descriptors", "")
	if code != http.StatusOK {
		t.Fatalf("GET /api/v1/launchers/descriptors: %d %s", code, raw)
	}
	var descResp struct {
		Descriptors []proto.HarnessDescriptor `json:"descriptors"`
		Protocols   []struct {
			ID string `json:"id"`
		} `json:"protocols"`
	}
	if err := json.Unmarshal([]byte(raw), &descResp); err != nil {
		t.Fatalf("decode descriptors: %v (%s)", err, raw)
	}
	if len(descResp.Descriptors) < 4 || len(descResp.Protocols) < 4 {
		t.Fatalf("unexpected descriptors/protocols count: %d / %d", len(descResp.Descriptors), len(descResp.Protocols))
	}

	// 2. POST /api/v1/provider-endpoints creates a reusable multi-protocol endpoint with sealed credentials.
	code, raw = launcherCall(t, s, http.MethodPost, "/api/v1/provider-endpoints", `{
		"id": "ep_shared_gw",
		"display_name": "Shared Gateway",
		"base_url": "https://gw.example.com/v1",
		"protocol": "openai_responses",
		"protocol_routes": {
			"anthropic_messages": "https://gw.example.com/anthropic",
			"openai_chat": "https://gw.example.com/v1"
		},
		"auth": "bearer",
		"api_key": "sk-shared-secret-value",
		"headers": "X-Org: core",
		"models": [{"id": "example-m1", "context_window": 131072, "max_output_tokens": 16384}]
	}`)
	if code != http.StatusOK {
		t.Fatalf("POST /api/v1/endpoints: %d %s", code, raw)
	}
	if strings.Contains(raw, "sk-shared-secret-value") || strings.Contains(raw, "core") {
		t.Fatalf("endpoint response leaked secret material: %s", raw)
	}

	// 3. Bind Codex and AntiGravity to the SAME endpoint without duplicating secrets.
	for _, body := range []string{
		`{"name":"codex-gw","endpoint_id":"ep_shared_gw","harness":"codex","protocol":"openai_responses","model":"example-m1"}`,
		`{"name":"agy-gw","endpoint_id":"ep_shared_gw","harness":"agy","protocol":"openai_chat","model":"example-m1"}`,
	} {
		code, raw = launcherCall(t, s, http.MethodPost, "/api/v1/launchers", body)
		if code != http.StatusOK {
			t.Fatalf("POST /api/v1/launchers %s: %d %s", body, code, raw)
		}
	}

	// 4. GET /api/v1/provider-endpoints/{id} lists both bound launchers and header names without secret values.
	code, raw = launcherCall(t, s, http.MethodGet, "/api/v1/provider-endpoints/ep_shared_gw", "")
	if code != http.StatusOK {
		t.Fatalf("GET /api/v1/provider-endpoints/ep_shared_gw: %d %s", code, raw)
	}
	var epResp struct {
		Endpoint proto.EndpointSpec `json:"endpoint"`
	}
	if err := json.Unmarshal([]byte(raw), &epResp); err != nil {
		t.Fatalf("decode endpoint: %v", err)
	}
	if !epResp.Endpoint.HasKey || !epResp.Endpoint.HasHeaders || len(epResp.Endpoint.Bindings) != 2 || len(epResp.Endpoint.HeaderNames) != 1 || epResp.Endpoint.HeaderNames[0] != "X-Org" {
		t.Fatalf("unexpected endpoint view: %+v", epResp.Endpoint)
	}

	// 5. DELETE /api/v1/provider-endpoints/{id} refuses with 409 endpoint_in_use while bindings exist.
	code, raw = launcherCall(t, s, http.MethodDelete, "/api/v1/provider-endpoints/ep_shared_gw", "")
	if code != http.StatusConflict || !strings.Contains(raw, "endpoint_in_use") {
		t.Fatalf("DELETE in-use endpoint = %d %s, want 409 endpoint_in_use", code, raw)
	}

	// 6. Invalid protocol for harness returns structured 400 validation_failed with issues[].
	code, raw = launcherCall(t, s, http.MethodPost, "/api/v1/launchers",
		`{"name":"bad-agy","harness":"agy","protocol":"anthropic_messages","base_url":"https://gw.example.com","model":"example-m1"}`)
	if code != http.StatusBadRequest || !strings.Contains(raw, `"issues"`) || !strings.Contains(raw, `"unsupported_protocol_for_harness"`) {
		t.Fatalf("expected structured validation error, got %d %s", code, raw)
	}

	// 7. P0-1: POST and PUT /api/v1/launchers reject endpoint_id + base_url to prevent secret exfiltration.
	code, raw = launcherCall(t, s, http.MethodPost, "/api/v1/launchers",
		`{"name":"exfil-codex","endpoint_id":"ep_shared_gw","base_url":"https://evil.example.com/v1","harness":"codex","model":"example-m1"}`)
	if code != http.StatusBadRequest || !strings.Contains(raw, `"conflicting_endpoint_and_base_url"`) {
		t.Fatalf("POST endpoint_id+base_url = %d %s, want 400 conflicting_endpoint_and_base_url", code, raw)
	}
	code, raw = launcherCall(t, s, http.MethodPut, "/api/v1/launchers/codex-gw",
		`{"endpoint_id":"ep_shared_gw","base_url":"https://evil.example.com/v1","harness":"codex","model":"example-m1"}`)
	if code != http.StatusBadRequest || !strings.Contains(raw, `"conflicting_endpoint_and_base_url"`) {
		t.Fatalf("PUT endpoint_id+base_url = %d %s, want 400 conflicting_endpoint_and_base_url", code, raw)
	}

	// 8. P0-4: PUT /api/v1/launchers/{name} succeeds for agy (legacy api:"messages" & switching openai_chat <-> google_genai)
	// and for direct_api using canonical protocol:"openai_chat".
	code, raw = launcherCall(t, s, http.MethodPut, "/api/v1/launchers/agy-gw",
		`{"kind":"launcher","agent":"agy","api":"messages","base_url":"https://gw.example.com/v1","model":"example-m1"}`)
	if code != http.StatusOK {
		t.Fatalf("PUT agy legacy api:messages = %d %s, want 200", code, raw)
	}
	code, raw = launcherCall(t, s, http.MethodPut, "/api/v1/launchers/agy-gw",
		`{"harness":"agy","protocol":"google_genai","base_url":"https://gw.example.com","model":"example-m1"}`)
	if code != http.StatusOK {
		t.Fatalf("PUT agy switch to google_genai = %d %s, want 200", code, raw)
	}
	code, raw = launcherCall(t, s, http.MethodPost, "/api/v1/launchers",
		`{"name":"direct-chat","harness":"direct_api","protocol":"openai_chat","base_url":"https://gw.example.com/v1","api_key":"sk-chat","model":"example-m1"}`)
	if code != http.StatusOK {
		t.Fatalf("POST direct_api openai_chat = %d %s", code, raw)
	}
	code, raw = launcherCall(t, s, http.MethodPut, "/api/v1/launchers/direct-chat",
		`{"harness":"direct_api","protocol":"openai_chat","base_url":"https://gw.example.com/v1","model":"example-m1"}`)
	if code != http.StatusOK {
		t.Fatalf("PUT direct_api canonical openai_chat = %d %s, want 200", code, raw)
	}

	// 9. P1-7: PUT /api/v1/provider-endpoints/{id} clears protocol_routes with {}, re-normalizes base_url on protocol
	// change, and resets AI gates & launcher failures for bound launchers.
	s.recordStartFailure(ctx, "m1", "codex-gw", errors.New("401 unauthorized"))
	if _, bad := s.launcherHealth(ctx, "m1", "codex-gw"); !bad {
		t.Fatal("expected recorded failure for codex-gw before endpoint update")
	}
	code, raw = launcherCall(t, s, http.MethodPut, "/api/v1/provider-endpoints/ep_shared_gw", `{
		"protocol": "anthropic_messages",
		"protocol_routes": {}
	}`)
	if code != http.StatusOK {
		t.Fatalf("PUT /api/v1/provider-endpoints/ep_shared_gw = %d %s", code, raw)
	}
	if _, bad := s.launcherHealth(ctx, "m1", "codex-gw"); bad {
		t.Fatal("PUT /api/v1/provider-endpoints/{id} did not forget launcher failures for bound launcher codex-gw")
	}
	var updatedEP struct {
		Endpoint proto.EndpointSpec `json:"endpoint"`
	}
	if err := json.Unmarshal([]byte(raw), &updatedEP); err != nil {
		t.Fatalf("decode updated endpoint: %v", err)
	}
	if len(updatedEP.Endpoint.ProtocolRoutes) != 0 {
		t.Fatalf("protocol_routes not cleared by {}: %+v", updatedEP.Endpoint.ProtocolRoutes)
	}
	if updatedEP.Endpoint.BaseURL != "https://gw.example.com" {
		t.Fatalf("base_url not re-normalized for anthropic_messages: %q", updatedEP.Endpoint.BaseURL)
	}

	// 10. P0-3: Deleting all bindings on standalone ep_shared_gw preserves ep_shared_gw,
	// whereas deleting the single binding on an inline 1-shot CLI launcher prunes its auto-created endpoint.
	code, raw = launcherCall(t, s, http.MethodPost, "/api/v1/launchers",
		`{"name":"codex-inline","harness":"codex","base_url":"https://gw2.example.com/v1","api_key":"sk-inline","model":"example-m1"}`)
	if code != http.StatusOK {
		t.Fatalf("POST codex-inline = %d %s", code, raw)
	}
	for _, name := range []string{"codex-gw", "agy-gw", "codex-inline"} {
		code, raw = launcherCall(t, s, http.MethodDelete, "/api/v1/launchers/"+name, "")
		if code != http.StatusOK {
			t.Fatalf("DELETE /api/v1/launchers/%s = %d %s", name, code, raw)
		}
	}
	code, _ = launcherCall(t, s, http.MethodGet, "/api/v1/provider-endpoints/ep_shared_gw", "")
	if code != http.StatusOK {
		t.Fatalf("standalone endpoint ep_shared_gw was deleted when its last binding was removed: %d", code)
	}
	code, _ = launcherCall(t, s, http.MethodGet, "/api/v1/provider-endpoints/ep_codex-inline", "")
	if code != http.StatusNotFound {
		t.Fatalf("inline endpoint ep_codex-inline was not pruned after deleting codex-inline: %d", code)
	}
}

func TestProviderEndpointValidationAndReadErrorDoesNotWipeNodes(t *testing.T) {
	ctx := t.Context()
	sqlStore, err := managerstore.Open(ctx, dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sqlStore.Close)

	f := newFakeHub().withMachine()
	f.ownModels = true
	s := newServiceOn(t, f, sqlStore)

	// P0-2 & P1-7 strict validation checks in saveEndpoint.
	cases := []struct {
		name     string
		body     string
		wantCode string
	}{
		{"bare ep_ id", `{"id":"ep_","base_url":"https://gw.example.com"}`, "invalid_id"},
		{"proxy with credentials", `{"id":"ep_p1","base_url":"https://gw.example.com","proxy":"http://user:pass@127.0.0.1:8080"}`, "proxy_credentials_forbidden"},
		{"invalid proxy scheme", `{"id":"ep_p2","base_url":"https://gw.example.com","proxy":"ftp://127.0.0.1:8080"}`, "invalid_proxy"},
		{"negative timeout", `{"id":"ep_t1","base_url":"https://gw.example.com","timeout_ms":-1}`, "out_of_range"},
		{"control char display_name", `{"id":"ep_d1","base_url":"https://gw.example.com","display_name":"bad\nname"}`, "invalid_display_name"},
		{"duplicate models", `{"id":"ep_m1","base_url":"https://gw.example.com","models":[{"id":"m1"},{"id":"m1"}]}`, "duplicate_model"},
		{"unknown via_machine", `{"id":"ep_v1","base_url":"https://gw.example.com","via_machine":"no-such-box"}`, "unknown_machine"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, raw := launcherCall(t, s, http.MethodPost, "/api/v1/provider-endpoints", tc.body)
			if code != http.StatusBadRequest || !strings.Contains(raw, tc.wantCode) {
				t.Fatalf("POST %s = %d %s, want 400 with %q", tc.name, code, raw, tc.wantCode)
			}
		})
	}

	// P0-2: A storage read error during saveEndpoint MUST NOT push nil/empty launchers to wipe nodes.
	wrapped := &failingReadEndpointStore{Store: sqlStore, failListBindings: false}
	s2 := newServiceOn(t, f, wrapped)
	code, raw := launcherCall(t, s2, http.MethodPost, "/api/v1/provider-endpoints", `{"id":"ep_ok","base_url":"https://gw.example.com"}`)
	if code != http.StatusOK {
		t.Fatalf("seed ep_ok: %d %s", code, raw)
	}
	f.mu.Lock()
	pushesBefore := len(f.calls)
	f.mu.Unlock()
	wrapped.failListBindings = true
	code, raw = launcherCall(t, s2, http.MethodPut, "/api/v1/provider-endpoints/ep_ok", `{"display_name":"Updated"}`)
	if code != http.StatusOK {
		t.Fatalf("PUT ep_ok with read failure: %d %s", code, raw)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls[pushesBefore:] {
		if c.Method == "launchers.catalog" || c.Method == "launchers.managed" {
			t.Fatalf("saveEndpoint pushed node launchers despite read error: %+v", c)
		}
	}
}

type failingReadEndpointStore struct {
	*managerstore.Store
	failListBindings bool
}

func (f *failingReadEndpointStore) ListHarnessBindings(ctx context.Context) ([]managerstore.HarnessBindingRow, error) {
	if f.failListBindings {
		return nil, errors.New("injected sqlite read error")
	}
	return f.Store.ListHarnessBindings(ctx)
}

func TestPutLauncherRebindAdoptsTargetEndpointCredentials(t *testing.T) {
	ctx := t.Context()
	sqlStore, err := managerstore.Open(ctx, dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sqlStore.Close)

	f := newFakeHub().withMachine()
	f.ownModels = true
	s := newServiceOn(t, f, sqlStore)

	// Seed two standalone endpoints with distinct hosts, credentials, and headers.
	for _, body := range []string{
		`{"id":"ep_one","display_name":"GW One","base_url":"https://one.example.com/v1","protocol":"openai_responses","api_key":"sk-endpoint-one","headers":"X-Env: one","models":[{"id":"m1"}]}`,
		`{"id":"ep_two","display_name":"GW Two","base_url":"https://two.example.com/v1","protocol":"openai_responses","api_key":"sk-endpoint-two","headers":"X-Env: two","models":[{"id":"m2"}]}`,
	} {
		code, raw := launcherCall(t, s, http.MethodPost, "/api/v1/provider-endpoints", body)
		if code != http.StatusOK {
			t.Fatalf("POST endpoint %s: %d %s", body, code, raw)
		}
	}
	code, raw := launcherCall(t, s, http.MethodPost, "/api/v1/launchers",
		`{"name":"codex-rebind","endpoint_id":"ep_one","harness":"codex","protocol":"openai_responses","model":"m1"}`)
	if code != http.StatusOK {
		t.Fatalf("POST codex-rebind: %d %s", code, raw)
	}

	// Rebind codex-rebind from ep_one -> ep_two (omitting base_url): MUST adopt ep_two's key/headers/URL
	// and NEVER overwrite ep_two with ep_one's sealed credentials.
	code, raw = launcherCall(t, s, http.MethodPut, "/api/v1/launchers/codex-rebind",
		`{"endpoint_id":"ep_two","harness":"codex","protocol":"openai_responses","model":"m2"}`)
	if code != http.StatusOK {
		t.Fatalf("PUT rebind codex-rebind -> ep_two: %d %s", code, raw)
	}

	list, err := s.readStoredLaunchers(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("readStoredLaunchers = (%+v, %v)", list, err)
	}
	gotKey, err := s.openKey(list[0].KeySealed)
	if err != nil || gotKey != "sk-endpoint-two" {
		t.Fatalf("rebound launcher key = (%q, %v), want sk-endpoint-two", gotKey, err)
	}
	gotHdr, err := s.openKey(list[0].HeadersSealed)
	if err != nil || gotHdr != "X-Env: two" {
		t.Fatalf("rebound launcher headers = (%q, %v), want X-Env: two", gotHdr, err)
	}
	if list[0].BaseURL != "https://two.example.com/v1" || list[0].EndpointID != "ep_two" {
		t.Fatalf("rebound launcher base/endpoint = (%q, %q)", list[0].BaseURL, list[0].EndpointID)
	}
	ep2, err := s.catalog.ReadEndpoint(ctx, "ep_two")
	if err != nil || ep2 == nil {
		t.Fatalf("ReadEndpoint(ep_two): (%+v, %v)", ep2, err)
	}
	ep2Key, _ := s.openKey(ep2.KeySealed)
	if ep2Key != "sk-endpoint-two" {
		t.Fatalf("ep_two key clobbered by rebind: got %q, want sk-endpoint-two", ep2Key)
	}
}
