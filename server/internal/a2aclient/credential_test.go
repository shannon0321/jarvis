package a2aclient

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/a2awire"
)

// countingTokens is a TokenSource that counts its calls.
type countingTokens struct {
	token string
	calls atomic.Int32
}

func (c *countingTokens) Token(context.Context) (string, error) {
	c.calls.Add(1)
	return c.token, nil
}

const agentOrigin = "https://agent.example.com"

func newAgentRequest(t *testing.T, target string) *http.Request {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	return req
}

func TestApplyAttachesEachKindOfCredential(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		cred  Credential
		check func(t *testing.T, r *http.Request)
	}{
		{"bearer", Credential{Kind: KindBearer, Secret: "tok-1"}, func(t *testing.T, r *http.Request) {
			if got := r.Header.Get("Authorization"); got != "Bearer tok-1" {
				t.Errorf("Authorization = %q", got)
			}
		}},
		{"basic", Credential{Kind: KindBasic, Username: "ann", Secret: "pa:ss"}, func(t *testing.T, r *http.Request) {
			if u, p, ok := r.BasicAuth(); !ok || u != "ann" || p != "pa:ss" {
				t.Errorf("basic auth = %q %q %v", u, p, ok)
			}
		}},
		{"api key in a header", Credential{Kind: KindAPIKey, APIKeyIn: APIKeyInHeader, APIKeyName: "X-API-Key",
			Secret: "k1"}, func(t *testing.T, r *http.Request) {
			if got := r.Header.Get("X-API-Key"); got != "k1" || r.Header.Get("Authorization") != "" {
				t.Errorf("X-API-Key = %q, Authorization = %q", got, r.Header.Get("Authorization"))
			}
		}},
		{"api key in a cookie", Credential{Kind: KindAPIKey, APIKeyIn: APIKeyInCookie, APIKeyName: "session",
			Secret: "k2"}, func(t *testing.T, r *http.Request) {
			if c, err := r.Cookie("session"); err != nil || c.Value != "k2" {
				t.Errorf("cookie = %v, %v", c, err)
			}
		}},
		{"api key in the query", Credential{Kind: KindAPIKey, APIKeyIn: APIKeyInQuery, APIKeyName: "key",
			Secret: "k 3&x"}, func(t *testing.T, r *http.Request) {
			if q := r.URL.Query(); q.Get("key") != "k 3&x" || q.Get("keep") != "1" {
				t.Errorf("query = %v", q)
			}
		}},
		{"oauth2 client credentials", Credential{Kind: KindOAuth2ClientCredentials,
			Tokens: &countingTokens{token: "access-1"}}, func(t *testing.T, r *http.Request) {
			if got := r.Header.Get("Authorization"); got != "Bearer access-1" {
				t.Errorf("Authorization = %q", got)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			req := newAgentRequest(t, agentOrigin+"/rpc?keep=1")
			tt.cred.Origin = agentOrigin
			if err := tt.cred.Apply(context.Background(), req); err != nil {
				t.Fatal(err)
			}
			tt.check(t, req)
		})
	}
}

func TestApplyRefusesMalformedCredentials(t *testing.T) {
	t.Parallel()
	for name, cred := range map[string]Credential{
		"empty bearer":             {Kind: KindBearer},
		"bearer with a newline":    {Kind: KindBearer, Secret: "sekrit\r\nX-Evil: 1"},
		"basic user with a colon":  {Kind: KindBasic, Username: "a:b", Secret: "sekrit-p"},
		"api key header not token": {Kind: KindAPIKey, APIKeyIn: APIKeyInHeader, APIKeyName: "X Key", Secret: "sekrit-h"},
		"api key cookie with ';'":  {Kind: KindAPIKey, APIKeyIn: APIKeyInCookie, APIKeyName: "s", Secret: "sekrit;b"},
		"api key nowhere":          {Kind: KindAPIKey, APIKeyIn: "body", APIKeyName: "k", Secret: "sekrit-n"},
		"oauth2 without tokens":    {Kind: KindOAuth2ClientCredentials},
		"unknown kind":             {Kind: "digest", Secret: "sekrit-u"},
	} {
		cred.Origin = agentOrigin
		req := newAgentRequest(t, agentOrigin+"/rpc")
		err := cred.Apply(context.Background(), req)
		if err == nil || errors.Is(err, ErrOriginMismatch) {
			t.Errorf("%s: err = %v, want a credential error", name, err)
			continue
		}
		if strings.Contains(err.Error(), "sekrit") {
			t.Errorf("%s: error %q reveals the secret", name, err)
		}
		if len(req.Header) != 0 {
			t.Errorf("%s: headers %v attached", name, req.Header)
		}
	}
}

