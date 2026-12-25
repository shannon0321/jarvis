package peera2a

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/a2awire"
	"github.com/shannon0321/jarvis/server/internal/bus"
)

// leaseGrants is the hub's answer about the live credentials holding a lease scope.
type leaseGrants struct {
	mu   sync.Mutex
	ids  []string
	fail bool
}

func (g *leaseGrants) ScopedCredentials(context.Context, string) (bus.CredentialMatches, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.fail {
		return bus.CredentialMatches{}, errors.New("the hub is away")
	}
	out := bus.CredentialMatches{Issuer: "hub", ManagerID: "manager"}
	for _, id := range g.ids {
		out.Matches = append(out.Matches, bus.CredentialMatch{ID: id})
	}
	return out, nil
}

func (g *leaseGrants) set(fail bool, ids ...string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.fail, g.ids = fail, ids
}

func leaseGrant(id string, scopes ...string) LeaseCredential {
	return LeaseCredential{Issuer: "hub", ManagerID: "manager", ID: id, Role: "scoped", Scopes: scopes}
}

func pairingSetup(t *testing.T) (*fixture, *leaseGrants) {
	t.Helper()
	f := newFixture(t)
	g := &leaseGrants{ids: []string{"dev_0123456789ab"}}
	f.d.deps.Control = Control{Credentials: g}
	return f, g
}

func asLab(ctx context.Context) context.Context {
	return WithLeaseCredential(ctx, leaseGrant("dev_0123456789ab", "a2a.lease:lab"))
}

func TestAPairingRequestWaitsForTheOwnerAndGrantsNothingUntilApproved(t *testing.T) {
	t.Parallel()
	f, _ := pairingSetup(t)
	ctx := asLab(t.Context())
	first, err := f.d.RequestPairing(ctx, "lab", PairingAsk{Name: "  Lab   runner ", Description: "Runs the nightly checks"})
	if err != nil || first.State != PairingPending || first.Duplicate || first.ExpiresAt == nil {
		t.Fatalf("request: %+v %v", first, err)
	}
	again, err := f.d.RequestPairing(ctx, "lab", PairingAsk{Name: "Another name"})
	if err != nil || !again.Duplicate || !again.ExpiresAt.Equal(*first.ExpiresAt) {
		t.Fatalf("a repeated request must answer the waiting one unchanged: %+v %v", again, err)
	}
	if _, err := f.d.Pull(ctx, "lab", a2awire.LeasePullRequest{}); code(err) != CodePeerUnknown {
		t.Fatalf("a waiting request must grant no lease: %v", err)
	}
	if peers, _ := f.d.Peers(ctx); len(peers) != 0 {
		t.Fatalf("a waiting request must register nothing: %+v", peers)
	}
	list := f.d.PairingRequests()
	if len(list) != 1 || list[0].Name != "Lab runner" || list[0].Description != "Runs the nightly checks" || list[0].CredentialHint != "6789ab" {
		t.Fatalf("list: %+v", list)
	}
	raw, _ := json.Marshal(list)
	if strings.Contains(string(raw), "dev_0123456789ab") || strings.Contains(string(raw), "manager") {
		t.Fatalf("the owner's list must not carry the credential's identity: %s", raw)
	}

	p, err := f.d.ApprovePairing(t.Context(), "lab")
	if err != nil || p.ID != "lab" || p.Name != "Lab runner" || p.Binding != string(a2awire.BindingReversePullLease) ||
		p.TrustZone != string(a2awire.TrustPaired) || !p.Enabled || p.Managed || p.EndpointURL != "" {
		t.Fatalf("approve: %+v %v", p, err)
	}
	if _, err := f.d.Pull(ctx, "lab", a2awire.LeasePullRequest{}); err != nil {
		t.Fatalf("an approved peer pulls: %v", err)
	}
	if got := f.d.PairingRequests(); len(got) != 0 {
		t.Fatalf("an approved request stays: %+v", got)
	}
	if r, err := f.d.RequestPairing(ctx, "lab", PairingAsk{}); err != nil || r.State != PairingRegistered {
		t.Fatalf("a registered peer's request: %+v %v", r, err)
	}
	if _, err := f.d.ApprovePairing(t.Context(), "lab"); code(err) != CodePairingUnknown {
		t.Fatalf("a second approval: %v", err)
	}
}

