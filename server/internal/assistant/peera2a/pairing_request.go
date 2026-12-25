package peera2a

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/a2awire"
	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/bus"
	"github.com/shannon0321/jarvis/server/internal/extwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Pairing requests spare the owner from typing a pull-lease agent's id, name and trust zone by hand. An agent that
// already holds the lease credential the owner issued for it (a scoped credential whose only scope is
// a2a.lease:<peer_id>) asks to be registered as that peer. The request only waits: it creates no peer, so the
// credential still pulls, renews and reports nothing. The owner approves it on an owner-only route, which checks
// that the asking credential is still live and then registers a reverse pull-lease peer in the paired trust zone,
// exactly as the owner's own registration form would; or rejects it, which keeps that id from asking again for a
// while. Requests are kept in memory with a deadline: a manager restart drops them and the agent asks again.

// The states a pairing request answers with.
const (
	PairingPending    = "pending_approval" // waiting for the owner
	PairingRegistered = "registered"       // the peer is registered (the owner approved, or added it by hand)
)

const (
	pairingTTL         = 24 * time.Hour
	pairingCooldown    = 10 * time.Minute // after the owner rejects a request
	pairingWindow      = time.Minute
	pairingPerWindow   = 6
	maxPairingRequests = 20
	maxPairingBody     = 4 << 10
	credentialHintLen  = 6
)

// Stable error codes of pairing requests.
const (
	CodePairingUnknown = "a2a_pairing_unknown"
	CodePairingLimited = "a2a_pairing_limited"
)

var (
	errPairingCredential = newError(http.StatusForbidden, CodeForbidden,
		"a pairing request needs a credential whose only scope is a2a.lease:<peer_id>")
	errPairingLimited = newError(http.StatusTooManyRequests, CodePairingLimited, "too many pairing requests; try again later")
	errPairingUnknown = newError(http.StatusNotFound, CodePairingUnknown, "no pairing request is waiting for this peer")
)

// PairingAsk is what an agent sends with its pairing request: how the owner will see it.
type PairingAsk struct {
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
}

