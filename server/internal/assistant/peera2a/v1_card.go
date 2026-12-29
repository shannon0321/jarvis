package peera2a

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/a2acard"
	"github.com/shannon0321/jarvis/server/internal/a2awire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/egressguard"
)

// A standard agent's card is read from its well-known address with no credential at all (G2), through the egress
// guard (no private, loopback or metadata address unless the owner allowed it for this peer, TLS 1.2 or later, at
// most three redirects on the same origin), bounded and sanitized, and its signature checked as the peer's policy
// asks. The owner approves the card's hash when registering the agent. A card read later that changes what is
// security-critical (its interfaces, its security schemes or requirements, who signs it) pauses the peer until the
// owner approves it again (Rug-Pull); a change of anything else is taken as it is.

const (
	cardTimeout  = 15 * time.Second
	cardRefresh  = 6 * time.Hour
	maxSkillView = 64
)

// egress is the guarded client's options for a peer's policy.
func (d *Domain) egress(policy string, o egressguard.Options) egressguard.Options {
	o.Policy, o.RequireHTTPS = egressguard.Policy(policy), true
	o.AllowLoopbackHTTP = o.Policy == egressguard.AllowLoopback
	if o.Timeout == 0 {
		o.Timeout = postTimeout
	}
	if d.deps.Egress != nil {
		o = d.deps.Egress(o)
	}
	return o
}

// cardClient reads cards and key sets: no credential, three redirects on the card's origin.
func (d *Domain) cardClient(policy string) *http.Client {
	return egressguard.Client(d.egress(policy, egressguard.Options{Timeout: cardTimeout,
		MaxRedirects: a2acard.MaxRedirects, SameOrigin: true}))
}

// rpcClient talks to an agent's interface and its token endpoint: never a redirect.
func (d *Domain) rpcClient(policy string) *http.Client {
	return egressguard.Client(d.egress(policy, egressguard.Options{Timeout: postTimeout}))
}

// keySets fetches a card's signing keys (jku) the way cards are fetched.
type keySets struct{ c *http.Client }

func (k keySets) JWKS(ctx context.Context, jku string) ([]byte, error) {
	return a2acard.Fetch(ctx, k.c, jku)
}

// readCard is a standard agent's card, read and checked: its raw JSON, the card, the warnings and the signature.
type readCard struct {
	URL      string
	Raw      []byte
	Card     a2awire.AgentCard
	Warnings []string
	JWS      a2acard.JWSResult
	SHA256   string
	Security string
}

func (d *Domain) fetchCard(ctx context.Context, cardURL, policy, mode, pin string) (readCard, error) {
	if _, err := egressguard.CheckURL(cardURL, d.egress(policy, egressguard.Options{})); err != nil {
		return readCard{}, newError(http.StatusBadRequest, CodeEgressRefused, "the card's address is refused: "+err.Error())
	}
	ctx, cancel := context.WithTimeout(ctx, cardTimeout)
	defer cancel()
	c := d.cardClient(policy)
	raw, err := a2acard.Fetch(ctx, c, cardURL)
	if err != nil {
		if errors.Is(err, egressguard.ErrRefused) {
			return readCard{}, newError(http.StatusBadGateway, CodeEgressRefused, "the card's address is refused: "+err.Error())
		}
		return readCard{}, newError(http.StatusBadGateway, CodeCardFailed, "the card could not be read: "+err.Error())
	}
	card, warnings, err := a2acard.Parse(raw, false)
	if err != nil {
		return readCard{}, newError(http.StatusBadGateway, CodeCardFailed, "the card is not a valid A2A v1.0 card: "+err.Error())
	}
	out := readCard{URL: cardURL, Raw: raw, Card: a2acard.Sanitize(card), Warnings: warnings}
	out.JWS = a2acard.Verify(ctx, raw, a2acard.VerifyOptions{Mode: a2acard.JWSMode(mode), PinnedThumbprint: pin,
		CardURL: cardURL, Keys: keySets{c}})
	if out.SHA256, err = a2acard.CardSHA256(raw); err == nil {
		out.Security, err = a2acard.SecuritySHA256(raw)
	}
	if err != nil {
		return readCard{}, newError(http.StatusBadGateway, CodeCardFailed, "the card cannot be canonicalized: "+err.Error())
	}
	return out, nil
}

