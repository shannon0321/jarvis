package peera2a

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/a2acard"
	"github.com/shannon0321/jarvis/server/internal/a2awire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/egressguard"
	"github.com/shannon0321/jarvis/server/internal/extwire"
)

const (
	maxNameRunes        = 80
	maxDescriptionRunes = 500
	maxURLLen           = 2048
	maxCapabilities     = 32
	maxCapabilityLen    = 64
	maxTokenLen         = 4096
	maxPerHourLimit     = 1000
)

// ValidPeerID reports whether id names a peer: 1 to 64 lower-case ASCII letters, digits, dots, underscores or hyphens.
func ValidPeerID(id string) bool { return extwire.ValidAdapterID(id) }

// checkURL accepts an absolute https address, or http to the owner's own machine or network (a local gateway).
func checkURL(name, raw string, required bool) error {
	if raw == "" && !required {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || len(raw) > maxURLLen || hasControl(raw) || u.Host == "" || u.User != nil {
		return badRequest(name + " must be an absolute http(s) address without credentials")
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if localHost(u.Hostname()) {
			return nil
		}
		return badRequest(name + " must use https unless it is on this machine or the local network")
	}
	return badRequest(name + " must be an http(s) address")
}

func localHost(host string) bool {
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast())
}

func checkCapabilities(list []string) ([]string, error) {
	if len(list) > maxCapabilities {
		return nil, badRequest(fmt.Sprintf("a peer lists at most %d capabilities", maxCapabilities))
	}
	out := []string{}
	for _, c := range list {
		c = strings.TrimSpace(c)
		if c == "" || len(c) > maxCapabilityLen || hasControl(c) || strings.ContainsAny(c, " \t") {
			return nil, badRequest("each capability is 1-64 characters without spaces")
		}
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out, nil
}

// apply puts the fields req gives onto p, checked.
func (d *Domain) apply(p *managerstore.A2APeer, req PeerRequest) error {
	if req.Name != nil {
		name := strings.Join(strings.Fields(*req.Name), " ")
		if utf8.RuneCountInString(name) > maxNameRunes {
			return badRequest("name must be at most 80 characters")
		}
		p.Name = name
	}
	if req.Description != nil {
		desc := strings.TrimSpace(*req.Description)
		if utf8.RuneCountInString(desc) > maxDescriptionRunes || strings.ContainsRune(desc, 0) {
			return badRequest("description must be at most 500 characters")
		}
		p.Description = desc
	}
	if leased(p.Binding) && (req.EndpointURL != nil || req.CardURL != nil || req.AuthToken != nil) {
		return badRequest("a reverse pull-lease peer has no address and no token: its agent pulls with a2a.lease:" + p.ID)
	}
	if req.EndpointURL != nil {
		p.EndpointURL = strings.TrimSpace(*req.EndpointURL)
	}
	if err := checkURL("endpoint_url", p.EndpointURL, bindingOf(*p) == string(a2awire.BindingPersonaPush)); err != nil {
		return err
	}
	if req.CardURL != nil {
		p.CardURL = strings.TrimSpace(*req.CardURL)
	}
	if err := checkURL("card_url", p.CardURL, false); err != nil {
		return err
	}
	if req.Capabilities != nil {
		caps, err := checkCapabilities(*req.Capabilities)
		if err != nil {
			return err
		}
		p.Capabilities = mustJSON(caps)
	}
	if req.AuthToken != nil {
		token := strings.TrimSpace(*req.AuthToken)
		switch {
		case token == "":
			p.AuthTokenSealed = ""
		case len(token) > maxTokenLen || hasControl(token):
			return badRequest("auth_token must be at most 4096 characters on one line")
		default:
			s := d.sealer()
			if s == nil {
				return newError(http.StatusServiceUnavailable, CodeUnavailable, "the secret key that seals peer tokens is unavailable")
			}
			sealed, err := s.Seal(token)
			if err != nil {
				return newError(http.StatusServiceUnavailable, CodeUnavailable, "the peer token could not be sealed")
			}
			p.AuthTokenSealed = sealed
		}
	}
	if req.Enabled != nil {
		p.Enabled = *req.Enabled
	}
	if req.MaxPerHour != nil {
		if *req.MaxPerHour < 0 || *req.MaxPerHour > maxPerHourLimit {
			return badRequest("max_per_hour must be between 0 and 1000 (0: the default)")
		}
		p.MaxPerHour = *req.MaxPerHour
	}
	return nil
}

// Peers lists the registered peers.
func (d *Domain) Peers(ctx context.Context) ([]Peer, error) {
	st, err := d.store()
	if err != nil {
		return nil, err
	}
	rows, err := st.A2APeers(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Peer, 0, len(rows))
	for _, p := range rows {
		out = append(out, d.peerView(ctx, st, p))
	}
	return out, nil
}

// CreatePeer registers a peer, enabled unless the request says otherwise.
func (d *Domain) CreatePeer(ctx context.Context, req PeerRequest) (Peer, error) {
	if !ValidPeerID(req.ID) {
		return Peer{}, badRequest("id must be 1-64 lower-case letters, digits, dots, underscores or hyphens")
	}
	st, err := d.store()
	if err != nil {
		return Peer{}, err
	}
	if _, found, err := st.A2APeer(ctx, req.ID); err != nil {
		return Peer{}, err
	} else if found {
		return Peer{}, errAlreadyRegistered
	}
	p, err := d.prepareRegistration(ctx, req)
	if err != nil {
		return Peer{}, err
	}
	err = st.PeerA2ATransaction(ctx, func(tx *managerstore.PeerA2ATx) error { return insertConnection(tx, p, managerstore.A2AIdentity{}) })
	if err != nil {
		return Peer{}, err
	}
	return d.peerView(ctx, st, p), nil
}

func (d *Domain) prepareRegistration(ctx context.Context, req PeerRequest) (managerstore.A2APeer, error) {
	now := d.now()
	binding := cmpOr(req.Binding, string(a2awire.BindingPersonaPush))
	if !a2awire.Binding(binding).Valid() {
		return managerstore.A2APeer{}, badRequest("binding must be persona-push-v1, standard-a2a-v1 or reverse-pull-lease")
	}
	p := managerstore.A2APeer{ConfigVersion: 1, IdentityGeneration: 1, ID: req.ID, Capabilities: json.RawMessage("[]"), Enabled: true, CreatedAt: now, UpdatedAt: now,
		Binding: binding, TrustZone: string(a2awire.TrustExternal), EgressPolicy: string(egressguard.PublicOnly),
		JWSMode: string(a2acard.JWSVerifyIfPresent)}
	if err := applyPolicies(&p, req); err != nil {
		return managerstore.A2APeer{}, err
	}
	if standard(binding) {
		if req.AuthToken != nil {
			return managerstore.A2APeer{}, badRequest("a standard A2A peer takes credentials by security scheme, not auth_token")
		}
		if err := d.registerStandard(ctx, &p, req); err != nil {
			return managerstore.A2APeer{}, err
		}
		req.EndpointURL, req.CardURL = nil, nil
	}
	if err := d.apply(&p, req); err != nil {
		return managerstore.A2APeer{}, err
	}
	return p, nil
}

// applyPolicies puts the trust zone, egress policy and card signature policy a request gives onto p.
func applyPolicies(p *managerstore.A2APeer, req PeerRequest) error {
	if req.TrustZone != nil {
		if !a2awire.TrustZone(*req.TrustZone).Valid() {
			return badRequest("trust_zone must be paired or external")
		}
		p.TrustZone = *req.TrustZone
	}
	if req.EgressPolicy != nil {
		p.EgressPolicy = *req.EgressPolicy
	}
	if req.JWSMode != nil {
		p.JWSMode = *req.JWSMode
	}
	if req.PinnedThumbprint != nil {
		pin := strings.TrimSpace(*req.PinnedThumbprint)
		if len(pin) > 128 || hasControl(pin) || strings.ContainsAny(pin, " =") {
			return badRequest("pinned_thumbprint is an RFC 7638 base64url SHA-256 thumbprint")
		}
		p.PinnedThumbprint = pin
	}
	return checkPolicies(p.EgressPolicy, p.JWSMode)
}

// UpdatePeer changes the fields req gives.
func (d *Domain) UpdatePeer(ctx context.Context, id string, req PeerRequest) (Peer, error) {
	if req.ID != "" && req.ID != id {
		return Peer{}, badRequest("a peer's id cannot change")
	}
	st, err := d.store()
	if err != nil {
		return Peer{}, err
	}
	p, found, err := st.A2APeer(ctx, id)
	if err != nil {
		return Peer{}, err
	}
	if !found {
		return Peer{}, errPeerUnknown
	}
	if decodeV1(p).Managed {
		return Peer{}, errStaleConnection
	}
	if req.Binding != "" && req.Binding != bindingOf(p) {
		return Peer{}, badRequest("a peer's binding cannot change: register it again")
	}
	if err := applyPolicies(&p, req); err != nil {
		return Peer{}, err
	}
	if req.EndpointURL != nil && strings.TrimSpace(*req.EndpointURL) != p.EndpointURL && p.AuthTokenSealed != "" && req.AuthToken == nil {
		return Peer{}, badRequest("changing the endpoint requires replacing or clearing its credential")
	}
	if standard(p.Binding) && (req.EndpointURL != nil || req.CardURL != nil || req.AuthToken != nil) {
		return Peer{}, badRequest("a standard A2A peer's addresses come from its approved card, its credentials by scheme")
	}
	if err := d.apply(&p, req); err != nil {
		return Peer{}, err
	}
	p.UpdatedAt = d.now()
	if err := replaceConnection(ctx, st, &p, nil); err != nil {
		return Peer{}, err
	}
	return d.peerView(ctx, st, p), nil
}

// DeletePeer removes a peer; its tasks stay as history.
func (d *Domain) DeletePeer(ctx context.Context, id string) error {
	st, err := d.store()
	if err != nil {
		return err
	}
	p, found, err := st.A2APeer(ctx, id)
	if err != nil {
		return err
	}
	if !found {
		return errPeerUnknown
	}
	return st.PeerA2ATransaction(ctx, func(tx *managerstore.PeerA2ATx) error {
		if err := unmanaged(tx, p); err != nil {
			return err
		}
		return retireConnection(tx, p, d.now())
	})
}

// Probe reads the peer's card (GET card_url) and takes its name, description and capabilities from it. A card that
// cannot be read is recorded on the peer and answered as an error.
func (d *Domain) Probe(ctx context.Context, id string) (Peer, error) {
	st, err := d.store()
	if err != nil {
		return Peer{}, err
	}
	p, found, err := st.A2APeer(ctx, id)
	if err != nil {
		return Peer{}, err
	}
	if !found {
		return Peer{}, errPeerUnknown
	}
	if decodeV1(p).Managed {
		return Peer{}, errStaleConnection
	}
	if standard(p.Binding) {
		next, err := d.refreshCard(ctx, p)
		if perr := replaceConnection(ctx, st, &next, nil); perr != nil {
			return Peer{}, perr
		}
		return d.peerView(ctx, st, next), err
	}
	if p.CardURL == "" {
		return Peer{}, badRequest("the peer has no card_url to read")
	}
	card, cardErr := d.readCard(ctx, p)
	now := d.now()
	p.CardCheckedAt, p.CardError = &now, ""
	if cardErr != nil {
		p.CardError = clip(cardErr.Error(), 300)
	} else {
		if card.Name != "" {
			p.Name = clip(strings.Join(strings.Fields(card.Name), " "), maxNameRunes)
		}
		if card.Description != "" {
			p.Description = clip(strings.TrimSpace(card.Description), maxDescriptionRunes)
		}
		if caps := cardCapabilities(card.Capabilities); caps != nil {
			p.Capabilities = mustJSON(caps)
		}
		p.UpdatedAt = now
	}
	if err := replaceConnection(ctx, st, &p, nil); err != nil {
		return Peer{}, err
	}
	if cardErr != nil {
		return toPeer(p), newError(http.StatusBadGateway, CodeCardFailed, "the peer's card could not be read: "+cardErr.Error())
	}
	return toPeer(p), nil
}

func (d *Domain) readCard(ctx context.Context, p managerstore.A2APeer) (Card, error) {
	ctx, cancel := context.WithTimeout(ctx, postTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.CardURL, nil)
	if err != nil {
		return Card{}, err
	}
	req.Header.Set("Accept", "application/json")
	if sameOrigin(p.CardURL, p.EndpointURL) { // G2: the token goes only where the peer's endpoint is
		if err := d.authorize(req, p); err != nil {
			return Card{}, err
		}
	}
	resp, err := d.http.Do(req)
	if err != nil {
		return Card{}, errors.New("the card did not answer")
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxBodyRead))
	if resp.StatusCode != http.StatusOK {
		return Card{}, fmt.Errorf("the card answered HTTP %d", resp.StatusCode)
	}
	var card Card
	if json.Unmarshal(body, &card) != nil {
		return Card{}, errors.New("the card is not a JSON object")
	}
	if card.Protocol != Protocol {
		return Card{}, fmt.Errorf("the card speaks %q, not %s", clip(card.Protocol, 40), Protocol)
	}
	if card.ID != "" && card.ID != p.ID {
		return Card{}, fmt.Errorf("the card is peer %q's, not %q's", clip(card.ID, 64), p.ID)
	}
	return card, nil
}

