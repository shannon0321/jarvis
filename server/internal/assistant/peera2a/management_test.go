package peera2a

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/a2aclient"
	"github.com/shannon0321/jarvis/server/internal/a2awire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

func leasePlan(f *fixture) ConnectionChange {
	return ConnectionChange{OperationID: "op-register", Approval: "card-1", Action: "register", PeerID: "lab", Generation: 1,
		Name: "Lab", TrustZone: "paired", ExpiresAt: f.clock.Now().Add(time.Minute),
		Grant: LeaseCredential{Issuer: "hub", ManagerID: "manager", ID: "device-a", Role: "scoped", Scopes: []string{"a2a.lease:lab"}}}
}

func applyChange(t *testing.T, f *fixture, c ConnectionChange, want string) {
	t.Helper()
	if _, err := f.d.PrepareConnection(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	got, err := f.d.ResolveConnection(t.Context(), c, true)
	if err != nil || got.State != want {
		t.Fatalf("resolve %s = %+v, %v", c.Action, got, err)
	}
}

func readConnection(t *testing.T, f *fixture, id string) managerstore.A2APeer {
	t.Helper()
	row, ok, err := f.st.A2APeer(t.Context(), id)
	if err != nil || !ok {
		t.Fatalf("read %s = %v, %v", id, ok, err)
	}
	return row
}

func TestConcurrentRegistrationHasOneWinner(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	start := make(chan struct{})
	results := make(chan error, 8)
	for range cap(results) {
		go func() {
			<-start
			_, err := f.d.CreatePeer(t.Context(), PeerRequest{ID: "lab", Binding: "reverse-pull-lease"})
			results <- err
		}()
	}
	close(start)
	wins := 0
	for range cap(results) {
		if err := <-results; err == nil {
			wins++
		} else if code(err) != CodePeerExists {
			t.Error(err)
		}
	}
	if p := readConnection(t, f, "lab"); wins != 1 || p.ConfigVersion != 1 || p.IdentityGeneration != 1 {
		t.Fatalf("wins=%d, version=%d generation=%d", wins, p.ConfigVersion, p.IdentityGeneration)
	}
}

func TestPullAndDisableCannotOverwriteEachOther(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), t.Context()
	if _, err := f.d.CreatePeer(ctx, PeerRequest{ID: "lab", Binding: "reverse-pull-lease"}); err != nil {
		t.Fatal(err)
	}
	stale := readConnection(t, f, "lab")
	if _, err := f.d.Pull(ctx, "lab", a2awire.LeasePullRequest{}); err != nil {
		t.Fatal(err)
	}
	if p := readConnection(t, f, "lab"); p.ConfigVersion != 1 || decodeV1(p).LastPullAt == nil {
		t.Fatal("pull changed configuration or lost its observation")
	}
	stale.Enabled = false
	if err := replaceConnection(ctx, f.st, &stale, nil); err != nil {
		t.Fatal(err)
	}
	if p := readConnection(t, f, "lab"); p.Enabled || p.ConfigVersion != 2 || decodeV1(p).LastPullAt == nil {
		t.Fatal("stale update lost observation")
	}
	if _, err := f.d.Pull(ctx, "lab", a2awire.LeasePullRequest{}); code(err) != CodePeerDisabled {
		t.Fatalf("disabled pull = %v", err)
	}
	on := true
	if _, err := f.d.UpdatePeer(ctx, "lab", PeerRequest{Enabled: &on}); err != nil {
		t.Fatal(err)
	}
	off := false
	start := make(chan struct{})
	done := make(chan error, 1)
	go func() { <-start; _, err := f.d.Pull(ctx, "lab", a2awire.LeasePullRequest{}); done <- err }()
	close(start)
	if _, err := f.d.UpdatePeer(ctx, "lab", PeerRequest{Enabled: &off}); err != nil {
		t.Error(err)
	}
	if err := <-done; err != nil && code(err) != CodePeerDisabled {
		t.Error(err)
	}
	if p := readConnection(t, f, "lab"); p.Enabled || p.ConfigVersion != 4 {
		t.Fatal("a late pull undid disable")
	}
}

