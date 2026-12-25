package a2aclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"

	"golang.org/x/net/publicsuffix"
)

// The kinds of credential.
const (
	KindBearer                  = "bearer"
	KindBasic                   = "basic"
	KindAPIKey                  = "api_key"
	KindOAuth2ClientCredentials = "oauth2_client_credentials"
)

// The places an API key goes (APIKeyIn), as an apiKey security scheme names them.
const (
	APIKeyInHeader = "header"
	APIKeyInCookie = "cookie"
	APIKeyInQuery  = "query"
)

// Credential is a resolved secret bound to one peer, one of its security schemes and one interface origin. Kind
// says how it travels: KindBearer (Authorization: Bearer Secret), KindBasic (Username and Secret as the password),
// KindAPIKey (Secret under APIKeyName in the header, cookie or query APIKeyIn names) or KindOAuth2ClientCredentials
// (Tokens' access token as a Bearer).
type Credential struct {
	PeerID, SchemeID, Origin, Kind string
	Secret                         string
	Username                       string
	APIKeyIn, APIKeyName           string
	Tokens                         TokenSource
}

// Apply authenticates req, but only when Origin(req.URL) is exactly c.Origin: for any other origin it attaches
// nothing, fetches no token and returns ErrOriginMismatch, so a secret never reaches a host it was not given for.
func (c Credential) Apply(ctx context.Context, req *http.Request) error {
	if req == nil || req.URL == nil {
		return errors.New("a2aclient: no request to authenticate")
	}
	if o := Origin(req.URL); o == "" || o != c.Origin {
		return ErrOriginMismatch
	}
	switch c.Kind {
	case KindBearer:
		if c.Secret == "" || !validHeaderValue(c.Secret) {
			return c.invalid("an empty or malformed token")
		}
		req.Header.Set("Authorization", "Bearer "+c.Secret)
	case KindBasic:
		if c.Username == "" || strings.Contains(c.Username, ":") || !validHeaderValue(c.Username) ||
			!validHeaderValue(c.Secret) {
			return c.invalid("a malformed user name or password")
		}
		req.SetBasicAuth(c.Username, c.Secret)
	case KindAPIKey:
		return c.applyAPIKey(req)
	case KindOAuth2ClientCredentials:
		if c.Tokens == nil {
			return c.invalid("no token source")
		}
		tok, err := c.Tokens.Token(ctx)
		if err != nil {
			return err
		}
		if tok == "" || !validHeaderValue(tok) {
			return c.invalid("an empty or malformed access token")
		}
		req.Header.Set("Authorization", "Bearer "+tok)
	default:
		return c.invalid(fmt.Sprintf("unknown kind %q", c.Kind))
	}
	return nil
}

func (c Credential) applyAPIKey(req *http.Request) error {
	if c.Secret == "" {
		return c.invalid("an empty key")
	}
	switch c.APIKeyIn {
	case APIKeyInHeader:
		if !validToken(c.APIKeyName) || !validHeaderValue(c.Secret) {
			return c.invalid("a malformed header name or key")
		}
		req.Header.Set(c.APIKeyName, c.Secret)
	case APIKeyInCookie:
		cookie := &http.Cookie{Name: c.APIKeyName, Value: c.Secret}
		if err := cookie.Valid(); err != nil {
			return c.invalid("a malformed cookie name or key")
		}
		req.AddCookie(cookie)
	case APIKeyInQuery:
		if c.APIKeyName == "" {
			return c.invalid("an empty query parameter name")
		}
		q := req.URL.Query()
		q.Set(c.APIKeyName, c.Secret)
		req.URL.RawQuery = q.Encode()
	default:
		return c.invalid(fmt.Sprintf("unknown api key location %q", c.APIKeyIn))
	}
	return nil
}

// invalid names the credential by peer and scheme, never by its secret.
func (c Credential) invalid(what string) error {
	return fmt.Errorf("a2aclient: credential %s/%s has %s", c.PeerID, c.SchemeID, what)
}

// Fingerprint identifies a secret to a person without revealing it: the first 8 hex characters of its SHA-256.
func Fingerprint(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:4])
}

// Origin is the form Credential.Origin takes: "scheme://host[:port]" in lower case, the scheme's default port
// elided, an IPv6 host in brackets. It is "" for anything but an absolute http or https URL with a host.
func Origin(u *url.URL) string {
	if u == nil {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return ""
	}
	port := u.Port()
	if scheme == "http" && port == "80" || scheme == "https" && port == "443" {
		port = ""
	}
	if port != "" {
		return scheme + "://" + net.JoinHostPort(host, port)
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return scheme + "://" + host
}

// SameSite reports whether two URLs are on the same site: the same registrable domain (public suffix plus one
// label, private suffixes such as github.io included), or for an IP literal, localhost or a single-label host,
// the very same host. Scheme and port do not matter; a URL that does not parse is on no site.
func SameSite(a, b string) bool {
	ha, hb := siteHost(a), siteHost(b)
	if ha == "" || hb == "" {
		return false
	}
	if net.ParseIP(ha) != nil || net.ParseIP(hb) != nil || !strings.Contains(ha, ".") || !strings.Contains(hb, ".") ||
		ha == "localhost" || strings.HasSuffix(ha, ".localhost") {
		return ha == hb
	}
	sa, errA := publicsuffix.EffectiveTLDPlusOne(ha)
	sb, errB := publicsuffix.EffectiveTLDPlusOne(hb)
	if errA != nil || errB != nil {
		return ha == hb
	}
	return sa == sb
}

func siteHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		return ""
	}
	return strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
}

// validToken reports whether s is an HTTP token (RFC 9110 §5.6.2), the syntax of a header name.
func validToken(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0:
		default:
			return false
		}
	}
	return true
}

// validHeaderValue reports whether s can travel in a header field: no control characters (so no CR or LF).
func validHeaderValue(s string) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i]; c < 0x20 && c != '\t' || c == 0x7f {
			return false
		}
	}
	return true
}
