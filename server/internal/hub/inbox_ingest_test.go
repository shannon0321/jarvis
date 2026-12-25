package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/extwire"
)

func TestInboxIngestScopedTokenAuthAndRelay(t *testing.T) {
	h := newTestHub(t)
	h.store = testDB(t)
	mgr, _ := connectInboxManager(t, h)
	var gotRole string
	var gotPath string
	mgr.mu.Lock()
	mgr.http = func(_ context.Context, r assistantwire.HTTPRequest) (any, error) {
		gotPath = r.Method + " " + r.Path
		gotRole = http.Header(r.Header).Get("X-Persona-Role")
		return assistantwire.HTTPResponse{
			Status: http.StatusCreated,
			Header: http.Header{"Content-Type": {"application/json; charset=utf-8"}},
			Body:   json.RawMessage(`{"item_id":"http:test","category":"inbox","duplicate":false}`),
		}, nil
	}
	mgr.mu.Unlock()

	mux := h.routes()
	master := h.cfg.Token

	// Paired full device (e.g. Web browser) may mint an inbox.ingest-only token,
	// while still being denied agents.* or mixed scopes.
	code, webCred := call(t, mux, "POST", "/api/v1/auth/tokens", master, `{"name":"Web Browser","kind":"web"}`)
	if code != http.StatusOK {
		t.Fatalf("mint web device: %d %v", code, webCred)
	}
	webToken := webCred["token"].(string)

	if code, out := call(t, mux, "POST", "/api/v1/auth/tokens", webToken, `{"name":"Bad","kind":"other","scopes":["agents.read"]}`); code != http.StatusForbidden || out["code"] != "permission_denied" {
		t.Fatalf("paired device must not mint agents.read: %d %v", code, out)
	}
	if code, out := call(t, mux, "POST", "/api/v1/auth/tokens", webToken, `{"name":"Mixed","kind":"other","scopes":["inbox.ingest","agents.read"]}`); code != http.StatusForbidden || out["code"] != "permission_denied" {
		t.Fatalf("paired device must not mint mixed scopes: %d %v", code, out)
	}

	code, ingestCred := call(t, mux, "POST", "/api/v1/auth/tokens", webToken, `{"name":"Alert Script","kind":"other","scopes":["inbox.ingest"]}`)
	if code != http.StatusOK || ingestCred["role"] != roleScoped || !reflect.DeepEqual(ingestCred["scopes"], []any{extwire.ScopeInboxIngest}) {
		t.Fatalf("paired device mint inbox.ingest: %d %v", code, ingestCred)
	}
	ingestID := ingestCred["id"].(string)
	ingestToken := ingestCred["token"].(string)

	// Master token can also mint inbox.ingest.
	code, masterIngest := call(t, mux, "POST", "/api/v1/auth/tokens", master, `{"name":"Master Script","kind":"other","scopes":["inbox.ingest"]}`)
	if code != http.StatusOK || masterIngest["role"] != roleScoped {
		t.Fatalf("master mint inbox.ingest: %d %v", code, masterIngest)
	}

	// Allowed: POST /api/v1/inbox/messages relays to manager with X-Persona-Role: scoped.
	body := `{"source":"ci","external_id":"1","sender":"Bot","content":"Build ok"}`
	code, out := call(t, mux, "POST", assistantwire.InboxMessagesPath, ingestToken, body)
	if code != http.StatusCreated || out["item_id"] != "http:test" {
		t.Fatalf("ingest with inbox.ingest token: %d %v", code, out)
	}
	if gotPath != assistantwire.InboxMessagesRoute || gotRole != roleScoped {
		t.Fatalf("unexpected relayed request: path=%q role=%q", gotPath, gotRole)
	}

	// Least privilege: inbox.ingest token is denied all read/write/admin/session/ws routes.
	for _, denied := range []struct{ method, path, body string }{
		{"GET", "/api/v1/sessions", ""},
		{"POST", "/api/v1/sessions", `{"machine_id":"m1"}`},
		{"GET", "/api/v1/auth/tokens", ""},
		{"POST", "/api/v1/auth/tokens", `{"name":"Escalate","kind":"other","scopes":["inbox.ingest"]}`},
		{"GET", "/api/v1/settings", ""},
		{"GET", "/api/v1/ws", ""},
	} {
		req := httptest.NewRequest(denied.method, denied.path, strings.NewReader(denied.body))
		req.Header.Set("Authorization", "Bearer "+ingestToken)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("inbox.ingest token must be denied %s %s: got %d %s", denied.method, denied.path, rec.Code, rec.Body.String())
		}
	}

	// An agents.read scoped token cannot call POST /api/v1/inbox/messages.
	code, readCred := call(t, mux, "POST", "/api/v1/auth/tokens", master, `{"name":"Reader","kind":"other","scopes":["agents.read"]}`)
	if code != http.StatusOK {
		t.Fatalf("mint agents.read: %d %v", code, readCred)
	}
	code, deniedOut := call(t, mux, "POST", assistantwire.InboxMessagesPath, readCred["token"].(string), body)
	if code != http.StatusForbidden || deniedOut["scope"] != extwire.ScopeInboxIngest {
		t.Fatalf("agents.read token must be denied inbox ingest: %d %v", code, deniedOut)
	}

	// Revoking the inbox.ingest token immediately rejects subsequent pushes with 401.
	code, _ = call(t, mux, "DELETE", "/api/v1/auth/tokens/"+ingestID, webToken, "")
	if code != http.StatusOK {
		t.Fatalf("revoke inbox.ingest token: %d", code)
	}
	code, _ = call(t, mux, "POST", assistantwire.InboxMessagesPath, ingestToken, body)
	if code != http.StatusUnauthorized {
		t.Fatalf("revoked inbox.ingest token must return 401, got %d", code)
	}
}