func TestConnectionOperationRequiresExactUnexpiredDecision(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), t.Context()
	c := leasePlan(f)
	bad := c
	bad.Grant.Scopes = []string{"a2a.lease:other"}
	if _, err := f.d.PrepareConnection(ctx, bad); code(err) != CodeInvalid {
		t.Fatal(err)
	}
	first, err := f.d.PrepareConnection(ctx, c)
	if err != nil || first.State != "pending" {
		t.Fatal(first, err)
	}
	copy := c
	copy.Approval = "other-card"
	if _, err := f.d.ResolveConnection(ctx, copy, true); code(err) != CodeIdempotencyConflict {
		t.Fatal(err)
	}
	copy = c
	copy.Grant.ID = "other"
	if _, err := f.d.PrepareConnection(ctx, copy); code(err) != CodeIdempotencyConflict {
		t.Fatal(err)
	}
	f.clock.advance(time.Minute)
	if op, err := f.d.ConnectionOperation(ctx, c.OperationID); err != nil || op.State != "expired" {
		t.Fatal(op, err)
	}
	if op, err := f.d.ResolveConnection(ctx, c, true); err != nil || op.State != "expired" {
		t.Fatal(op, err)
	}
	c.OperationID = "declined"
	c.ExpiresAt = f.clock.Now().Add(time.Minute)
	if _, err := f.d.PrepareConnection(ctx, c); err != nil {
		t.Fatal(err)
	}
	for _, allowed := range []bool{false, true} {
		if op, err := f.d.ResolveConnection(ctx, c, allowed); err != nil || op.State != "declined" {
			t.Fatal(op, err)
		}
	}
	if _, found, err := f.st.A2APeer(ctx, c.PeerID); err != nil || found {
		t.Fatal("an expired or declined decision wrote the connection")
	}
}

