package peera2a

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/a2aclient"
	"github.com/shannon0321/jarvis/server/internal/a2awire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/egressguard"
)

// A standard peer's credentials: one per security scheme of its approved card, sealed with the manager's key (db
// sealedTables, so a key rotation re-seals them), written and never read back. Each is bound to the peer, its scheme
// and the origin of the interface it was written for (G2): a request to any other origin carries none of it. An
// OAuth 2.0 client credentials token is fetched from the card's https token URL through the egress guard, kept
// sealed, and renewed a minute before it expires; a token URL on another site than the agent's interface needs the
// owner's confirmation. The deprecated implicit and password flows are refused.

const maxSecretLen = 8192

// credentialSummary is a credential as the API shows it.
func credentialSummary(c managerstore.A2ACredential, endpoint string) CredentialSummary {
	var cfg credentialConfig
	_ = json.Unmarshal(c.Config, &cfg)
	out := CredentialSummary{SchemeID: c.SchemeID, Kind: c.Kind, HasCredential: c.SecretSealed != "",
		InterfaceOrigin: c.InterfaceOrigin, Fingerprint: c.Fingerprint, TokenURLConfirmed: cfg.TokenURLConfirmed}
	if c.Kind == CredClientCredentials {
		out.ExpiresAt = c.TokenExpiresAt
	}
	if u, err := url.Parse(endpoint); err == nil && egressguard.Origin(u) != c.InterfaceOrigin {
		out.OriginMismatch = true
	}
	return out
}

func validSecret(s string) bool {
	return s != "" && len(s) <= maxSecretLen && utf8.ValidString(s) && !hasControl(s)
}

// PutCredential writes the credential of scheme schemeID of a standard peer.
func (d *Domain) PutCredential(ctx context.Context, id, schemeID string, req CredentialRequest) (CredentialSummary, error) {
	st, err := d.store()
	if err != nil {
		return CredentialSummary{}, err
	}
	p, found, err := st.A2APeer(ctx, id)
	if err != nil {
		return CredentialSummary{}, err
	}
	if !found {
		return CredentialSummary{}, errPeerUnknown
	}
	if decodeV1(p).Managed {
		return CredentialSummary{}, errStaleConnection
	}
	if !standard(p.Binding) {
		return CredentialSummary{}, badRequest("only a standard A2A peer takes credentials by security scheme")
	}
	card, ok := approvedCard(p)
	scheme, listed := card.SecuritySchemes[schemeID]
	if !ok || !listed {
		return CredentialSummary{}, badRequest("the peer's approved card lists no security scheme " + clip(schemeID, 64))
	}
	kind, supported := credentialKind(scheme)
	if !supported {
		msg := "Persona cannot satisfy security scheme " + schemeID + " (" + scheme.Kind() + ")"
		if scheme.OAuth2 != nil {
			msg += ": only the OAuth 2.0 client credentials flow is supported; implicit and password are deprecated"
		}
		return CredentialSummary{}, newError(http.StatusUnprocessableEntity, CodeSchemeUnsupported, msg)
	}
	if req.Kind != kind {
		return CredentialSummary{}, badRequest("scheme " + schemeID + " takes a credential of kind " + kind)
	}
	iface, err := url.Parse(p.EndpointURL)
	if err != nil {
		return CredentialSummary{}, badRequest("the peer has no interface address")
	}
	now := d.now()
	c := managerstore.A2ACredential{PeerID: p.ID, SchemeID: schemeID, Kind: kind, InterfaceOrigin: egressguard.Origin(iface),
		CreatedAt: now, UpdatedAt: now}
	var cfg credentialConfig
	secret := ""
	switch kind {
	case CredBearer:
		secret = strings.TrimSpace(req.Token)
	case CredBasic:
		cfg.Username, secret = strings.TrimSpace(req.Username), req.Password
		if !validSecret(cfg.Username) || strings.Contains(cfg.Username, ":") {
			return CredentialSummary{}, badRequest("username is required, without a colon")
		}
	case CredAPIKey:
		cfg.APIKeyIn, cfg.APIKeyName, secret = scheme.APIKey.Location, scheme.APIKey.Name, strings.TrimSpace(req.Key)
	case CredClientCredentials:
		flow := scheme.OAuth2.Flows.ClientCredentials
		cfg.TokenURL, cfg.ClientID, secret = flow.TokenURL, strings.TrimSpace(req.ClientID), req.ClientSecret
		if !validSecret(cfg.ClientID) {
			return CredentialSummary{}, badRequest("client_id is required")
		}
		for _, s := range req.Scopes {
			if _, listed := flow.Scopes[s]; !listed {
				return CredentialSummary{}, badRequest("scope " + clip(s, 64) + " is not one the card offers")
			}
		}
		cfg.Scopes = req.Scopes
		if _, err := egressguard.CheckURL(cfg.TokenURL, d.egress(p.EgressPolicy, egressguard.Options{})); err != nil {
			return CredentialSummary{}, newError(http.StatusBadRequest, CodeEgressRefused, "the token URL is refused: "+err.Error())
		}
		cfg.TokenURLConfirmed = a2aclient.SameSite(cfg.TokenURL, p.EndpointURL) || req.ConfirmTokenURL
		if !cfg.TokenURLConfirmed {
			tu, _ := url.Parse(cfg.TokenURL)
			return CredentialSummary{}, newError(http.StatusConflict, CodeTokenURLUnconfirm,
				"the token URL is on another site ("+tu.Host+") than the agent; confirm it to send the client secret there")
		}
	}
	if !validSecret(secret) {
		return CredentialSummary{}, badRequest("the secret is required: one line, at most 8192 characters")
	}
	s := d.sealer()
	if s == nil {
		return CredentialSummary{}, newError(http.StatusServiceUnavailable, CodeUnavailable, "the secret key that seals credentials is unavailable")
	}
	if c.SecretSealed, err = s.Seal(secret); err != nil {
		return CredentialSummary{}, newError(http.StatusServiceUnavailable, CodeUnavailable, "the credential could not be sealed")
	}
	c.Fingerprint, c.Config = a2aclient.Fingerprint(secret), mustJSON(cfg)
	if err := replaceConnection(ctx, st, &p, func(tx *managerstore.PeerA2ATx) error { return tx.PutA2ACredential(c) }); err != nil {
		return CredentialSummary{}, err
	}
	return credentialSummary(c, p.EndpointURL), nil
}

