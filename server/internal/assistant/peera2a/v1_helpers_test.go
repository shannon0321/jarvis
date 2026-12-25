package peera2a

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/a2acard"
	"github.com/shannon0321/jarvis/server/internal/a2awire"
	"github.com/shannon0321/jarvis/server/internal/egressguard"
)

// mockAgent is a standard A2A v1.0 agent over TLS: its card (signed when it has a key), its key set, an OAuth 2.0
// token endpoint and a JSON-RPC interface with SSE streaming. Its host is example.com (in the httptest certificate),
// which the fixture's resolver points at 127.0.0.1.
type mockAgent struct {
	*httptest.Server
	t      *testing.T
	mu     sync.Mutex
	card   map[string]any
	key    *ecdsa.PrivateKey
	kid    string
	signed []byte // the card as last signed: an agent signs once, not per request
	seen   []seenRequest
	tokens int
	expiry int
	// onSend answers SendMessage (default: a working task); stream answers SendStreamingMessage; tasks answer GetTask.
	onSend  func(a2awire.SendMessageRequest) a2awire.SendMessageResponse
	stream  func(a2awire.SendMessageRequest) []a2awire.StreamResponse
	tasks   map[string]a2awire.Task
	cancels map[string]bool
}

type seenRequest struct {
	Path, Method, Auth, Cookie, APIKey, Version string
	Params                                      json.RawMessage
}

func newMockAgent(t *testing.T) *mockAgent {
	t.Helper()
	m := &mockAgent{t: t, expiry: 3600, tasks: map[string]a2awire.Task{}, cancels: map[string]bool{}}
	m.Server = httptest.NewTLSServer(http.HandlerFunc(m.serve))
	t.Cleanup(m.Close)
	m.card = map[string]any{
		"name": "Research Desk", "description": "Finds and summarizes papers.", "version": "2.1.0",
		"provider":            map[string]any{"organization": "Example Org", "url": "https://example.org"},
		"supportedInterfaces": []any{map[string]any{"url": m.base() + "/rpc", "protocolBinding": "JSONRPC", "protocolVersion": "1.0"}},
		"capabilities":        map[string]any{"streaming": false, "extendedAgentCard": true},
		"securitySchemes": map[string]any{
			"bearer": map[string]any{"httpAuthSecurityScheme": map[string]any{"scheme": "Bearer"}},
			"key":    map[string]any{"apiKeySecurityScheme": map[string]any{"location": "header", "name": "X-Agent-Key"}},
			"oauth": map[string]any{"oauth2SecurityScheme": map[string]any{"flows": map[string]any{"clientCredentials": map[string]any{
				"tokenUrl": m.base() + "/token", "scopes": map[string]any{"tasks": "run tasks"}}}}},
			"legacy": map[string]any{"oauth2SecurityScheme": map[string]any{"flows": map[string]any{"implicit": map[string]any{
				"authorizationUrl": m.base() + "/authorize", "scopes": map[string]any{}}}}},
		},
		"securityRequirements": []any{map[string]any{"schemes": map[string]any{"bearer": map[string]any{"list": []any{}}}}},
		"defaultInputModes":    []any{"text/plain"}, "defaultOutputModes": []any{"text/plain", "application/json"},
		"skills": []any{
			map[string]any{"id": "paper-search", "name": "Paper search", "description": "Search papers by topic and summarize the best ones.",
				"tags": []any{"research", "papers", "论文"}, "examples": []any{"Find papers on JCS"}},
			map[string]any{"id": "translate", "name": "Translate", "description": "Translate a text.", "tags": []any{"language"}},
		},
	}
	return m
}

// base is the agent's https origin, by name.
func (m *mockAgent) base() string {
	return "https://example.com:" + strconv.Itoa(m.Server.Listener.Addr().(*net.TCPAddr).Port)
}

// sign gives the card an ES256 signature whose key the agent's key set (jku, same origin) holds.
func (m *mockAgent) sign() {
	m.mu.Lock()
	defer m.mu.Unlock()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		m.t.Fatal(err)
	}
	m.key, m.kid, m.signed = key, "k"+strconv.Itoa(len(m.seen)), nil
}

