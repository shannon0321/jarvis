// Package a2acard discovers an A2A v1.0 Agent Card and defends against a poisoned one: it fetches the card with no
// credentials and within bounds (Fetch, WellKnownURL), refuses a malformed or oversized one and removes hidden
// characters from what a person or a model reads (Parse, CleanText, Sanitize), fingerprints the card and its
// security-critical parts so that a later change to them is noticed (Canonicalize, CardSHA256, SecuritySHA256,
// SecurityDiff), and verifies its JWS signatures against a key it has a reason to trust (Verify, Thumbprint).
//
// It is a platform package: the caller passes the *http.Client (an egressguard client) and a KeyResolver; the
// package keeps no state.
package a2acard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/a2awire"
	"github.com/shannon0321/jarvis/server/internal/egressguard"
)

// The bounds on a card.
const (
	MaxCardBytes = 64 << 10 // the largest card read or parsed
	MaxDepth     = 16       // the deepest nesting of objects and arrays (the card object itself is 1)
	MaxSkills    = 64       // the most skills a card may list
	MaxRedirects = 3        // the most redirects a card fetch follows
)

// The errors a card is refused with (wrapped: match with errors.Is).
var (
	ErrTooLarge = errors.New("a2acard: agent card larger than 64 KiB")
	ErrInvalid  = errors.New("a2acard: invalid agent card")
)

// The warnings Parse reports about a card it accepts.
const (
	WarnAPIKeyInQuery           = "api_key_in_query"             // an apiKey scheme puts the key in the URL's query
	WarnDeprecatedFlowPrefix    = "deprecated_oauth_flow:"       // + implicit | password: never run
	WarnUnsupportedFlowPrefix   = "unsupported_oauth_flow:"      // + authorizationCode | deviceCode | unknown
	WarnUnsupportedSchemePrefix = "unsupported_scheme:"          // + openIdConnect | mtls
	WarnUnknownScheme           = "unknown_scheme"               // a security scheme of none of the known kinds
	WarnUnsupportedHTTPAuth     = "unsupported_http_auth"        // an httpAuth scheme other than Bearer or Basic
	WarnUnsupportedAPIKeyPlace  = "unsupported_api_key_location" // an apiKey location other than header, cookie, query
	WarnInsecureTokenURL        = "insecure_token_url"           // a client credentials token URL that is not https
	WarnUnknownSchemeReference  = "unknown_scheme_reference"     // a security requirement names an undeclared scheme
	WarnNoSupportedBinding      = "no_supported_binding"         // no interface Persona speaks (JSONRPC/HTTP+JSON 1.x)
	WarnInsecureInterface       = "insecure_interface"           // an http:// interface (accepted only with allowHTTP)
	WarnHiddenCharacters        = "hidden_characters"            // controls, bidi or zero-width characters were removed
)

