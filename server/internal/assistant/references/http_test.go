package references_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/references"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

func TestHTTPRoleIsolationAndValidation(t *testing.T) {
	t.Parallel()
	store := &fakeStore{
		todos: []managerstore.TodoRow{{ID: "todo_1312a951a1ad634d", Title: "Allowed todo"}},
	}
	dom := references.New(references.Dependencies{Store: func() references.Store { return store }})
	mux := http.NewServeMux()
	var registered []string
	dom.RegisterRoutes(func(pattern string, fn http.HandlerFunc) {
		registered = append(registered, pattern)
		mux.HandleFunc(pattern, fn)
	})
	if !slices.Equal(registered, []string{assistantwire.ReferencesResolveRoute}) || !slices.Contains(assistantwire.Routes, assistantwire.ReferencesResolveRoute) {
		t.Fatalf("registered routes = %v, wire route missing?", registered)
	}

	doReq := func(role, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/assistant/references/resolve", strings.NewReader(body))
		if role != "" {
			req.Header.Set(assistantwire.RoleHeader, role)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// Non-full roles must be rejected with 403 references_forbidden.
	for _, role := range []string{"extension", "scoped", "readonly", "link"} {
		rec := doReq(role, `{"items":[{"kind":"todo","raw":"todo_1312a951"}]}`)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("role %q: got %d, want 403 (%s)", role, rec.Code, rec.Body.String())
		}
		var errBody map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &errBody)
		if errBody["code"] != references.CodeForbidden {
			t.Fatalf("role %q: got code %v, want %s", role, errBody["code"], references.CodeForbidden)
		}
	}

	// Full role succeeds.
	rec := doReq("full", `{"items":[{"kind":"todo","raw":"todo_1312a951"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("full role: got %d (%s)", rec.Code, rec.Body.String())
	}
	var out assistantwire.ReferencesResolveResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(out.Results) != 1 || out.Results[0].Status != assistantwire.ReferenceStatusUnique || out.Results[0].Match == nil || out.Results[0].Match.ID != "todo_1312a951a1ad634d" {
		t.Fatalf("unexpected response: %+v", out)
	}

	// Unknown JSON field -> 400.
	if rec := doReq("full", `{"items":[],"extra":true}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown field: got %d, want 400", rec.Code)
	}
	// Trailing JSON object -> 400.
	if rec := doReq("full", `{"items":[]}{"items":[]}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("trailing json: got %d, want 400", rec.Code)
	}
	// Unsupported kind -> 400.
	if rec := doReq("full", `{"items":[{"kind":"commit","raw":"deadbeef"}]}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("unsupported kind: got %d, want 400", rec.Code)
	}
	// Empty raw -> 400.
	if rec := doReq("full", `{"items":[{"kind":"todo","raw":"   "}]}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty raw: got %d, want 400", rec.Code)
	}
	// Batch > 50 items -> 400.
	items := make([]assistantwire.ReferenceQuery, references.MaxBatchItems+1)
	for i := range items {
		items[i] = assistantwire.ReferenceQuery{Kind: assistantwire.ReferenceKindTodo, Raw: "todo_1312a951"}
	}
	tooMany, _ := json.Marshal(assistantwire.ReferencesResolveRequest{Items: items})
	if rec := doReq("full", string(tooMany)); rec.Code != http.StatusBadRequest {
		t.Fatalf("batch limit: got %d, want 400", rec.Code)
	}
	// Body > 64 KiB -> 413.
	big := bytes.Repeat([]byte("a"), 70<<10)
	if rec := doReq("full", `{"items":[{"kind":"agent","raw":"`+string(big)+`"}]}`); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body: got %d, want 413", rec.Code)
	}
}