func TestCredentialForAnotherOriginIsNeverSent(t *testing.T) {
	t.Parallel()
	t.Run("apply", func(t *testing.T) {
		t.Parallel()
		for _, target := range []string{
			"http://agent.example.com/rpc",       // another scheme
			"https://agent.example.com:8443/rpc", // another port
			"https://evil.agent.example.com/rpc", // a subdomain
			"https://agent.example.com.evil.example/rpc",
			"https://example.com/rpc",
			"/rpc", // no origin at all
		} {
			for _, cred := range []Credential{
				{Kind: KindBearer, Secret: "s"},
				{Kind: KindAPIKey, APIKeyIn: APIKeyInQuery, APIKeyName: "key", Secret: "s"},
				{Kind: KindAPIKey, APIKeyIn: APIKeyInCookie, APIKeyName: "c", Secret: "s"},
				{Kind: KindOAuth2ClientCredentials, Tokens: &countingTokens{token: "s"}},
			} {
				cred.Origin = agentOrigin
				req := newAgentRequest(t, target)
				before := req.URL.String()
				if err := cred.Apply(context.Background(), req); !errors.Is(err, ErrOriginMismatch) {
					t.Errorf("%s %s: err = %v, want ErrOriginMismatch", cred.Kind, target, err)
				}
				if len(req.Header) != 0 || req.URL.String() != before {
					t.Errorf("%s %s: request changed: %v %s", cred.Kind, target, req.Header, req.URL)
				}
				if ts, ok := cred.Tokens.(*countingTokens); ok && ts.calls.Load() != 0 {
					t.Errorf("%s: a token was fetched for another origin", target)
				}
			}
		}
		// The same origin spelled differently is the same origin.
		req := newAgentRequest(t, "HTTPS://Agent.Example.COM:443/rpc")
		if err := (Credential{Kind: KindBearer, Secret: "s", Origin: agentOrigin}).Apply(context.Background(),
			req); err != nil || req.Header.Get("Authorization") != "Bearer s" {
			t.Fatalf("same origin: err = %v, header %q", err, req.Header.Get("Authorization"))
		}
	})
	t.Run("client", func(t *testing.T) {
		t.Parallel()
		forBothBindings(t, func(t *testing.T, binding string) {
			m := newMockAgent(t)
			c := m.client(binding, "")
			c.Credential = &Credential{Kind: KindBearer, Secret: "s", Origin: "http://elsewhere.example"}
			if _, err := c.SendMessage(context.Background(), userText("hi")); !errors.Is(err, ErrOriginMismatch) ||
				Retryable(err) {
				t.Fatalf("err = %v, want ErrOriginMismatch", err)
			}
			if hits, _ := m.counts(); hits != 0 {
				t.Fatalf("the agent was reached %d times", hits)
			}
		})
	})
}