// Fetch GETs the card at cardURL and returns its bytes. It sends no credentials: no Authorization header, no cookie
// (the client's cookie jar is not used), no userinfo, initially or on a redirect. It follows at most MaxRedirects
// redirects, reads at most MaxCardBytes (more is ErrTooLarge), and requires a 200 answer whose body is one JSON
// object. c must be an egressguard client (same-origin redirects, https only) built by the caller.
func Fetch(ctx context.Context, c *http.Client, cardURL string) ([]byte, error) {
	if c == nil {
		return nil, errors.New("a2acard: fetch: no HTTP client")
	}
	u, err := url.Parse(cardURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, fmt.Errorf("a2acard: fetch: %q is not an absolute http(s) URL", cardURL)
	}
	if u.User != nil {
		return nil, errors.New("a2acard: fetch: the card URL must not carry credentials")
	}
	client := *c
	client.Jar = nil
	next := c.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > MaxRedirects {
			return fmt.Errorf("a2acard: fetch: more than %d redirects", MaxRedirects)
		}
		if req.URL.User != nil {
			return errors.New("a2acard: fetch: a redirect carries credentials")
		}
		req.Header.Del("Authorization")
		req.Header.Del("Cookie")
		if next != nil {
			return next(req, via)
		}
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("a2acard: fetch: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("a2acard: fetch: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("a2acard: fetch: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxCardBytes+1))
	if err != nil {
		return nil, fmt.Errorf("a2acard: fetch: %w", err)
	}
	if len(body) > MaxCardBytes {
		return nil, ErrTooLarge
	}
	if !isJSONObject(body) {
		return nil, fmt.Errorf("%w: the answer is not a JSON object", ErrInvalid)
	}
	return body, nil
}

func isJSONObject(b []byte) bool {
	t := strings.TrimLeft(string(b), " \t\r\n")
	return strings.HasPrefix(t, "{") && json.Valid(b)
}

// WellKnownURL turns what an owner typed into the URL of the agent's public card: a bare host or any URL on the host
// becomes <scheme>://host[:port]/.well-known/agent-card.json, and a URL whose path already ends in ".json" is kept
// (without its fragment). A bare host gets https; an explicit http:// is kept so that the caller's https-only client
// refuses it visibly instead of reaching another origin.
func WellKnownURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("a2acard: empty agent URL")
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", fmt.Errorf("a2acard: agent URL: %w", err)
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return "", fmt.Errorf("a2acard: agent URL: scheme %q is not http(s)", u.Scheme)
	}
	if u.User != nil {
		return "", errors.New("a2acard: agent URL must not carry credentials")
	}
	if u.Hostname() == "" {
		return "", errors.New("a2acard: agent URL has no host")
	}
	u.Host = strings.ToLower(u.Host)
	u.Fragment, u.RawFragment = "", ""
	if strings.HasSuffix(strings.ToLower(u.Path), ".json") {
		return u.String(), nil
	}
	return (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: a2awire.WellKnownCardPath}).String(), nil
}

