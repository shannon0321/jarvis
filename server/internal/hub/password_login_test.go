package hub

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/hubstore"
	"github.com/shannon0321/jarvis/server/internal/passwordpake"
)

type passwordMemStore struct {
	*adminMemStore
	password *hubstore.ClientPassword
	tokens   map[string]hubstore.DeviceToken
}

func (s *passwordMemStore) ClientPassword(context.Context) (*hubstore.ClientPassword, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.password == nil {
		return nil, nil
	}
	p := *s.password
	return &p, nil
}
func (s *passwordMemStore) SaveClientPassword(_ context.Context, p hubstore.ClientPassword, previous string, revoke bool) (bool, []string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if passwordRevision(s.password) != previous {
		return false, nil, nil
	}
	s.password = &p
	var ids []string
	if revoke {
		for hash, device := range s.tokens {
			ids = append(ids, device.ID)
			delete(s.tokens, hash)
		}
	}
	return true, ids, nil
}
func (s *passwordMemStore) IssuePasswordDevice(_ context.Context, revision string, d hubstore.DeviceToken, hash string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.password == nil || !s.password.Enabled || s.password.Revision != revision {
		return false, nil
	}
	s.tokens[hash] = d
	return true, nil
}
func (s *passwordMemStore) DeviceTokenByHash(_ context.Context, hash string) (*hubstore.DeviceToken, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.tokens[hash]
	if !ok {
		return nil, nil
	}
	return &d, nil
}
func (s *passwordMemStore) TouchDeviceToken(context.Context, string) error { return nil }

func passwordTestHub(t *testing.T) (*Hub, *passwordMemStore, *adminClient, *adminClient) {
	t.Helper()
	h, parent, _ := adminTestHub(t)
	s := &passwordMemStore{adminMemStore: parent, tokens: map[string]hubstore.DeviceToken{}}
	h.store = s
	setAdmin(h, AdminConfig{Access: accessLoopback})
	cookie := "admin-test-cookie"
	s.sessions[sha256Hex(cookie)] = hubstore.AdminSession{IDHash: sha256Hex(cookie), CSRF: "csrf-test", ExpiresAt: time.Now().Add(time.Hour)}
	// The existing admin guard also requires a configured administrator password.
	s.hash = "configured-admin-password"
	admin := &adminClient{t: t, h: h.routes(), remote: "127.0.0.1:1234", tls: true, csrf: "csrf-test", cookie: &http.Cookie{Name: compat.AdminCookieNames(true)[1], Value: cookie}}
	client := &adminClient{t: t, h: h.routes(), remote: "192.0.2.9:1234", tls: true}
	return h, s, admin, client
}

func passwordCall(t *testing.T, c *adminClient, method, path string, in any, want int) map[string]any {
	t.Helper()
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	status, out, _ := c.do(method, path, string(b))
	if status != want {
		t.Fatalf("%s %s: got %d, want %d: %+v", method, path, status, want, out)
	}
	return out
}

func registerClientPassword(t *testing.T, admin *adminClient, password, previous string, revoke bool) {
	t.Helper()
	c, _ := passwordpake.Configuration().Client()
	request, err := c.RegistrationInit([]byte(password))
	if err != nil {
		t.Fatal(err)
	}
	start := passwordCall(t, admin, "POST", "/api/v1/admin/password-login/register/start", map[string]any{"message": request.Serialize(), "revision": previous}, 200)
	m, _ := base64.StdEncoding.DecodeString(start["message"].(string))
	response, err := c.Deserialize.RegistrationResponse(m)
	if err != nil {
		t.Fatal(err)
	}
	record, _, err := c.RegistrationFinalize(response, passwordpake.ClientIdentity, []byte(start["identity"].(string)))
	if err != nil {
		t.Fatal(err)
	}
	passwordCall(t, admin, "POST", "/api/v1/admin/password-login/register/finish", map[string]any{"session": start["session"], "message": record.Serialize(), "revoke_devices": revoke}, 200)
}

