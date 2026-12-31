package peera2a

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/a2awire"
	"github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/bus"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/egressguard"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type pairingFixture struct {
	offline error
	*fixture
	grants  []bus.CredentialMatch
	cards   []proto.Interaction
	ops     []approval.Operation
	session proto.Session
}

func (f *pairingFixture) ScopedCredentials(context.Context, string) (bus.CredentialMatches, error) {
	return bus.CredentialMatches{ManagerID: "manager", Issuer: "hub", Matches: f.grants}, nil
}
func pairing(base *fixture) *pairingFixture {
	f := &pairingFixture{fixture: base, session: proto.Session{SourceInstanceID: "first"}}
	f.d.deps.Control = Control{Credentials: f, Current: func(context.Context, string, string) (proto.Session, string, error) {
		return f.session, "owner-message", f.offline
	}, Present: func(_ context.Context, ix proto.Interaction, op approval.Operation) error {
		f.cards = append(f.cards, ix)
		f.ops = append(f.ops, op)
		return nil
	}}
	return f
}
func (f *pairingFixture) propose(t *testing.T, action, value string) *proto.ConnectionApproval {
	t.Helper()
	raw := json.RawMessage(`{"action":"` + action + `","key":"connections.a2a","value":` + value + `}`)
	proof := proto.SourcePermission{At: f.clock.Now(), Session: "main", Generation: "one", Class: "prompting", Digest: proto.SourceCallDigest("persona_settings", raw)}
	ctx := devicewire.WithSourcePermission(t.Context(), proof)
	if _, err := f.d.manage(ctx, "local", "main", raw); err != nil {
		t.Fatal(action, err)
	}
	return f.cards[len(f.cards)-1].Connection
}
func (f *pairingFixture) allow(t *testing.T) error {
	t.Helper()
	ix := f.cards[len(f.cards)-1]
	ctx := assistantwire.WithDeviceDecision(t.Context(), assistantwire.DeviceDecision{DeviceID: "device", ManagerID: "manager", Issuer: "hub", InteractionID: ix.ID})
	yes := true
	_, err := f.ops[len(f.ops)-1].Apply(ctx, proto.Resolution{Action: ix.Connection.Digest, Allow: &yes})
	return err
}
func TestConnectionDeliveryIsOneLocalObservation(t *testing.T) {
	t.Parallel()
	f := pairing(newFixture(t))
	f.grants = []bus.CredentialMatch{{ID: "device-a"}}
	f.propose(t, "add", `{"id":"lab","name":"Lab","binding":"reverse-pull-lease","credential_ref":"existing-match"}`)
	if err := f.allow(t); err != nil {
		t.Fatal(err)
	}
	observe := func(n int) {
		t.Helper()
		if err := f.d.ObserveConnections(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := len(f.router.deliveries()); got != n {
			t.Fatalf("want %d notices got %d", n, got)
		}
	}
	observe(0)
	ctx := WithLeaseCredential(t.Context(), leasePlan(f.fixture).Grant)
	pull := func() {
		t.Helper()
		out, err := f.d.Pull(ctx, "lab", a2awire.LeasePullRequest{})
		if err != nil || len(out.Leases) != 0 {
			t.Fatal("pull", err)
		}
	}
	pull()
	f.offline = context.DeadlineExceeded
	observe(0)
	f.offline = nil
	f.session.Status = proto.StatusWorking
	observe(0)
	f.session.Status = proto.StatusIdle
	observe(1)
	pull()
	observe(1)
	f.propose(t, "test", `{"id":"lab","version":1}`)
	if err := f.allow(t); err != nil {
		t.Fatal(err)
	}
	observe(1)
	f.clock.advance(3 * time.Minute)
	observe(2)
	pull()
	observe(2)
	f.propose(t, "set", `{"id":"lab","version":1,"intent":"pause"}`)
	if err := f.allow(t); err != nil {
		t.Fatal(err)
	}
	if _, err := f.d.Pull(ctx, "lab", a2awire.LeasePullRequest{}); err == nil {
		t.Fatal("paused")
	}
	f.session.SourceInstanceID = "changed"
	observe(2)
}
func TestNativeGrantHandoffFencesTheOldGeneration(t *testing.T) {
	t.Parallel()
	f := pairing(newFixture(t))
	before := leasePlan(f.fixture)
	applyChange(t, f.fixture, before, "registered")
	card := f.propose(t, "set", `{"id":"lab","version":1,"intent":"rotate"}`)
	if card.Credential != "new" || card.Retire != "device-a" {
		t.Fatal(card)
	}
	if err := f.allow(t); err != nil {
		t.Fatal(err)
	}
	old := WithLeaseCredential(t.Context(), before.Grant)
	if _, err := f.d.Pull(old, "lab", a2awire.LeasePullRequest{}); err == nil {
		t.Fatal("old grant")
	}
	if p := readConnection(t, f.fixture, "lab"); p.Enabled || p.IdentityGeneration != 2 {
		t.Fatal("not reserved")
	}
	f.grants = []bus.CredentialMatch{{ID: "device-b", CreatedAt: f.clock.Now()}}
	attach := func(device string) error {
		return f.d.attachGrant(devicewire.WithCaller(t.Context(), devicewire.Caller{Kind: "device", Issuer: "hub", CredentialID: device}), card.Operation, "device-b")
	}
	if attach("other") == nil || attach("device") != nil || attach("device") == nil {
		t.Fatal("one redemption on the approving device")
	}
	if _, err := f.d.Pull(old, "lab", a2awire.LeasePullRequest{}); err == nil {
		t.Fatal("old generation")
	}
	before.Grant.ID = "device-b"
	fresh := WithLeaseCredential(t.Context(), before.Grant)
	if _, err := f.d.Pull(fresh, "lab", a2awire.LeasePullRequest{}); err != nil {
		t.Fatal(err)
	}
	f.propose(t, "remove", `{"id":"lab","version":3}`)
	if err := f.allow(t); err != nil {
		t.Fatal(err)
	}
	if _, err := f.d.Pull(fresh, "lab", a2awire.LeasePullRequest{}); err == nil {
		t.Fatal("revoked")
	}
}
func TestConnectionInputsAreExactAndCannotSupplySecrets(t *testing.T) {
	t.Parallel()
	for _, value := range []string{`"ID":"lab"`, `"id":"lab","id":"lab"`, `"id":"lab","scopes":[]`, `"id":"lab","token":"x"`, `"id":"lab","approval":true`} {
		raw := `{"key":"connections.a2a","action":"add","value":{"name":"Lab","binding":"reverse-pull-lease","credential_ref":"new",` + value + `}}`
		if _, _, err := parseControl([]byte(raw)); err == nil {
			t.Fatal(value)
		}
	}
	for _, url := range []string{"http://example.com", "https://user@example.com", "https://example.com/?key=value", "https://example.com/#key"} {
		if publicURL(url) {
			t.Fatal(url)
		}
	}
	args := json.RawMessage(`{"action":"get","key":"connections.a2a"}`)
	proof := proto.SourcePermission{Session: "main", At: time.Now(), Class: "prompting", Generation: "g", Digest: proto.SourceCallDigest("persona_settings", args)}
	items := []proto.Item{{Kind: proto.KindText, Role: "user", ClientMsgID: "in"}, {Kind: proto.KindToolUse, Role: "assistant", ToolUseID: "use", ToolName: "persona_call", ToolInput: json.RawMessage(`{"name":"persona_settings","arguments":` + string(args) + `}`)}}
	if !AppliedCall(items, "in", proof) || AppliedCall(items, "other", proof) {
		t.Fatal("native call")
	}
	items[1].From = "child"
	if AppliedCall(items, "in", proof) {
		t.Fatal("child")
	}
	if strings.Contains(string(mustJSON(proto.ConnectionApproval{})), "token") {
		t.Fatal("secret field")
	}
}

func TestConnectionSelectionBindsExactlyTheReviewedCandidate(t *testing.T) {
	t.Parallel()
	f := pairing(newFixture(t))
	f.grants = []bus.CredentialMatch{{ID: "first"}, {ID: "second"}}
	card := f.propose(t, "add", `{"id":"lab","name":"Lab","binding":"reverse-pull-lease","credential_ref":"existing-match"}`)
	if len(card.Choices) != 2 || f.allow(t) == nil {
		t.Fatal("unselected candidate")
	}
	ctx := assistantwire.WithDeviceDecision(t.Context(), assistantwire.DeviceDecision{DeviceID: "owner"})
	yes := true
	if _, err := f.ops[0].Apply(ctx, proto.Resolution{Allow: &yes, Action: card.Choices[1].Digest}); err != nil {
		t.Fatal(err)
	}
	grant := leasePlan(f.fixture).Grant
	grant.ID = "first"
	if _, err := f.d.Pull(WithLeaseCredential(ctx, grant), "lab", a2awire.LeasePullRequest{}); err == nil {
		t.Fatal("wrong candidate")
	}
	grant.ID = "second"
	if _, err := f.d.Pull(WithLeaseCredential(ctx, grant), "lab", a2awire.LeasePullRequest{}); err != nil {
		t.Fatal(err)
	}
}

func TestConnectionDirectCardAndLegacyEndpoint(t *testing.T) {
	t.Parallel()
	a := newMockAgent(t)
	f := pairing(v1Fixture(t, a))
	prior := f.d.deps.Egress
	f.d.deps.Egress = func(o egressguard.Options) egressguard.Options { o.Policy = egressguard.AllowLoopback; return prior(o) }
	f.propose(t, "add", `{"id":"lab","name":"Lab","binding":"standard-a2a-v1","card_url":"`+a.base()+`"}`)
	if len(a.requests("/rpc")) != 0 {
		t.Fatal("unapproved request")
	}
	if err := f.allow(t); err != nil {
		t.Fatal("discovery", err)
	}
	if len(f.cards) != 2 || f.cards[1].Connection.Endpoint != a.base()+"/rpc" {
		t.Fatal("interface")
	}
	if err := f.allow(t); err != nil {
		t.Fatal("card review", err)
	}
	p := readConnection(t, f.fixture, "lab")
	if p.ApprovedSHA256 == "" || p.EndpointURL != a.base()+"/rpc" || !decodeV1(p).Managed || len(a.requests("/rpc")) != 0 {
		t.Fatal("unverified standard connection")
	}
	f.propose(t, "add", `{"id":"push","name":"Push","binding":"persona-push-v1","endpoint_url":"https://example.com/inbox"}`)
	if err := f.allow(t); err != nil {
		t.Fatal(err)
	}
	p = readConnection(t, f.fixture, "push")
	if !decodeV1(p).Managed || p.EndpointURL != "https://example.com/inbox" {
		t.Fatal("destination")
	}
}

func TestConnectionObservationDoesNotTakeQueuedWork(t *testing.T) {
	t.Parallel()
	f := pairing(newFixture(t))
	grant := leasePlan(f.fixture)
	applyChange(t, f.fixture, grant, "registered")
	f.grants = []bus.CredentialMatch{{ID: grant.Grant.ID}}
	ctx := WithLeaseCredential(t.Context(), grant.Grant)
	if _, err := f.d.Pull(ctx, "lab", a2awire.LeasePullRequest{}); err != nil {
		t.Fatal(err)
	}
	f.delegate(t, worker, DelegateRequest{PeerID: "lab", Instruction: "Check the index"})
	f.propose(t, "test", `{"id":"lab","version":1}`)
	if err := f.allow(t); err != nil {
		t.Fatal(err)
	}
	for _, want := range []int{0, 1} {
		got, err := f.d.Pull(ctx, "lab", a2awire.LeasePullRequest{})
		if err != nil || len(got.Leases) != want {
			t.Fatalf("pull got %d want %d: %v", len(got.Leases), want, err)
		}
	}
	if _, err := f.d.TestPeer(ctx, "lab"); err == nil {
		t.Fatal("old client can validate a managed connection")
	}
}

func TestDirectSettingsApplyConnectionWithoutAnOwnerDecision(t *testing.T) {
	t.Parallel()
	f := pairing(newFixture(t))
	f.grants = []bus.CredentialMatch{{ID: "bound"}}
	ctx := approval.WithSettingsMode(t.Context(), approval.Direct)
	for _, args := range []string{
		`{"action":"add","key":"connections.a2a","value":{"id":"lab","name":"Lab","binding":"reverse-pull-lease","credential_ref":"existing-match"}}`,
		`{"action":"set","key":"connections.a2a","value":{"id":"lab","version":1,"intent":"pause"}}`,
	} {
		raw := json.RawMessage(args)
		proof := proto.SourcePermission{At: f.clock.Now(), Session: "main", Generation: "one", Class: "bypass", Digest: proto.SourceCallDigest("persona_settings", raw)}
		result := f.d.Manage(devicewire.WithSourcePermission(ctx, proof), "local", "main", raw)
		if result.IsError || len(f.cards) != 0 || !strings.Contains(result.Content[0].Text, `"state":"registered"`) {
			t.Fatalf("unexpected result %+v, cards %d", result, len(f.cards))
		}
	}
	if p := readConnection(t, f.fixture, "lab"); p.Enabled || p.ConfigVersion != 2 {
		t.Fatalf("pause: %+v", p)
	}
}

func TestDirectDiscoveryReturnsTheRegistrationWatch(t *testing.T) {
	t.Parallel()
	a := newMockAgent(t)
	f := pairing(v1Fixture(t, a))
	prior := f.d.deps.Egress
	f.d.deps.Egress = func(o egressguard.Options) egressguard.Options { o.Policy = egressguard.AllowLoopback; return prior(o) }
	raw := json.RawMessage(`{"action":"add","key":"connections.a2a","value":{"id":"lab","name":"Lab","binding":"standard-a2a-v1","card_url":"` + a.base() + `"}}`)
	proof := proto.SourcePermission{At: f.clock.Now(), Session: "main", Generation: "one", Class: "bypass", Digest: proto.SourceCallDigest("persona_settings", raw)}
	ctx := devicewire.WithSourcePermission(approval.WithSettingsMode(t.Context(), approval.Direct), proof)
	result := f.d.Manage(ctx, "local", "main", raw)
	var receipt struct {
		Operation string `json:"operation_id"`
	}
	watches, err := f.st.DueConnections(ctx, f.clock.Now().Add(3*time.Minute))
	if result.IsError || len(f.cards) != 0 || json.Unmarshal([]byte(result.Content[0].Text), &receipt) != nil || err != nil || len(watches) != 1 || watches[0].Operation != receipt.Operation {
		t.Fatalf("result %+v cards %d watches %+v err %v", result, len(f.cards), watches, err)
	}
}