func TestExactGrantAndGenerationFenceLeaseTraffic(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), t.Context()
	c := leasePlan(f)
	applyChange(t, f, c, "registered")
	applyChange(t, f, c, "registered")
	if _, err := f.d.Delegate(ctx, worker, DelegateRequest{PeerID: "lab", Instruction: "Test"}); code(err) != CodePeerDisabled {
		t.Fatalf("unverified delegation = %v", err)
	}
	if rec := scopedCall(leaseMux(f), "POST", "/api/v1/a2a/lease/lab/pull", `{"credential_id":"device-a"}`, "a2a.lease:lab"); rec.Code != http.StatusForbidden {
		t.Fatalf("HTTP body supplied a grant: %d", rec.Code)
	}
	if err := f.d.DeletePeer(ctx, "lab"); err != errStaleConnection {
		t.Fatalf("legacy route deleted managed identity: %v", err)
	}
	for _, field := range []string{"issuer", "manager", "id", "scope", "role", "mixed"} {
		wrong := c.Grant
		switch field {
		case "issuer":
			wrong.Issuer = "different"
		case "manager":
			wrong.ManagerID = "different"
		case "id":
			wrong.ID = "different"
		case "scope":
			wrong.Scopes = []string{"a2a.lease"}
		case "mixed":
			wrong.Scopes = []string{"a2a.lease:lab", "a2a.lease:second"}
		case "role":
			wrong.Role = "full"
		}
		if _, err := f.d.Pull(WithLeaseCredential(ctx, wrong), "lab", a2awire.LeasePullRequest{}); code(err) != CodeForbidden {
			t.Fatal(field, err)
		}
	}
	if _, err := f.d.Pull(ctx, "lab", a2awire.LeasePullRequest{}); code(err) != CodeForbidden {
		t.Fatal("unproven pull", err)
	}
	if decodeV1(readConnection(t, f, "lab")).LastPullAt != nil {
		t.Fatal("failed authorization recorded contact")
	}
	trusted := WithLeaseCredential(ctx, c.Grant)
	if first, err := f.d.Pull(trusted, "lab", a2awire.LeasePullRequest{}); err != nil || len(first.Leases) != 0 {
		t.Fatal(first, err)
	}
	if op, err := f.d.ConnectionOperation(ctx, c.OperationID); err != nil || op.State != "verified" {
		t.Fatal("lost result", op, err)
	}
	applyChange(t, f, c, "verified")
	task := f.delegate(t, worker, DelegateRequest{PeerID: "lab", Instruction: "Test"}).Task
	pull, err := f.d.Pull(trusted, "lab", a2awire.LeasePullRequest{})
	if err != nil || len(pull.Leases) != 1 {
		t.Fatal(pull, err)
	}
	grant := pull.Leases[0]
	may := func(id string) bool { return id == "lab" }
	renew := a2awire.LeaseRenewRequest{LeaseID: grant.LeaseID}
	if _, err := f.d.Renew(ctx, task.ID, may, renew); code(err) != CodeForbidden {
		t.Fatal("unproven renewal", err)
	}
	if _, err := f.d.Renew(trusted, task.ID, may, renew); err != nil {
		t.Fatal(err)
	}
	revoked := ConnectionChange{OperationID: "op-revoke", Action: "revoke", Approval: "card-2", PeerID: "lab", Generation: 1, ConfigVersion: 1, ExpiresAt: c.ExpiresAt}
	applyChange(t, f, revoked, "revoked")
	applyChange(t, f, c, "revoked")
	if _, err := f.d.CreatePeer(ctx, PeerRequest{ID: "lab", Binding: "reverse-pull-lease"}); !errors.Is(err, errStaleConnection) {
		t.Fatal("reused tombstone", err)
	}
	next := c
	next.OperationID = "reused"
	next.Generation, next.ConfigVersion, err = f.d.ConnectionVersion(ctx, "lab")
	if err != nil || next.Generation != 2 || next.ConfigVersion != 0 {
		t.Fatal("tombstone", next.Generation, next.ConfigVersion, err)
	}
	applyChange(t, f, next, "stale")
	next.OperationID = "new"
	next.Grant.ID = "device-b"
	applyChange(t, f, next, "registered")
	if _, err := f.d.Pull(trusted, "lab", a2awire.LeasePullRequest{}); code(err) != CodeForbidden {
		t.Fatal("retired credential pulled", err)
	}
	fresh := WithLeaseCredential(ctx, next.Grant)
	for range 2 {
		if got, err := f.d.Pull(fresh, "lab", a2awire.LeasePullRequest{}); err != nil || len(got.Leases) != 0 {
			t.Fatalf("inherited queue = %v, %v", got, err)
		}
	}
	for _, caller := range []context.Context{trusted, fresh} {
		if _, err := f.d.Renew(caller, task.ID, may, renew); code(err) != CodeNotFound {
			t.Fatal("stale renewal", err)
		}
		report := a2awire.LeaseReportRequest{LeaseID: grant.LeaseID, Status: a2awire.TaskStatusSnapshot{State: a2awire.TaskStateCompleted}}
		if _, err := f.d.Report(caller, task.ID, may, report); code(err) != CodeNotFound {
			t.Fatal("stale report", err)
		}
	}
	old, _, err := f.st.PeerTask(ctx, task.ID)
	if err != nil || old.State != StateCancelled || old.LeaseID != "" || old.LeaseExpiresAt != nil || old.IdentityGeneration != 1 {
		t.Fatal("invalid historical task", err)
	}
	if row := readConnection(t, f, "lab"); row.ConfigVersion != 1 || row.IdentityGeneration != 2 {
		t.Fatal("wrong generation")
	}
}