func passwordProof(t *testing.T, client *adminClient, password string) (string, []byte, error) {
	t.Helper()
	c, _ := passwordpake.Configuration().Client()
	ke1, err := c.GenerateKE1([]byte(password))
	if err != nil {
		t.Fatal(err)
	}
	start := passwordCall(t, client, "POST", "/api/v1/auth/password/start", map[string]any{"message": ke1.Serialize(), "name": "测试设备", "kind": "web"}, 200)
	m, _ := base64.StdEncoding.DecodeString(start["message"].(string))
	ke2, err := c.Deserialize.KE2(m)
	if err != nil {
		t.Fatal(err)
	}
	ke3, _, _, err := c.GenerateKE3(ke2, passwordpake.ClientIdentity, []byte(start["identity"].(string)))
	if err != nil {
		return start["session"].(string), nil, err
	}
	return start["session"].(string), ke3.Serialize(), nil
}

func TestPasswordLoginAdminCookies(t *testing.T) {
	_, _, legacy, _ := passwordTestHub(t)
	names := compat.AdminCookieNames(true)
	if len(names) != 2 || names[0] != "persona_admin_tls" || names[0] == names[1] {
		t.Fatalf("unexpected secure admin cookie names: %v", names)
	}
	passwordCall(t, legacy, "GET", "/api/v1/admin/password-login", nil, 200)
	current := *legacy
	current.cookie = &http.Cookie{Name: names[0], Value: legacy.cookie.Value}
	passwordCall(t, &current, "GET", "/api/v1/admin/password-login", nil, 200)
	for _, invalid := range []string{"", "invalid"} {
		mixed := *legacy
		mixed.header = http.Header{"Cookie": {(&http.Cookie{Name: names[0], Value: invalid}).String()}}
		passwordCall(t, &mixed, "GET", "/api/v1/admin/password-login", nil, 401)
	}
	current.header = http.Header{"Cookie": {(&http.Cookie{Name: names[1], Value: "invalid"}).String()}}
	passwordCall(t, &current, "GET", "/api/v1/admin/password-login", nil, 200)
}

func TestPasswordLoginProxyTLS(t *testing.T) {
	h, _, admin, client := passwordTestHub(t)
	registerClientPassword(t, admin, "client password", "", false)
	h.admin.gateways = func() []netip.Addr { return []netip.Addr{netip.MustParseAddr("fd00::1")} }
	for _, tc := range []struct {
		name, remote, proto, forwarded string
		tls                            bool
		want                           int
	}{
		{"native TLS", "192.0.2.9:1234", "", "", true, 200},
		{"loopback", "127.0.0.1:1234", "", "", false, 200},
		{"LAN HTTPS proxy", "[fd00::20]:1234", "https", "", false, 200},
		{"LAN Forwarded proxy", "[fd00::20]:1234", "", "proto=https", false, 200},
		{"LAN plaintext", "[fd00::20]:1234", "", "", false, 403},
		{"LAN HTTP proxy", "[fd00::20]:1234", "http", "", false, 403},
		{"public plaintext", "192.0.2.9:1234", "", "", false, 403},
		{"public spoofed HTTPS", "192.0.2.9:1234", "https", "", false, 403},
		{"public spoofed Forwarded", "192.0.2.9:1234", "", "proto=https", false, 403},
		{"untrusted container gateway", "[fd00::1]:1234", "https", "", false, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := *client
			c.t, c.remote, c.tls = t, tc.remote, tc.tls
			c.header = http.Header{"X-Forwarded-Proto": {tc.proto}, "Forwarded": {tc.forwarded}}
			state := passwordCall(t, &c, "GET", "/api/v1/auth/password/state", nil, tc.want)
			if tc.want == 200 && state["enabled"] != true {
				t.Fatal(state)
			}
			if tc.want == 403 && state["code"] != "tls_required" {
				t.Fatal(state)
			}
		})
	}
	// Complete the password exchange through the proxy, not just discovery.
	client.remote, client.tls = "[fd00::20]:1234", false
	client.header = http.Header{"X-Forwarded-Proto": {"https"}}
	session, proof, err := passwordProof(t, client, "client password")
	if err != nil {
		t.Fatal(err)
	}
	result := passwordCall(t, client, "POST", "/api/v1/auth/password/finish", map[string]any{"session": session, "message": proof}, 200)
	principal, ok := h.authenticate(context.Background(), result["token"].(string))
	if !ok || principal.Role != roleFull {
		t.Fatal("proxy login did not issue a usable device token")
	}
	client.header.Set("Origin", "https://attacker.example")
	passwordCall(t, client, "POST", "/api/v1/auth/password/start", map[string]any{}, 403)
}

