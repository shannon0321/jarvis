package a2aclient

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/a2awire"
)

// fakeClock is a Clock tests move by hand.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock { return &fakeClock{now: time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// memCache is a TokenCache in memory that records what it stored.
type memCache struct {
	mu     sync.Mutex
	stored []Token
}

func (c *memCache) Load(context.Context) (Token, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.stored) == 0 {
		return Token{}, false
	}
	return c.stored[len(c.stored)-1], true
}

func (c *memCache) Store(_ context.Context, t Token) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stored = append(c.stored, t)
	return nil
}

func (c *memCache) all() []Token {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]Token(nil), c.stored...)
}

// tokenServer is an OAuth 2.0 token endpoint: it checks the client credentials grant (method, content type, HTTP
// Basic client authentication with form-encoded id and secret, grant type and scope) and answers respond's body
// with access token tok-<n> for its n-th hit.
type tokenServer struct {
	srv     *httptest.Server
	mu      sync.Mutex
	hits    int
	respond func(n int) (status int, body string)
}

const (
	testClientID     = "client id:1"
	testClientSecret = "s&cr+t/=é"
)

func newTokenServer(t *testing.T, tls bool, respond func(n int) (int, string)) *tokenServer {
	t.Helper()
	ts := &tokenServer{respond: respond}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ts.mu.Lock()
		ts.hits++
		n := ts.hits
		ts.mu.Unlock()
		wantAuth := "Basic " + base64.StdEncoding.EncodeToString(
			[]byte(url.QueryEscape(testClientID)+":"+url.QueryEscape(testClientSecret)))
		if got := r.Header.Get("Authorization"); got != wantAuth {
			t.Errorf("token request Authorization = %q, want %q", got, wantAuth)
		}
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
			t.Errorf("token request %s with Content-Type %q", r.Method, r.Header.Get("Content-Type"))
		}
		raw, _ := io.ReadAll(r.Body)
		form, err := url.ParseQuery(string(raw))
		if err != nil || form.Get("grant_type") != "client_credentials" || form.Get("scope") != "a2a.read a2a.write" ||
			form.Get("client_secret") != "" {
			t.Errorf("token request form = %q", raw)
		}
		status, body := ts.respond(n)
		if body == "" {
			body = fmt.Sprintf(`{"access_token":"tok-%d","token_type":"Bearer","expires_in":600}`, n)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		io.WriteString(w, body)
	})
	if tls {
		ts.srv = httptest.NewTLSServer(h)
	} else {
		ts.srv = httptest.NewServer(h)
	}
	t.Cleanup(ts.srv.Close)
	return ts
}

func (ts *tokenServer) hitCount() int {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return ts.hits
}

func (ts *tokenServer) grant(clock Clock, cache TokenCache) *ClientCredentials {
	return &ClientCredentials{TokenURL: ts.srv.URL + "/oauth/token", ClientID: testClientID,
		ClientSecret: testClientSecret, Scopes: []string{"a2a.read", "a2a.write"}, HTTP: ts.srv.Client(),
		Cache: cache, Clock: clock}
}

func okToken(int) (int, string) { return http.StatusOK, "" }

func TestClientCredentialsReusesTheTokenUntilSixtySecondsBeforeExpiry(t *testing.T) {
	t.Parallel()
	ts := newTokenServer(t, true, okToken)
	clock, cache := newFakeClock(), &memCache{}
	start := clock.Now()
	cc := ts.grant(clock, cache)
	ctx := context.Background()
	expect := func(step, wantTok string, wantHits int) {
		t.Helper()
		tok, err := cc.Token(ctx)
		if err != nil || tok != wantTok || ts.hitCount() != wantHits {
			t.Fatalf("%s: token %q, %v after %d hits; want %q after %d", step, tok, err, ts.hitCount(), wantTok,
				wantHits)
		}
	}
	expect("first use fetches", "tok-1", 1)
	expect("second use reuses", "tok-1", 1)
	clock.Advance(600*time.Second - 61*time.Second)
	expect("61 s before expiry it is still reused", "tok-1", 1)
	clock.Advance(time.Second)
	expect("60 s before expiry it is replaced", "tok-2", 2)
	expect("the replacement is reused", "tok-2", 2)

	stored := cache.all()
	if len(stored) != 2 || !stored[0].ExpiresAt.Equal(start.Add(600*time.Second)) ||
		!stored[1].ExpiresAt.Equal(start.Add(1140*time.Second)) || stored[1].AccessToken != "tok-2" {
		t.Fatalf("cache holds %+v", stored)
	}
	// Another source over the same cache (a restart) uses the stored token without asking again.
	again := ts.grant(clock, cache)
	if tok, err := again.Token(ctx); err != nil || tok != "tok-2" || ts.hitCount() != 2 {
		t.Fatalf("after restart: token %q, %v, %d hits", tok, err, ts.hitCount())
	}
}

func TestClientCredentialsSharesOneFetchAmongConcurrentCallers(t *testing.T) {
	t.Parallel()
	ts := newTokenServer(t, true, okToken)
	cc := ts.grant(newFakeClock(), nil)
	var wg sync.WaitGroup
	got := make([]string, 8)
	for i := range got {
		wg.Go(func() {
			tok, err := cc.Token(context.Background())
			if err != nil {
				t.Error(err)
			}
			got[i] = tok
		})
	}
	wg.Wait()
	if ts.hitCount() != 1 || strings.Join(got, ",") != strings.Repeat("tok-1,", 7)+"tok-1" {
		t.Fatalf("%d token requests, tokens %v; want one shared fetch", ts.hitCount(), got)
	}
}

