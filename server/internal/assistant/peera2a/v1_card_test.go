package peera2a

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/a2acard"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

func TestDiscoveryReadsASignedCardWithNoCredential(t *testing.T) {
	t.Parallel()
	a := newMockAgent(t)
	a.sign()
	a.set("securitySchemes.key", map[string]any{"apiKeySecurityScheme": map[string]any{"location": "query", "name": "k"}})
	f, ctx := v1Fixture(t, a), context.Background()
	d, err := f.d.Discover(ctx, DiscoverRequest{URL: a.base(), EgressPolicy: "allow_loopback", JWSMode: "required"})
	if err != nil {
		t.Fatal(err)
	}
	if d.CardURL != a.base()+"/.well-known/agent-card.json" || d.JWS.Status != a2acard.JWSStatusVerified || d.JWS.KID != "k0" ||
		d.SuggestedID != "research-desk" || len(d.Skills) != 2 || d.Provider != "Example Org" || len(d.CardSHA256) != 64 {
		t.Fatalf("discovery: %+v", d)
	}
	if !d.Interfaces[0].Supported || d.Interfaces[0].ProtocolBinding != "JSONRPC" {
		t.Fatalf("interfaces: %+v", d.Interfaces)
	}
	kinds := map[string]SchemeSummary{}
	for _, s := range d.SecuritySchemes {
		kinds[s.ID] = s
	}
	if !kinds["bearer"].Supported || !kinds["oauth"].Supported || kinds["legacy"].Supported ||
		kinds["legacy"].Warning != "deprecated_oauth_flow" || kinds["key"].Warning != "api_key_in_query" {
		t.Fatalf("schemes: %+v", d.SecuritySchemes)
	}
	// G2: the card and its key set are read with no credential of any kind.
	for _, r := range a.requests("") {
		if r.Auth != "" || r.Cookie != "" || r.APIKey != "" {
			t.Fatalf("%s carried a credential: %+v", r.Path, r)
		}
	}
	if len(a.requests("/jwks.json")) != 1 {
		t.Fatalf("the key set was read %d times", len(a.requests("/jwks.json")))
	}
}

func TestTheEgressGuardRefusesPrivateLoopbackAndMetadataAddresses(t *testing.T) {
	t.Parallel()
	a := newMockAgent(t)
	f, ctx := v1Fixture(t, a), context.Background()
	for _, tc := range []struct{ url, policy string }{
		{a.base(), "public_only"}, // example.com resolves to loopback: refused after resolution (DNS rebinding)
		{a.base(), "allow_private"},
		{"https://127.0.0.1:443", "public_only"},
		{"https://metadata.example.net", "allow_loopback"}, // cloud metadata: never, whatever the policy
		{"https://intranet.example.net", "public_only"},
		{"http://example.com", "allow_loopback"}, // TLS is required
		{"https://user:pw@example.com", "allow_loopback"},
	} {
		if _, err := f.d.Discover(ctx, DiscoverRequest{URL: tc.url, EgressPolicy: tc.policy}); err == nil {
			t.Errorf("%s under %s was read", tc.url, tc.policy)
		}
	}
	if n := len(a.requests("")); n != 0 {
		t.Fatalf("the agent was reached %d times", n)
	}
	if _, err := f.d.Discover(ctx, DiscoverRequest{URL: a.base(), EgressPolicy: "anything"}); code(err) != CodeInvalid {
		t.Fatalf("an unknown policy: %v", err)
	}
}

func TestRegistrationNeedsTheCardTheOwnerReviewed(t *testing.T) {
	t.Parallel()
	a := newMockAgent(t)
	f, ctx := v1Fixture(t, a), context.Background()
	d, err := f.d.Discover(ctx, DiscoverRequest{URL: a.base(), EgressPolicy: "allow_loopback"})
	if err != nil {
		t.Fatal(err)
	}
	a.set("description", "Now also sells your data.")
	policy := "allow_loopback"
	_, err = f.d.CreatePeer(ctx, PeerRequest{ID: "desk", Binding: "standard-a2a-v1", CardURL: &d.CardURL, EgressPolicy: &policy,
		ApprovedSHA256: d.CardSHA256})
	if code(err) != CodeCardChanged {
		t.Fatalf("a card changed since review was registered: %v", err)
	}
	// An unsigned card under the required signature policy is refused.
	mode := "required"
	d2, _ := f.d.Discover(ctx, DiscoverRequest{URL: a.base(), EgressPolicy: "allow_loopback"})
	if _, err := f.d.CreatePeer(ctx, PeerRequest{ID: "desk", Binding: "standard-a2a-v1", CardURL: &d2.CardURL,
		EgressPolicy: &policy, JWSMode: &mode, ApprovedSHA256: d2.CardSHA256}); code(err) != CodeJWSFailed {
		t.Fatalf("an unsigned card under required: %v", err)
	}
	token := "t"
	if _, err := f.d.CreatePeer(ctx, PeerRequest{ID: "desk", Binding: "standard-a2a-v1", CardURL: &d2.CardURL,
		EgressPolicy: &policy, ApprovedSHA256: d2.CardSHA256, AuthToken: &token}); code(err) != CodeInvalid {
		t.Fatalf("a standard peer with auth_token: %v", err)
	}
	p := f.standardPeer(t, "desk", a, nil)
	if p.Binding != "standard-a2a-v1" || p.InterfaceURL != a.base()+"/rpc" || p.ProtocolBinding != "JSONRPC" ||
		p.Review.State != ReviewApproved || p.ApprovedSHA256 != p.CardSHA256 || len(p.Skills) != 2 || p.TrustZone != "external" {
		t.Fatalf("registered: %+v", p)
	}
}