// pickInterface is the interface Persona speaks to: JSON-RPC first, then HTTP+JSON, of protocol version 1.
// HTTPS is always required except for explicit loopback targets when the peer's egress policy is allow_loopback.
func pickInterface(c a2awire.AgentCard, policy string) (a2awire.AgentInterface, bool) {
	for _, want := range []string{a2awire.ProtocolJSONRPC, a2awire.ProtocolHTTPJSON} {
		for _, i := range c.SupportedInterfaces {
			if strings.EqualFold(i.ProtocolBinding, want) && supportedVersion(i.ProtocolVersion) &&
				allowedInterfaceURL(i.URL, policy) {
				i.ProtocolBinding = want
				return i, true
			}
		}
	}
	return a2awire.AgentInterface{}, false
}

func allowedInterfaceURL(raw, policy string) bool {
	low := strings.ToLower(raw)
	if strings.HasPrefix(low, "https://") {
		return true
	}
	return egressguard.Policy(policy) == egressguard.AllowLoopback &&
		strings.HasPrefix(low, "http://") && egressguard.IsLoopbackURL(raw)
}

func supportedVersion(v string) bool { return v == "1" || v == "1.0" || strings.HasPrefix(v, "1.") }

func skillSummaries(c a2awire.AgentCard) []SkillSummary {
	out := []SkillSummary{}
	for _, s := range c.Skills[:min(len(c.Skills), maxSkillView)] {
		out = append(out, SkillSummary{ID: s.ID, Name: clip(s.Name, 120), Description: clip(s.Description, 600),
			Tags: s.Tags[:min(len(s.Tags), 12)]})
	}
	return out
}

// schemeSummaries lists a card's security schemes by id, with what Persona can satisfy (phase 1: HTTP Bearer and
// Basic, an API key, OAuth 2.0 client credentials; never the deprecated implicit or password flows).
func schemeSummaries(c a2awire.AgentCard) []SchemeSummary {
	ids := make([]string, 0, len(c.SecuritySchemes))
	for id := range c.SecuritySchemes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := []SchemeSummary{}
	for _, id := range ids {
		s := c.SecuritySchemes[id]
		v := SchemeSummary{ID: id, Kind: s.Kind()}
		_, v.Supported = credentialKind(s)
		switch {
		case s.HTTPAuth != nil:
			v.Detail = "HTTP " + s.HTTPAuth.Scheme
		case s.APIKey != nil:
			v.Detail = s.APIKey.Location + " " + s.APIKey.Name
			if s.APIKey.Location == a2awire.APIKeyQuery {
				v.Warning = "api_key_in_query"
			}
		case s.OAuth2 != nil:
			v.Detail = "OAuth 2.0 " + s.OAuth2.Flows.Flow()
			if f := s.OAuth2.Flows.ClientCredentials; f != nil {
				if u, err := url.Parse(f.TokenURL); err == nil {
					v.Detail += " · " + u.Host
				}
			}
			if flow := s.OAuth2.Flows.Flow(); flow == a2awire.FlowImplicit || flow == a2awire.FlowPassword {
				v.Warning = "deprecated_oauth_flow"
			}
		case s.OpenIDConnect != nil:
			v.Detail = "OpenID Connect"
		case s.MTLS != nil:
			v.Detail = "mutual TLS"
		}
		out = append(out, v)
	}
	return out
}

