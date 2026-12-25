package knowledge

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

func TestKnowledgeHTTPExposureAndCatalog(t *testing.T) {
	t.Parallel()
	request := func(enable, authorized bool, method, origin, version, body string) *httptest.ResponseRecorder {
		mux := http.NewServeMux()
		New(Dependencies{HTTP: enable}).Register(func(pattern string, h http.HandlerFunc) { mux.HandleFunc(pattern, h) }, func(w http.ResponseWriter, _ *http.Request) bool {
			if !authorized {
				w.WriteHeader(http.StatusForbidden)
			}
			return authorized
		})
		r := httptest.NewRequest(method, assistantwire.KnowledgeMCPPath, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if version != "" {
			r.Header.Set("MCP-Protocol-Version", version)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	const list = `{"jsonrpc":"2.0","method":"tools/list","id":1}`
	for _, tc := range []struct {
		on, authorized                bool
		method, origin, version, body string
		status                        int
	}{
		{false, true, "POST", "", "", list, 404},
		{true, false, "POST", "", "", list, 403},
		{true, true, "GET", "", "", "", 405},
		{true, true, "POST", "https://untrusted.example", "", "", 403},
		{true, true, "POST", "", "unsupported", list, 400},
		{true, true, "POST", "", "", "{", 400},
		{true, true, "POST", "", "", strings.Repeat("x", 1<<20+1), 413},
		{true, true, "POST", "", "", `{"jsonrpc":"2.0","method":"notifications/initialized"}`, 202},
		{true, true, "POST", "", "", `{"jsonrpc":"2.0","method":"initialize","params":{"protocolVersion":"2025-11-25"},"id":1}`, 200},
	} {
		w := request(tc.on, tc.authorized, tc.method, tc.origin, tc.version, tc.body)
		if w.Code != tc.status {
			t.Errorf("status %d, want %d", w.Code, tc.status)
		}
	}
	w := request(true, true, "POST", "", "2025-06-18", list)
	var got struct {
		Result struct {
			Tools []struct {
				Name        string
				InputSchema struct {
					Properties map[string]any
					Required   []string
				}
			}
		}
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got.Result.Tools) != 5 {
		t.Fatal("incomplete catalog")
	}
	for i, tool := range got.Result.Tools {
		if tool.Name != prompts.KnowledgeTools[i] || len(tool.InputSchema.Properties) > 5 || len(tool.InputSchema.Required) < 1 || len(tool.InputSchema.Required) > 2 {
			t.Fatalf("invalid schema for %s", tool.Name)
		}
	}
}

func TestKnowledgePageEndpointGuards(t *testing.T) {
	t.Parallel()
	call := func(authorized bool, ref string) *httptest.ResponseRecorder {
		mux := http.NewServeMux()
		New(Dependencies{}).Register(func(pattern string, h http.HandlerFunc) { mux.HandleFunc(pattern, h) }, func(w http.ResponseWriter, _ *http.Request) bool {
			if !authorized {
				w.WriteHeader(http.StatusForbidden)
			}
			return authorized
		})
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/assistant/knowledge/page?ref="+ref, nil))
		return w
	}
	if w := call(false, "qa:example"); w.Code != http.StatusForbidden {
		t.Fatalf("unauthorized status = %d, want 403", w.Code)
	}
	if w := call(true, "knowledge/entities/qa/example.md"); w.Code != http.StatusBadRequest {
		t.Fatalf("path ref status = %d, want 400", w.Code)
	}
	if w := call(true, "qa:example"); w.Code != http.StatusNotFound {
		t.Fatalf("unmounted store status = %d, want 404", w.Code)
	}
}
