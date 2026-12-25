package egressguard

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// pipeDial is a dial hook that records the addresses it is asked for and answers with one end of a pipe.
type pipeDial struct {
	mu   sync.Mutex
	addr []string
	fail map[string]bool // addresses whose dial fails
}

func (d *pipeDial) dial(_ context.Context, _, addr string) (net.Conn, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.addr = append(d.addr, addr)
	if d.fail[addr] {
		return nil, errors.New("connection refused by the test")
	}
	conn, peer := net.Pipe()
	_ = peer.Close()
	return conn, nil
}

func (d *pipeDial) dialled() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.addr)
}

func ips(s ...string) []net.IP {
	out := make([]net.IP, len(s))
	for i, a := range s {
		out[i] = net.ParseIP(a)
	}
	return out
}

// A name that answers a public address first and loopback next (DNS rebinding) is resolved once per dial, the
// connection goes to the checked literal, and the second dial is refused without connecting anywhere.
func TestDialContextResolvesOnceAndDialsTheCheckedAddress(t *testing.T) {
	t.Parallel()
	var lookups atomic.Int32
	d := &pipeDial{}
	dial := DialContext(Options{
		Lookup: func(_ context.Context, host string) ([]net.IP, error) {
			if host != "rebind.test" {
				t.Errorf("looked up %q", host)
			}
			if lookups.Add(1) == 1 {
				return ips("93.184.216.34"), nil
			}
			return ips("127.0.0.1"), nil
		},
		dial: d.dial,
	})
	conn, err := dial(t.Context(), "tcp", "rebind.test:443")
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	if got := d.dialled(); !slices.Equal(got, []string{"93.184.216.34:443"}) || lookups.Load() != 1 {
		t.Fatalf("dialled %v after %d lookups, want the checked literal after one", got, lookups.Load())
	}
	_, err = dial(t.Context(), "tcp", "rebind.test:443")
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "rebind.test resolves to loopback address 127.0.0.1") {
		t.Fatalf("the rebound name: %v", err)
	}
	if got := d.dialled(); len(got) != 1 || lookups.Load() != 2 {
		t.Fatalf("dialled %v after %d lookups, want nothing more after a second lookup", got, lookups.Load())
	}
}

func TestDialContextSkipsRefusedAddresses(t *testing.T) {
	t.Parallel()
	mixed := ips("127.0.0.1", dotted(10, 0, 0, 1), "::ffff:"+dotted(169, 254, 169, 254), "fd00:ec2::254", "2606:4700::1111", "93.184.216.34")
	cases := []struct {
		name    string
		policy  Policy
		network string
		answer  []net.IP
		fail    []string
		want    []string
	}{
		{"public only", PublicOnly, "tcp", mixed, nil, []string{"[2606:4700::1111]:443"}},
		{"private", AllowPrivate, "tcp", mixed, nil, []string{dotted(10, 0, 0, 1) + ":443"}},
		{"loopback", AllowLoopback, "tcp", mixed, nil, []string{"127.0.0.1:443"}},
		{"tcp4", PublicOnly, "tcp4", mixed, nil, []string{"93.184.216.34:443"}},
		{"tcp6", AllowPrivate, "tcp6", mixed, nil, []string{"[2606:4700::1111]:443"}},
		{"next on failure", PublicOnly, "tcp", mixed, []string{"[2606:4700::1111]:443"}, []string{"[2606:4700::1111]:443", "93.184.216.34:443"}},
	}
	for _, c := range cases {
		d := &pipeDial{fail: map[string]bool{}}
		for _, f := range c.fail {
			d.fail[f] = true
		}
		dial := DialContext(Options{Policy: c.policy, Lookup: func(context.Context, string) ([]net.IP, error) { return c.answer, nil }, dial: d.dial})
		conn, err := dial(t.Context(), c.network, "mixed.test:443")
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		_ = conn.Close()
		if got := d.dialled(); !slices.Equal(got, c.want) {
			t.Errorf("%s: dialled %v, want %v", c.name, got, c.want)
		}
	}
}

