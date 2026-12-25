package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/extwire"
)

func TestAChannelAdapterCredentialReachesOnlyTheIngestAndCarriesItsScopes(t *testing.T) {
	h := newTestHub(t)
	h.store = testDB(t)
	mgr, _ := connectInboxManager(t, h)
	var got []assistantwire.HTTPRequest
	mgr.mu.Lock()
	mgr.http = func(_ context.Context, r assistantwire.HTTPRequest) (any, error) {
		got = append(got, r)
		return assistantwire.HTTPResponse{Status: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
			Body: json.RawMessage(`{"items":[]}`)}, nil
	}
	mgr.mu.Unlock()
	mux := h.routes()
	master := h.cfg.Token

	code, web := call(t, mux, "POST", "/api/v1/auth/tokens", master, `{"name":"Web Browser","kind":"web"}`)
	if code != http.StatusOK {
		t.Fatalf("web device: %d %v", code, web)
	}
	for _, bad := range []string{`["outbox.dispatch"]`, `["outbox.dispatch:Team Bot"]`, `["outbox.dispatch:team-bot","outbox.dispatch:team-bot"]`} {
		if code, out := call(t, mux, "POST", "/api/v1/auth/tokens", master, `{"name":"Bad","kind":"other","scopes":`+bad+`}`); code != http.StatusBadRequest {
			t.Fatalf("%s: %d %v", bad, code, out)
		}
	}
	if code, out := call(t, mux, "POST", "/api/v1/auth/tokens", web["token"].(string), `{"name":"Mixed","kind":"other","scopes":["outbox.dispatch:team-bot","agents.read"]}`); code != http.StatusForbidden {
		t.Fatalf("a paired device minted agents.read beside an adapter scope: %d %v", code, out)
	}
	scopes := []any{extwire.ScopeInboxIngest, "outbox.dispatch:team-bot"}
	code, cred := call(t, mux, "POST", "/api/v1/auth/tokens", web["token"].(string), `{"name":"Team bot","kind":"other","scopes":["inbox.ingest","outbox.dispatch:team-bot"]}`)
	if code != http.StatusOK || cred["role"] != roleScoped || !reflect.DeepEqual(cred["scopes"], scopes) {
		t.Fatalf("adapter credential: %d %v", code, cred)
	}
	token := cred["token"].(string)

	if code, out := call(t, mux, "POST", assistantwire.InboxMessagesPath, token, `{}`); code != http.StatusOK {
		t.Fatalf("ingest: %d %v", code, out)
	}
	if len(got) != 1 {
		t.Fatalf("relayed %d requests", len(got))
	}
	if h := http.Header(got[0].Header); h.Get(assistantwire.RoleHeader) != roleScoped ||
		!reflect.DeepEqual(h.Values(assistantwire.ScopesHeader), []string{"inbox.ingest", "outbox.dispatch:team-bot"}) {
		t.Fatalf("relayed headers: %v", got[0].Header)
	}
	for _, denied := range []struct{ method, path string }{
		{"GET", "/api/v1/inbox/items"}, {"POST", "/api/v1/inbox/items/http:1/mark"}, {"GET", "/api/v1/inbox"},
	} {
		code, out := call(t, mux, denied.method, denied.path, token, `{}`)
		if code != http.StatusForbidden || out["code"] != "permission_denied" {
			t.Fatalf("adapter credential reached %s %s: %d %v", denied.method, denied.path, code, out)
		}
	}

	got = nil
	req := httptest.NewRequest("GET", "/api/v1/inbox/items", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set("Authorization", "Bearer "+master)
	req.Header.Set(assistantwire.ScopesHeader, "outbox.dispatch:forged")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if len(got) != 1 || len(http.Header(got[0].Header).Values(assistantwire.ScopesHeader)) != 0 {
		t.Fatalf("a client's scopes header reached the manager: %d %s %+v", rec.Code, rec.Body, got)
	}
}