const browserLoginPath = "/api/v1/auth/password/browser"

func browserHub(t *testing.T) (*Hub, *hubstore.Store, *adminClient) {
	t.Helper()
	store, err := hubstore.Open(t.Context(), dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	h := newTestHub(t)
	h.store = store
	h.cfg.Token = randomToken()
	setAdmin(h, AdminConfig{Access: accessLoopback})
	return h, store, &adminClient{t: t, h: h.routes(), remote: "192.0.2.7:1234", tls: true}
}

func TestBrowserLoginIssuesRevocableDevices(t *testing.T) {
	h, s, c := browserHub(t)
	ctx := t.Context()
	state := func(enabled bool) {
		t.Helper()
		status, out, w := c.do("GET", browserLoginPath, "")
		if status != 200 || len(out) != 2 || out["password_login_enabled"] != enabled || out["connection_password_enabled"] != false || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unexpected sign-in capabilities: status %d, fields %d", status, len(out))
		}
	}
	state(false)
	const body = `{"password":"  correct phrase ","name":"Browser · Desktop"}`
	if status, out, _ := c.do("POST", browserLoginPath, body); status != 409 || out["code"] != "not_set" {
		t.Fatalf("unset password: %d %v", status, out["code"])
	}
	hash, err := hashAdminPassword("  correct phrase ")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.SetAdminPassword(ctx, hash, true); err != nil || !ok {
		t.Fatal("set password", err)
	}
	state(true)
	login := func() (string, string) {
		t.Helper()
		status, out, w := c.do("POST", browserLoginPath, body)
		token, _ := out["token"].(string)
		id, _ := out["id"].(string)
		if status != 200 || len(out) != 2 || len(w.Result().Cookies()) != 0 || w.Header().Get("Cache-Control") != "no-store" ||
			!strings.HasPrefix(token, "jd_") || !strings.HasPrefix(id, "dev_") || token == h.cfg.Token {
			t.Fatalf("unexpected credential response: %d, fields %d", status, len(out))
		}
		return token, id
	}
	first, id := login()
	c.tls = false
	c.remote = "127.0.0.1:1234"
	c.header = http.Header{"X-Forwarded-Proto": {"https"}, "X-Forwarded-For": {"192.0.2.9"}}
	second, other := login()
	if first == second || id == other {
		t.Fatal("browser credentials reused")
	}
	request := func(method, path, token string, want int) {
		t.Helper()
		w := securityRequest(c.h, method, path, token, "", "192.0.2.7:1", true)
		if w.Code != want {
			t.Fatalf("%s: %d, want %d", path, w.Code, want)
		}
	}
	request("GET", "/api/v1/machines", first, 200)
	status, out := call(t, c.h, "GET", "/api/v1/auth/tokens", first, "")
	devices, _ := out["tokens"].([]any)
	if status != 200 || out["current"] != id || len(devices) != 2 {
		t.Fatal("missing device listing")
	}
	for _, entry := range devices {
		device := entry.(map[string]any)
		if device["kind"] != "web" || device["name"] != "Browser · Desktop" || device["role"] != roleFull || device["token"] != nil {
			t.Fatal("unexpected device metadata")
		}
	}
	request("DELETE", "/api/v1/auth/tokens/"+id, second, 200)
	request("GET", "/api/v1/machines", first, 401)
	request("GET", "/api/v1/machines", second, 200)
	if err := s.ClearAdminPassword(ctx); err != nil {
		t.Fatal(err)
	}
	device, _, digest := newBrowserDevice("Browser")
	if issued, err := s.IssueAdminDevice(ctx, hash, device, digest); err != nil || issued {
		t.Fatal("stale password check after reset", err)
	}
}

