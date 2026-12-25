package acceptance

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/shannon0321/jarvis/server/internal/egressguard"
)

// The limits of an http check.
const (
	HTTPTimeout   = 10 * time.Second
	MostRedirects = 3
	MostBody      = 64 << 10
)

// HTTP is the GET an http check makes: http and https only, no credentials, no custom headers, no proxy, a time limit,
// at most MostRedirects redirects and MostBody bytes of the body. A zero Timeout means the limit above. Every
// connection, a redirect's included, is an egressguard connection under its AllowPrivate policy: it goes to an address
// checked after the name was resolved; loopback, link-local (the cloud metadata address), unspecified, multicast and
// reserved addresses, IPv4 and IPv6, are refused; private ranges are not.
type HTTP struct {
	Timeout time.Duration

	// Only tests set these (a test of this package; no setting reaches them): loopback is let through for an httptest
	// server (egressguard's AllowLoopback), and lookup stands in for the resolver.
	testLoopback bool
	lookup       func(ctx context.Context, host string) ([]net.IP, error)
}

// Refused says why the hub's own request may not go to ip, "" when it may: egressguard's AllowPrivate policy.
func Refused(ip net.IP) string { return egressguard.Refused(ip, egressguard.AllowPrivate) }

// Fetch GETs target.
func (h HTTP) Fetch(ctx context.Context, target string) (Page, error) {
	if _, err := ParseHTTP(target); err != nil {
		return Page{}, err
	}
	timeout := h.Timeout
	if timeout <= 0 {
		timeout = HTTPTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	policy := egressguard.AllowPrivate
	if h.testLoopback {
		policy = egressguard.AllowLoopback
	}
	client := egressguard.Client(egressguard.Options{Policy: policy, Timeout: timeout, MaxRedirects: MostRedirects, Lookup: h.lookup})
	client.Transport = ownConnection{client.Transport}
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return Page{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		var failed *url.Error
		if errors.As(err, &failed) {
			err = failed.Err
		}
		return Page{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, MostBody))
	if err != nil {
		return Page{}, err
	}
	return Page{Status: resp.StatusCode, Body: body}, nil
}

// ownConnection gives every request, a redirect's included, a connection of its own that closes after it: each one
// resolves its name and checks the address again, as a check did before it went through egressguard.
type ownConnection struct{ next http.RoundTripper }

func (o ownConnection) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Close = true
	return o.next.RoundTrip(req)
}

func (o ownConnection) CloseIdleConnections() {
	if c, ok := o.next.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}
