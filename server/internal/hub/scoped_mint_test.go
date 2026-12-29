package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/hubstore"
	"github.com/shannon0321/jarvis/server/internal/extwire"
)

func TestPasswordSignedInBrowserMintsAndRevokesScopedDevice(t *testing.T) {
	h, _, admin, client := passwordTestHub(t)
	store := testDB(t)
	h.store = store
	if _, err := store.SetAdminPassword(t.Context(), "configured-test-password", false); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateAdminSession(t.Context(), hubstore.AdminSession{
		IDHash: sha256Hex(admin.cookie.Value), CSRF: admin.csrf, ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	registerClientPassword(t, admin, "test password", "", false)
	session, proof, err := passwordProof(t, client, "test password")
	if err != nil {
		t.Fatal(err)
	}
	owner := passwordCall(t, client, "POST", "/api/v1/auth/password/finish", map[string]any{"session": session, "message": proof}, 200)
	bearer := owner["token"].(string)

	const path = "/api/v1/auth/tokens"
	request := httptest.NewRequest("POST", "https://hub.example.com"+path,
		strings.NewReader(`{"name":"Ticket radar","kind":"other","scopes":["decisions.write","inbox.ingest"]}`))
	request.RemoteAddr = "192.0.2.9:1234"
	request.Header.Set("Authorization", "Bearer "+bearer)
	rec := httptest.NewRecorder()
	client.h.ServeHTTP(rec, request)
	var issued struct {
		ID, Token, Role string
		Scopes          []string
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &issued); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" || issued.Role != roleScoped ||
		!reflect.DeepEqual(issued.Scopes, []string{extwire.ScopeDecisionsWrite, extwire.ScopeInboxIngest}) {
		t.Fatalf("issued response has wrong status, role, scopes, or cache control: %d %s %v", rec.Code, issued.Role, issued.Scopes)
	}
	if p, ok := h.authenticate(t.Context(), issued.Token); !ok || p.Role != roleScoped || p.ID != issued.ID {
		t.Fatal("issued token does not authenticate with its scoped identity")
	}
	if code, _ := call(t, client.h, "GET", path, issued.Token, ""); code != http.StatusForbidden {
		t.Fatalf("scoped credential read the device list: %d", code)
	}
	if code, _ := call(t, client.h, "DELETE", path+"/"+issued.ID, bearer, ""); code != http.StatusOK {
		t.Fatalf("owner could not revoke issued credential: %d", code)
	}
	if _, ok := h.authenticate(t.Context(), issued.Token); ok {
		t.Fatal("revoked credential still authenticates")
	}
}

func TestScopedDecisionGrantsReachOnlySelectedRoutes(t *testing.T) {
	h := newTestHub(t)
	h.store = testDB(t)
	manager, _ := connectInboxManager(t, h)
	manager.mu.Lock()
	manager.http = func(_ context.Context, r assistantwire.HTTPRequest) (any, error) {
		if http.Header(r.Header).Get(assistantwire.RoleHeader) != roleScoped {
			t.Error("manager did not receive the scoped role")
		}
		return assistantwire.HTTPResponse{Status: http.StatusOK, Body: json.RawMessage(`{}`)}, nil
	}
	manager.mu.Unlock()
	mux := h.routes()
	for _, tc := range []struct {
		scopes, method, path string
		status               int
	}{
		{`"decisions.write"`, "PUT", "/api/v1/decisions/tickets/42", 200},
		{`"decisions.write"`, "GET", "/api/v1/decisions", 403},
		{`"inbox.ingest"`, "PUT", "/api/v1/decisions/tickets/42", 403},
	} {
		code, out := call(t, mux, "POST", "/api/v1/auth/tokens", h.cfg.Token, `{"scopes":[`+tc.scopes+`]}`)
		if code != http.StatusOK {
			t.Fatalf("mint %s: %d", tc.scopes, code)
		}
		if code, _ := call(t, mux, tc.method, tc.path, out["token"].(string), `{}`); code != tc.status {
			t.Errorf("%s did %s %s: %d, want %d", tc.scopes, tc.method, tc.path, code, tc.status)
		}
	}
}

func TestOnlyMasterOrFullWebDeviceMintsDecisionScope(t *testing.T) {
	h := newTestHub(t)
	h.store = testDB(t)
	mux := h.routes()
	const path = "/api/v1/auth/tokens"
	const body = `{"scopes":["decisions.write","inbox.ingest","outbox.dispatch:ticket-radar"]}`
	issue := func(bearer, payload, role string) string {
		t.Helper()
		code, out := call(t, mux, "POST", path, bearer, payload)
		if code != http.StatusOK || out["role"] != role {
			t.Fatalf("issue %s: got %d", role, code)
		}
		return out["token"].(string)
	}
	master := h.cfg.Token
	issue(master, body, roleScoped)
	web := issue(master, `{"kind":"web"}`, roleFull)
	scoped := issue(web, body, roleScoped)
	full := issue(master, `{"kind":"other"}`, roleFull)
	extension := extTokensOf(t, h).issue("ticket-radar", "Ticket radar", []string{extwire.ScopeAgentsControl})
	pair := newPairCode(t, h).Token
	for name, token := range map[string]string{"scoped": scoped, "extension": extension, "full other": full, "pair": pair} {
		t.Run(name, func(t *testing.T) {
			code, out := call(t, mux, "POST", path, token, body)
			if code != http.StatusForbidden || out["code"] != "permission_denied" {
				t.Fatalf("unauthorized mint returned %d (%v)", code, out["code"])
			}
		})
	}
}
