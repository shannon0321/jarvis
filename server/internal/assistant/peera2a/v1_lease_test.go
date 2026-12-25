package peera2a

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/a2aengine"
	"github.com/shannon0321/jarvis/server/internal/a2awire"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

func leaseMux(f *fixture) *http.ServeMux {
	mux := http.NewServeMux()
	f.d.RegisterRoutes(func(p string, h http.HandlerFunc) { mux.HandleFunc(p, h) })
	return mux
}

// scopedCall calls the mux as a scoped device credential holding scopes.
func scopedCall(mux *http.ServeMux, method, path, body string, scopes ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set(assistantwire.RoleHeader, "scoped")
	for _, s := range scopes {
		req.Header.Add(assistantwire.ScopesHeader, s)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestAPrivateAgentPullsRenewsAndReportsUnderItsLease(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	name := "Lab box"
	if _, err := f.d.CreatePeer(ctx, PeerRequest{ID: "lab", Name: &name, Binding: "reverse-pull-lease"}); err != nil {
		t.Fatal(err)
	}
	endpoint := "https://example.com"
	if _, err := f.d.CreatePeer(ctx, PeerRequest{ID: "lab2", Binding: "reverse-pull-lease", EndpointURL: &endpoint}); code(err) != CodeInvalid {
		t.Fatalf("a pulling peer with an address: %v", err)
	}
	res := f.delegate(t, worker, DelegateRequest{PeerID: "lab", Instruction: "Run the benchmark", SkillHint: ""})
	if res.Task.State != StatePending || res.Task.Binding != "reverse-pull-lease" || res.Task.NextAttemptAt != nil {
		t.Fatalf("queued: %+v", res.Task)
	}
	f.d.Sweep(ctx) // nothing posts a pulled task
	mux := leaseMux(f)
	own := "a2a.lease:lab"
	if rec := scopedCall(mux, "POST", "/api/v1/a2a/lease/lab/pull", `{}`, "a2a.lease:other"); rec.Code != http.StatusForbidden {
		t.Fatalf("another peer's lease scope pulled: %d", rec.Code)
	}
	if rec := scopedCall(mux, "POST", "/api/v1/a2a/lease/lab/pull", `{}`, "a2a.lease"); rec.Code != http.StatusForbidden {
		t.Fatalf("the bare lease scope pulled: %d", rec.Code)
	}
	rec := scopedCall(mux, "POST", "/api/v1/a2a/lease/lab/pull", `{"max":5,"lease_seconds":60}`, own)
	var pulled a2awire.LeasePullResponse
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &pulled) != nil || len(pulled.Leases) != 1 {
		t.Fatalf("pull: %d %s", rec.Code, rec.Body)
	}
	g := pulled.Leases[0]
	if g.Task.ID != res.Task.ID || g.Task.Status.State != a2awire.TaskStateSubmitted || len(g.Task.History) != 1 ||
		*g.Task.History[0].Parts[0].Text != "Run the benchmark" || g.LeaseExpiresAt != f.clock.Now().Add(time.Minute) {
		t.Fatalf("grant: %+v", g)
	}
	if rec := scopedCall(mux, "POST", "/api/v1/a2a/lease/lab/pull", `{}`, own); !strings.Contains(rec.Body.String(), `"leases":[]`) {
		t.Fatalf("a leased task was pulled again: %s", rec.Body)
	}
	path := "/api/v1/a2a/lease/tasks/" + g.Task.ID
	if rec := scopedCall(mux, "POST", path+"/renew", `{"lease_id":"lse_wrong"}`, own); rec.Code != http.StatusConflict {
		t.Fatalf("renew under another lease: %d", rec.Code)
	}
	if rec := scopedCall(mux, "POST", path+"/renew", `{"lease_id":"`+g.LeaseID+`"}`, "a2a.lease:other"); rec.Code != http.StatusNotFound {
		t.Fatalf("renew by another peer: %d", rec.Code)
	}
	if rec := scopedCall(mux, "POST", path+"/renew", `{"lease_id":"`+g.LeaseID+`","lease_seconds":120}`, own); rec.Code != 200 ||
		!strings.Contains(rec.Body.String(), `"cancel_requested":false`) {
		t.Fatalf("renew: %d %s", rec.Code, rec.Body)
	}
	report := func(state a2awire.TaskState, text string, arts string) *httptest.ResponseRecorder {
		body := fmt.Sprintf(`{"lease_id":%q,"status":{"state":%q,"message":{"messageId":"m","role":"ROLE_AGENT","parts":[{"text":%q}]}},"artifacts":%s}`,
			g.LeaseID, state, text, arts)
		return scopedCall(mux, "POST", path+"/report", body, own)
	}
	if rec := report(a2awire.TaskStateWorking, "warming up", `[{"artifactId":"log","parts":[{"text":"step 1"}]}]`); rec.Code != 200 {
		t.Fatalf("working: %d %s", rec.Code, rec.Body)
	}
	if rec := report(a2awire.TaskStateInputRequired, "Which dataset?", `[]`); rec.Code != 200 {
		t.Fatalf("input required: %d %s", rec.Code, rec.Body)
	}
	got, _, _ := f.st.PeerTask(ctx, g.Task.ID)
	if got.State != StateNeedsInput || got.LeaseExpiresAt != nil {
		t.Fatalf("waiting: %+v", got)
	}
	// The worker answers; the agent finds the answer on its next pull, with the whole conversation.
	if _, err := f.d.PeerSend(ctx, "box", "s1", "", false, json.RawMessage(`{"session_id":"`+g.Task.ID+`","text":"Use the 2026 set"}`)); err != nil {
		t.Fatal(err)
	}
	rec = scopedCall(mux, "POST", "/api/v1/a2a/lease/lab/pull", `{}`, own)
	_ = json.Unmarshal(rec.Body.Bytes(), &pulled)
	if len(pulled.Leases) != 1 || len(pulled.Leases[0].Task.History) != 2 || *pulled.Leases[0].Task.History[1].Parts[0].Text != "Use the 2026 set" {
		t.Fatalf("pulled again: %s", rec.Body)
	}
	g = pulled.Leases[0]
	if rec := report(a2awire.TaskStateCompleted, "Benchmark done: 3.2x faster", `[{"artifactId":"log","parts":[{"text":"step 2"}]}]`); rec.Code != 200 {
		t.Fatalf("completed: %d %s", rec.Code, rec.Body)
	}
	got, _, _ = f.st.PeerTask(ctx, g.Task.ID)
	if got.State != StateCompleted || got.Summary != "Benchmark done: 3.2x faster" || got.RoutedEpoch != got.Epoch {
		t.Fatalf("completed: %+v", got)
	}
	if rec := report(a2awire.TaskStateWorking, "again", `[]`); rec.Code != http.StatusConflict {
		t.Fatalf("a report after the end: %d", rec.Code)
	}
	peers, _ := f.d.Peers(ctx)
	if peers[0].Lease == nil || peers[0].Lease.Scope != "a2a.lease:lab" || peers[0].Lease.LastPullAt == nil {
		t.Fatalf("lease view: %+v", peers[0].Lease)
	}
}

func TestALapsedLeaseIsOfferedAgainThenFails(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	if _, err := f.d.CreatePeer(ctx, PeerRequest{ID: "lab", Binding: "reverse-pull-lease"}); err != nil {
		t.Fatal(err)
	}
	res := f.delegate(t, worker, DelegateRequest{PeerID: "lab", Instruction: "Slow job"})
	for i := 1; i <= maxLeaseTries; i++ {
		out, err := f.d.Pull(ctx, "lab", a2awire.LeasePullRequest{LeaseSeconds: 30})
		if err != nil || len(out.Leases) != 1 {
			t.Fatalf("pull %d: %+v %v", i, out, err)
		}
		f.clock.advance(31 * time.Second)
		f.d.Sweep(ctx)
	}
	got, _, _ := f.st.PeerTask(ctx, res.Task.ID)
	if got.State != StateFailed || !strings.Contains(got.Error, "lease run out") {
		t.Fatalf("after %d lapses: %+v", maxLeaseTries, got)
	}
}

func TestACancelledLeasedTaskTellsItsAgent(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	if _, err := f.d.CreatePeer(ctx, PeerRequest{ID: "lab", Binding: "reverse-pull-lease"}); err != nil {
		t.Fatal(err)
	}
	res := f.delegate(t, worker, DelegateRequest{PeerID: "lab", Instruction: "Long job"})
	out, _ := f.d.Pull(ctx, "lab", a2awire.LeasePullRequest{})
	if _, err := f.d.Cancel(ctx, res.Task.ID); err != nil {
		t.Fatal(err)
	}
	may := func(p string) bool { return p == "lab" }
	r, err := f.d.Renew(ctx, res.Task.ID, may, a2awire.LeaseRenewRequest{LeaseID: out.Leases[0].LeaseID})
	if err != nil || !r.CancelRequested {
		t.Fatalf("renew after cancel: %+v %v", r, err)
	}
	rep, err := f.d.Report(ctx, res.Task.ID, may, a2awire.LeaseReportRequest{LeaseID: out.Leases[0].LeaseID,
		Status: a2awire.TaskStatusSnapshot{State: a2awire.TaskStateCanceled}})
	if err != nil || !rep.CancelRequested {
		t.Fatalf("the agent confirms: %+v %v", rep, err)
	}
	// A queued task the owner withdraws is never pulled.
	queued := f.delegate(t, worker, DelegateRequest{PeerID: "lab", Instruction: "Never mind"})
	_, _ = f.d.Cancel(ctx, queued.Task.ID)
	if out, _ := f.d.Pull(ctx, "lab", a2awire.LeasePullRequest{}); len(out.Leases) != 0 {
		t.Fatalf("a withdrawn task was pulled: %+v", out)
	}
}

func TestACallbackCredentialBoundToAPeerReportsOnlyOnItsTasks(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	srv := newPeerServer(t, answerSpec{202, `{"protocol":"persona.a2a.v1","state":"accepted"}`})
	f.peer(t, "alpha", srv.URL, nil)
	f.peer(t, "beta", srv.URL, nil)
	ta := f.delegate(t, worker, DelegateRequest{PeerID: "alpha", Instruction: "A"})
	tb := f.delegate(t, worker, DelegateRequest{PeerID: "beta", Instruction: "B"})
	mux := leaseMux(f)
	body := func(key string) string {
		return `{"protocol":"persona.a2a.v1","idempotency_key":"` + key + `","state":"completed","summary":"done"}`
	}
	// G1: alpha's credential cannot report on beta's task, whatever it knows of it.
	if rec := scopedCall(mux, "POST", "/api/v1/a2a/callbacks/"+tb.Task.ID, body("k1"), "a2a.callback:alpha"); rec.Code != http.StatusForbidden {
		t.Fatalf("a forged cross-peer callback: %d %s", rec.Code, rec.Body)
	}
	if got, _, _ := f.st.PeerTask(ctx, tb.Task.ID); got.State != StateAccepted {
		t.Fatalf("the forged callback moved the task: %s", got.State)
	}
	if rec := scopedCall(mux, "POST", "/api/v1/a2a/callbacks/"+ta.Task.ID, body("k2"), "a2a.callback:alpha"); rec.Code != 200 {
		t.Fatalf("its own task: %d %s", rec.Code, rec.Body)
	}
	if rec := scopedCall(mux, "POST", "/api/v1/a2a/callbacks/"+tb.Task.ID, body("k3"), "a2a.callback"); rec.Code != 200 {
		t.Fatalf("the legacy broad scope: %d %s", rec.Code, rec.Body)
	}
	if rec := scopedCall(mux, "POST", "/api/v1/a2a/callbacks/"+ta.Task.ID, body("k4"), "a2a.lease:alpha"); rec.Code != http.StatusForbidden {
		t.Fatalf("a lease scope reported: %d", rec.Code)
	}
	// A pulled task is never reported by callback.
	if _, err := f.d.CreatePeer(ctx, PeerRequest{ID: "lab", Binding: "reverse-pull-lease"}); err != nil {
		t.Fatal(err)
	}
	tl := f.delegate(t, worker, DelegateRequest{PeerID: "lab", Instruction: "L"})
	if rec := scopedCall(mux, "POST", "/api/v1/a2a/callbacks/"+tl.Task.ID, body("k5"), "a2a.callback:lab"); rec.Code != http.StatusConflict {
		t.Fatalf("a callback on a pulled task: %d", rec.Code)
	}
}

func TestInternalExchangesAreAuditedThroughTheEngine(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	delivered := false
	b := a2aengine.BindingFunc{Kind: a2awire.BindingInternalRuntime, Fn: func(context.Context, a2aengine.Envelope) (a2aengine.Outcome, error) {
		delivered = true
		return a2aengine.Outcome{State: "delivered", TaskID: "a2a_1"}, nil
	}}
	entry := a2aengine.ProjectSession(a2aengine.Session{Machine: "box", Session: "s2", Title: "Reviewer"})
	// An owner session may be told a local path: the red line is for what leaves the owner's machines.
	out, err := f.d.Dispatch(ctx, b, a2aengine.Envelope{From: "box/s1", To: entry.Address, Binding: entry.Binding,
		TrustZone: entry.TrustZone, Message: a2aengine.UserMessage("m1", "", "", "see /Users/me/notes.md", nil, "")})
	if err != nil || !delivered || out.State != "delivered" {
		t.Fatalf("dispatch: %+v %v", out, err)
	}
	audits, _ := f.st.A2AAudits(ctx, 5)
	if len(audits) != 1 || audits[0].Binding != "internal-runtime" || audits[0].TrustZone != "owner" || audits[0].To != "box/s2" ||
		audits[0].Outcome != "delivered" || audits[0].TaskID != "a2a_1" || audits[0].Verdict != "" {
		t.Fatalf("audit: %+v", audits)
	}
	if entry.Card.SupportedInterfaces[0].ProtocolBinding != a2awire.ProtocolPersonaRuntime || entry.Card.Name != "Reviewer" {
		t.Fatalf("projected card: %+v", entry.Card)
	}
}