func TestOnlyAMinimalLeaseCredentialForThatPeerMayAskToPair(t *testing.T) {
	t.Parallel()
	f, _ := pairingSetup(t)
	for name, ctx := range map[string]context.Context{
		"no credential":       t.Context(),
		"another peer":        WithLeaseCredential(t.Context(), leaseGrant("dev_0123456789ab", "a2a.lease:other")),
		"a broader grant":     WithLeaseCredential(t.Context(), leaseGrant("dev_0123456789ab", "a2a.lease:lab", "a2a.callback:lab")),
		"a full credential":   WithLeaseCredential(t.Context(), LeaseCredential{Issuer: "hub", ManagerID: "manager", ID: "dev_0123456789ab", Role: "full", Scopes: []string{"a2a.lease:lab"}}),
		"no issuer behind it": WithLeaseCredential(t.Context(), LeaseCredential{ManagerID: "manager", ID: "dev_0123456789ab", Role: "scoped", Scopes: []string{"a2a.lease:lab"}}),
	} {
		if _, err := f.d.RequestPairing(ctx, "lab", PairingAsk{}); code(err) != CodeForbidden {
			t.Errorf("%s: %v, want forbidden", name, err)
		}
	}
	for _, ask := range []PairingAsk{{Name: strings.Repeat("n", 81)}, {Name: "two\nlines"}, {Name: "hidden\u200bmark"},
		{Description: strings.Repeat("d", 501)}, {Description: "tab\tinside"}} {
		if _, err := f.d.RequestPairing(asLab(t.Context()), "lab", ask); code(err) != CodeInvalid {
			t.Errorf("%+v: %v, want invalid", ask, err)
		}
	}
	if _, err := f.d.RequestPairing(asLab(t.Context()), "Lab!", PairingAsk{}); code(err) != CodeInvalid {
		t.Errorf("an invalid peer id: %v", err)
	}
	if got := f.d.PairingRequests(); len(got) != 0 {
		t.Fatalf("a refused request was kept: %+v", got)
	}

	mux := f.mux()
	for name, rec := range map[string]interface{ Result() *http.Response }{
		"owner credential": call(mux, "POST", "/api/v1/a2a/lease/lab/pairing", `{}`, "full"),
		"another peer":     call(mux, "POST", "/api/v1/a2a/lease/lab/pairing", `{}`, "scoped", "a2a.lease:other"),
		"other scope":      call(mux, "POST", "/api/v1/a2a/lease/lab/pairing", `{}`, "scoped", "a2a.callback:lab"),
		// the headers alone are not the hub's word: without the transport's credential identity it is refused
		"headers only": call(mux, "POST", "/api/v1/a2a/lease/lab/pairing", `{}`, "scoped", "a2a.lease:lab"),
	} {
		if res := rec.Result(); res.StatusCode != http.StatusForbidden {
			t.Errorf("%s: HTTP %d, want 403", name, res.StatusCode)
		}
	}
}

