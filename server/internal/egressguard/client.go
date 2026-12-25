package egressguard

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// defaultTimeout limits a whole request when Options.Timeout is zero.
const defaultTimeout = 15 * time.Second

// Options configure Client, DialContext and CheckURL. The zero value is PublicOnly, a 15-second limit, no redirect
// followed, the system's roots and resolver.
type Options struct {
	// Policy is what a connection may reach; "" or an unknown value is PublicOnly.
	Policy Policy
	// Timeout limits a whole request, redirects and reading the body included; 0 is 15 seconds.
	Timeout time.Duration
	// MaxRedirects is how many redirects a request follows; at 0 (or below) a 3xx answer is an error wrapping
	// ErrRedirect.
	MaxRedirects int
	// SameOrigin keeps every redirect on the scheme, host and port of the first request.
	SameOrigin bool
	// RequireHTTPS refuses http:// for the first request and for every redirect.
	RequireHTTPS bool
	// AllowLoopbackHTTP permits http:// when RequireHTTPS is set and Policy is AllowLoopback, strictly for parsed
	// loopback hosts (localhost, canonical 127.0.0.0/8, or ::1) whose dialed IPs are all loopback.
	AllowLoopbackHTTP bool
	// RootCAs replace the system's roots; only tests set them (httptest.NewTLSServer's certificate).
	RootCAs *x509.CertPool
	// Lookup resolves a name; only tests set it. nil is net.DefaultResolver.
	Lookup func(ctx context.Context, host string) ([]net.IP, error)

	// dial connects to a checked address literal; only this package's tests set it. nil is a net.Dialer.
	dial func(ctx context.Context, network, addr string) (net.Conn, error)
}

func (o Options) withDefaults() Options {
	if !o.Policy.Valid() {
		o.Policy = PublicOnly
	}
	if o.Timeout <= 0 {
		o.Timeout = defaultTimeout
	}
	o.MaxRedirects = max(o.MaxRedirects, 0)
	if o.Lookup == nil {
		o.Lookup = systemLookup
	}
	if o.dial == nil {
		o.dial = (&net.Dialer{Timeout: o.Timeout}).DialContext
	}
	return o
}

func systemLookup(ctx context.Context, host string) ([]net.IP, error) {
	found, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	ips := make([]net.IP, len(found))
	for i, a := range found {
		ips[i] = a.IP
	}
	return ips, nil
}

// Client is an http.Client that reaches only what o allows. Its connections go to checked addresses (DialContext);
// it uses no proxy (a proxy would resolve the name itself) and no cookie jar; TLS is 1.2 or later and is verified
// against the URL's host name; every request URL, a redirect's included, passes CheckURL's checks; and redirects
// follow o's MaxRedirects, SameOrigin and RequireHTTPS.
func Client(o Options) *http.Client {
	o = o.withDefaults()
	next := &http.Transport{
		Proxy:                  nil,
		DialContext:            DialContext(o),
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: o.RootCAs},
		ForceAttemptHTTP2:      true,
		TLSHandshakeTimeout:    min(10*time.Second, o.Timeout),
		IdleConnTimeout:        90 * time.Second,
		MaxIdleConns:           16,
		ExpectContinueTimeout:  time.Second,
		MaxResponseHeaderBytes: 1 << 20,
	}
	return &http.Client{Transport: &transport{o: o, next: next}, CheckRedirect: o.checkRedirect, Timeout: o.Timeout}
}

// transport checks every request's URL, a redirect's included, before the guarded http.Transport sends it.
type transport struct {
	o    Options
	next *http.Transport
}

type loopbackOnlyKey struct{}

func (t *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := t.o.checkTarget(req.URL); err != nil {
		if req.Body != nil {
			_ = req.Body.Close() // a RoundTripper closes the body, on an error too
		}
		return nil, err
	}
	if t.o.RequireHTTPS && t.o.AllowLoopbackHTTP && strings.EqualFold(req.URL.Scheme, "http") {
		req = req.Clone(context.WithValue(req.Context(), loopbackOnlyKey{}, true))
	}
	return t.next.RoundTrip(req)
}

// CloseIdleConnections lets http.Client.CloseIdleConnections reach the pool.
func (t *transport) CloseIdleConnections() { t.next.CloseIdleConnections() }

