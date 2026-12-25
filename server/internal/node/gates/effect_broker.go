package gates

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// BrokerFor is how long an address Broker opened for an allowed effect command reaches its API: long enough for the
// one command's calls, and it is never in an Agent's environment otherwise.
const BrokerFor = 10 * time.Minute

// BrokerDeps are what a Broker uses: a loopback listener, made at its first Open, and the clock its addresses expire
// by.
type BrokerDeps struct {
	Listen func() (net.Listener, error)
	Now    func() time.Time
}

// Broker carries an allowed effect command's calls to its API with the credential the manager sent with the allow
// (proto.EffectBroker), as the command gates' proxy does for the assistant's gated commands: the command gets an
// address on this machine, and the credential stays here.
type Broker struct {
	deps BrokerDeps
	mu   sync.Mutex
	ln   net.Listener
	keys map[string]brokerKey
}

type brokerKey struct {
	to    proto.EffectBroker
	until time.Time
}

// NewBroker makes a broker over deps.
func NewBroker(deps BrokerDeps) *Broker {
	if deps.Now == nil {
		deps.Now = time.Now
	}
	return &Broker{deps: deps, keys: map[string]brokerKey{}}
}

// Open gives one allowed command an address that reaches to's API with its credential until BrokerFor has passed.
func (k *Broker) Open(to proto.EffectBroker) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.ln == nil {
		if k.deps.Listen == nil {
			return "", errors.New("no listener")
		}
		ln, err := k.deps.Listen()
		if err != nil {
			return "", err
		}
		k.ln = ln
		srv := &http.Server{Handler: k, ReadHeaderTimeout: 30 * time.Second, ErrorLog: log.New(io.Discard, "", 0)}
		go func() { _ = srv.Serve(ln) }()
	}
	key, err := k.addLocked(to)
	if err != nil {
		return "", err
	}
	return "http://" + k.ln.Addr().String() + "/" + key, nil
}

func (k *Broker) addLocked(to proto.EffectBroker) (string, error) {
	if u, err := url.Parse(to.URL); err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
		return "", errors.New("the broker's API address is not an http(s) URL")
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	now := k.deps.Now()
	for key, v := range k.keys {
		if now.After(v.until) {
			delete(k.keys, key)
		}
	}
	key := hex.EncodeToString(b)
	k.keys[key] = brokerKey{to: to, until: now.Add(BrokerFor)}
	return key, nil
}

// ServeHTTP forwards a call at an open address to its API, with the credential and only the headers the API needs.
func (k *Broker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	key, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.EscapedPath(), "/"), "/")
	k.mu.Lock()
	v, ok := k.keys[key]
	k.mu.Unlock()
	if !ok || k.deps.Now().After(v.until) {
		http.Error(w, "this address is not open: an effect command gets one only when Persona allows it", http.StatusForbidden)
		return
	}
	up, _ := url.Parse(v.to.URL)
	restPath, err := url.PathUnescape(rest)
	if err != nil {
		http.Error(w, "bad path: "+err.Error(), http.StatusBadRequest)
		return
	}
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			out := pr.Out
			out.URL.Scheme, out.URL.Host, out.Host = up.Scheme, up.Host, up.Host
			out.URL.Path, out.URL.RawPath = strings.TrimSuffix(up.Path, "/")+"/"+restPath, ""
			out.URL.RawQuery = r.URL.RawQuery
			for name := range out.Header {
				if !PassHeader(name, nil) {
					out.Header.Del(name)
				}
			}
			out.Header.Set(v.to.Auth.Header, AuthValue(v.to.Auth.Value, v.to.Env))
		},
		ErrorLog: log.New(io.Discard, "", 0),
	}
	rp.ServeHTTP(w, r)
}
