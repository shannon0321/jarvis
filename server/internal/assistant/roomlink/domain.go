// Package roomlink is this installation's call to a colleague's hub: the one request of a shared chat's link, the
// addresses it tries, the certificate it accepts, its limits, and what a refusal of it comes to.
package roomlink

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/egressguard"
	"github.com/shannon0321/jarvis/server/internal/link"
)

const (
	answerMost = assistantwire.RoomSyncBytes
	// connectMost bounds connecting to one address, TLS included: a dead one is soon left for the next.
	connectMost = 3 * time.Second
	// spare is how long over its wait a call may take once it is connected.
	spare = 10 * time.Second
	// forgottenWait is the pause after a hub that is not known to be the host's forgot the credential: far enough apart
	// that the hub never counts enough failures to shut this side's address out.
	forgottenWait = 15 * time.Minute
)

// To is where a link's calls go, as its invitation gave it.
type To struct {
	Addresses  []string // the host's hub, in the order to try them
	Pin        string   // the key of its certificate (link.Pin), "" when only the system's word counts
	Manager    string   // the assistant on it, "" for its default
	Room       string   // the room of the link
	Credential string   // the bearer token that opens that room's route
}

// Refusal is a call that did not go through, with the code it comes to (assistantwire.CodeRoom…).
type Refusal struct {
	Code  string
	Err   error         // what happened, for the log
	After time.Duration // not to be tried again sooner than this
}

func (r *Refusal) Error() string { return r.Code + ": " + r.Err.Error() }

func (r *Refusal) Unwrap() error { return r.Err }

type Dependencies struct {
	// Egress adjusts the guard's options; nil: as they are. Tests reach their own servers with it.
	Egress func(egressguard.Options) egressguard.Options
}

// Domain makes the calls.
type Domain struct {
	guard  egressguard.Options
	mu     sync.Mutex
	worked map[string]string // by room: the address that answered last
}

// New makes the calls go to addresses of the internet and of private networks, where colleagues' hubs are, never to
// this computer or its link, and without redirects.
func New(d Dependencies) *Domain {
	o := egressguard.Options{Policy: egressguard.AllowPrivate, Timeout: connectMost}
	if d.Egress != nil {
		o = d.Egress(o)
	}
	return &Domain{guard: o, worked: map[string]string{}}
}

// Call is one call to a host: in goes to the sync route of the link's room and the host's half comes back. It tries
// the link's addresses in turn, the one that answered last first, until the host answers. Its error is a *Refusal.
func (d *Domain) Call(ctx context.Context, to To, in assistantwire.RoomSync) (assistantwire.RoomSync, error) {
	var none assistantwire.RoomSync
	body, err := json.Marshal(in)
	if err != nil {
		return none, refuse(assistantwire.CodeRoomUnreachable, err)
	}
	client := d.client(to.Pin)
	failed := []error{}
	guarded := len(to.Addresses) > 0 // no address may be reached at all
	for _, address := range d.order(to) {
		out, answered, err := d.post(ctx, client, address, to, body, in)
		if answered {
			return out, err
		}
		// A host ending its long poll on disconnect can race the client's
		// cancellation with an empty response. Neither warrants another call.
		if cause := ctx.Err(); cause != nil {
			return none, refuse(assistantwire.CodeRoomUnreachable, cause)
		}
		failed = append(failed, fmt.Errorf("%s: %w", address, err))
		guarded = guarded && errors.Is(err, egressguard.ErrRefused)
	}
	err = errors.Join(failed...)
	if guarded {
		return none, refuse(assistantwire.CodeRoomAddress, err)
	}
	refusal := &Refusal{Code: assistantwire.CodeRoomUnreachable, Err: err}
	if errors.Is(err, errForgotten) {
		refusal.After = forgottenWait
	}
	return none, refusal
}

// order is the link's addresses, the one that answered last first.
func (d *Domain) order(to To) []string {
	d.mu.Lock()
	last := d.worked[to.Room]
	d.mu.Unlock()
	i := slices.Index(to.Addresses, last)
	if i <= 0 {
		return to.Addresses
	}
	return append([]string{last}, slices.Delete(slices.Clone(to.Addresses), i, i+1)...)
}