func TestBrowserLoginSharesCooldownWithAdmin(t *testing.T) {
	h, s, c := browserHub(t)
	setAdmin(h, AdminConfig{Access: accessAny})
	now := time.Unix(10, 0)
	h.admin.now = func() time.Time { return now }
	hash, err := hashAdminPassword("correct phrase")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SetAdminPassword(t.Context(), hash, true); err != nil {
		t.Fatal(err)
	}
	check := func(path, password string, status, seconds int) {
		t.Helper()
		code, out, w := c.do("POST", path, `{"password":"`+password+`"}`)
		if code != status || code == 401 && out["code"] != "bad_password" {
			t.Fatalf("status %d, want %d", code, status)
		}
		if seconds > 0 && (out["code"] != "rate_limited" || out["retry_after"] != float64(seconds) || w.Header().Get("Retry-After") != strconv.Itoa(seconds)) {
			t.Fatalf("missing retry of %d seconds", seconds)
		}
	}
	check(browserLoginPath, "wrong", 401, 0)
	check("/api/v1/admin/login", "wrong", 401, 0)
	check(browserLoginPath, "wrong", 429, 5)
	now = now.Add(1100 * time.Millisecond)
	check(browserLoginPath, "correct phrase", 429, 4)
	now = now.Add(3900 * time.Millisecond)
	check(browserLoginPath, "wrong", 429, 10)
	now = now.Add(10 * time.Second)
	check(browserLoginPath, "correct phrase", 200, 0)
	check(browserLoginPath, "wrong", 401, 0)
}

func TestBrowserLoginRejectsUnsafeRequests(t *testing.T) {
	_, _, c := browserHub(t)
	for _, tc := range []struct {
		tls     bool
		headers http.Header
		body    string
		status  int
		code    string
	}{
		{false, http.Header{"X-Forwarded-Proto": {"https"}}, "{}", 403, "tls_required"},
		{true, http.Header{"Origin": {"https://other.example.com"}}, "{}", 403, "csrf"},
		{true, http.Header{"Sec-Fetch-Site": {"cross-site"}}, "{}", 403, "csrf"},
		{true, nil, `{"kind":"link"}`, 400, "bad_request"},
		{true, nil, `{}{}`, 400, "bad_request"},
		{true, nil, `{"password":"` + strings.Repeat("x", 8192) + `"}`, 400, "bad_request"},
	} {
		c.header, c.tls = tc.headers, tc.tls
		status, out, _ := c.do("POST", browserLoginPath, tc.body)
		if status != tc.status || out["code"] != tc.code {
			t.Fatalf("got %d %v, want %d %s", status, out["code"], tc.status, tc.code)
		}
	}
}

func TestBrowserLoginConcurrentRequestsCannotOverrunCooldown(t *testing.T) {
	_, store, client := browserHub(t)
	hash, err := hashAdminPassword("a test phrase")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.SetAdminPassword(t.Context(), hash, true); err != nil {
		t.Fatal(err)
	}
	const count = 16
	results := make(chan int, count)
	for range count {
		go func() {
			c := *client
			status, _, _ := c.do("POST", browserLoginPath, `{"password":"wrong"}`)
			results <- status
		}()
	}
	failures := 0
	for range count {
		switch status := <-results; status {
		case 401:
			failures++
		case 429:
		default:
			t.Errorf("unexpected status %d", status)
		}
	}
	if failures < 1 || failures > 2 {
		t.Fatalf("got %d unchecked failures", failures)
	}
	if devices, err := store.DeviceTokens(t.Context()); err != nil || len(devices) > 0 {
		t.Fatal("unexpected device after failures", err)
	}
}
