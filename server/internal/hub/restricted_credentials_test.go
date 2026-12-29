package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/hubstore"
	"github.com/shannon0321/jarvis/server/internal/extwire"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

var patternWildcard = lazyre.New(`\{[^}]*\}`)

// The hub's own table decides which routes a restricted credential may open, on every route it registers. A manager says
// whose an extension's token is, but one that vouches for a token on every route opens none that is for full
// credentials only; a scoped device and the credentials of a computer's link open none of them either. So no handler
// of such a route checks the caller again.
func TestRoutesWithoutAScopeRefuseEveryRestrictedCredential(t *testing.T) {
	h, srv, _ := newBusHub(t)
	ctx := context.Background()
	ext := extTokenPrefix + "vouched-for-everywhere"
	connectGuardManager(t, h, srv.URL, assistantwire.AssistantID, func(method string, _ json.RawMessage) (any, error) {
		if method == extwire.MethodAuthorize {
			return extwire.Authorized{OK: true, Extension: "bx", Name: "BX", Scopes: []string{extwire.ScopeAgentsRead}}, nil
		}
		return map[string]any{}, nil
	})
	tokens := map[string]string{"an extension its manager vouches for": ext}
	for _, dt := range []hubstore.DeviceToken{
		{ID: "dev_scoped", Name: "Scoped", Kind: "other", Role: roleScoped, Scopes: []string{extwire.ScopeAgentsRead}},
		{ID: "dev_link", Name: "Link", Kind: "link", Role: roleLink, MachineID: "m1"},
	} {
		tok := "jd_" + dt.ID
		if err := h.store.CreateDeviceToken(ctx, dt, hashToken(tok)); err != nil {
			t.Fatal(err)
		}
		tokens[dt.ID] = tok
	}
	h.routes() // registers them on h.apiMux
	served := ""
	guarded := h.auth(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { served = r.Method + " " + r.URL.Path }))
	open := func(token, method, path string) (int, bool) {
		served = ""
		r := httptest.NewRequest(method, path, strings.NewReader("{}"))
		r.RemoteAddr = "127.0.0.1:1"
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		guarded.ServeHTTP(w, r)
		return w.Code, served != ""
	}
	checked := 0
	for _, pattern := range routePatterns(t) {
		method, path, ok := strings.Cut(pattern, " ")
		if !ok || !strings.HasPrefix(path, "/api/v1/") || strings.HasSuffix(path, "/") {
			continue
		}
		path = patternWildcard.ReplaceAllString(path, "x1")
		if _, registered := h.apiMux.Handler(httptest.NewRequest(method, path, nil)); registered != pattern ||
			extwire.RouteScopes[pattern] != "" || opensToExtensions(pattern) || path == assistantwire.ConditionCallback {
			continue // the callback takes a credential of its own (auth)
		}
		checked++
		for who, token := range tokens {
			if pattern == "GET /api/v1/ws" && who == "dev_scoped" || strings.HasPrefix(path, "/api/v1/link") && who == "dev_link" {
				continue // the scoped chat socket and the link itself
			}
			if code, through := open(token, method, path); through && !scopedDeviceReads(pattern, who) || !through && code != http.StatusForbidden {
				t.Errorf("%s: %s got %d, served %v", pattern, who, code, through)
			}
		}
		if _, through := open(h.cfg.Token, method, path); !through {
			t.Errorf("%s: the full credential is refused", pattern)
		}
	}
	if checked < 100 {
		t.Fatalf("only %d routes checked", checked)
	}
}

// scopedDeviceReads: the two launcher reads a device with agents.read may open and an extension may not
// (scopedDeviceRoute).
func scopedDeviceReads(pattern, who string) bool {
	return who == "dev_scoped" && strings.HasPrefix(pattern, "GET /api/v1/machines/{mid}/launchers")
}
