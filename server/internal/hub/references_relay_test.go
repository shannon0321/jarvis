package hub

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/hubstore"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestBusRelaysReferencesResolveByManagerAndBlocksExtensionTokens(t *testing.T) {
	h := newTestHub(t)
	const fullToken = "test-full-device-token"
	const extToken = "test-extension-token"
	h.store = &tokenStore{
		memStore: *newMemStore(),
		rows: map[string]hubstore.DeviceToken{
			hashToken(fullToken): {ID: "device-1", Name: "Owner device", Role: roleFull},
			hashToken(extToken):  {ID: "ext-1", Name: "Extension", Role: roleExtension, Scopes: []string{"todos.read", "assistant.ask"}},
		},
		rev: map[string]bool{},
	}

	attachManager := func(name string) chan assistantwire.HTTPRequest {
		hubIn, mgrOut := io.Pipe()
		mgrIn, hubOut := io.Pipe()
		hp, mp := rpc.New("h-"+name, hubOut), rpc.New("m-"+name, mgrOut)
		got := make(chan assistantwire.HTTPRequest, 1)
		mp.OnRequest = func(_ context.Context, method string, params json.RawMessage) (any, error) {
			if method != assistantwire.MethodHTTP {
				return nil, errors.New("unexpected " + method)
			}
			var req assistantwire.HTTPRequest
			if err := json.Unmarshal(params, &req); err != nil {
				return nil, err
			}
			got <- req
			return assistantwire.HTTPResponse{
				Status: http.StatusOK,
				Header: map[string][]string{"Content-Type": {"application/json"}},
				Body:   []byte(`{"results":[{"kind":"todo","raw":"todo_1312a951","status":"unique","complete":true,"match":{"kind":"todo","id":"todo_1312a951a1ad634d","title":"From ` + name + `"}}]}`),
			}, nil
		}
		ctx, cancel := context.WithCancel(context.Background())
		go hp.Serve(ctx, hubIn)
		go mp.Serve(ctx, mgrIn)
		t.Cleanup(func() {
			cancel()
			hp.Close(io.EOF)
			mp.Close(io.EOF)
			_ = hubIn.Close()
			_ = mgrIn.Close()
			_ = hubOut.Close()
			_ = mgrOut.Close()
		})
		if h.bus.current == nil {
			h.bus.current = map[string]*busConn{}
		}
		h.bus.current[name] = &busConn{peer: hp}
		return got
	}

	defaultGot := attachManager(busAssistant)
	altGot := attachManager("alt-manager")
	routes := h.routes()

	// Full device targeting alt-manager via X-Persona-Manager routes ONLY to alt-manager.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/assistant/references/resolve", strings.NewReader(`{"items":[{"kind":"todo","raw":"todo_1312a951"}]}`))
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set("Authorization", "Bearer "+fullToken)
	req.Header.Set(ManagerHeader, "alt-manager")
	w := httptest.NewRecorder()
	routes.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "From alt-manager") {
		t.Fatalf("alt-manager relay: status=%d body=%s", w.Code, w.Body.String())
	}
	select {
	case fwd := <-altGot:
		if fwd.Path != "/api/v1/assistant/references/resolve" {
			t.Fatalf("forwarded path = %q", fwd.Path)
		}
		if gotRole := fwd.Header[assistantwire.RoleHeader]; len(gotRole) != 1 || gotRole[0] != roleFull {
			t.Fatalf("forwarded role = %v", gotRole)
		}
		if _, leaked := fwd.Header["Authorization"]; leaked {
			t.Fatal("Authorization header leaked to manager")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("alt-manager did not receive forwarded request")
	}
	select {
	case unexpected := <-defaultGot:
		t.Fatalf("default manager unexpectedly received request: %+v", unexpected)
	default:
	}

	// Extension token must be blocked before reaching any manager.
	extReq := httptest.NewRequest(http.MethodPost, "/api/v1/assistant/references/resolve", strings.NewReader(`{"items":[{"kind":"todo","raw":"todo_1312a951"}]}`))
	extReq.RemoteAddr = "127.0.0.1:12345"
	extReq.Header.Set("Authorization", "Bearer "+extToken)
	extW := httptest.NewRecorder()
	routes.ServeHTTP(extW, extReq)
	if extW.Code != http.StatusForbidden {
		t.Fatalf("extension token got %d, want 403 (%s)", extW.Code, extW.Body.String())
	}
}