// DeleteCredential removes the credential of a scheme.
func (d *Domain) DeleteCredential(ctx context.Context, id, schemeID string) error {
	st, err := d.store()
	if err != nil {
		return err
	}
	p, found, err := st.A2APeer(ctx, id)
	if err != nil {
		return err
	}
	if !found {
		return errNotFound
	}
	if decodeV1(p).Managed {
		return errStaleConnection
	}
	return replaceConnection(ctx, st, &p, func(tx *managerstore.PeerA2ATx) error {
		removed, err := tx.DeleteA2ACredential(id, schemeID)
		if err != nil {
			return err
		}
		if !removed {
			return errNotFound
		}
		return nil
	})
}

// credentialFor resolves the credential a request to a standard peer carries: for the first security requirement
// of the card (or any scheme when it names none) whose one scheme has a stored credential. nil when it has none.
func (d *Domain) credentialFor(ctx context.Context, st Store, p managerstore.A2APeer, card a2awire.AgentCard) (*a2aclient.Credential, error) {
	if len(card.SecuritySchemes) == 0 {
		return nil, nil
	}
	stored, err := st.A2ACredentials(ctx, p.ID)
	if err != nil || len(stored) == 0 {
		return nil, err
	}
	byScheme := map[string]managerstore.A2ACredential{}
	for _, c := range stored {
		byScheme[c.SchemeID] = c
	}
	var order []string
	for _, r := range card.SecurityRequirements {
		if len(r.Schemes) == 1 {
			for id := range r.Schemes {
				order = append(order, id)
			}
		}
	}
	for _, c := range stored {
		if !slices.Contains(order, c.SchemeID) {
			order = append(order, c.SchemeID)
		}
	}
	for _, schemeID := range order {
		c, ok := byScheme[schemeID]
		if _, listed := card.SecuritySchemes[schemeID]; !ok || !listed {
			continue
		}
		return d.openCredential(p, c)
	}
	return nil, nil
}