// checkRedirect is the Client's CheckRedirect: the address of the next URL's host is checked when it is dialled.
func (o Options) checkRedirect(next *http.Request, via []*http.Request) error {
	switch {
	case len(via) > o.MaxRedirects && o.MaxRedirects == 0:
		return fmt.Errorf("%w: redirects are not followed", ErrRedirect)
	case len(via) > o.MaxRedirects:
		return fmt.Errorf("%w: more than %d redirects", ErrRedirect, o.MaxRedirects)
	}
	if why := o.urlProblem(next.URL); why != "" {
		return fmt.Errorf("%w: %s", ErrRedirect, why)
	}
	if from, to := Origin(via[0].URL), Origin(next.URL); o.SameOrigin && from != to {
		return fmt.Errorf("%w: %s leaves the origin %s", ErrRedirect, to, from)
	}
	return nil
}

// DialContext returns a dial function for an http.Transport. It resolves addr's host once (an address literal is not
// resolved), checks every address against o.Policy and connects to the allowed ones in turn, each by its literal, so
// nothing resolves the name again for this connection. Refused addresses are skipped; when no address is left the
// error wraps ErrRefused. Only tcp, tcp4 and tcp6 are dialled.
func DialContext(o Options) func(ctx context.Context, network, addr string) (net.Conn, error) {
	o = o.withDefaults()
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		switch network {
		case "tcp", "tcp4", "tcp6":
		default:
			return nil, fmt.Errorf("%w: network %q", ErrRefused, network)
		}
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("egressguard: %w", err)
		}
		ips, literal, err := o.resolve(ctx, host)
		if err != nil {
			return nil, err
		}
		loopbackOnly, _ := ctx.Value(loopbackOnlyKey{}).(bool)
		var refused []string
		var dialErr error
		for _, ip := range ips {
			if network == "tcp4" && ip.To4() == nil || network == "tcp6" && ip.To4() != nil {
				continue
			}
			if loopbackOnly && !ip.IsLoopback() {
				refused = append(refused, "non-loopback address "+ip.String())
				continue
			}
			if why := Refused(ip, o.Policy); why != "" {
				refused = append(refused, why+" address "+ip.String())
				continue
			}
			conn, err := o.dial(ctx, network, net.JoinHostPort(ip.String(), port))
			if err == nil {
				return conn, nil
			}
			if dialErr == nil {
				dialErr = err
			}
			if ctx.Err() != nil {
				break
			}
		}
		switch {
		case dialErr != nil:
			return nil, dialErr
		case len(refused) > 0 && literal:
			return nil, fmt.Errorf("%w: %s", ErrRefused, refused[0])
		case len(refused) > 0:
			return nil, fmt.Errorf("%w: %s resolves to %s", ErrRefused, host, strings.Join(refused, ", "))
		}
		return nil, fmt.Errorf("egressguard: %s has no address to dial over %s", host, network)
	}
}

// resolve is host's addresses: an address literal as it is (literal true), a name through o.Lookup.
func (o Options) resolve(ctx context.Context, host string) ([]net.IP, bool, error) {
	if host == "" {
		return nil, false, fmt.Errorf("%w: no host", ErrRefused)
	}
	if a, err := netip.ParseAddr(host); err == nil {
		return []net.IP{a.WithZone("").AsSlice()}, true, nil
	}
	ips, err := o.Lookup(ctx, host)
	return ips, false, err
}

// CheckURL parses raw and checks it before any request: an absolute http or https URL (https only with
// RequireHTTPS) that names a host, carries no credentials, no white space or control characters, a port from 1 to
// 65535 if any, and whose host, when it is an address literal, is allowed under o.Policy. A host whose last label is
// a number but that is no canonical address literal ("127.1", "2130706433", "0x7f.1") is refused: no top-level
// domain is numeric, and resolvers read such names as IPv4 addresses. Errors wrap ErrRefused and do not repeat raw.
func CheckURL(raw string, o Options) (*url.URL, error) {
	o = o.withDefaults()
	if strings.ContainsFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return nil, fmt.Errorf("%w: the URL contains white space or control characters", ErrRefused)
	}
	u, err := url.Parse(raw)
	if err != nil {
		var parse *url.Error
		if errors.As(err, &parse) {
			err = parse.Err // the url.Error repeats raw, credentials included
		}
		return nil, fmt.Errorf("%w: not a URL: %v", ErrRefused, err)
	}
	if !u.IsAbs() {
		return nil, fmt.Errorf("%w: not an absolute URL", ErrRefused)
	}
	if err := o.checkTarget(u); err != nil {
		return nil, err
	}
	return u, nil
}