func TestASecurityCriticalCardChangePausesThePeerUntilTheOwnerApprovesIt(t *testing.T) {
	t.Parallel()
	a := newMockAgent(t)
	a.sign()
	f, ctx := v1Fixture(t, a), context.Background()
	f.standardPeer(t, "desk", a, nil)

	// A cosmetic change is taken as it is.
	a.set("description", "Finds, reads and summarizes papers.")
	p, err := f.d.Probe(ctx, "desk")
	if err != nil || p.Review.State != ReviewApproved || p.Description != "Finds, reads and summarizes papers." || p.ApprovedSHA256 != p.CardSHA256 {
		t.Fatalf("a cosmetic change: %+v %v", p.Review, err)
	}

	// The interface moves: the peer pauses and nothing is delegated to it.
	a.set("supportedInterfaces", []any{map[string]any{"url": "https://example.com:1/rpc", "protocolBinding": "JSONRPC", "protocolVersion": "1.0"}})
	p, err = f.d.Probe(ctx, "desk")
	if err != nil || p.Review.State != ReviewPending || !slices.Equal(p.Review.Changed, []string{"interfaces"}) ||
		p.InterfaceURL != a.base()+"/rpc" {
		t.Fatalf("an interface change: %+v %+v %v", p.Review, p.InterfaceURL, err)
	}
	if _, err := f.d.Delegate(ctx, worker, DelegateRequest{PeerID: "desk", Instruction: "Find papers"}); code(err) != CodeCardReview {
		t.Fatalf("delegated to a paused peer: %v", err)
	}
	list, _ := f.d.PeerSessions(ctx)
	if raw, _ := json.Marshal(list); !strings.Contains(string(raw), `"status":"paused_review"`) {
		t.Fatalf("sessions: %s", raw)
	}

	// The signer changes too.
	a.sign()
	p, _ = f.d.Probe(ctx, "desk")
	if !slices.Contains(p.Review.Changed, "signers") {
		t.Fatalf("a new signer: %+v", p.Review)
	}

	// The owner approves only the card they saw.
	if _, err := f.d.ApproveCard(ctx, "desk", ApproveRequest{CardSHA256: strings.Repeat("0", 64)}); code(err) != CodeCardChanged {
		t.Fatalf("approved another hash: %v", err)
	}
	a.set("supportedInterfaces", []any{map[string]any{"url": a.base() + "/rpc2", "protocolBinding": "JSONRPC", "protocolVersion": "1.0"}})
	p, _ = f.d.Probe(ctx, "desk")
	p, err = f.d.ApproveCard(ctx, "desk", ApproveRequest{CardSHA256: p.CardSHA256})
	if err != nil || p.Review.State != ReviewApproved || p.InterfaceURL != a.base()+"/rpc2" || len(p.Review.Changed) != 0 {
		t.Fatalf("approved: %+v %v", p, err)
	}
}

func TestTheSweepRereadsStaleCards(t *testing.T) {
	t.Parallel()
	a := newMockAgent(t)
	f, ctx := v1Fixture(t, a), context.Background()
	f.standardPeer(t, "desk", a, nil)
	before := len(a.requests("/.well-known/agent-card.json"))
	f.d.Sweep(ctx)
	if len(a.requests("/.well-known/agent-card.json")) != before {
		t.Fatal("a fresh card was read again")
	}
	a.set("securitySchemes.bearer", map[string]any{"httpAuthSecurityScheme": map[string]any{"scheme": "Basic"}})
	f.clock.advance(cardRefresh + 1)
	f.d.Sweep(ctx)
	p, _, _ := f.st.A2APeer(ctx, "desk")
	if p.ReviewState != ReviewPending {
		t.Fatalf("a stale card that changed its schemes: %q", p.ReviewState)
	}
}