func TestOnlyTheOwnerListsApprovesOrRejectsPairingRequests(t *testing.T) {
	t.Parallel()
	f, _ := pairingSetup(t)
	if _, err := f.d.RequestPairing(asLab(t.Context()), "lab", PairingAsk{Name: "Lab"}); err != nil {
		t.Fatal(err)
	}
	mux := f.mux()
	for _, path := range []string{"/api/v1/a2a/pairing-requests/lab/approve", "/api/v1/a2a/pairing-requests/lab/reject"} {
		for _, scopes := range [][]string{{"a2a.lease:lab"}, {"a2a.callback"}, nil} {
			if rec := call(mux, "POST", path, "", "scoped", scopes...); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), CodeForbidden) {
				t.Fatalf("%s by a scoped credential %v: %d %s", path, scopes, rec.Code, rec.Body)
			}
		}
	}
	if rec := call(mux, "GET", "/api/v1/a2a/pairing-requests", "", "scoped", "a2a.lease:lab"); rec.Code != http.StatusForbidden {
		t.Fatalf("a scoped credential listed the requests: %d", rec.Code)
	}
	if peers, _ := f.d.Peers(t.Context()); len(peers) != 0 || len(f.d.PairingRequests()) != 1 {
		t.Fatalf("a refused approval changed something: %+v", peers)
	}
	rec := call(mux, "GET", "/api/v1/a2a/pairing-requests", "", "full")
	var list struct{ Requests []PairingRequest }
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &list) != nil || len(list.Requests) != 1 ||
		list.Requests[0].PeerID != "lab" || list.Requests[0].State != PairingPending {
		t.Fatalf("owner list: %d %s", rec.Code, rec.Body)
	}
	rec = call(mux, "POST", "/api/v1/a2a/pairing-requests/lab/approve", "", "full")
	var p Peer
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &p) != nil || p.ID != "lab" || p.TrustZone != "paired" {
		t.Fatalf("owner approve: %d %s", rec.Code, rec.Body)
	}
	if rec := call(mux, "POST", "/api/v1/a2a/pairing-requests/lab/reject", "", "full"); rec.Code != http.StatusNotFound ||
		!strings.Contains(rec.Body.String(), CodePairingUnknown) {
		t.Fatalf("rejecting a handled request: %d %s", rec.Code, rec.Body)
	}
}