func TestBlockedCardReadCannotRestoreDeletedPeer(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), t.Context()
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	resume := func() { once.Do(func() { close(release) }) }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-release
		_, _ = w.Write([]byte(`{"protocol":"persona.a2a.v1","id":"helper","name":"Late"}`))
	}))
	defer srv.Close()
	defer resume()
	if _, err := f.d.CreatePeer(ctx, PeerRequest{ID: "helper", EndpointURL: &srv.URL, CardURL: &srv.URL}); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { _, err := f.d.Probe(ctx, "helper"); result <- err }()
	select {
	case <-entered:
	case err := <-result:
		t.Fatal(err)
	}
	if err := f.d.DeletePeer(ctx, "helper"); err != nil {
		t.Fatal(err)
	}
	resume()
	if err := <-result; !errors.Is(err, errStaleConnection) {
		t.Fatalf("late probe = %v", err)
	}
	if _, ok, err := f.st.A2APeer(ctx, "helper"); ok || err != nil {
		t.Fatal("deleted peer returned", err)
	}
}

func TestCredentialRevisionBlocksLateRefreshAndDeleteRollsBack(t *testing.T) {
	t.Parallel()
	a := newMockAgent(t)
	f, ctx := v1Fixture(t, a), t.Context()
	f.standardPeer(t, "desk", a, nil)
	put := func(value string) {
		t.Helper()
		if _, err := f.d.PutCredential(ctx, "desk", "bearer", CredentialRequest{Kind: CredBearer, Token: value}); err != nil {
			t.Fatal(err)
		}
	}
	put("sample-first")
	before := readConnection(t, f, "desk")
	put("sample-second")
	if before.ConfigVersion != 2 || readConnection(t, f, "desk").ConfigVersion != 3 {
		t.Fatal("credentials must participate in configuration versioning")
	}
	cache := tokenCache{d: f.d, peer: before, scheme: "bearer"}
	if err := cache.Store(ctx, a2aclient.Token{AccessToken: "late-result", ExpiresAt: f.clock.Now().Add(time.Hour)}); err != errStaleConnection {
		t.Fatal("old cache wrote over replacement", err)
	}
	if err := f.d.DeleteCredential(ctx, "desk", "missing"); code(err) != CodeNotFound {
		t.Fatal(err)
	}
	if readConnection(t, f, "desk").ConfigVersion != 3 {
		t.Fatal("failed removal changed configuration version")
	}
	if _, err := f.st.Exec(ctx, `CREATE TRIGGER test_refuse_retirement BEFORE UPDATE OF revoked_at ON a2a_connection_identities
 BEGIN SELECT RAISE(ABORT,'test retirement failed'); END`); err != nil {
		t.Fatal(err)
	}
	if err := f.d.DeletePeer(ctx, "desk"); err == nil {
		t.Fatal("missing retirement failure")
	}
	if _, err := f.st.Exec(ctx, `DROP TRIGGER test_refuse_retirement`); err != nil {
		t.Fatal(err)
	}
	rows, err := f.st.A2ACredentials(ctx, "desk")
	if err != nil || len(rows) != 1 || rows[0].TokenSealed != "" || rows[0].SecretSealed != "sealed:sample-second" {
		t.Fatal("failed retirement did not preserve just the current credential", err)
	}
	if err := f.d.DeletePeer(ctx, "desk"); err != nil {
		t.Fatal(err)
	}
	if rows, err := f.st.A2ACredentials(ctx, "desk"); err != nil || len(rows) != 0 {
		t.Fatal("credentials survived deletion", err)
	}
	if err := replaceConnection(ctx, f.st, &before, nil); err != errStaleConnection {
		t.Fatal("stale write restored deleted peer", err)
	}
}