// Parse reads a card. It refuses (ErrTooLarge, ErrInvalid) a card larger than MaxCardBytes, nested deeper than
// MaxDepth, with duplicate keys, invalid UTF-8 or lone surrogates, more than MaxSkills skills, no name, no
// supportedInterfaces, or an interface without a protocolBinding or whose url is not an absolute https URL (http is
// accepted only with allowHTTP) without credentials or hidden characters. It returns the card Sanitize cleaned and
// the sorted warning codes (Warn*) about what Persona will not use.
func Parse(raw []byte, allowHTTP bool) (a2awire.AgentCard, []string, error) {
	var card a2awire.AgentCard
	if len(raw) > MaxCardBytes {
		return card, nil, ErrTooLarge
	}
	v, err := decodeStrict(raw, MaxDepth)
	if err != nil {
		return card, nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if _, ok := v.(map[string]any); !ok {
		return card, nil, fmt.Errorf("%w: not a JSON object", ErrInvalid)
	}
	if err := json.Unmarshal(raw, &card); err != nil {
		return a2awire.AgentCard{}, nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if len(card.Skills) > MaxSkills {
		return a2awire.AgentCard{}, nil, fmt.Errorf("%w: %d skills, at most %d", ErrInvalid, len(card.Skills), MaxSkills)
	}

	var warn []string
	add := func(code string) {
		if !slices.Contains(warn, code) {
			warn = append(warn, code)
		}
	}
	card, changed := sanitize(card)
	if changed || slices.ContainsFunc(card.Skills, func(s a2awire.AgentSkill) bool { return CleanText(s.ID) != s.ID }) {
		add(WarnHiddenCharacters)
	}
	if strings.TrimSpace(card.Name) == "" {
		return a2awire.AgentCard{}, nil, fmt.Errorf("%w: name is required", ErrInvalid)
	}
	if len(card.SupportedInterfaces) == 0 {
		return a2awire.AgentCard{}, nil, fmt.Errorf("%w: supportedInterfaces is required", ErrInvalid)
	}
	supported := false
	for i, in := range card.SupportedInterfaces {
		if strings.TrimSpace(in.ProtocolBinding) == "" {
			return a2awire.AgentCard{}, nil, fmt.Errorf("%w: interface %d has no protocolBinding", ErrInvalid, i)
		}
		insecure, err := checkInterfaceURL(in.URL, allowHTTP)
		if err != nil {
			return a2awire.AgentCard{}, nil, fmt.Errorf("%w: interface %d: %v", ErrInvalid, i, err)
		}
		if insecure {
			add(WarnInsecureInterface)
		}
		supported = supported || SupportedInterface(in)
	}
	if !supported {
		add(WarnNoSupportedBinding)
	}
	for _, s := range card.SecuritySchemes {
		for _, w := range schemeWarnings(s) {
			add(w)
		}
	}
	reqs := slices.Clone(card.SecurityRequirements)
	for _, s := range card.Skills {
		reqs = append(reqs, s.SecurityRequirements...)
	}
	for _, r := range reqs {
		for name := range r.Schemes {
			if _, ok := card.SecuritySchemes[name]; !ok {
				add(WarnUnknownSchemeReference)
			}
		}
	}
	slices.Sort(warn)
	return card, warn, nil
}

// checkInterfaceURL accepts an absolute https URL (or http when allowHTTP or for explicit loopback hosts,
// reported as insecure) with a host, without credentials, and without a character CleanText would remove.
func checkInterfaceURL(raw string, allowHTTP bool) (insecure bool, err error) {
	if CleanText(raw) != raw {
		return false, errors.New("url contains hidden characters")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false, fmt.Errorf("url: %v", err)
	}
	if u.Hostname() == "" {
		return false, fmt.Errorf("url %q has no host", raw)
	}
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && (allowHTTP || egressguard.IsLoopbackHost(u.Hostname())):
		insecure = true
	default:
		return false, fmt.Errorf("url %q is not an absolute https URL", raw)
	}
	if u.User != nil {
		return false, errors.New("url must not carry credentials")
	}
	return insecure, nil
}

// SupportedInterface reports whether Persona's standard A2A client can talk to the interface: protocolBinding
// JSONRPC or HTTP+JSON, and protocolVersion 1.x (or unset).
func SupportedInterface(in a2awire.AgentInterface) bool {
	if in.ProtocolBinding != a2awire.ProtocolJSONRPC && in.ProtocolBinding != a2awire.ProtocolHTTPJSON {
		return false
	}
	v := strings.TrimSpace(in.ProtocolVersion)
	major, _, _ := strings.Cut(v, ".")
	return v == "" || major == "1"
}

// schemeWarnings are the warnings about one security scheme.
func schemeWarnings(s a2awire.SecurityScheme) []string {
	switch s.Kind() {
	case a2awire.SchemeAPIKey:
		switch s.APIKey.Location {
		case a2awire.APIKeyQuery:
			return []string{WarnAPIKeyInQuery}
		case a2awire.APIKeyHeader, a2awire.APIKeyCookie:
			return nil
		}
		return []string{WarnUnsupportedAPIKeyPlace}
	case a2awire.SchemeHTTPAuth:
		if s.HTTPAuth.IsBearer() || s.HTTPAuth.IsBasic() {
			return nil
		}
		return []string{WarnUnsupportedHTTPAuth}
	case a2awire.SchemeOAuth2:
		f := s.OAuth2.Flows
		var w []string
		if len(f.Implicit) > 0 {
			w = append(w, WarnDeprecatedFlowPrefix+a2awire.FlowImplicit)
		}
		if len(f.Password) > 0 {
			w = append(w, WarnDeprecatedFlowPrefix+a2awire.FlowPassword)
		}
		if f.AuthorizationCode != nil {
			w = append(w, WarnUnsupportedFlowPrefix+a2awire.FlowAuthorizationCode)
		}
		if f.DeviceCode != nil {
			w = append(w, WarnUnsupportedFlowPrefix+a2awire.FlowDeviceCode)
		}
		if cc := f.ClientCredentials; cc != nil {
			if u, err := url.Parse(cc.TokenURL); err != nil || u.Scheme != "https" || u.Host == "" {
				w = append(w, WarnInsecureTokenURL)
			}
		} else if len(w) == 0 {
			w = append(w, WarnUnsupportedFlowPrefix+"unknown")
		}
		return w
	case a2awire.SchemeOpenIDConnect:
		return []string{WarnUnsupportedSchemePrefix + a2awire.SchemeOpenIDConnect}
	case a2awire.SchemeMTLS:
		return []string{WarnUnsupportedSchemePrefix + a2awire.SchemeMTLS}
	}
	return []string{WarnUnknownScheme}
}

// CleanText removes what can hide or reorder text from the person or model reading it: C0 and C1 controls (but
// not \n and \t), DEL, the Unicode bidi controls (U+202A–U+202E, U+2066–U+2069, U+200E, U+200F, U+061C), the
// zero-width characters (U+200B–U+200D, U+2060, U+FEFF, U+180E), every other format (Cf) character (soft hyphen,
// invisible operators, tag characters…), and bytes that are not UTF-8. Nothing else changes.
func CleanText(s string) string {
	if strings.IndexFunc(s, removed) < 0 && utf8.ValidString(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if !(r == utf8.RuneError && size == 1) && !removed(r) {
			b.WriteString(s[i : i+size])
		}
		i += size
	}
	return b.String()
}

// removed reports whether CleanText drops r.
func removed(r rune) bool {
	switch {
	case r == '\n' || r == '\t':
		return false
	case r < 0x20, r >= 0x7F && r <= 0x9F:
		return true
	case r == 0x061C, r == 0x200E, r == 0x200F, r >= 0x202A && r <= 0x202E, r >= 0x2066 && r <= 0x2069:
		return true
	case r >= 0x200B && r <= 0x200D, r == 0x2060, r == 0xFEFF, r == 0x180E:
		return true
	}
	return r > 0x7F && unicode.Is(unicode.Cf, r)
}

// Sanitize returns the card with CleanText applied to every human-readable string: name, description, version,
// provider organization, skill names, descriptions, tags and examples, extension and security scheme descriptions.
// Identifiers, URLs and modes are left as they are (Parse refuses an interface URL with hidden characters). The
// card passed in is not modified.
func Sanitize(c a2awire.AgentCard) a2awire.AgentCard {
	c, _ = sanitize(c)
	return c
}

// sanitize is Sanitize, and whether it changed anything.
func sanitize(c a2awire.AgentCard) (a2awire.AgentCard, bool) {
	changed := false
	clean := func(s string) string {
		t := CleanText(s)
		changed = changed || t != s
		return t
	}
	cleanList := func(l []string) []string {
		if l == nil {
			return nil
		}
		out := make([]string, len(l))
		for i, s := range l {
			out[i] = clean(s)
		}
		return out
	}
	c.Name = clean(c.Name)
	c.Description = clean(c.Description)
	c.Version = clean(c.Version)
	if c.Provider != nil {
		p := *c.Provider
		p.Organization = clean(p.Organization)
		c.Provider = &p
	}
	if c.Skills != nil {
		skills := make([]a2awire.AgentSkill, len(c.Skills))
		for i, s := range c.Skills {
			s.Name = clean(s.Name)
			s.Description = clean(s.Description)
			s.Tags = cleanList(s.Tags)
			s.Examples = cleanList(s.Examples)
			skills[i] = s
		}
		c.Skills = skills
	}
	if c.Capabilities.Extensions != nil {
		exts := make([]a2awire.AgentExtension, len(c.Capabilities.Extensions))
		for i, e := range c.Capabilities.Extensions {
			e.Description = clean(e.Description)
			exts[i] = e
		}
		c.Capabilities.Extensions = exts
	}
	if c.SecuritySchemes != nil {
		schemes := make(map[string]a2awire.SecurityScheme, len(c.SecuritySchemes))
		for name, s := range c.SecuritySchemes {
			if s.APIKey != nil {
				v := *s.APIKey
				v.Description = clean(v.Description)
				s.APIKey = &v
			}
			if s.HTTPAuth != nil {
				v := *s.HTTPAuth
				v.Description = clean(v.Description)
				s.HTTPAuth = &v
			}
			if s.OAuth2 != nil {
				v := *s.OAuth2
				v.Description = clean(v.Description)
				s.OAuth2 = &v
			}
			if s.OpenIDConnect != nil {
				v := *s.OpenIDConnect
				v.Description = clean(v.Description)
				s.OpenIDConnect = &v
			}
			if s.MTLS != nil {
				v := *s.MTLS
				v.Description = clean(v.Description)
				s.MTLS = &v
			}
			schemes[name] = s
		}
		c.SecuritySchemes = schemes
	}
	return c, changed
}