func TestARejectedPeerCoolsDownAndPairingRequestsAreBounded(t *testing.T) {
	t.Parallel()
	f, _ := pairingSetup(t)
	ctx := asLab(t.Context())
	if _, err := f.d.RequestPairing(ctx, "lab", PairingAsk{}); err != nil {
		t.Fatal(err)
	}
	if err := f.d.RejectPairing("lab"); err != nil {
		t.Fatal(err)
	}
	if err := f.d.RejectPairing("lab"); code(err) != CodePairingUnknown {
		t.Fatalf("a second rejection: %v", err)
	}
	if _, err := f.d.RequestPairing(ctx, "lab", PairingAsk{}); code(err) != CodePairingLimited {
		t.Fatalf("a rejected peer asked again at once: %v", err)
	}
	f.clock.advance(pairingCooldown)
	if r, err := f.d.RequestPairing(ctx, "lab", PairingAsk{}); err != nil || r.State != PairingPending {
		t.Fatalf("after the cooldown: %+v %v", r, err)
	}

	// each peer's attempts inside a window are bounded, duplicates included
	f.clock.advance(pairingWindow)
	for i := range pairingPerWindow {
		if _, err := f.d.RequestPairing(ctx, "lab", PairingAsk{}); err != nil {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if _, err := f.d.RequestPairing(ctx, "lab", PairingAsk{}); code(err) != CodePairingLimited {
		t.Fatalf("a burst was not limited: %v", err)
	}
	f.clock.advance(pairingWindow)
	if _, err := f.d.RequestPairing(ctx, "lab", PairingAsk{}); err != nil {
		t.Fatalf("after the window: %v", err)
	}

	// the waiting requests are bounded too
	for i := 1; i < maxPairingRequests; i++ {
		id := fmt.Sprintf("peer-%02d", i)
		if _, err := f.d.RequestPairing(WithLeaseCredential(t.Context(), leaseGrant("dev_"+id, "a2a.lease:"+id)), id, PairingAsk{}); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
	}
	if _, err := f.d.RequestPairing(WithLeaseCredential(t.Context(), leaseGrant("dev_over", "a2a.lease:over")), "over", PairingAsk{}); code(err) != CodePairingLimited {
		t.Fatalf("one request too many: %v", err)
	}

	// and they expire
	f.clock.advance(pairingTTL)
	if got := f.d.PairingRequests(); len(got) != 0 {
		t.Fatalf("expired requests stay: %d", len(got))
	}
	if _, err := f.d.ApprovePairing(t.Context(), "lab"); code(err) != CodePairingUnknown {
		t.Fatalf("approving an expired request: %v", err)
	}
}

func TestApprovalNeedsTheAskingCredentialStillLive(t *testing.T) {
	t.Parallel()
	f, grants := pairingSetup(t)
	if _, err := f.d.RequestPairing(asLab(t.Context()), "lab", PairingAsk{}); err != nil {
		t.Fatal(err)
	}
	grants.set(true)
	if _, err := f.d.ApprovePairing(t.Context(), "lab"); code(err) != CodeUnavailable {
		t.Fatalf("approval while the hub is away: %v", err)
	}
	if got := f.d.PairingRequests(); len(got) != 1 {
		t.Fatalf("a passing failure dropped the request: %+v", got)
	}
	grants.set(false, "dev_another00")
	if _, err := f.d.ApprovePairing(t.Context(), "lab"); code(err) != CodeConnectionChanged {
		t.Fatalf("approval after the asking credential was revoked: %v", err)
	}
	if peers, _ := f.d.Peers(t.Context()); len(peers) != 0 || len(f.d.PairingRequests()) != 0 {
		t.Fatalf("a revoked credential's request registered or stayed: %+v", peers)
	}

	f.d.deps.Control = Control{}
	if _, err := f.d.RequestPairing(asLab(t.Context()), "lab", PairingAsk{}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.d.ApprovePairing(t.Context(), "lab"); code(err) != CodeUnavailable {
		t.Fatalf("approval without a way to check the credential: %v", err)
	}
}

func TestAPeerTheOwnerAddedMeanwhileEndsItsPairingRequest(t *testing.T) {
	t.Parallel()
	f, _ := pairingSetup(t)
	if _, err := f.d.RequestPairing(asLab(t.Context()), "lab", PairingAsk{}); err != nil {
		t.Fatal(err)
	}
	zone, name := "external", "Added by hand"
	if _, err := f.d.CreatePeer(t.Context(), PeerRequest{ID: "lab", Name: &name, Binding: string(a2awire.BindingReversePullLease), TrustZone: &zone}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.d.ApprovePairing(t.Context(), "lab"); code(err) != CodePeerExists {
		t.Fatalf("approving over a registered peer: %v", err)
	}
	if peers, _ := f.d.Peers(t.Context()); len(peers) != 1 || peers[0].TrustZone != "external" || peers[0].Name != name {
		t.Fatalf("the approval changed the owner's own registration: %+v", peers)
	}
	if got := f.d.PairingRequests(); len(got) != 0 {
		t.Fatalf("the request stays: %+v", got)
	}
}

func TestConcurrentPairingApprovalsRegisterThePeerOnce(t *testing.T) {
	t.Parallel()
	f, _ := pairingSetup(t)
	ctx := asLab(t.Context())
	if _, err := f.d.RequestPairing(ctx, "lab", PairingAsk{}); err != nil {
		t.Fatal(err)
	}
	var approved, unknown atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			switch _, err := f.d.ApprovePairing(t.Context(), "lab"); code(err) {
			case "":
				approved.Add(1)
			case CodePairingUnknown, CodePeerExists:
				unknown.Add(1)
			default:
				t.Errorf("approve: %v", err)
			}
		}()
		go func() {
			defer wg.Done()
			_, _ = f.d.RequestPairing(ctx, "lab", PairingAsk{})
			_ = f.d.PairingRequests()
		}()
	}
	wg.Wait()
	if approved.Load() != 1 || unknown.Load() != 7 {
		t.Fatalf("approved %d times, refused %d", approved.Load(), unknown.Load())
	}
	f.clock.advance(time.Second)
	if peers, _ := f.d.Peers(t.Context()); len(peers) != 1 {
		t.Fatalf("peers: %+v", peers)
	}
}

func TestPairingChangedFiresOnRequestApproveRejectAndStaleDrop(t *testing.T) {
	t.Parallel()
	f, creds := pairingSetup(t)
	var changes atomic.Int32
	f.d.deps.PairingChanged = func() { changes.Add(1) }

	ctx := asLab(t.Context())
	if _, err := f.d.RequestPairing(ctx, "lab", PairingAsk{Name: "Lab Agent"}); err != nil {
		t.Fatal(err)
	}
	if got := changes.Load(); got != 1 {
		t.Fatalf("new pairing request changes = %d, want 1", got)
	}
	// Duplicate request does not emit an extra change notification.
	if reply, err := f.d.RequestPairing(ctx, "lab", PairingAsk{Name: "Lab Agent"}); err != nil || !reply.Duplicate {
		t.Fatalf("duplicate request = (%+v, %v)", reply, err)
	}
	if got := changes.Load(); got != 1 {
		t.Fatalf("duplicate pairing request changes = %d, want 1", got)
	}
	// Reject emits a change.
	if err := f.d.RejectPairing("lab"); err != nil {
		t.Fatal(err)
	}
	if got := changes.Load(); got != 2 {
		t.Fatalf("reject changes = %d, want 2", got)
	}
	// After cooldown, a new request + approve emits two more changes.
	f.clock.advance(pairingCooldown + time.Second)
	if _, err := f.d.RequestPairing(ctx, "lab", PairingAsk{Name: "Lab Agent"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.d.ApprovePairing(t.Context(), "lab"); err != nil {
		t.Fatal(err)
	}
	if got := changes.Load(); got != 4 {
		t.Fatalf("request+approve changes = %d, want 4", got)
	}
	// Stale credential drop during approve emits a change; transient credential unavailability restores without change.
	otherCtx := WithLeaseCredential(t.Context(), leaseGrant("cred-other", "a2a.lease:other"))
	creds.set(false, "dev_0123456789ab", "cred-other")
	if _, err := f.d.RequestPairing(otherCtx, "other", PairingAsk{Name: "Other"}); err != nil {
		t.Fatal(err)
	}
	if got := changes.Load(); got != 5 {
		t.Fatalf("other request changes = %d, want 5", got)
	}
	creds.set(true, "dev_0123456789ab", "cred-other")
	if _, err := f.d.ApprovePairing(t.Context(), "other"); code(err) != CodeUnavailable {
		t.Fatalf("transient approve err = %v", err)
	}
	if got := changes.Load(); got != 5 {
		t.Fatalf("restored transient approve should not notify, got %d", got)
	}
	creds.set(false, "dev_0123456789ab")
	if _, err := f.d.ApprovePairing(t.Context(), "other"); !errors.Is(err, errStaleConnection) {
		t.Fatalf("stale approve err = %v", err)
	}
	if got := changes.Load(); got != 6 {
		t.Fatalf("stale credential drop changes = %d, want 6", got)
	}
}

// The hub pushes the owner's list as rows, and nothing is written when a request expires: the source says when it does.
func TestPairingRowsSayWhenTheFirstRequestExpires(t *testing.T) {
	f, _ := pairingSetup(t)
	if rows, next, err := f.d.PairingRows(t.Context()); err != nil || len(rows) != 0 || !next.IsZero() {
		t.Fatalf("without requests: %v, next %v, %v", rows, next, err)
	}
	if _, err := f.d.RequestPairing(asLab(t.Context()), "lab", PairingAsk{Name: "Lab"}); err != nil {
		t.Fatal(err)
	}
	rows, next, err := f.d.PairingRows(t.Context())
	want, _ := json.Marshal(f.d.PairingRequests()[0])
	if err != nil || len(rows) != 1 || rows[0].ID != "lab" || string(rows[0].Row) != string(want) || !next.Equal(f.clock.Now().Add(pairingTTL)) {
		t.Fatalf("rows %+v, next %v, %v; want %s", rows, next, err, want)
	}
}