// cardCapabilities reads a card's capabilities: names, or objects with an id or a name. nil when it lists none
// that can be kept.
func cardCapabilities(raw json.RawMessage) []string {
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) != nil {
		return nil
	}
	var names []string
	for _, item := range items {
		var name string
		if json.Unmarshal(item, &name) != nil {
			var obj struct{ ID, Name string }
			_ = json.Unmarshal(item, &obj)
			name = obj.ID
			if name == "" {
				name = obj.Name
			}
		}
		names = append(names, name)
	}
	caps, err := checkCapabilities(names)
	if err != nil || len(caps) == 0 {
		return nil
	}
	return caps
}

// authorize puts the peer's token on req as a bearer credential, when the peer has one.
func (d *Domain) authorize(req *http.Request, p managerstore.A2APeer) error {
	if p.AuthTokenSealed == "" {
		return nil
	}
	s := d.sealer()
	if s == nil {
		return errors.New("the secret key that opens the peer's token is unavailable")
	}
	token, err := s.Open(p.AuthTokenSealed)
	if err != nil {
		return errors.New("the peer's token could not be opened")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	return nil
}

// sameOrigin reports whether two absolute URLs share scheme, host and port.
func sameOrigin(a, b string) bool {
	ua, err := url.Parse(a)
	if err != nil {
		return false
	}
	ub, err := url.Parse(b)
	return err == nil && ua.Host != "" && egressguard.Origin(ua) == egressguard.Origin(ub)
}

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}
