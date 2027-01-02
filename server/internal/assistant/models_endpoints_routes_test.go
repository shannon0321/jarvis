package assistant

import (
	"encoding/json"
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
}