func TestCredentialReachesTheAgent(t *testing.T) {
	t.Parallel()
	forBothBindings(t, func(t *testing.T, binding string) {
		m := newMockAgent(t)
		c := m.client(binding, "")
		c.Credential = &Credential{Kind: KindAPIKey, APIKeyIn: APIKeyInQuery, APIKeyName: "key", Secret: "k1",
			Origin: m.srv.URL}
		if _, err := c.SendMessage(context.Background(), userText("hi")); err != nil {
			t.Fatal(err)
		}
		if got := m.seen().query.Get("key"); got != "k1" {
			t.Fatalf("agent saw key %q", got)
		}
		c.Credential = &Credential{Kind: KindBasic, Username: "ann", Secret: "pw", Origin: m.srv.URL}
		if _, err := c.SendMessage(context.Background(), userText("hi")); err != nil {
			t.Fatal(err)
		}
		want := "Basic " + base64.StdEncoding.EncodeToString([]byte("ann:pw"))
		if got := m.seen().header.Get("Authorization"); got != want {
			t.Fatalf("agent saw Authorization %q, want %q", got, want)
		}
	})
}

func TestQueryAPIKeyNeverAppearsInErrors(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close() // nothing answers: the transport fails
	c := &Client{HTTP: srv.Client(), Interface: a2awire.AgentInterface{URL: srv.URL + "/rpc",
		ProtocolBinding: a2awire.ProtocolJSONRPC}, Credential: &Credential{Kind: KindAPIKey, APIKeyIn: APIKeyInQuery,
		APIKeyName: "key", Secret: "super-secret-key", Origin: srv.URL}}
	_, err := c.SendMessage(context.Background(), userText("hi"))
	if err == nil || strings.Contains(err.Error(), "super-secret-key") {
		t.Fatalf("err = %v, want a transport error without the key", err)
	}
	if !Retryable(err) {
		t.Fatalf("a refused connection should be retryable: %v", err)
	}
}

func TestOriginIsLowerCaseWithoutDefaultPorts(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]string{
		"https://Agent.Example.com/a?b#c": "https://agent.example.com",
		"https://agent.example.com:443/":  "https://agent.example.com",
		"http://agent.example.com:80":     "http://agent.example.com",
		"https://agent.example.com:80":    "https://agent.example.com:80",
		"http://127.0.0.1:8080/rpc":       "http://127.0.0.1:8080",
		"https://[::1]/rpc":               "https://[::1]",
		"https://[::1]:8443/rpc":          "https://[::1]:8443",
		"ftp://agent.example.com":         "",
		"/relative":                       "",
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := Origin(u); got != want {
			t.Errorf("Origin(%s) = %q, want %q", raw, got, want)
		}
	}
}

func TestFingerprintIsTheStartOfTheSHA256(t *testing.T) {
	t.Parallel()
	// SHA-256("abc") = ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad
	if got := Fingerprint("abc"); got != "ba7816bf" {
		t.Fatalf("Fingerprint(abc) = %q", got)
	}
}

func TestSameSiteComparesRegistrableDomains(t *testing.T) {
	t.Parallel()
	tests := []struct {
		a, b string
		want bool
	}{
		{"https://agent.example.com/a2a", "https://auth.example.com/token", true},
		{"https://example.com", "https://login.example.com:8443/x", true},
		{"https://agent.example.co.uk", "https://auth.example.co.uk", true},
		{"https://example.co.uk", "https://other.co.uk", false},
		{"https://agent.example.com", "https://example.org", false},
		{"https://alice.github.io", "https://bob.github.io", false}, // a private suffix
		{"https://127.0.0.1:8443", "https://127.0.0.1/token", true},
		{"https://127.0.0.1", "https://127.0.0.2", false},
		{"https://[::1]:1", "https://[::1]:2", true},
		{"http://localhost:1", "http://localhost:2", true},
		{"http://a.localhost", "http://b.localhost", false},
		{"https://intranet", "https://intranet", true},
		{"https://Agent.Example.COM.", "https://example.com", true},
		{"agent.example.com", "agent.example.com", false}, // not URLs
		{"https://agent.example.com", "::", false},
	}
	for _, tt := range tests {
		if got := SameSite(tt.a, tt.b); got != tt.want {
			t.Errorf("SameSite(%q, %q) = %v, want %v", tt.a, tt.b, got, tt.want)
		}
	}
}