// PairingReply answers the asking agent.
type PairingReply struct {
	PeerID    string     `json:"peer_id"`
	State     string     `json:"state"`
	Duplicate bool       `json:"duplicate,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// PairingRequest is one waiting request as the owner sees it. The asking credential is named by its last characters
// only, the way Settings › Devices tells credentials apart.
type PairingRequest struct {
	PeerID         string    `json:"peer_id"`
	Name           string    `json:"name"`
	Description    string    `json:"description,omitempty"`
	State          string    `json:"state"`
	CredentialHint string    `json:"credential_hint,omitempty"`
	RequestedAt    time.Time `json:"requested_at"`
	ExpiresAt      time.Time `json:"expires_at"`

	grant LeaseCredential // who asked: checked again when the owner approves
}

// pairingBook keeps the waiting requests, the ids the owner rejected lately and each id's recent attempts.
type pairingBook struct {
	mu       sync.Mutex
	pending  map[string]PairingRequest
	declined map[string]time.Time   // peer id → until when it may not ask again
	attempts map[string][]time.Time // peer id → its attempts inside the window
}

// sweep drops what is over by now; the caller holds mu.
func (b *pairingBook) sweep(now time.Time) {
	if b.pending == nil {
		b.pending, b.declined, b.attempts = map[string]PairingRequest{}, map[string]time.Time{}, map[string][]time.Time{}
	}
	for id, r := range b.pending {
		if !now.Before(r.ExpiresAt) {
			delete(b.pending, id)
		}
	}
	for id, until := range b.declined {
		if !now.Before(until) {
			delete(b.declined, id)
		}
	}
	for id, list := range b.attempts {
		list = slices.DeleteFunc(list, func(at time.Time) bool { return !now.Before(at.Add(pairingWindow)) })
		if len(list) == 0 {
			delete(b.attempts, id)
		} else {
			b.attempts[id] = list
		}
	}
}

// admit counts an attempt of id and says whether it may go on: inside its window's budget and not rejected lately.
func (b *pairingBook) admit(id string, now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sweep(now)
	if len(b.attempts[id]) >= pairingPerWindow {
		return false
	}
	b.attempts[id] = append(b.attempts[id], now)
	_, declined := b.declined[id]
	return !declined
}

// add keeps r unless a request for its id already waits (that one is answered, unchanged).
func (b *pairingBook) add(r PairingRequest, now time.Time) (PairingRequest, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sweep(now)
	if old, ok := b.pending[r.PeerID]; ok {
		return old, true, nil
	}
	if _, declined := b.declined[r.PeerID]; declined {
		return PairingRequest{}, false, errPairingLimited
	}
	if len(b.pending) >= maxPairingRequests {
		return PairingRequest{}, false, errPairingLimited
	}
	b.pending[r.PeerID] = r
	return r, false, nil
}

// take removes and returns the waiting request of id.
func (b *pairingBook) take(id string, now time.Time) (PairingRequest, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sweep(now)
	r, ok := b.pending[id]
	delete(b.pending, id)
	return r, ok
}

// restore puts back a request whose approval failed for a passing reason, unless another took its place meanwhile.
func (b *pairingBook) restore(r PairingRequest, now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sweep(now)
	if _, ok := b.pending[r.PeerID]; !ok && now.Before(r.ExpiresAt) {
		b.pending[r.PeerID] = r
	}
}

// forget drops whatever request waits for id (the peer is registered now).
func (b *pairingBook) forget(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.pending, id)
}

// decline removes the waiting request of id and keeps id from asking again until the cooldown is over.
func (b *pairingBook) decline(id string, now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sweep(now)
	if _, ok := b.pending[id]; !ok {
		return false
	}
	delete(b.pending, id)
	b.declined[id] = now.Add(pairingCooldown)
	return true
}

func (b *pairingBook) list(now time.Time) []PairingRequest {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sweep(now)
	out := make([]PairingRequest, 0, len(b.pending))
	for _, r := range b.pending {
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b PairingRequest) int {
		return cmp.Or(a.RequestedAt.Compare(b.RequestedAt), strings.Compare(a.PeerID, b.PeerID))
	})
	return out
}

// pairingText checks what the agent says about itself: one line each, a name of at most 80 characters (the peer's id
// when it gives none) and a description of at most 500, without control or invisible formatting characters.
func pairingText(id string, ask PairingAsk) (string, string, error) {
	invisible := func(s string) bool {
		return hasControl(s) || strings.ContainsFunc(s, func(r rune) bool { return unicode.Is(unicode.Cf, r) })
	}
	name := strings.Join(strings.Fields(ask.Name), " ")
	desc := strings.TrimSpace(ask.Description)
	if utf8.RuneCountInString(name) > maxNameRunes || invisible(ask.Name) {
		return "", "", badRequest("name must be one line of at most 80 characters")
	}
	if utf8.RuneCountInString(desc) > maxDescriptionRunes || invisible(ask.Description) {
		return "", "", badRequest("description must be one line of at most 500 characters")
	}
	if name == "" {
		name = id
	}
	return name, desc, nil
}

func (d *Domain) pairingChanged() {
	if d.deps.PairingChanged != nil {
		d.deps.PairingChanged()
	}
}

// PairingRows are the waiting requests as the hub pushes them (assistant/rowsync), and when the first of them expires.
func (d *Domain) PairingRows(context.Context) (rows []proto.Row, next time.Time, err error) {
	for _, r := range d.PairingRequests() {
		raw, err := json.Marshal(r)
		if err != nil {
			return nil, time.Time{}, err
		}
		rows = append(rows, proto.Row{ID: r.PeerID, Row: raw})
		if next.IsZero() || r.ExpiresAt.Before(next) {
			next = r.ExpiresAt
		}
	}
	return rows, next, nil
}

func credentialHint(id string) string { return id[max(0, len(id)-credentialHintLen):] }

// RequestPairing records an agent's request to be registered as peerID. Only a credential the hub vouched for whose
// one scope is a2a.lease:<peerID> may ask. A peer already registered answers so; a request already waiting is
// answered unchanged.
func (d *Domain) RequestPairing(ctx context.Context, peerID string, ask PairingAsk) (PairingReply, error) {
	if !ValidPeerID(peerID) {
		return PairingReply{}, badRequest("peer_id must be 1-64 lower-case letters, digits, dots, underscores or hyphens")
	}
	grant, _ := ctx.Value(leaseCredentialKey{}).(LeaseCredential)
	if !grant.validFor(peerID) {
		return PairingReply{}, errPairingCredential
	}
	name, desc, err := pairingText(peerID, ask)
	if err != nil {
		return PairingReply{}, err
	}
	if !d.pairing.admit(peerID, d.now()) {
		return PairingReply{}, errPairingLimited
	}
	st, err := d.store()
	if err != nil {
		return PairingReply{}, err
	}
	if _, found, err := st.A2APeer(ctx, peerID); err != nil {
		return PairingReply{}, err
	} else if found {
		return PairingReply{PeerID: peerID, State: PairingRegistered}, nil
	}
	now := d.now()
	r, dup, err := d.pairing.add(PairingRequest{PeerID: peerID, Name: name, Description: desc, State: PairingPending,
		CredentialHint: credentialHint(grant.ID), RequestedAt: now, ExpiresAt: now.Add(pairingTTL), grant: grant}, now)
	if err != nil {
		return PairingReply{}, err
	}
	if !dup {
		d.pairingChanged()
	}
	return PairingReply{PeerID: peerID, State: PairingPending, Duplicate: dup, ExpiresAt: &r.ExpiresAt}, nil
}

// PairingRequests lists the waiting requests, oldest first.
func (d *Domain) PairingRequests() []PairingRequest { return d.pairing.list(d.now()) }

// ApprovePairing is the owner's approval of the request waiting for peerID: when the credential that asked is still
// live (not revoked, still holding only a2a.lease:<peerID>, from the same hub and manager), the peer is registered as
// a reverse pull-lease peer in the paired trust zone, with the name and description it asked with.
func (d *Domain) ApprovePairing(ctx context.Context, peerID string) (Peer, error) {
	r, ok := d.pairing.take(peerID, d.now())
	if !ok {
		return Peer{}, errPairingUnknown
	}
	creds := d.deps.Control.Credentials
	if creds == nil {
		d.pairing.restore(r, d.now())
		return Peer{}, errUnavailable
	}
	grants, err := creds.ScopedCredentials(ctx, extwire.A2ALeasePrefix+peerID)
	if err != nil {
		d.pairing.restore(r, d.now())
		return Peer{}, errUnavailable
	}
	live := slices.ContainsFunc(grants.Matches, func(m bus.CredentialMatch) bool { return m.ID == r.grant.ID })
	if !live || grants.Issuer != r.grant.Issuer || grants.ManagerID != r.grant.ManagerID {
		d.pairingChanged()
		return Peer{}, errStaleConnection // the credential that asked was revoked or replaced: the request goes with it
	}
	zone := string(a2awire.TrustPaired)
	req := PeerRequest{ID: peerID, Name: &r.Name, Binding: string(a2awire.BindingReversePullLease), TrustZone: &zone}
	if r.Description != "" {
		req.Description = &r.Description
	}
	p, err := d.CreatePeer(ctx, req)
	var e *Error
	restored := false
	switch {
	case err == nil || errors.As(err, &e) && e.Code == CodePeerExists:
		d.pairing.forget(peerID) // a request the agent sent again meanwhile has nothing left to wait for
	case errors.As(err, &e) && e.Status >= http.StatusInternalServerError:
		d.pairing.restore(r, d.now()) // the store was away: the owner may approve again
		restored = true
	}
	if !restored {
		d.pairingChanged()
	}
	if err != nil {
		return Peer{}, err
	}
	return p, nil
}

// RejectPairing is the owner's rejection of the request waiting for peerID.
func (d *Domain) RejectPairing(peerID string) error {
	if !d.pairing.decline(peerID, d.now()) {
		return errPairingUnknown
	}
	d.pairingChanged()
	return nil
}

// registerPairingRoutes mounts the pairing request routes (assistantwire a2a_pairing.go): the agent's request, which
// a credential holding a2a.lease:<peer_id> may make, and the owner's list, approval and rejection.
func (d *Domain) registerPairingRoutes(handle func(string, http.HandlerFunc), owner func(http.HandlerFunc) http.HandlerFunc) {
	handle(assistantwire.A2APairingRequestRoute, func(w http.ResponseWriter, r *http.Request) {
		peer := r.PathValue("peer_id")
		if scopes(r) == nil || !leaseMay(r)(peer) {
			writeErr(w, errPairingCredential)
			return
		}
		var in PairingAsk
		if !decodeLimit(w, r, &in, maxPairingBody) {
			return
		}
		out, err := d.RequestPairing(r.Context(), peer, in)
		reply(w, out, err)
	})
	handle(assistantwire.A2APairingRequestsRoute, owner(func(w http.ResponseWriter, r *http.Request) {
		apierr.WriteJSON(w, map[string]any{"requests": d.PairingRequests()})
	}))
	handle(assistantwire.A2APairingApproveRoute, owner(func(w http.ResponseWriter, r *http.Request) {
		out, err := d.ApprovePairing(r.Context(), r.PathValue("peer_id"))
		reply(w, out, err)
	}))
	handle(assistantwire.A2APairingRejectRoute, owner(func(w http.ResponseWriter, r *http.Request) {
		if err := d.RejectPairing(r.PathValue("peer_id")); err != nil {
			writeErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
}