func TestClientCredentialsTokenAuthenticatesTheAgentCall(t *testing.T) {
	t.Parallel()
	ts := newTokenServer(t, true, okToken)
	m := newMockAgent(t)
	c := m.client(a2awire.ProtocolHTTPJSON, "")
	c.Credential = &Credential{Kind: KindOAuth2ClientCredentials, Origin: m.srv.URL, Tokens: ts.grant(newFakeClock(), nil)}
	for range 2 {
		if _, err := c.SendMessage(context.Background(), userText("hi")); err != nil {
			t.Fatal(err)
		}
		if got := m.seen().header.Get("Authorization"); got != "Bearer tok-1" {
			t.Fatalf("agent saw Authorization %q", got)
		}
	}
	if ts.hitCount() != 1 {
		t.Fatalf("token endpoint hit %d times, want 1", ts.hitCount())
	}
}

func TestClientCredentialsRefusesAnInsecureTokenURL(t *testing.T) {
	t.Parallel()
	ts := newTokenServer(t, false, okToken)
	cc := ts.grant(newFakeClock(), nil)
	if _, err := cc.Token(context.Background()); !errors.Is(err, ErrInsecureTokenURL) || Retryable(err) {
		t.Fatalf("http token URL: err = %v, want ErrInsecureTokenURL", err)
	}
	for _, bad := range []string{"ftp://auth.example.com/token", "https://user:pw@auth.example.com/token", "/token"} {
		cc := ts.grant(newFakeClock(), nil)
		cc.TokenURL = bad
		if _, err := cc.Token(context.Background()); err == nil {
			t.Errorf("token URL %q accepted", bad)
		}
	}
	if ts.hitCount() != 0 {
		t.Fatalf("token endpoint hit %d times", ts.hitCount())
	}
	cc.AllowInsecureTokenURL = true // tests and a local mock agent only
	if tok, err := cc.Token(context.Background()); err != nil || tok != "tok-1" {
		t.Fatalf("with AllowInsecureTokenURL: %q, %v", tok, err)
	}
}

func TestClientCredentialsRejectsBadTokenResponses(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		status    int
		body      string
		wantErr   error
		retryable bool
	}{
		{"not bearer", 200, `{"access_token":"a","token_type":"mac"}`, ErrInvalidResponse, false},
		{"no token type", 200, `{"access_token":"a"}`, ErrInvalidResponse, false},
		{"no access token", 200, `{"token_type":"bearer"}`, ErrInvalidResponse, false},
		{"access token with a newline", 200, `{"access_token":"a\r\nb","token_type":"bearer"}`, ErrInvalidResponse, false},
		{"not JSON", 200, `<html>`, ErrInvalidResponse, false},
		{"too large", 200, `{"access_token":"` + strings.Repeat("a", MaxTokenResponse) + `","token_type":"bearer"}`,
			ErrResponseTooLarge, false},
		{"refused client", 401, `{"error":"invalid_client","error_description":"no"}`, nil, false},
		{"unavailable", 503, `{"error":"temporarily_unavailable"}`, nil, true},
		{"rate limited", 429, `{}`, nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ts := newTokenServer(t, true, func(int) (int, string) { return tt.status, tt.body })
			_, err := ts.grant(newFakeClock(), nil).Token(context.Background())
			if err == nil || Retryable(err) != tt.retryable {
				t.Fatalf("err = %v (retryable %v), want an error with retryable %v", err, Retryable(err), tt.retryable)
			}
			if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			var te *TokenError
			if tt.status != 200 && (!errors.As(err, &te) || te.HTTPStatus != tt.status) {
				t.Fatalf("err = %v, want a TokenError with HTTP %d", err, tt.status)
			}
		})
	}
}

func TestClientCredentialsNeverFollowsARedirect(t *testing.T) {
	t.Parallel()
	target := newTokenServer(t, true, okToken)
	redirector := httptest.NewTLSServer(http.RedirectHandler(target.srv.URL+"/oauth/token", http.StatusFound))
	t.Cleanup(redirector.Close)
	cc := target.grant(newFakeClock(), nil)
	cc.TokenURL, cc.HTTP = redirector.URL+"/oauth/token", redirector.Client() // that client would follow
	_, err := cc.Token(context.Background())
	var te *TokenError
	if !errors.As(err, &te) || te.HTTPStatus != http.StatusFound || target.hitCount() != 0 {
		t.Fatalf("err = %v, target hit %d times; want HTTP 302 and no hit", err, target.hitCount())
	}
}

func TestClientCredentialsLifetimeDefaultsToAnHour(t *testing.T) {
	t.Parallel()
	for body, want := range map[string]time.Duration{
		`{"access_token":"a","token_type":"bearer"}`:                     time.Hour,
		`{"access_token":"a","token_type":"BEARER","expires_in":0}`:      time.Hour,
		`{"access_token":"a","token_type":"bearer","expires_in":"120"}`:  120 * time.Second,
		`{"access_token":"a","token_type":"Bearer","expires_in":90.5}`:   90500 * time.Millisecond,
		`{"access_token":"a","token_type":"bearer","expires_in":1e300}`:  365 * 24 * time.Hour,
		`{"access_token":"a","token_type":"bearer","expires_in":"soon"}`: time.Hour,
	} {
		ts := newTokenServer(t, true, func(int) (int, string) { return 200, body })
		clock, cache := newFakeClock(), &memCache{}
		if _, err := ts.grant(clock, cache).Token(context.Background()); err != nil {
			t.Fatalf("%s: %v", body, err)
		}
		if got := cache.all(); len(got) != 1 || got[0].ExpiresAt.Sub(clock.Now()) != want {
			t.Errorf("%s: stored %+v, want a lifetime of %v", body, got, want)
		}
	}
}