// client is the guarded client of one call. It keeps no connection, so that a certificate checked for one link never
// serves another.
func (d *Domain) client(pin string) *http.Client {
	guard := egressguard.DialContext(d.guard)
	connect := func(ctx context.Context, network, addr string) (net.Conn, error) {
		ctx, cancel := context.WithTimeout(ctx, connectMost)
		defer cancel()
		return guard(ctx, network, addr)
	}
	return &http.Client{
		Transport: &http.Transport{
			Proxy:       nil, // a proxy would resolve the name itself, past the guard
			DialContext: connect,
			DialTLSContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				ctx, cancel := context.WithTimeout(ctx, connectMost)
				defer cancel()
				host, _, err := net.SplitHostPort(addr)
				if err != nil {
					return nil, err
				}
				raw, err := guard(ctx, network, addr)
				if err != nil {
					return nil, err
				}
				c := tls.Client(raw, d.trust(host, pin))
				if err := c.HandshakeContext(ctx); err != nil {
					_ = raw.Close()
					return nil, err
				}
				return c, nil
			},
			DisableKeepAlives:      true,
			MaxResponseHeaderBytes: 64 << 10,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// trust is how a host's certificate is checked: its key is the link's pin, or else the system trusts it for the name.
func (d *Domain) trust(host, pin string) *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"}, ServerName: host,
		InsecureSkipVerify: true, // VerifyConnection is the check
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("no certificate")
			}
			leaf := cs.PeerCertificates[0]
			if pin != "" && link.Pin(leaf) == pin {
				return nil
			}
			between := x509.NewCertPool()
			for _, cert := range cs.PeerCertificates[1:] {
				between.AddCert(cert)
			}
			_, err := leaf.Verify(x509.VerifyOptions{DNSName: host, Intermediates: between, Roots: d.guard.RootCAs})
			return err
		}}
}

// post asks one address. answered is false when what came back is not the host's word, and the next address is worth
// trying: no connection, an answer that is no hub's, or a plain-http hub that says it does not know the credential,
// which may be another hub at the same private address.
func (d *Domain) post(ctx context.Context, client *http.Client, address string, to To, body []byte, in assistantwire.RoomSync) (out assistantwire.RoomSync, answered bool, err error) {
	u, err := egressguard.CheckURL(address, d.guard)
	if err != nil {
		return out, false, err
	}
	ctx, cancel := context.WithTimeout(ctx, connectMost+time.Duration(in.Wait)*time.Second+spare)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(address, "/")+"/api/v1/a2a/rooms/"+url.PathEscape(to.Room)+"/sync", bytes.NewReader(body))
	if err != nil {
		return out, false, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+to.Credential)
	if to.Manager != "" {
		req.Header.Set(assistantwire.ManagerHeader, to.Manager)
	}
	res, err := client.Do(req)
	if err != nil {
		return out, false, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, answerMost+1))
	if err != nil {
		return out, false, err
	}
	if len(raw) > answerMost {
		return out, false, errors.New("the answer is too long")
	}
	if res.StatusCode == http.StatusOK {
		if err := json.Unmarshal(raw, &out); err != nil || out.V == 0 {
			return assistantwire.RoomSync{}, false, fmt.Errorf("the answer is no exchange: %v", err)
		}
		d.mu.Lock()
		d.worked[to.Room] = address
		d.mu.Unlock()
		return out, true, nil
	}
	var said struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(raw, &said) != nil || said.Code == "" {
		return out, false, fmt.Errorf("status %d, no hub's answer", res.StatusCode)
	}
	cause := fmt.Errorf("the host answered %d %q", res.StatusCode, said.Code)
	switch {
	case res.StatusCode == http.StatusUnauthorized && said.Code == "invalid_token":
		// The hub says this only after looking the credential up (else it answers 503).
		switch {
		case in.Hello != nil:
			return out, true, refuse(assistantwire.CodeRoomExpired, cause) // only a new invitation helps
		case u.Scheme == "https":
			return out, true, refuse(assistantwire.CodeRoomClosed, cause)
		}
		return out, false, fmt.Errorf("%w: %w", errForgotten, cause)
	case slices.Contains(hostCodes, said.Code):
		return out, true, refuse(said.Code, cause)
	}
	return out, true, refuse(assistantwire.CodeRoomUnreachable, cause)
}

func refuse(code string, err error) error { return &Refusal{Code: code, Err: err} }

// errForgotten marks an answer that a hub not known to be the host's does not know the credential.
var errForgotten = errors.New("the credential is not known there")

// hostCodes are the codes of a host's refusals, which reach the room as they are.
var hostCodes = []string{assistantwire.CodeRoomInvitation, assistantwire.CodeRoomExpired, assistantwire.CodeRoomTaken,
	assistantwire.CodeRoomConnected, assistantwire.CodeRoomKey, assistantwire.CodeRoomClosed, assistantwire.CodeRoomUnknown,
	assistantwire.CodeRoomBusy, assistantwire.CodeRoomUnreachable}