func TestDialContextRefusals(t *testing.T) {
	t.Parallel()
	lookupFailed := errors.New("lookup failed by the test")
	cases := []struct {
		name    string
		o       Options
		network string
		addr    string
		refused bool
		want    string
	}{
		{"loopback literal", Options{}, "tcp", "127.0.0.1:80", true, "loopback address 127.0.0.1"},
		{"mapped literal", Options{Policy: AllowPrivate}, "tcp", "[::ffff:127.0.0.1]:80", true, "loopback address"},
		{"metadata literal", Options{Policy: AllowLoopback}, "tcp", "[fd00:ec2::254]:80", true, "metadata address"},
		{"link-local literal", Options{Policy: AllowLoopback}, "tcp", dotted(169, 254, 169, 254) + ":80", true, "link-local address"},
		{"zoned literal", Options{Policy: AllowLoopback}, "tcp", "[fe80::1%en0]:80", true, "link-local address"},
		{"private name", Options{Lookup: func(context.Context, string) ([]net.IP, error) { return ips(dotted(10, 1, 2, 3), "fd00::1"), nil }},
			"tcp", "intranet.test:80", true, "intranet.test resolves to private address " + dotted(10, 1, 2, 3) + ", private address fd00::1"},
		{"unix", Options{Policy: AllowLoopback}, "unix", "/tmp/sock", true, `network "unix"`},
		{"udp", Options{Policy: AllowLoopback}, "udp", "93.184.216.34:53", true, `network "udp"`},
		{"no host", Options{}, "tcp", ":80", true, "no host"},
		{"no address", Options{Lookup: func(context.Context, string) ([]net.IP, error) { return nil, nil }}, "tcp", "empty.test:80", false, "no address"},
		{"no address of the family", Options{Lookup: func(context.Context, string) ([]net.IP, error) { return ips("2606:4700::1111"), nil }},
			"tcp4", "six.test:80", false, "no address"},
		{"lookup error", Options{Lookup: func(context.Context, string) ([]net.IP, error) { return nil, lookupFailed }}, "tcp", "broken.test:80", false, "lookup failed"},
		{"no port", Options{}, "tcp", "example.com", false, "missing port"},
	}
	for _, c := range cases {
		d := &pipeDial{}
		o := c.o
		o.dial = d.dial
		if o.Lookup == nil {
			o.Lookup = func(_ context.Context, host string) ([]net.IP, error) {
				t.Errorf("%s: looked up %q", c.name, host)
				return nil, errors.New("no lookup expected")
			}
		}
		conn, err := DialContext(o)(t.Context(), c.network, c.addr)
		if err == nil {
			_ = conn.Close()
		}
		if err == nil || errors.Is(err, ErrRefused) != c.refused || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v (refused %v), want an error saying %q (refused %v)", c.name, err, errors.Is(err, ErrRefused), c.want, c.refused)
		}
		if got := d.dialled(); len(got) != 0 {
			t.Errorf("%s: dialled %v", c.name, got)
		}
	}
	if _, err := DialContext(Options{Lookup: func(context.Context, string) ([]net.IP, error) { return nil, lookupFailed }})(t.Context(), "tcp", "x.test:1"); !errors.Is(err, lookupFailed) {
		t.Errorf("the lookup's error is not kept: %v", err)
	}
}

// get GETs u with c and returns the status and the body.
func get(t *testing.T, c *http.Client, u string) (int, string, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, u, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.Do(req)
	if err != nil {
		if resp != nil {
			_ = resp.Body.Close()
		}
		return 0, "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body), err
}

// throughTo is a dial hook standing for the network: whatever checked address it is asked for, it records it and
// connects to srv.
func throughTo(srv *httptest.Server, rec *[]string, mu *sync.Mutex) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		mu.Lock()
		*rec = append(*rec, addr)
		mu.Unlock()
		var d net.Dialer
		return d.DialContext(ctx, network, srv.Listener.Addr().String())
	}
}