func (m *mockAgent) set(path string, v any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	parts := strings.Split(path, ".")
	obj := m.card
	for _, p := range parts[:len(parts)-1] {
		obj = obj[p].(map[string]any)
	}
	obj[parts[len(parts)-1]] = v
	m.signed = nil
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (m *mockAgent) cardJSON() []byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	raw, _ := json.Marshal(m.card)
	if m.key == nil {
		return raw
	}
	if m.signed != nil {
		return m.signed
	}
	payload, err := a2acard.Canonicalize(raw)
	if err != nil {
		m.t.Fatal(err)
	}
	protected := b64([]byte(`{"alg":"ES256","typ":"JOSE","kid":"` + m.kid + `","jku":"` + m.base() + `/jwks.json"}`))
	sum := sha256.Sum256([]byte(protected + "." + b64(payload)))
	r, s, err := ecdsa.Sign(rand.Reader, m.key, sum[:])
	if err != nil {
		m.t.Fatal(err)
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	signed := map[string]any{}
	_ = json.Unmarshal(raw, &signed)
	signed["signatures"] = []any{map[string]any{"protected": protected, "signature": b64(sig)}}
	m.signed, _ = json.Marshal(signed)
	return m.signed
}

func (m *mockAgent) jwks() []byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.key == nil {
		return []byte(`{"keys":[]}`)
	}
	x, y := make([]byte, 32), make([]byte, 32)
	m.key.X.FillBytes(x)
	m.key.Y.FillBytes(y)
	return []byte(fmt.Sprintf(`{"keys":[{"kty":"EC","crv":"P-256","kid":"%s","x":"%s","y":"%s"}]}`, m.kid, b64(x), b64(y)))
}

func (m *mockAgent) requests(path string) []seenRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []seenRequest
	for _, r := range m.seen {
		if path == "" || r.Path == path {
			out = append(out, r)
		}
	}
	return out
}

func (m *mockAgent) tokenHits() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.tokens
}

func (m *mockAgent) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	var rpc a2awire.JSONRPCRequest
	if r.URL.Path == "/rpc" {
		_ = json.Unmarshal(body, &rpc)
	}
	cookie := ""
	if c, err := r.Cookie("session"); err == nil {
		cookie = c.Value
	}
	m.mu.Lock()
	m.seen = append(m.seen, seenRequest{Path: r.URL.Path, Method: rpc.Method, Auth: r.Header.Get("Authorization"),
		Cookie: cookie, APIKey: r.Header.Get("X-Agent-Key"), Version: r.Header.Get(a2awire.VersionHeader), Params: rpc.Params})
	m.mu.Unlock()
	switch r.URL.Path {
	case "/.well-known/agent-card.json":
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(m.cardJSON())
	case "/jwks.json":
		_, _ = w.Write(m.jwks())
	case "/token":
		id, secret, ok := r.BasicAuth()
		if !ok || id != "client-1" || secret != "client-secret-1" {
			http.Error(w, `{"error":"invalid_client"}`, http.StatusUnauthorized)
			return
		}
		m.mu.Lock()
		m.tokens++
		n, exp := m.tokens, m.expiry
		m.mu.Unlock()
		_, _ = fmt.Fprintf(w, `{"access_token":"oauth-token-%d","token_type":"Bearer","expires_in":%d}`, n, exp)
	case "/rpc":
		m.rpc(w, rpc)
	default:
		http.NotFound(w, r)
	}
}