func (d *Domain) openCredential(p managerstore.A2APeer, c managerstore.A2ACredential) (*a2aclient.Credential, error) {
	s := d.sealer()
	if s == nil {
		return nil, newError(http.StatusServiceUnavailable, CodeUnavailable, "the secret key that opens credentials is unavailable")
	}
	secret, err := s.Open(c.SecretSealed)
	if err != nil {
		return nil, newError(http.StatusServiceUnavailable, CodeUnavailable, "the credential could not be opened")
	}
	var cfg credentialConfig
	_ = json.Unmarshal(c.Config, &cfg)
	out := &a2aclient.Credential{PeerID: p.ID, SchemeID: c.SchemeID, Origin: c.InterfaceOrigin, Kind: c.Kind,
		Secret: secret, Username: cfg.Username, APIKeyIn: cfg.APIKeyIn, APIKeyName: cfg.APIKeyName}
	if c.Kind == CredClientCredentials {
		if !cfg.TokenURLConfirmed {
			return nil, newError(http.StatusConflict, CodeTokenURLUnconfirm, "the token URL waits for the owner's confirmation")
		}
		out.Tokens = &a2aclient.ClientCredentials{TokenURL: cfg.TokenURL, ClientID: cfg.ClientID, ClientSecret: secret,
			Scopes: cfg.Scopes, HTTP: d.rpcClient(p.EgressPolicy), Cache: tokenCache{d: d, peer: p, scheme: c.SchemeID},
			Clock: d.clock, AllowInsecureTokenURL: egressguard.Policy(p.EgressPolicy) == egressguard.AllowLoopback && egressguard.IsLoopbackURL(cfg.TokenURL)}
	}
	return out, nil
}

// tokenCache keeps an OAuth credential's access token sealed in its row.
type tokenCache struct {
	d      *Domain
	peer   managerstore.A2APeer
	scheme string
}

func (t tokenCache) Load(ctx context.Context) (a2aclient.Token, bool) {
	st, err := t.d.store()
	if err != nil {
		return a2aclient.Token{}, false
	}
	creds, err := st.A2ACredentials(ctx, t.peer.ID)
	if err != nil {
		return a2aclient.Token{}, false
	}
	if activeConnection(ctx, st, t.peer) != nil {
		return a2aclient.Token{}, false
	}
	for _, c := range creds {
		if c.SchemeID != t.scheme || c.TokenSealed == "" || c.TokenExpiresAt == nil {
			continue
		}
		s := t.d.sealer()
		if s == nil {
			return a2aclient.Token{}, false
		}
		token, err := s.Open(c.TokenSealed)
		if err != nil {
			return a2aclient.Token{}, false
		}
		return a2aclient.Token{AccessToken: token, ExpiresAt: *c.TokenExpiresAt}, true
	}
	return a2aclient.Token{}, false
}

func (t tokenCache) Store(ctx context.Context, tok a2aclient.Token) error {
	st, err := t.d.store()
	if err != nil {
		return err
	}
	s := t.d.sealer()
	if s == nil {
		return errUnavailable
	}
	sealed, err := s.Seal(tok.AccessToken)
	if err != nil {
		return err
	}
	return st.PeerA2ATransaction(ctx, func(tx *managerstore.PeerA2ATx) error {
		if err := current(tx, t.peer); err != nil {
			return err
		}
		return tx.SetA2ACredentialToken(t.peer.ID, t.scheme, sealed, tok.ExpiresAt.UTC(), t.d.now())
	})
}

// standardClient is the A2A client of a standard peer's approved interface, with its credential.
func (d *Domain) standardClient(p managerstore.A2APeer, cred *a2aclient.Credential) (*a2aclient.Client, error) {
	v := decodeV1(p)
	if _, err := egressguard.CheckURL(p.EndpointURL, d.egress(p.EgressPolicy, egressguard.Options{})); err != nil {
		return nil, newError(http.StatusBadGateway, CodeEgressRefused, "the agent's interface is refused: "+err.Error())
	}
	return &a2aclient.Client{HTTP: d.rpcClient(p.EgressPolicy), Credential: cred,
		Interface: a2awire.AgentInterface{URL: p.EndpointURL, ProtocolBinding: v.ProtocolBinding, Tenant: v.Tenant,
			ProtocolVersion: v.ProtocolVersion},
		NewID: func() string { return "rpc_" + d.random(6) }}, nil
}

// clientFor is the client of a standard peer with its resolved credential.
func (d *Domain) clientFor(ctx context.Context, p managerstore.A2APeer) (*a2aclient.Client, error) {
	st, err := d.store()
	if err != nil {
		return nil, err
	}
	card, _ := approvedCard(p)
	cred, err := d.credentialFor(ctx, st, p, card)
	if err != nil {
		return nil, err
	}
	if err := activeConnection(ctx, st, p); err != nil {
		return nil, err
	}
	return d.standardClient(p, cred)
}