// The Client resolves the name again for a new connection (the server closes the first) and refuses the rebound
// address there: the redirect is never sent.
func TestClientStopsARebindingNameOnTheNextConnection(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Connection", "close")
		http.Redirect(w, r, "http://rebind.test/second", http.StatusFound)
	}))
	defer srv.Close()
	var lookups atomic.Int32
	var mu sync.Mutex
	var dialled []string
	o := Options{MaxRedirects: 3, SameOrigin: true, Lookup: func(_ context.Context, host string) ([]net.IP, error) {
		if lookups.Add(1) == 1 {
			return ips("93.184.216.34"), nil
		}
		return ips(dotted(169, 254, 169, 254)), nil
	}}
	o.dial = throughTo(srv, &dialled, &mu)
	c := Client(o)
	defer c.CloseIdleConnections()
	_, _, err := get(t, c, "http://rebind.test/first")
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "link-local address "+dotted(169, 254, 169, 254)) {
		t.Fatalf("the rebound redirect: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(dialled, []string{"93.184.216.34:80"}) || hits.Load() != 1 || lookups.Load() != 2 {
		t.Fatalf("dialled %v, %d hits, %d lookups", dialled, hits.Load(), lookups.Load())
	}
}

// redirector is a server whose /hop/N redirects to /hop/N-1 until /hop/0, and whose /to?u= redirects to u.
func redirector(hits *atomic.Int32) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/hop/{n}", func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		n, _ := strconv.Atoi(r.PathValue("n"))
		if n <= 0 {
			_, _ = io.WriteString(w, "end")
			return
		}
		http.Redirect(w, r, "/hop/"+strconv.Itoa(n-1), http.StatusFound)
	})
	mux.HandleFunc("/to", func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, r.URL.Query().Get("u"), http.StatusFound)
	})
	return mux
}

func TestClientRedirectPolicy(t *testing.T) {
	t.Parallel()
	var hits, otherHits atomic.Int32
	srv := httptest.NewServer(redirector(&hits))
	defer srv.Close()
	other := httptest.NewServer(redirector(&otherHits))
	defer other.Close()
	var mu sync.Mutex
	var dialled []string
	dialAny := func(ctx context.Context, network, addr string) (net.Conn, error) {
		mu.Lock()
		dialled = append(dialled, addr)
		mu.Unlock()
		var d net.Dialer
		return d.DialContext(ctx, network, addr)
	}
	to := func(target string) string { return srv.URL + "/to?u=" + url.QueryEscape(target) }
	port := srv.URL[strings.LastIndex(srv.URL, ":")+1:]
	cases := []struct {
		name      string
		o         Options
		url       string
		err       error
		want      string
		otherHits int32
	}{
		{"within the limit", Options{MaxRedirects: 2}, srv.URL + "/hop/2", nil, "", 0},
		{"over the limit", Options{MaxRedirects: 2}, srv.URL + "/hop/3", ErrRedirect, "more than 2 redirects", 0},
		{"none followed", Options{}, srv.URL + "/hop/1", ErrRedirect, "redirects are not followed", 0},
		{"none followed when negative", Options{MaxRedirects: -1}, srv.URL + "/hop/1", ErrRedirect, "redirects are not followed", 0},
		{"same origin kept", Options{MaxRedirects: 3, SameOrigin: true}, srv.URL + "/hop/3", nil, "", 0},
		{"other origin refused", Options{MaxRedirects: 3, SameOrigin: true}, to(other.URL + "/hop/0"), ErrRedirect, "leaves the origin", 0},
		{"other origin followed", Options{MaxRedirects: 3}, to(other.URL + "/hop/0"), nil, "", 1},
		{"another scheme", Options{MaxRedirects: 3}, to("ftp://example.com/"), ErrRedirect, "not http or https", 0},
		{"credentials", Options{MaxRedirects: 3}, to(strings.Replace(other.URL, "://", "://u:secret@", 1) + "/hop/0"), ErrRedirect, "credentials", 0},
		{"a numeric host", Options{MaxRedirects: 3}, to("http://2130706433/"), ErrRedirect, "a number", 0},
		{"metadata literal", Options{MaxRedirects: 3}, to("http://" + dotted(169, 254, 169, 254) + "/latest/meta-data/"), ErrRefused, "link-local address " + dotted(169, 254, 169, 254), 0},
		{"loopback name", Options{MaxRedirects: 3, Lookup: func(context.Context, string) ([]net.IP, error) { return ips("127.0.0.1"), nil }},
			to("http://loopback.test:" + port + "/hop/0"), nil, "", 0}, // AllowLoopback lets a name for loopback through
	}
	for _, c := range cases {
		hits.Store(0)
		otherHits.Store(0)
		mu.Lock()
		dialled = nil
		mu.Unlock()
		o := c.o
		o.Policy = AllowLoopback
		o.dial = dialAny
		cl := Client(o)
		_, body, err := get(t, cl, c.url)
		cl.CloseIdleConnections()
		switch {
		case c.err == nil && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.err != nil && (!errors.Is(err, c.err) || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: %v, want %v saying %q", c.name, err, c.err, c.want)
		case c.err == nil && body != "end":
			t.Errorf("%s: answered %q", c.name, body)
		}
		if otherHits.Load() != c.otherHits {
			t.Errorf("%s: the other server was hit %d times, want %d", c.name, otherHits.Load(), c.otherHits)
		}
		mu.Lock()
		for _, a := range dialled {
			if strings.HasPrefix(a, "169.254.") {
				t.Errorf("%s: dialled %s", c.name, a)
			}
		}
		mu.Unlock()
	}
}

// MaxRedirects 0 hands back the 3xx as an ErrRedirect error and does not reach the target.
func TestClientFollowsNoRedirectAtZero(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	srv := httptest.NewServer(redirector(&hits))
	defer srv.Close()
	c := Client(Options{Policy: AllowLoopback})
	defer c.CloseIdleConnections()
	_, _, err := get(t, c, srv.URL+"/hop/1")
	if !errors.Is(err, ErrRedirect) || errors.Is(err, ErrRefused) || hits.Load() != 1 {
		t.Fatalf("%v after %d hits", err, hits.Load())
	}
}

func TestClientRefusesPlainHTTPWhenHTTPSIsRequired(t *testing.T) {
	t.Parallel()
	var hits, tlsHits atomic.Int32
	plain := httptest.NewServer(redirector(&hits))
	defer plain.Close()
	secure := httptest.NewTLSServer(redirector(&tlsHits))
	defer secure.Close()
	c := Client(Options{Policy: AllowLoopback, RequireHTTPS: true, MaxRedirects: 3, RootCAs: roots(secure)})
	defer c.CloseIdleConnections()
	if _, _, err := get(t, c, plain.URL+"/hop/0"); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "not https") {
		t.Errorf("plain http: %v", err)
	}
	if _, _, err := get(t, c, secure.URL+"/to?u="+url.QueryEscape(plain.URL+"/hop/0")); !errors.Is(err, ErrRedirect) || !strings.Contains(err.Error(), "not https") {
		t.Errorf("a redirect to plain http: %v", err)
	}
	if hits.Load() != 0 || tlsHits.Load() != 1 {
		t.Errorf("plain hits %d, TLS hits %d", hits.Load(), tlsHits.Load())
	}
	if code, body, err := get(t, c, secure.URL+"/hop/1"); err != nil || code != http.StatusOK || body != "end" {
		t.Errorf("https: %d %q %v", code, body, err)
	}
}

