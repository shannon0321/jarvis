package roomlink

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/egressguard"
	"github.com/shannon0321/jarvis/server/internal/link"
)

// here lets the calls reach the test's own servers, under names of their own.
func here(o egressguard.Options) egressguard.Options {
	o.Policy = egressguard.AllowLoopback
	o.Lookup = func(context.Context, string) ([]net.IP, error) { return []net.IP{net.IPv4(127, 0, 0, 1)}, nil }
	return o
}

// ownCertificate is a certificate nobody else vouches for, for name alone, as a hub makes for itself.
func ownCertificate(t *testing.T, name string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{name}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}
}

// tlsHub is a hub that serves answer over TLS with cert, at https://bob.example.test:its-port.
func tlsHub(t *testing.T, cert tls.Certificate, answer http.HandlerFunc) string {
	t.Helper()
	srv := httptest.NewUnstartedServer(answer)
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.Config.ErrorLog = log.New(io.Discard, "", 0) // refused handshakes are the point
	srv.StartTLS()
	t.Cleanup(srv.Close)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	return "https://bob.example.test:" + port
}

// plainHub is the same without TLS.
func plainHub(t *testing.T, answer http.HandlerFunc) string {
	t.Helper()
	srv := httptest.NewServer(answer)
	t.Cleanup(srv.Close)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	return "http://bob.example.test:" + port
}

// dead is an address that nothing listens at.
func dead(t *testing.T, scheme string) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(l.Addr().String())
	_ = l.Close()
	return scheme + "://dead.example.test:" + port
}