// credentialKind is the kind of credential that satisfies scheme s, false when Persona cannot satisfy it.
func credentialKind(s a2awire.SecurityScheme) (string, bool) {
	switch {
	case s.HTTPAuth != nil && s.HTTPAuth.IsBearer():
		return CredBearer, true
	case s.HTTPAuth != nil && s.HTTPAuth.IsBasic():
		return CredBasic, true
	case s.APIKey != nil && slices.Contains([]string{a2awire.APIKeyHeader, a2awire.APIKeyCookie, a2awire.APIKeyQuery}, s.APIKey.Location) && s.APIKey.Name != "":
		return CredAPIKey, true
	case s.OAuth2 != nil && s.OAuth2.Flows.Flow() == a2awire.FlowClientCredentials && s.OAuth2.Flows.ClientCredentials.TokenURL != "":
		return CredClientCredentials, true
	}
	return "", false
}

func approvedCard(p managerstore.A2APeer) (a2awire.AgentCard, bool) {
	var c a2awire.AgentCard
	if len(p.ApprovedCardJSON) < 3 || json.Unmarshal(p.ApprovedCardJSON, &c) != nil {
		return a2awire.AgentCard{}, false
	}
	return a2acard.Sanitize(c), true
}

// checkSkill refuses a skill hint the peer's approved card does not list.
func checkSkill(p managerstore.A2APeer, skill string) error {
	if skill == "" {
		return nil
	}
	card, ok := approvedCard(p)
	if !ok || !slices.ContainsFunc(card.Skills, func(s a2awire.AgentSkill) bool { return s.ID == skill }) {
		return badRequest("peer " + p.ID + " lists no skill " + skill)
	}
	return nil
}

func suggestedID(c a2awire.AgentCard, cardURL string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(c.Name) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
		case b.Len() > 0 && (r == ' ' || r == '-' || r == '_' || r == '.'):
			b.WriteByte('-')
		}
	}
	id := strings.Trim(b.String(), "-")
	if !ValidPeerID(id) {
		if u, err := url.Parse(cardURL); err == nil {
			id = strings.ReplaceAll(strings.ToLower(u.Hostname()), ".", "-")
		}
	}
	if len(id) > 40 {
		id = strings.TrimRight(id[:40], "-")
	}
	if !ValidPeerID(id) {
		return "agent"
	}
	return id
}

func jwsSummary(mode, pin string, r a2acard.JWSResult) JWSSummary {
	return JWSSummary{Mode: mode, Status: r.Status, KID: r.KID, Thumbprint: r.Thumbprint, PinnedThumbprint: pin,
		Error: clip(r.Error, 200)}
}

func checkPolicies(policy, mode string) error {
	if _, err := egressguard.ParsePolicy(policy); err != nil {
		return badRequest("egress_policy must be public_only, allow_private or allow_loopback")
	}
	if !slices.Contains([]a2acard.JWSMode{a2acard.JWSOff, a2acard.JWSVerifyIfPresent, a2acard.JWSRequired}, a2acard.JWSMode(mode)) {
		return badRequest("jws_mode must be off, verify_if_present or required")
	}
	return nil
}

// Discover reads a standard agent's card before it is registered: what the owner reviews and approves.
func (d *Domain) Discover(ctx context.Context, req DiscoverRequest) (Discovery, error) {
	policy, mode := cmpOr(req.EgressPolicy, string(egressguard.PublicOnly)), cmpOr(req.JWSMode, string(a2acard.JWSVerifyIfPresent))
	if err := checkPolicies(policy, mode); err != nil {
		return Discovery{}, err
	}
	cardURL, err := a2acard.WellKnownURL(strings.TrimSpace(req.URL))
	if err != nil || len(req.URL) > maxURLLen {
		return Discovery{}, badRequest("url must be the agent's https address or its card's")
	}
	rc, err := d.fetchCard(ctx, cardURL, policy, mode, strings.TrimSpace(req.PinnedThumbprint))
	if err != nil {
		return Discovery{}, err
	}
	out := Discovery{CardURL: cardURL, CardSHA256: rc.SHA256, SecuritySHA256: rc.Security,
		SuggestedID: suggestedID(rc.Card, cardURL), Name: clip(rc.Card.Name, maxNameRunes),
		Description: clip(rc.Card.Description, maxDescriptionRunes), Version: clip(rc.Card.Version, 40),
		Skills: skillSummaries(rc.Card), SecuritySchemes: schemeSummaries(rc.Card),
		JWS: jwsSummary(mode, req.PinnedThumbprint, rc.JWS), Warnings: append([]string{}, rc.Warnings...)}
	if rc.Card.Provider != nil {
		out.Provider = clip(rc.Card.Provider.Organization, 120)
	}
	out.Streaming = rc.Card.Capabilities.Streaming != nil && *rc.Card.Capabilities.Streaming
	picked, ok := pickInterface(rc.Card, policy)
	for _, i := range rc.Card.SupportedInterfaces {
		out.Interfaces = append(out.Interfaces, InterfaceSummary{URL: i.URL, ProtocolBinding: i.ProtocolBinding,
			ProtocolVersion: i.ProtocolVersion, Supported: ok && i.URL == picked.URL})
	}
	if !ok {
		out.Warnings = append(out.Warnings, "no_supported_interface")
	}
	if rc.JWS.Status == a2acard.JWSStatusFailed {
		out.Warnings = append(out.Warnings, "jws_failed")
	}
	return out, nil
}