func roots(srv *httptest.Server) *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	return pool
}

func answerOK(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") }

func TestClientTLS(t *testing.T) {
	t.Parallel()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(answerOK))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0) // the refused handshakes below
	srv.StartTLS()
	defer srv.Close()
	port := srv.URL[strings.LastIndex(srv.URL, ":")+1:]
	toLoopback := func(context.Context, string) ([]net.IP, error) { return ips("127.0.0.1"), nil }

	c := Client(Options{Policy: AllowLoopback, RootCAs: roots(srv)})
	defer c.CloseIdleConnections()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL, nil)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.TLS == nil || resp.TLS.Version < tls.VersionTLS12 {
		t.Fatalf("TLS state %+v", resp.TLS)
	}

	// The certificate is checked against the URL's host name, not the address dialled.
	named := Client(Options{Policy: AllowLoopback, RootCAs: roots(srv), Lookup: toLoopback})
	defer named.CloseIdleConnections()
	if code, body, err := get(t, named, "https://example.com:"+port+"/"); err != nil || code != http.StatusOK || body != "ok" {
		t.Fatalf("the certificate's own name: %d %q %v", code, body, err)
	}
	var wrongHost x509.HostnameError
	if _, _, err := get(t, named, "https://other.test:"+port+"/"); !errors.As(err, &wrongHost) {
		t.Fatalf("a name the certificate does not hold: %v", err)
	}

	// Without the test's roots the certificate is not trusted: verification is never skipped.
	system := Client(Options{Policy: AllowLoopback})
	defer system.CloseIdleConnections()
	var unverified *tls.CertificateVerificationError
	if _, _, err := get(t, system, srv.URL); !errors.As(err, &unverified) {
		t.Fatalf("the system's roots: %v", err)
	}
}