func ok(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"v":1,"agreed":true}`) }

func says(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

func refusal(status int, code string) http.HandlerFunc {
	return says(status, `{"error":"no","code":"`+code+`"}`)
}

func code(err error) string {
	var r *Refusal
	if errors.As(err, &r) {
		return r.Code
	}
	return ""
}

func to(pin string, addresses ...string) To {
	return To{Addresses: addresses, Pin: pin, Room: "room_1", Credential: "jd_1"}
}

func TestACallCarriesTheLinksCredentialAndBringsTheHostsHalf(t *testing.T) {
	var got []string
	cert := ownCertificate(t, "hub-1.persona.invalid")
	address := tlsHub(t, cert, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = append(got, r.Method+" "+r.URL.EscapedPath()+" "+r.Header.Get("Authorization")+" "+r.Header.Get(assistantwire.ManagerHeader)+
			" "+r.Header.Get("Content-Type")+" "+string(body))
		_, _ = io.WriteString(w, `{"v":1,"agreed":true,"later":"a newer host's field"}`)
	})
	d := New(Dependencies{Egress: here})
	in := assistantwire.RoomSync{V: 1, Key: "the key", Wait: 25}
	first := to(link.Pin(cert.Leaf), address+"/")
	first.Manager = "m-a1"
	for _, at := range []To{first, to(link.Pin(cert.Leaf), address)} {
		out, err := d.Call(t.Context(), at, in)
		if err != nil || out.V != 1 || !out.Agreed {
			t.Fatalf("Call = %+v, %v", out, err)
		}
	}
	sent, _ := json.Marshal(in)
	want := []string{
		"POST /api/v1/a2a/rooms/room_1/sync Bearer jd_1 m-a1 application/json " + string(sent),
		"POST /api/v1/a2a/rooms/room_1/sync Bearer jd_1  application/json " + string(sent),
	}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("sent %q, want %q", got, want)
	}
}

// A hub's certificate counts when its key is the link's pin, whatever name it carries; else only when the system
// trusts it for the name called.
func TestACertificateCountsByItsPinOrTheSystemsTrust(t *testing.T) {
	cert, other := ownCertificate(t, "hub-1.persona.invalid"), ownCertificate(t, "bob.example.test")
	reached := 0
	count := func(w http.ResponseWriter, r *http.Request) { reached++; ok(w, r) }
	at, atName := tlsHub(t, cert, count), tlsHub(t, other, count)
	trusting := func(o egressguard.Options) egressguard.Options {
		o = here(o)
		o.RootCAs = x509.NewCertPool()
		o.RootCAs.AddCert(other.Leaf)
		return o
	}
	for _, c := range []struct {
		what    string
		trust   func(egressguard.Options) egressguard.Options
		pin     string
		address string
		through bool
	}{
		{"the pinned key, under a name it does not carry", here, link.Pin(cert.Leaf), at, true},
		{"another key than the pin", here, link.Pin(other.Leaf), at, false},
		{"no pin and a certificate nobody vouches for", here, "", at, false},
		{"no pin and the system's word for the name", trusting, "", atName, true},
		{"another pin, but the system's word for the name", trusting, link.Pin(cert.Leaf), atName, true},
		{"the system's word for another name", trusting, "", strings.Replace(atName, "bob.", "carol.", 1), false},
	} {
		before := reached
		_, err := New(Dependencies{Egress: c.trust}).Call(t.Context(), to(c.pin, c.address), assistantwire.RoomSync{V: 1})
		if got := reached > before; got != c.through || (err == nil) != c.through || err != nil && code(err) != assistantwire.CodeRoomUnreachable {
			t.Errorf("%s: reached %v, %v", c.what, got, err)
		}
	}
}

func TestAnAddressThatIsNotTheHostsGivesWayToTheNext(t *testing.T) {
	var mu sync.Mutex
	looked := map[string]int{}
	counting := func(o egressguard.Options) egressguard.Options {
		o = here(o)
		o.Lookup = func(_ context.Context, host string) ([]net.IP, error) {
			mu.Lock()
			defer mu.Unlock()
			looked[host]++
			return []net.IP{net.IPv4(127, 0, 0, 1)}, nil
		}
		return o
	}
	cert := ownCertificate(t, "hub-1.persona.invalid")
	good := tlsHub(t, cert, ok)
	stranger := tlsHub(t, ownCertificate(t, "printer.example.test"), ok)
	router := plainHub(t, says(404, "<html>router</html>"))
	moved := plainHub(t, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, good, http.StatusTemporaryRedirect) })
	d := New(Dependencies{Egress: counting})
	at := to(link.Pin(cert.Leaf), dead(t, "https"), stranger, router, moved, good)
	for range 2 {
		if _, err := d.Call(t.Context(), at, assistantwire.RoomSync{V: 1}); err != nil {
			t.Fatal(err)
		}
	}
	// The second call goes straight to the address that answered.
	if looked["dead.example.test"] != 1 || looked["bob.example.test"] != 5 {
		t.Fatalf("looked up %v", looked)
	}
}

// A hub over plain http that does not know the credential may be another hub at the same private address: it does not
// end the link. The host, known for sure by its certificate, does.
func TestOnlyAHostKnownForSureEndsTheLink(t *testing.T) {
	cert := ownCertificate(t, "hub-1.persona.invalid")
	forgot := tlsHub(t, cert, refusal(401, "invalid_token"))
	another := plainHub(t, refusal(401, "invalid_token"))
	good := plainHub(t, ok)
	d := New(Dependencies{Egress: here})
	hello := &assistantwire.RoomHello{Commit: "c"}
	for _, c := range []struct {
		addresses []string
		hello     *assistantwire.RoomHello
		want      string
	}{
		{[]string{forgot}, nil, assistantwire.CodeRoomClosed},
		{[]string{forgot}, hello, assistantwire.CodeRoomExpired},
		{[]string{another}, nil, assistantwire.CodeRoomUnreachable},
		{[]string{another}, hello, assistantwire.CodeRoomExpired},
		{[]string{another, good}, nil, ""},
	} {
		_, err := d.Call(t.Context(), to(link.Pin(cert.Leaf), c.addresses...), assistantwire.RoomSync{V: 1, Hello: c.hello})
		if code(err) != c.want || (err == nil) != (c.want == "") {
			t.Errorf("%v (handshake %v): %v, want %q", c.addresses, c.hello != nil, err, c.want)
		}
		// Only the answer that may be a stranger's waits long for its next try.
		var refused *Refusal
		if errors.As(err, &refused) && (refused.After == forgottenWait) != (c.want == assistantwire.CodeRoomUnreachable) {
			t.Errorf("%v (handshake %v): tried again after %s", c.addresses, c.hello != nil, refused.After)
		}
	}
}

func TestWhatARefusalComesTo(t *testing.T) {
	var answer http.HandlerFunc
	followed := false
	cert := ownCertificate(t, "hub-1.persona.invalid")
	address := tlsHub(t, cert, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/elsewhere") {
			followed = true
			return
		}
		answer(w, r)
	})
	d := New(Dependencies{Egress: here})
	for _, c := range []struct {
		answer http.HandlerFunc
		want   string
	}{
		{refusal(503, "token_store_unavailable"), assistantwire.CodeRoomUnreachable},
		{refusal(403, "permission_denied"), assistantwire.CodeRoomUnreachable},
		{refusal(403, "tls_required"), assistantwire.CodeRoomUnreachable},
		{refusal(404, "not_found"), assistantwire.CodeRoomUnreachable}, // a hub rolled back
		{refusal(404, "no_manager"), assistantwire.CodeRoomUnreachable},
		{refusal(503, "assistant_offline"), assistantwire.CodeRoomUnreachable},
		{refusal(429, "rate_limited"), assistantwire.CodeRoomUnreachable},
		{refusal(429, assistantwire.CodeRoomBusy), assistantwire.CodeRoomBusy},
		{refusal(409, assistantwire.CodeRoomTaken), assistantwire.CodeRoomTaken},
		{refusal(410, assistantwire.CodeRoomExpired), assistantwire.CodeRoomExpired},
		{refusal(409, assistantwire.CodeRoomConnected), assistantwire.CodeRoomConnected},
		{refusal(400, assistantwire.CodeRoomInvitation), assistantwire.CodeRoomInvitation},
		{refusal(403, assistantwire.CodeRoomKey), assistantwire.CodeRoomKey},
		{refusal(409, assistantwire.CodeRoomClosed), assistantwire.CodeRoomClosed},
		{refusal(404, assistantwire.CodeRoomUnknown), assistantwire.CodeRoomUnknown},
		{refusal(500, "room_of_tomorrow"), assistantwire.CodeRoomUnreachable},
		{says(401, "<html>sign in</html>"), assistantwire.CodeRoomUnreachable}, // not a hub's word
		{says(200, "<html>a portal</html>"), assistantwire.CodeRoomUnreachable},
		{says(200, `{"status":"ok"}`), assistantwire.CodeRoomUnreachable},
		{says(200, `{"v":1,"now":"`+strings.Repeat("x", answerMost)+`"}`), assistantwire.CodeRoomUnreachable},
		{func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
		}, assistantwire.CodeRoomUnreachable},
	} {
		answer = c.answer
		out, err := d.Call(t.Context(), to(link.Pin(cert.Leaf), address), assistantwire.RoomSync{V: 1})
		if code(err) != c.want || out.V != 0 {
			t.Errorf("%v %+v, want %q", err, out, c.want)
		}
	}
	if followed {
		t.Error("a redirect was followed")
	}
}

// The guard as the manager uses it: no call reaches this computer or its link, however the address is written.
func TestACallNeverReachesThisComputer(t *testing.T) {
	reached := false
	address := plainHub(t, func(http.ResponseWriter, *http.Request) { reached = true })
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(address, "http://"))
	var policy egressguard.Options
	d := New(Dependencies{Egress: func(o egressguard.Options) egressguard.Options {
		policy = o
		o.Lookup = func(_ context.Context, host string) ([]net.IP, error) {
			found := map[string][]net.IP{"bob.example.test": {net.ParseIP("127.0.0.1")}, "metadata.test": {net.IPv4(169, 254, 169, 254)}}[host]
			if found == nil {
				return nil, errors.New("no such host")
			}
			return found, nil
		}
		return o
	}})
	for _, at := range []string{address, "http://127.0.0.1:" + port, "http://metadata.test", "https://[::1]:" + port, "http://2130706433:" + port} {
		if _, err := d.Call(t.Context(), to("", at), assistantwire.RoomSync{V: 1}); code(err) != assistantwire.CodeRoomAddress {
			t.Errorf("%s: %v", at, err)
		}
	}
	// Another address that the guard does not refuse, only nothing answers there: the host is away, not at a wrong one.
	if _, err := d.Call(t.Context(), to("", "http://[::1]:"+port, "http://nowhere.example.test:"+port), assistantwire.RoomSync{V: 1}); code(err) != assistantwire.CodeRoomUnreachable {
		t.Error(err)
	}
	if reached || policy.Policy != egressguard.AllowPrivate || policy.MaxRedirects != 0 {
		t.Fatalf("reached %v with %q and %d redirects", reached, policy.Policy, policy.MaxRedirects)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Each address has a few seconds to connect and, once it has, a little more than the wait to answer.
func TestEveryAddressHasItsTimeToConnectAndToAnswer(t *testing.T) {
	var connecting []time.Duration
	d := New(Dependencies{Egress: func(o egressguard.Options) egressguard.Options {
		o.Lookup = func(ctx context.Context, _ string) ([]net.IP, error) {
			deadline, _ := ctx.Deadline()
			connecting = append(connecting, time.Until(deadline))
			return nil, errors.New("no such host")
		}
		return o
	}})
	_, _ = d.Call(t.Context(), to("", "https://a.example.test", "http://b.example.test"), assistantwire.RoomSync{V: 1, Wait: 25})
	if len(connecting) != 2 {
		t.Fatalf("tried %d addresses", len(connecting))
	}
	for _, left := range connecting {
		if left > connectMost || left < connectMost-time.Second {
			t.Errorf("connecting may take %s", left)
		}
	}
	for _, wait := range []int{0, assistantwire.RoomWaitMax} {
		var left time.Duration
		client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			deadline, _ := r.Context().Deadline()
			left = time.Until(deadline)
			return nil, errors.New("stop here")
		})}
		_, _, _ = d.post(t.Context(), client, "https://bob.example.test", to(""), nil, assistantwire.RoomSync{V: 1, Wait: wait})
		if most := connectMost + time.Duration(wait)*time.Second + spare; left > most || left < most-time.Second {
			t.Errorf("wait %d: %s left, want %s", wait, left, most)
		}
	}
}

func TestACallEndsWithItsCaller(t *testing.T) {
	arrived, gone := make(chan struct{}), make(chan struct{})
	cert := ownCertificate(t, "hub-1.persona.invalid")
	address := tlsHub(t, cert, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		close(arrived)
		<-r.Context().Done()
		close(gone)
	})
	second := 0
	other := tlsHub(t, cert, func(http.ResponseWriter, *http.Request) { second++ })
	ctx, leave := context.WithCancel(context.Background())
	done := make(chan error)
	d := New(Dependencies{Egress: here})
	go func() {
		_, err := d.Call(ctx, to(link.Pin(cert.Leaf), address, other), assistantwire.RoomSync{V: 1, Wait: 25})
		done <- err
	}()
	<-arrived
	leave()
	select {
	case <-gone:
	case <-time.After(5 * time.Second):
		t.Fatal("the host still waits")
	}
	if err := <-done; code(err) != assistantwire.CodeRoomUnreachable || !errors.Is(err, context.Canceled) || second != 0 {
		t.Fatal(err, second)
	}
}
