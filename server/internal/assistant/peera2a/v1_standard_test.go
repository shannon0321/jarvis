package peera2a

import (
	"context"
	"encoding/json"
	"net"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/a2awire"
)

func TestCredentialsAreSealedWriteOnlyAndSentOnlyToTheirOrigin(t *testing.T) {
	t.Parallel()
	a := newMockAgent(t)
	f, ctx := v1Fixture(t, a), context.Background()
	f.standardPeer(t, "desk", a, nil)
	sum, err := f.d.PutCredential(ctx, "desk", "bearer", CredentialRequest{Kind: CredBearer, Token: "agent-bearer-secret-1"})
	if err != nil || !sum.HasCredential || len(sum.Fingerprint) != 8 || sum.InterfaceOrigin != a.base() || sum.OriginMismatch {
		t.Fatalf("put: %+v %v", sum, err)
	}
	rows, _ := f.st.A2ACredentials(ctx, "desk")
	if len(rows) != 1 || rows[0].SecretSealed != "sealed:agent-bearer-secret-1" {
		t.Fatalf("stored: %+v", rows)
	}
	peers, _ := f.d.Peers(ctx)
	if raw, _ := json.Marshal(peers); strings.Contains(string(raw), "agent-bearer-secret-1") || !strings.Contains(string(raw), `"has_credential":true`) {
		t.Fatalf("the peer list shows the secret or not the credential: %s", raw)
	}
	// Kind and scheme are checked; an unsupported or deprecated scheme is refused.
	for _, tc := range []struct {
		scheme string
		req    CredentialRequest
		want   string
	}{
		{"bearer", CredentialRequest{Kind: CredAPIKey, Key: "x"}, CodeInvalid},
		{"legacy", CredentialRequest{Kind: CredClientCredentials, ClientID: "c", ClientSecret: "s"}, CodeSchemeUnsupported},
		{"nobody", CredentialRequest{Kind: CredBearer, Token: "x"}, CodeInvalid},
		{"bearer", CredentialRequest{Kind: CredBearer, Token: "line\nbreak"}, CodeInvalid},
	} {
		if _, err := f.d.PutCredential(ctx, "desk", tc.scheme, tc.req); code(err) != tc.want {
			t.Errorf("%s %+v: %v", tc.scheme, tc.req, err)
		}
	}
	res := f.delegate(t, worker, DelegateRequest{PeerID: "desk", Instruction: "Find papers on canonical JSON"})
	if res.Task.State != StateAccepted || res.Task.ExternalTaskID != "remote-1" || res.Task.Binding != "standard-a2a-v1" {
		t.Fatalf("delegated: %+v", res.Task)
	}
	sends := a.requests("/rpc")
	if len(sends) != 1 || sends[0].Auth != "Bearer agent-bearer-secret-1" || sends[0].Version != "1.0" {
		t.Fatalf("the agent saw: %+v", sends)
	}
	for _, r := range a.requests("/.well-known/agent-card.json") {
		if r.Auth != "" {
			t.Fatal("the card read carried the credential")
		}
	}
	// The interface moves to another origin and the owner approves it: the credential stays bound to the old one.
	b := newMockAgent(t)
	f.d.deps.Egress = v1Fixture(t, a, b).d.deps.Egress
	a.set("supportedInterfaces", []any{map[string]any{"url": "https://127.0.0.1:" + strconv.Itoa(b.Listener.Addr().(*net.TCPAddr).Port) + "/rpc",
		"protocolBinding": "JSONRPC", "protocolVersion": "1.0"}})
	p, _ := f.d.Probe(ctx, "desk")
	p, err = f.d.ApproveCard(ctx, "desk", ApproveRequest{CardSHA256: p.CardSHA256})
	if err != nil || !p.Credentials[0].OriginMismatch {
		t.Fatalf("after the move: %+v %v", p.Credentials, err)
	}
	res = f.delegate(t, worker, DelegateRequest{PeerID: "desk", Instruction: "Another search"})
	for _, r := range b.requests("") {
		if r.Auth != "" {
			t.Fatalf("the new origin got the old origin's credential: %+v", r)
		}
	}
	if res.Task.State == StateAccepted {
		t.Fatalf("a request without its credential went through: %+v", res.Task)
	}
	if err := f.d.DeleteCredential(ctx, "desk", "bearer"); err != nil {
		t.Fatal(err)
	}
	if err := f.d.DeleteCredential(ctx, "desk", "bearer"); code(err) != CodeNotFound {
		t.Fatalf("deleted twice: %v", err)
	}
}