func TestRevocationRejectsStaleDecisionAndLateCallback(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), t.Context()
	srv := newPeerServer(t, answerSpec{status: http.StatusAccepted})
	if _, err := f.d.CreatePeer(ctx, PeerRequest{ID: "desk", EndpointURL: &srv.URL}); err != nil {
		t.Fatal(err)
	}
	task := f.delegate(t, worker, DelegateRequest{PeerID: "desk", Instruction: "Check the report"}).Task
	c := ConnectionChange{OperationID: "op", Approval: "card", PeerID: "desk", Action: "revoke", Generation: 1, ConfigVersion: 1, ExpiresAt: f.clock.Now().Add(time.Minute)}
	if _, err := f.d.PrepareConnection(ctx, c); err != nil {
		t.Fatal(err)
	}
	name := "New desk"
	if _, err := f.d.UpdatePeer(ctx, "desk", PeerRequest{Name: &name}); err != nil {
		t.Fatal(err)
	}
	if op, err := f.d.ResolveConnection(ctx, c, true); err != nil || op.State != "stale" {
		t.Fatal(op, err)
	}
	if err := f.d.DeletePeer(ctx, "desk"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.d.Callback(ctx, task.ID, Report{Protocol: Protocol, IdempotencyKey: "callback", State: StateCompleted}, nil); code(err) != CodeNotFound {
		t.Fatal("retired callback", err)
	}
	if got, err := f.d.Get(ctx, task.ID); err != nil || got.State != StateCancelled {
		t.Fatal("history", got, err)
	}
}

func TestConcurrentOperationConsumesOneDecision(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), t.Context()
	c := leasePlan(f)
	if _, err := f.d.PrepareConnection(ctx, c); err != nil {
		t.Fatal(err)
	}
	results := make(chan managerstore.A2AOperation, 2)
	start := make(chan struct{})
	for _, allow := range []bool{true, false} {
		go func() {
			<-start
			op, err := f.d.ResolveConnection(ctx, c, allow)
			if err != nil {
				t.Error(err)
			}
			results <- op
		}()
	}
	close(start)
	a, b := <-results, <-results
	if a != b || a.State != "registered" && a.State != "declined" {
		t.Fatal(a, b)
	}
	if _, exists, err := f.st.A2APeer(ctx, c.PeerID); err != nil || exists != (a.State == "registered") {
		t.Fatal("effect disagrees with decision", err)
	}
}

func TestPauseStopsRenewalAndAllowsOnlyTheCurrentLeaseToFinish(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), t.Context()
	if _, err := f.d.CreatePeer(ctx, PeerRequest{ID: "lab", Binding: "reverse-pull-lease"}); err != nil {
		t.Fatal(err)
	}
	if rec := scopedCall(leaseMux(f), "POST", "/api/v1/a2a/lease/lab/pull", `{}`); rec.Code != http.StatusForbidden {
		t.Fatal("missing scope", rec.Code)
	}
	for _, msg := range []string{"one", "two"} {
		f.delegate(t, worker, DelegateRequest{PeerID: "lab", Instruction: msg})
	}
	pulled, err := f.d.Pull(ctx, "lab", a2awire.LeasePullRequest{Max: 2})
	if err != nil || len(pulled.Leases) != 2 {
		t.Fatal(pulled, err)
	}
	off := false
	if _, err := f.d.UpdatePeer(ctx, "lab", PeerRequest{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	may := func(id string) bool { return id == "lab" }
	for i, g := range pulled.Leases {
		if _, err := f.d.Renew(ctx, g.Task.ID, may, a2awire.LeaseRenewRequest{LeaseID: g.LeaseID}); code(err) != CodePeerDisabled {
			t.Fatal(err)
		}
		if i == 1 {
			f.clock.advance(defaultLease)
		}
		_, err := f.d.Report(ctx, g.Task.ID, may, a2awire.LeaseReportRequest{LeaseID: g.LeaseID, Status: a2awire.TaskStatusSnapshot{State: a2awire.TaskStateCompleted}})
		if i == 0 && err != nil || i == 1 && code(err) != CodePeerDisabled {
			t.Fatalf("report %d: %v", i, err)
		}
	}
}