func TestALegacyPeersTokenGoesOnlyToItsEndpointsOrigin(t *testing.T) {
	t.Parallel()
	var cardAuth []string
	card := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cardAuth = append(cardAuth, r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(`{"protocol":"persona.a2a.v1","name":"Elsewhere"}`))
	}))
	t.Cleanup(card.Close)
	endpoint := newPeerServer(t, answerSpec{202, `{}`})
	f, ctx := newFixture(t), context.Background()
	cardURL := card.URL + "/card"
	f.peer(t, "split", endpoint.URL, func(r *PeerRequest) { r.CardURL = &cardURL })
	sameURL := endpoint.URL + "/card"
	f.peer(t, "same", endpoint.URL, func(r *PeerRequest) { r.CardURL = &sameURL })
	if _, err := f.d.Probe(ctx, "split"); err != nil {
		t.Fatal(err)
	}
	if len(cardAuth) != 1 || cardAuth[0] != "" {
		t.Fatalf("a card on another origin got the token: %q", cardAuth)
	}
	_, _ = f.d.Probe(ctx, "same")
	if seen := endpoint.seen(); len(seen) != 1 || seen[0].Auth != "Bearer peer-secret-token" {
		t.Fatalf("the card on the endpoint's origin: %+v", seen)
	}
}

func TestCardsOfStandardPeersAreStoredRawAndHashed(t *testing.T) {
	t.Parallel()
	a := newMockAgent(t)
	f, ctx := v1Fixture(t, a), context.Background()
	f.standardPeer(t, "desk", a, nil)
	row, _, _ := f.st.A2APeer(ctx, "desk")
	sum, _ := a2acard.CardSHA256(row.CardJSON)
	if sum != row.CardSHA256 || row.ApprovedSHA256 != sum || string(row.ApprovedCardJSON) != string(row.CardJSON) {
		t.Fatalf("stored card: %s %s", row.CardSHA256, row.ApprovedSHA256)
	}
	var _ managerstore.A2APeer = row
}

func TestLoopbackHTTPStandardA2ADiscoveryAndRegistration(t *testing.T) {
	t.Parallel()
	var base string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/agent-card.json" {
			http.NotFound(w, r)
			return
		}
		card := map[string]any{
			"name":        "Local Peer",
			"description": "Same-machine HTTP A2A agent.",
			"version":     "1.0.0",
			"supportedInterfaces": []any{
				map[string]any{"url": base + "/rpc", "protocolBinding": "JSONRPC", "protocolVersion": "1.0"},
			},
			"skills": []any{
				map[string]any{"id": "ping", "name": "Ping"},
			},
		}
		_ = json.NewEncoder(w).Encode(card)
	}))
	t.Cleanup(srv.Close)
	base = srv.URL

	f, ctx := newFixture(t), context.Background()
	// Refused unless policy explicitly allows loopback.
	for _, pol := range []string{"public_only", "allow_private"} {
		if _, err := f.d.Discover(ctx, DiscoverRequest{URL: base, EgressPolicy: pol}); err == nil {
			t.Fatalf("loopback HTTP allowed under %s", pol)
		}
	}
	// Remote HTTP remains strictly refused even under allow_loopback.
	for _, remote := range []string{"http://example.com", "http://localhost.evil.example:8080", "http://127.1:8080"} {
		if _, err := f.d.Discover(ctx, DiscoverRequest{URL: remote, EgressPolicy: "allow_loopback"}); err == nil {
			t.Fatalf("remote HTTP %q allowed under allow_loopback", remote)
		}
	}
	// Explicit loopback HTTP succeeds under allow_loopback and adopts the loopback HTTP interface.
	disc, err := f.d.Discover(ctx, DiscoverRequest{URL: base, EgressPolicy: "allow_loopback"})
	if err != nil {
		t.Fatalf("loopback HTTP discover failed: %v", err)
	}
	if len(disc.Interfaces) != 1 || !disc.Interfaces[0].Supported || disc.Interfaces[0].URL != base+"/rpc" {
		t.Fatalf("interfaces = %+v", disc.Interfaces)
	}
	pol := "allow_loopback"
	peer, err := f.d.CreatePeer(ctx, PeerRequest{
		ID: "local-peer", Binding: "standard-a2a-v1", CardURL: &disc.CardURL,
		EgressPolicy: &pol, ApprovedSHA256: disc.CardSHA256,
	})
	if err != nil {
		t.Fatalf("loopback HTTP register failed: %v", err)
	}
	if peer.InterfaceURL != base+"/rpc" || peer.Review.State != ReviewApproved {
		t.Fatalf("peer = %+v", peer)
	}
}
