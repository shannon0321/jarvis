package a2aclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Clock is the time source token expiry is judged by; tests drive a fake one.
type Clock interface{ Now() time.Time }

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

// Token is an OAuth 2.0 access token and the moment it expires.
type Token struct {
	AccessToken string
	ExpiresAt   time.Time
}

// TokenCache persists a token across restarts (the caller seals it at rest). Load's false means none is stored.
type TokenCache interface {
	Load(ctx context.Context) (Token, bool)
	Store(ctx context.Context, t Token) error
}

// TokenSource yields an access token to send as a Bearer.
type TokenSource interface {
	Token(ctx context.Context) (string, error)
}

// The OAuth 2.0 client credentials grant's bounds.
const (
	// MaxTokenResponse bounds a token endpoint's answer.
	MaxTokenResponse = 64 << 10
	// DefaultRefreshBefore is how long before its expiry a token is replaced.
	DefaultRefreshBefore = 60 * time.Second
	// defaultExpiresIn is the lifetime assumed when the token endpoint names none (RFC 6749 §5.1 leaves it
	// optional).
	defaultExpiresIn = 3600 * time.Second
	// maxExpiresIn caps a lifetime so an absurd expires_in cannot overflow a time.Duration.
	maxExpiresIn = 365 * 24 * time.Hour
)

// ClientCredentials is an OAuth 2.0 client credentials grant (RFC 6749 §4.4) as a TokenSource. It POSTs
// grant_type=client_credentials (and the Scopes, space-separated) to TokenURL, authenticating the client with HTTP
// Basic over the form-urlencoded ClientID and ClientSecret (§2.3.1), and accepts only a bearer token. A token is
// reused until RefreshBefore (0 means DefaultRefreshBefore) ahead of its expiry by Clock (nil means the system
// clock), then replaced; Cache (optional) keeps it across restarts. Concurrent callers share one fetch.
//
// TokenURL must be https unless AllowInsecureTokenURL is set, which only tests and a local mock agent use. HTTP is
// the caller's egress-guarded client and is required; redirects are never followed and no cookie jar is used.
// The zero value is not usable, and a ClientCredentials must not be copied after its first use.
type ClientCredentials struct {
	TokenURL, ClientID, ClientSecret string
	Scopes                           []string
	HTTP                             *http.Client
	Cache                            TokenCache
	Clock                            Clock
	RefreshBefore                    time.Duration
	AllowInsecureTokenURL            bool

	mu  sync.Mutex
	tok Token
}

// Token returns a valid access token, fetching a new one only when neither memory nor the cache holds one that
// lives beyond the refresh margin. A failed Store is not an error: the token stays in memory.
func (c *ClientCredentials) Token(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if c.fresh(c.tok, now) {
		return c.tok.AccessToken, nil
	}
	if c.Cache != nil {
		if t, ok := c.Cache.Load(ctx); ok && c.fresh(t, now) {
			c.tok = t
			return t.AccessToken, nil
		}
	}
	t, err := c.fetch(ctx, now)
	if err != nil {
		return "", err
	}
	c.tok = t
	if c.Cache != nil {
		_ = c.Cache.Store(ctx, t)
	}
	return t.AccessToken, nil
}

func (c *ClientCredentials) now() time.Time {
	if c.Clock == nil {
		return systemClock{}.Now()
	}
	return c.Clock.Now()
}

func (c *ClientCredentials) fresh(t Token, now time.Time) bool {
	margin := c.RefreshBefore
	if margin <= 0 {
		margin = DefaultRefreshBefore
	}
	return t.AccessToken != "" && now.Before(t.ExpiresAt.Add(-margin))
}

// fetch runs the grant once. The token's lifetime counts from now, taken before the request, so it never
// outlives the server's idea of it.
func (c *ClientCredentials) fetch(ctx context.Context, now time.Time) (Token, error) {
	if c.HTTP == nil {
		return Token{}, errors.New("a2aclient: no HTTP client for the token endpoint")
	}
	if err := c.checkTokenURL(); err != nil {
		return Token{}, err
	}
	form := url.Values{"grant_type": {"client_credentials"}}
	if len(c.Scopes) > 0 {
		form.Set("scope", strings.Join(c.Scopes, " "))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return Token{}, fmt.Errorf("a2aclient: token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.SetBasicAuth(url.QueryEscape(c.ClientID), url.QueryEscape(c.ClientSecret))
	resp, err := noRedirects(c.HTTP).Do(req)
	if err != nil {
		return Token{}, fmt.Errorf("a2aclient: token request: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxTokenResponse+1))
	if err != nil {
		return Token{}, fmt.Errorf("a2aclient: token response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		var body struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(raw, &body)
		return Token{}, &TokenError{HTTPStatus: resp.StatusCode, Code: oauthErrorCode(body.Error)}
	}
	if len(raw) > MaxTokenResponse {
		return Token{}, fmt.Errorf("%w: token response over %d bytes", ErrResponseTooLarge, MaxTokenResponse)
	}
	var body struct {
		AccessToken string          `json:"access_token"`
		TokenType   string          `json:"token_type"`
		ExpiresIn   json.RawMessage `json:"expires_in"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return Token{}, fmt.Errorf("%w: token response is not JSON", ErrInvalidResponse)
	}
	if !strings.EqualFold(body.TokenType, "bearer") {
		return Token{}, fmt.Errorf("%w: token type %q is not bearer", ErrInvalidResponse, clipText(body.TokenType))
	}
	if body.AccessToken == "" || !validHeaderValue(body.AccessToken) {
		return Token{}, fmt.Errorf("%w: empty or malformed access token", ErrInvalidResponse)
	}
	return Token{AccessToken: body.AccessToken, ExpiresAt: now.Add(expiresIn(body.ExpiresIn))}, nil
}

func (c *ClientCredentials) checkTokenURL() error {
	u, err := url.Parse(c.TokenURL)
	if err != nil || u.Host == "" || u.User != nil {
		return fmt.Errorf("a2aclient: token URL is not an absolute URL without user info")
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		if c.AllowInsecureTokenURL {
			return nil
		}
	}
	return ErrInsecureTokenURL
}

// expiresIn reads expires_in, a number of seconds (some servers send it as a string). Absent, zero or negative
// means defaultExpiresIn.
func expiresIn(raw json.RawMessage) time.Duration {
	s := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	n, err := strconv.ParseFloat(s, 64)
	if err != nil || n <= 0 {
		return defaultExpiresIn
	}
	if n >= maxExpiresIn.Seconds() {
		return maxExpiresIn
	}
	return time.Duration(n * float64(time.Second))
}

// oauthErrorCode keeps an RFC 6749 §5.2 error code (printable ASCII, short) and drops anything else.
func oauthErrorCode(s string) string {
	if len(s) > 64 {
		return ""
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e || s[i] == '"' || s[i] == '\\' {
			return ""
		}
	}
	return s
}

// noRedirects is c without redirects and without a cookie jar: an RPC or a token request reports a 3xx instead of
// following it, and carries no cookie but one a credential adds.
func noRedirects(c *http.Client) *http.Client {
	cp := *c
	cp.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	cp.Jar = nil
	return &cp
}