// adoptCard makes the card the peer's approved one: its interface, name, description and skills.
func adoptCard(p *managerstore.A2APeer, rc readCard, now time.Time) error {
	iface, ok := pickInterface(rc.Card, p.EgressPolicy)
	if !ok {
		return newError(http.StatusUnprocessableEntity, CodeCardFailed,
			"the card lists no https JSON-RPC or HTTP+JSON interface of protocol version 1")
	}
	if rc.JWS.Status == a2acard.JWSStatusFailed {
		return newError(http.StatusUnprocessableEntity, CodeJWSFailed, "the card's signature does not verify: "+rc.JWS.Error)
	}
	v := decodeV1(*p)
	p.EndpointURL, p.CardURL = iface.URL, rc.URL
	v.ProtocolBinding, v.ProtocolVersion, v.Tenant = iface.ProtocolBinding, iface.ProtocolVersion, iface.Tenant
	if p.Name == "" || p.Name == p.ID {
		p.Name = clip(strings.Join(strings.Fields(rc.Card.Name), " "), maxNameRunes)
	}
	p.Description = clip(strings.TrimSpace(rc.Card.Description), maxDescriptionRunes)
	ids := []string{}
	for _, s := range rc.Card.Skills {
		if len(ids) < maxCapabilities && s.ID != "" && len(s.ID) <= maxCapabilityLen && !strings.ContainsAny(s.ID, " \t") {
			ids = append(ids, s.ID)
		}
	}
	p.Capabilities = mustJSON(ids)
	p.CardJSON, p.CardSHA256, p.ApprovedSHA256, p.ApprovedCardJSON = rc.Raw, rc.SHA256, rc.SHA256, rc.Raw
	p.ReviewState = ReviewApproved
	v.SecuritySHA256, v.ApprovedSecuritySHA256, v.ReviewChanged, v.ReviewDetectedAt = rc.Security, rc.Security, nil, nil
	v.JWSStatus, v.JWSKID, v.JWSThumbprint, v.JWSError = rc.JWS.Status, rc.JWS.KID, rc.JWS.Thumbprint, clip(rc.JWS.Error, 200)
	v.Streaming = rc.Card.Capabilities.Streaming != nil && *rc.Card.Capabilities.Streaming
	v.ExtendedCard = rc.Card.Capabilities.ExtendedAgentCard != nil && *rc.Card.Capabilities.ExtendedAgentCard
	v.Warnings = rc.Warnings
	p.V1 = mustJSON(v)
	p.CardCheckedAt, p.CardError = &now, ""
	return nil
}