func (m *mockAgent) rpc(w http.ResponseWriter, req a2awire.JSONRPCRequest) {
	reply := func(result any, rpcErr *a2awire.JSONRPCError) {
		raw, _ := json.Marshal(result)
		out := a2awire.JSONRPCResponse{JSONRPC: "2.0", ID: req.ID}
		if rpcErr != nil {
			out.Error = rpcErr
		} else {
			out.Result = raw
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}
	switch req.Method {
	case a2awire.MethodSendMessage:
		var p a2awire.SendMessageRequest
		_ = json.Unmarshal(req.Params, &p)
		m.mu.Lock()
		on := m.onSend
		m.mu.Unlock()
		if on == nil {
			reply(a2awire.SendMessageResponse{Task: &a2awire.Task{ID: "remote-1", ContextID: "ctx-1",
				Status: a2awire.TaskStatusSnapshot{State: a2awire.TaskStateWorking}}}, nil)
			return
		}
		reply(on(p), nil)
	case a2awire.MethodSendStreamingMessage:
		var p a2awire.SendMessageRequest
		_ = json.Unmarshal(req.Params, &p)
		w.Header().Set("Content-Type", "text/event-stream")
		for _, ev := range m.stream(p) {
			raw, _ := json.Marshal(ev)
			line, _ := json.Marshal(a2awire.JSONRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: raw})
			_, _ = fmt.Fprintf(w, "data: %s\n\n", line)
		}
	case a2awire.MethodGetTask:
		var p a2awire.GetTaskRequest
		_ = json.Unmarshal(req.Params, &p)
		m.mu.Lock()
		t, ok := m.tasks[p.ID]
		m.mu.Unlock()
		if !ok {
			reply(nil, &a2awire.JSONRPCError{Code: a2awire.CodeTaskNotFound, Message: "no such task"})
			return
		}
		reply(t, nil)
	case a2awire.MethodCancelTask:
		var p a2awire.CancelTaskRequest
		_ = json.Unmarshal(req.Params, &p)
		m.mu.Lock()
		m.cancels[p.ID] = true
		m.mu.Unlock()
		reply(a2awire.Task{ID: p.ID, Status: a2awire.TaskStatusSnapshot{State: a2awire.TaskStateCanceled}}, nil)
	case a2awire.MethodGetExtendedAgentCard:
		reply(json.RawMessage(m.cardJSON()), nil)
	default:
		reply(nil, &a2awire.JSONRPCError{Code: -32601, Message: "method not found"})
	}
}

// resolver points the test names at addresses: example.com at the mock agent (loopback), others at addresses the
// egress guard must refuse.
func resolver(_ context.Context, host string) ([]net.IP, error) {
	switch host {
	case "example.com":
		return []net.IP{net.ParseIP("127.0.0.1")}, nil
	case "metadata.example.net":
		return []net.IP{net.IPv4(169, 254, 169, 254)}, nil
	case "intranet.example.net":
		return []net.IP{net.IPv4(10, 0, 0, 7)}, nil
	}
	return nil, errors.New("no such host in the test")
}

// v1Fixture is the fixture with the egress guard trusting the agent's certificate and using the test resolver.
func v1Fixture(t *testing.T, agents ...*mockAgent) *fixture {
	t.Helper()
	f := newFixture(t)
	pool := x509.NewCertPool()
	for _, a := range agents {
		pool.AddCert(a.Server.Certificate())
	}
	f.d.deps.Egress = func(o egressguard.Options) egressguard.Options {
		o.RootCAs, o.Lookup = pool, resolver
		return o
	}
	return f
}

// standardPeer discovers agent a and registers it as id, with the card the discovery approved.
func (f *fixture) standardPeer(t *testing.T, id string, a *mockAgent, mod func(*PeerRequest)) Peer {
	t.Helper()
	ctx := context.Background()
	disc, err := f.d.Discover(ctx, DiscoverRequest{URL: a.base(), EgressPolicy: "allow_loopback"})
	if err != nil {
		t.Fatalf("discover %s: %v", id, err)
	}
	policy, cardURL := "allow_loopback", disc.CardURL
	req := PeerRequest{ID: id, Binding: string(a2awire.BindingStandardA2A), CardURL: &cardURL, EgressPolicy: &policy,
		ApprovedSHA256: disc.CardSHA256}
	if mod != nil {
		mod(&req)
	}
	p, err := f.d.CreatePeer(ctx, req)
	if err != nil {
		t.Fatalf("register %s: %v", id, err)
	}
	return p
}

func code(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}