// checkTarget checks a request's URL: urlProblem, then the address when the host is an address literal.
func (o Options) checkTarget(u *url.URL) error {
	if why := o.urlProblem(u); why != "" {
		return fmt.Errorf("%w: %s", ErrRefused, why)
	}
	if a, err := netip.ParseAddr(u.Hostname()); err == nil {
		a = a.WithZone("")
		if why := Refused(a.AsSlice(), o.Policy); why != "" {
			return fmt.Errorf("%w: %s address %s", ErrRefused, why, a)
		}
	}
	return nil
}

// urlProblem says what is wrong with u as a request's target, "" when nothing is; the address is not checked.
func (o Options) urlProblem(u *url.URL) string {
	if u == nil {
		return "no URL"
	}
	scheme := strings.ToLower(u.Scheme)
	host := u.Hostname()
	switch {
	case scheme != "http" && scheme != "https":
		return fmt.Sprintf("the scheme %q is not http or https", u.Scheme)
	case u.Opaque != "":
		return "the URL is not hierarchical"
	case u.User != nil:
		return "the URL carries credentials"
	case host == "":
		return "the URL names no host"
	case o.RequireHTTPS && scheme != "https" && !o.allowsLoopbackHTTP(host):
		return "the URL is not https"
	case numericName(host):
		return fmt.Sprintf("the host %q is a number but no canonical IP address", host)
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
			return "the port is not from 1 to 65535"
		}
	}
	return ""
}

// numericName says whether host is no address literal yet ends in a numeric label, decimal or 0x hexadecimal.
func numericName(host string) bool {
	if _, err := netip.ParseAddr(host); err == nil {
		return false
	}
	label := strings.ToLower(strings.TrimSuffix(host, "."))
	if i := strings.LastIndexByte(label, '.'); i >= 0 {
		label = label[i+1:]
	}
	if label == "" {
		return false
	}
	digits := "0123456789"
	if rest, ok := strings.CutPrefix(label, "0x"); ok {
		label, digits = rest, "0123456789abcdef"
	}
	return strings.Trim(label, digits) == ""
}

func (o Options) allowsLoopbackHTTP(host string) bool {
	return o.AllowLoopbackHTTP && o.Policy == AllowLoopback && IsLoopbackHost(host)
}

var ipv6Loopback = netip.MustParseAddr("::1")

// IsLoopbackHost reports whether host is an explicit loopback target: exact "localhost" (case-insensitive),
// a canonical IPv4 loopback address (127.0.0.0/8), or canonical IPv6 loopback (::1) without a zone.
// Shorthand numeric hosts (127.1), IPv4-mapped IPv6 (::ffff:127.0.0.1), subdomains (a.localhost, localhost.evil),
// and all non-loopback hosts return false.
func IsLoopbackHost(host string) bool {
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	a, err := netip.ParseAddr(host)
	if err != nil || a.Zone() != "" {
		return false
	}
	return (a.Is4() && a.IsLoopback()) || a == ipv6Loopback
}

// IsLoopbackURL reports whether raw is a well-formed absolute http(s) URL without credentials whose host
// satisfies IsLoopbackHost.
func IsLoopbackURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || !u.IsAbs() || u.Opaque != "" || u.User != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	return (scheme == "http" || scheme == "https") && IsLoopbackHost(u.Hostname())
}

// Origin is u's scheme, host and port in lower case ("https://host:8443"), the scheme's default port (80 for http, 443
// for https) left out and an IPv6 host in brackets; "" for nil.
func Origin(u *url.URL) string {
	if u == nil {
		return ""
	}
	scheme, host, port := strings.ToLower(u.Scheme), strings.ToLower(u.Hostname()), u.Port()
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if n, err := strconv.Atoi(port); err == nil {
		port = strconv.Itoa(n)
	}
	if port == "" || scheme == "http" && port == "80" || scheme == "https" && port == "443" {
		return scheme + "://" + host
	}
	return scheme + "://" + host + ":" + port
}