// registerStandard reads the card of a standard agent being registered; the owner approved the hash they saw, and
// a card that changed since is refused.
func (d *Domain) registerStandard(ctx context.Context, p *managerstore.A2APeer, req PeerRequest) error {
	raw := ""
	if req.CardURL != nil {
		raw = *req.CardURL
	} else if req.EndpointURL != nil {
		raw = *req.EndpointURL
	}
	cardURL, err := a2acard.WellKnownURL(strings.TrimSpace(raw))
	if err != nil {
		return badRequest("card_url must be the agent's https address or its card's")
	}
	rc, err := d.fetchCard(ctx, cardURL, p.EgressPolicy, p.JWSMode, p.PinnedThumbprint)
	if err != nil {
		return err
	}
	if req.ApprovedSHA256 == "" {
		return badRequest("approved_sha256 is required: the card hash the owner reviewed (POST /api/v1/a2a/discover)")
	}
	if rc.SHA256 != req.ApprovedSHA256 {
		return newError(http.StatusConflict, CodeCardChanged, "the card changed since it was reviewed; review it again")
	}
	return adoptCard(p, rc, d.now())
}

// refreshCard reads a standard peer's card again. The same card changes nothing; a card that differs only in what
// is not security-critical is taken; any other change, or a signature that no longer verifies, pauses the peer for
// the owner's review.
func (d *Domain) refreshCard(ctx context.Context, p managerstore.A2APeer) (managerstore.A2APeer, error) {
	now := d.now()
	p.CardCheckedAt = &now
	rc, err := d.fetchCard(ctx, p.CardURL, p.EgressPolicy, p.JWSMode, p.PinnedThumbprint)
	if err != nil {
		p.CardError = clip(err.Error(), 300)
		return p, err
	}
	p.CardError = ""
	v := decodeV1(p)
	p.CardJSON, p.CardSHA256, v.SecuritySHA256 = rc.Raw, rc.SHA256, rc.Security
	v.JWSStatus, v.JWSKID, v.JWSThumbprint, v.JWSError = rc.JWS.Status, rc.JWS.KID, rc.JWS.Thumbprint, clip(rc.JWS.Error, 200)
	var changed []string
	switch {
	case rc.SHA256 == p.ApprovedSHA256:
	case rc.JWS.Status == a2acard.JWSStatusFailed:
		changed = []string{"signers"}
	default:
		changed = a2acard.SecurityDiff(p.ApprovedCardJSON, rc.Raw)
	}
	if rc.JWS.Status == a2acard.JWSStatusFailed && !slices.Contains(changed, "signers") {
		changed = append(changed, "signers")
	}
	switch {
	case len(changed) > 0:
		if p.ReviewState != ReviewPending || v.ReviewDetectedAt == nil {
			v.ReviewDetectedAt = &now
		}
		p.ReviewState, v.ReviewChanged = ReviewPending, changed
		p.V1 = mustJSON(v)
		d.logf("a2a: peer %s changed its card (%s): paused for the owner's review", p.ID, strings.Join(changed, ", "))
	case rc.SHA256 != p.ApprovedSHA256:
		p.V1 = mustJSON(v)
		if err := adoptCard(&p, rc, now); err != nil {
			return p, err
		}
	default:
		p.ReviewState, v.ReviewChanged, v.ReviewDetectedAt = ReviewApproved, nil, nil
		p.V1 = mustJSON(v)
	}
	p.UpdatedAt = now
	return p, nil
}

// ApproveCard approves the card a paused standard peer shows now: the hash the owner reviewed must still be it.
func (d *Domain) ApproveCard(ctx context.Context, id string, req ApproveRequest) (Peer, error) {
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
	if !standard(p.Binding) {
		return Peer{}, badRequest("only a standard A2A peer has a card to approve")
	}
	if req.CardSHA256 == "" || req.CardSHA256 != p.CardSHA256 {
		return Peer{}, newError(http.StatusConflict, CodeCardChanged, "the card changed since it was reviewed; review it again")
	}
	card, warnings, err := a2acard.Parse(p.CardJSON, false)
	if err != nil {
		return Peer{}, newError(http.StatusUnprocessableEntity, CodeCardFailed, "the card is not valid: "+err.Error())
	}
	v := decodeV1(p)
	security, _ := a2acard.SecuritySHA256(p.CardJSON)
	rc := readCard{URL: p.CardURL, Raw: p.CardJSON, Card: a2acard.Sanitize(card), Warnings: warnings,
		JWS:    a2acard.JWSResult{Status: v.JWSStatus, KID: v.JWSKID, Thumbprint: v.JWSThumbprint, Error: v.JWSError},
		SHA256: p.CardSHA256, Security: security}
	if err := adoptCard(&p, rc, d.now()); err != nil {
		return Peer{}, err
	}
	p.UpdatedAt = d.now()
	if err := replaceConnection(ctx, st, &p, nil); err != nil {
		return Peer{}, err
	}
	return d.peerView(ctx, st, p), nil
}