func TestClientRefusesTLSBelow12(t *testing.T) {
	t.Parallel()
	old := httptest.NewUnstartedServer(http.HandlerFunc(answerOK))
	old.TLS = &tls.Config{MinVersion: tls.VersionTLS10, MaxVersion: tls.VersionTLS11}
	old.Config.ErrorLog = log.New(io.Discard, "", 0)
	old.StartTLS()
	defer old.Close()

	// A client that allows TLS 1.1 reaches the server, so the refusal below is the guard's minimum version.
	lax := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots(old), MinVersion: tls.VersionTLS10}}}
	defer lax.CloseIdleConnections()
	if code, _, err := get(t, lax, old.URL); err != nil || code != http.StatusOK {
		t.Fatalf("the control client: %d %v", code, err)
	}

	c := Client(Options{Policy: AllowLoopback, RootCAs: roots(old)})
	defer c.CloseIdleConnections()
	if _, _, err := get(t, c, old.URL); err == nil || !strings.Contains(err.Error(), "protocol version") {
		t.Fatalf("TLS 1.1: %v", err)
	}
}

func TestClientConfiguration(t *testing.T) {
	t.Parallel()
	c := Client(Options{Policy: "bogus"})
	tr, isGuard := c.Transport.(*transport)
	if !isGuard {
		t.Fatalf("transport %T", c.Transport)
	}
	cfg := tr.next.TLSClientConfig
	switch {
	case tr.next.Proxy != nil:
		t.Error("a proxy is used")
	case cfg == nil || cfg.MinVersion != tls.VersionTLS12 || cfg.InsecureSkipVerify || cfg.ServerName != "":
		t.Errorf("TLS config %+v", cfg)
	case c.Jar != nil || c.CheckRedirect == nil:
		t.Error("a cookie jar, or no redirect check")
	case c.Timeout != 15*time.Second:
		t.Errorf("default timeout %v", c.Timeout)
	case tr.o.Policy != PublicOnly:
		t.Errorf("an unknown policy became %q", tr.o.Policy)
	}
	if got := Client(Options{Timeout: 3 * time.Second}).Timeout; got != 3*time.Second {
		t.Errorf("timeout %v", got)
	}
}

// A request the guard refuses never reaches the network and its body is closed, as a RoundTripper must.
func TestClientRefusesBeforeDialingAndClosesTheBody(t *testing.T) {
	t.Parallel()
	d := &pipeDial{}
	o := Options{}
	o.dial = d.dial
	c := Client(o)
	body := &closeRecorder{Reader: strings.NewReader("x")}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://127.0.0.1:1/", body)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.Transport.RoundTrip(req)
	if resp != nil || !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("%v %v", resp, err)
	}
	if !body.closed.Load() || len(d.dialled()) != 0 {
		t.Fatalf("body closed %v, dialled %v", body.closed.Load(), d.dialled())
	}
}

type closeRecorder struct {
	io.Reader
	closed atomic.Bool
}

func (c *closeRecorder) Close() error {
	c.closed.Store(true)
	return nil
}

// Even if "localhost" is hijacked to resolve to a public or private IP, AllowLoopbackHTTP refuses dialing it over HTTP.
func TestLoopbackHTTPBlocksNonLoopbackDNSResolution(t *testing.T) {
	t.Parallel()
	d := &pipeDial{}
	c := Client(Options{
		Policy:            AllowLoopback,
		RequireHTTPS:      true,
		AllowLoopbackHTTP: true,
		Lookup: func(_ context.Context, _ string) ([]net.IP, error) {
			return ips("93.184.216.34", dotted(10, 0, 0, 1)), nil
		},
		dial: d.dial,
	})
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://localhost:8080/a2a", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.Do(req)
	if resp != nil || !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "non-loopback") {
		t.Fatalf("hijacked localhost http: resp=%v err=%v", resp, err)
	}
	if got := d.dialled(); len(got) != 0 {
		t.Fatalf("dialled non-loopback address over http: %v", got)
	}
}