func TestAPIKeyAndOAuthClientCredentialsReachTheAgent(t *testing.T) {
	t.Parallel()
	a := newMockAgent(t)
	a.set("securityRequirements", []any{map[string]any{"schemes": map[string]any{"oauth": map[string]any{"list": []any{"tasks"}}}}})
	f, ctx := v1Fixture(t, a), context.Background()
	f.standardPeer(t, "desk", a, nil)
	if _, err := f.d.PutCredential(ctx, "desk", "oauth", CredentialRequest{Kind: CredClientCredentials, ClientID: "client-1",
		ClientSecret: "client-secret-1", Scopes: []string{"nope"}}); code(err) != CodeInvalid {
		t.Fatalf("a scope the card does not offer: %v", err)
	}
	sum, err := f.d.PutCredential(ctx, "desk", "oauth", CredentialRequest{Kind: CredClientCredentials, ClientID: "client-1",
		ClientSecret: "client-secret-1", Scopes: []string{"tasks"}})
	if err != nil || !sum.TokenURLConfirmed {
		t.Fatalf("oauth: %+v %v", sum, err)
	}
	f.delegate(t, worker, DelegateRequest{PeerID: "desk", Instruction: "First"})
	f.delegate(t, worker, DelegateRequest{PeerID: "desk", Instruction: "Second"})
	if a.tokenHits() != 1 {
		t.Fatalf("the token was fetched %d times for two tasks", a.tokenHits())
	}
	rows, _ := f.st.A2ACredentials(ctx, "desk")
	if rows[0].TokenSealed != "sealed:oauth-token-1" || rows[0].TokenExpiresAt == nil {
		t.Fatalf("the token is not kept sealed: %+v", rows[0])
	}
	f.clock.advance(time.Hour - 59*time.Second) // within a minute of its expiry: renewed first
	f.delegate(t, worker, DelegateRequest{PeerID: "desk", Instruction: "Third"})
	sends := a.requests("/rpc")
	if a.tokenHits() != 2 || sends[0].Auth != "Bearer oauth-token-1" || sends[len(sends)-1].Auth != "Bearer oauth-token-2" {
		t.Fatalf("renewal: %d hits, %q then %q", a.tokenHits(), sends[0].Auth, sends[len(sends)-1].Auth)
	}

	// An API key goes in its header, and a token URL on another site needs the owner's confirmation.
	b := newMockAgent(t)
	b.set("securityRequirements", []any{map[string]any{"schemes": map[string]any{"key": map[string]any{"list": []any{}}}}})
	b.set("securitySchemes.oauth", map[string]any{"oauth2SecurityScheme": map[string]any{"flows": map[string]any{"clientCredentials": map[string]any{
		"tokenUrl": "https://127.0.0.1:" + strconv.Itoa(b.Listener.Addr().(*net.TCPAddr).Port) + "/token", "scopes": map[string]any{}}}}})
	f2 := v1Fixture(t, b)
	f2.standardPeer(t, "keyed", b, nil)
	if _, err := f2.d.PutCredential(ctx, "keyed", "key", CredentialRequest{Kind: CredAPIKey, Key: "agent-key-123456"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f2.d.PutCredential(ctx, "keyed", "oauth", CredentialRequest{Kind: CredClientCredentials, ClientID: "client-1",
		ClientSecret: "client-secret-1"}); code(err) != CodeTokenURLUnconfirm {
		t.Fatalf("a cross-site token URL without confirmation: %v", err)
	}
	if b.tokenHits() != 0 {
		t.Fatal("the client secret reached an unconfirmed token URL")
	}
	f2.delegate(t, worker, DelegateRequest{PeerID: "keyed", Instruction: "Hello"})
	if s := b.requests("/rpc"); len(s) != 1 || s[0].APIKey != "agent-key-123456" || s[0].Auth != "" {
		t.Fatalf("the API key: %+v", s)
	}
	res, _ := f2.d.TestPeer(ctx, "keyed")
	if !res.OK || res.Card != "ok" || res.Auth != "ok" {
		t.Fatalf("test: %+v", res)
	}
}

func TestAStandardTaskStreamsIsPolledAnsweredAndCancelled(t *testing.T) {
	t.Parallel()
	a := newMockAgent(t)
	a.set("capabilities.streaming", true)
	a.set("securitySchemes", map[string]any{})
	a.set("securityRequirements", []any{})
	chunk := func(id, text string, appendIt bool) a2awire.StreamResponse {
		return a2awire.StreamResponse{ArtifactUpdate: &a2awire.TaskArtifactUpdateEvent{TaskID: "remote-1", ContextID: "ctx-1",
			Append: appendIt, Artifact: a2awire.Artifact{ArtifactID: id, Name: "Report", Parts: []a2awire.Part{a2awire.TextPart(text)}}}}
	}
	a.stream = func(req a2awire.SendMessageRequest) []a2awire.StreamResponse {
		return []a2awire.StreamResponse{
			{StatusUpdate: &a2awire.TaskStatusUpdateEvent{TaskID: "remote-1", ContextID: "ctx-1", Status: a2awire.TaskStatusSnapshot{State: a2awire.TaskStateWorking}}},
			chunk("report", "Part one. ", false), chunk("report", "Part two‮.", true),
		}
	}
	f, ctx := v1Fixture(t, a), context.Background()
	f.standardPeer(t, "desk", a, nil)
	res := f.delegate(t, worker, DelegateRequest{PeerID: "desk", Instruction: "Write the report", SkillHint: "paper-search"})
	if res.Task.State != StateAccepted || res.Task.A2AState != "TASK_STATE_WORKING" || res.Task.ContextID != "ctx-1" {
		t.Fatalf("streamed: %+v", res.Task)
	}
	var sent a2awire.SendMessageRequest
	_ = json.Unmarshal(a.requests("/rpc")[0].Params, &sent)
	if a.requests("/rpc")[0].Method != a2awire.MethodSendStreamingMessage || !strings.Contains(string(sent.Message.Metadata), `"skillHint":"paper-search"`) ||
		sent.Message.Role != a2awire.RoleUser || *sent.Message.Parts[0].Text != "Write the report" {
		t.Fatalf("the agent got: %+v", sent)
	}
	det, _ := f.d.Get(ctx, res.Task.ID)
	if len(det.Artifacts) != 1 || det.Artifacts[0].Parts[0].Text != "Part one. " || det.Artifacts[0].Parts[1].Text != "Part two." {
		t.Fatalf("artifacts (appended, cleaned): %+v", det.Artifacts)
	}

	// Polled while it works; then it asks for input, which goes back to the to-do.
	f.d.Sweep(ctx)
	if n := len(a.requests("/rpc")); n != 1 {
		t.Fatalf("polled before its time: %d", n)
	}
	a.mu.Lock()
	a.tasks["remote-1"] = a2awire.Task{ID: "remote-1", ContextID: "ctx-1", Status: a2awire.TaskStatusSnapshot{State: a2awire.TaskStateInputRequired,
		Message: &a2awire.Message{Role: a2awire.RoleAgent, Parts: []a2awire.Part{a2awire.TextPart("Which year range?")}}}}
	a.mu.Unlock()
	f.clock.advance(5 * time.Second)
	f.d.Sweep(ctx)
	got, _, _ := f.st.PeerTask(ctx, res.Task.ID)
	if got.State != StateNeedsInput || got.Summary != "Which year range?" || got.A2AState != "TASK_STATE_INPUT_REQUIRED" {
		t.Fatalf("after the poll: %+v", got)
	}
	if ds := f.router.deliveries(); !slices.ContainsFunc(ds, func(d delivery) bool { return d.Kind == "wake" && d.To == "todo_1" }) {
		t.Fatalf("the to-do was not told: %+v", ds)
	}

	// The worker answers on the same task and context.
	a.stream = func(req a2awire.SendMessageRequest) []a2awire.StreamResponse {
		return []a2awire.StreamResponse{{Task: &a2awire.Task{ID: "remote-1", ContextID: "ctx-1", Status: a2awire.TaskStatusSnapshot{State: a2awire.TaskStateCompleted,
			Message: &a2awire.Message{Role: a2awire.RoleAgent, Parts: []a2awire.Part{a2awire.TextPart("Done: 12 papers.")}}}}}}
	}
	if _, err := f.d.PeerSend(ctx, "other", "s9", "", false, json.RawMessage(`{"session_id":"`+res.Task.ID+`","text":"2020 to 2026"}`)); code(err) != CodeForbidden {
		t.Fatalf("another conversation answered the task: %v", err)
	}
	out, err := f.d.PeerSend(ctx, "box", "s1", "todo_1", false, json.RawMessage(`{"session_id":"`+res.Task.ID+`","text":"2020 to 2026"}`))
	if raw, _ := json.Marshal(out); err != nil || !strings.Contains(string(raw), `"state":"completed"`) {
		t.Fatalf("reply: %s %v", raw, err)
	}
	rpcs := a.requests("/rpc")
	var cont a2awire.SendMessageRequest
	_ = json.Unmarshal(rpcs[len(rpcs)-1].Params, &cont)
	if cont.Message.TaskID != "remote-1" || cont.Message.ContextID != "ctx-1" {
		t.Fatalf("the continuation: %+v", cont.Message)
	}

	// A second task is withdrawn: the agent is asked to cancel it.
	a.stream = func(a2awire.SendMessageRequest) []a2awire.StreamResponse {
		return []a2awire.StreamResponse{{StatusUpdate: &a2awire.TaskStatusUpdateEvent{TaskID: "remote-2", ContextID: "ctx-2",
			Status: a2awire.TaskStatusSnapshot{State: a2awire.TaskStateWorking}}}}
	}
	second := f.delegate(t, worker, DelegateRequest{PeerID: "desk", Instruction: "Another"})
	out, err = f.d.PeerSend(ctx, "box", "s1", "", false, json.RawMessage(`{"session_id":"`+second.Task.ID+`","text":"not needed","cancel":true}`))
	if raw, _ := json.Marshal(out); err != nil || !strings.Contains(string(raw), `"state":"cancelled"`) || !a.cancels["remote-2"] {
		t.Fatalf("cancel: %s %v %v", raw, err, a.cancels)
	}
	if _, err := f.d.PeerSend(ctx, "box", "s1", "", false, json.RawMessage(`{"session_id":"peer:desk","text":"x","cancel":true}`)); err == nil {
		t.Fatal("cancel on a peer was taken")
	}
}

func TestAPollThatFindsNoTaskFailsIt(t *testing.T) {
	t.Parallel()
	a := newMockAgent(t)
	a.set("securitySchemes", map[string]any{})
	a.set("securityRequirements", []any{})
	f, ctx := v1Fixture(t, a), context.Background()
	f.standardPeer(t, "desk", a, nil)
	res := f.delegate(t, worker, DelegateRequest{PeerID: "desk", Instruction: "Go"})
	f.clock.advance(time.Minute)
	f.d.Sweep(ctx)
	got, _, _ := f.st.PeerTask(ctx, res.Task.ID)
	if got.State != StateFailed || !strings.Contains(got.Error, "no such task") {
		t.Fatalf("a task the agent lost: %+v", got)
	}
}

func TestTheOutboundRedLineBlocksCredentialsAndPrivatePaths(t *testing.T) {
	t.Parallel()
	a := newMockAgent(t)
	a.set("securitySchemes", map[string]any{})
	a.set("securityRequirements", []any{})
	f, ctx := v1Fixture(t, a), context.Background()
	f.standardPeer(t, "desk", a, nil)
	for _, tc := range []struct {
		req  DelegateRequest
		rule string
	}{
		{DelegateRequest{PeerID: "desk", Instruction: "Read /Users/alice/.ssh/config for me"}, RulePath},
		{DelegateRequest{PeerID: "desk", Instruction: "Use this", Input: json.RawMessage(`{"cfg":{"k":"sk-` + strings.Repeat("A", 24) + `"}}`)}, RuleCredential},
	} {
		res := f.delegate(t, worker, tc.req)
		if res.Task.State != StateBlockedDLP || res.Task.PolicyRule != tc.rule {
			t.Fatalf("%+v: %+v", tc.req, res.Task)
		}
	}
	if n := len(a.requests("/rpc")); n != 0 {
		t.Fatalf("%d blocked requests reached the agent", n)
	}
	audits, _ := f.st.A2AAudits(ctx, 10)
	blocked := 0
	for _, r := range audits {
		if r.Outcome == "blocked" && r.Binding == "standard-a2a-v1" && (r.Verdict == RulePath || r.Verdict == RuleCredential) {
			blocked++
		}
	}
	if blocked != 2 {
		t.Fatalf("audit: %+v", audits)
	}
	// A legacy push peer is held to the same line (G4).
	push := newPeerServer(t, answerSpec{202, `{}`})
	f.peer(t, "legacy", push.URL, nil)
	res := f.delegate(t, worker, DelegateRequest{PeerID: "legacy", Instruction: "see ~/.aws/credentials"})
	if res.Task.State != StateBlockedDLP || len(push.seen()) != 0 {
		t.Fatalf("legacy: %+v", res.Task)
	}
}