// TestPeer reads a standard peer's card again with no credential and tries its credentials: the token endpoint of
// an OAuth one, and the extended card when the agent offers it.
func (d *Domain) TestPeer(ctx context.Context, id string) (TestResult, error) {
	st, err := d.store()
	if err != nil {
		return TestResult{}, err
	}
	p, found, err := st.A2APeer(ctx, id)
	if err != nil {
		return TestResult{}, err
	}
	if !found {
		return TestResult{}, errPeerUnknown
	}
	if decodeV1(p).Managed {
		return TestResult{}, errStaleConnection
	}
	if !standard(p.Binding) {
		return TestResult{Card: "not_applicable", Auth: "unknown"}, nil
	}
	out := TestResult{Card: "ok", Auth: "none"}
	next, err := d.refreshCard(ctx, p)
	if perr := replaceConnection(ctx, st, &next, nil); perr != nil {
		return TestResult{}, perr
	}
	switch {
	case err != nil:
		out.Card, out.Detail = "error", err.Error()
	case next.ReviewState == ReviewPending:
		out.Card, out.Detail = "changed", "the card changed: "+strings.Join(decodeV1(next).ReviewChanged, ", ")
	}
	if out.Card != "ok" || !next.Enabled {
		return out, nil
	}
	card, _ := approvedCard(next)
	if len(card.SecuritySchemes) > 0 {
		cred, cerr := d.credentialFor(ctx, st, next, card)
		if err := activeConnection(ctx, st, next); err != nil {
			return TestResult{}, err
		}
		switch {
		case cerr != nil:
			out.Auth, out.Detail = "error", cmpOr(out.Detail, cerr.Error())
		case cred == nil:
			out.Auth = "missing"
		default:
			out.Auth = "ok"
			if cred.Tokens != nil {
				if _, err := cred.Tokens.Token(ctx); err != nil {
					out.Auth, out.Detail = "error", cmpOr(out.Detail, "the token endpoint refused: "+err.Error())
				}
			}
			if out.Auth == "ok" && decodeV1(next).ExtendedCard {
				c, err := d.standardClient(next, cred)
				if err == nil {
					_, err = c.GetExtendedAgentCard(ctx)
				}
				if err != nil {
					out.Auth, out.Detail = "error", cmpOr(out.Detail, "the agent refused the credential: "+err.Error())
				}
			}
		}
	}
	out.OK = out.Card == "ok" && (out.Auth == "ok" || out.Auth == "none")
	return out, nil
}

// refreshCards reads again the card of one standard peer whose card is older than cardRefresh.
func (d *Domain) refreshCards(ctx context.Context, st Store) {
	peers, err := st.A2APeers(ctx)
	if err != nil {
		return
	}
	for _, p := range peers {
		if !standard(p.Binding) || !p.Enabled || p.CardCheckedAt != nil && d.now().Sub(*p.CardCheckedAt) < cardRefresh {
			continue
		}
		next, err := d.refreshCard(ctx, p)
		if err != nil {
			d.logf("a2a: refresh the card of %s: %v", p.ID, err)
		}
		if err := replaceConnection(ctx, st, &next, nil); err != nil {
			d.logf("a2a: record the card of %s: %v", p.ID, err)
		}
		return // one a sweep: a card read is slow
	}
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
