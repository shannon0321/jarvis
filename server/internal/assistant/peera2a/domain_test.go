package peera2a

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTheRegistryChecksPeersAndNeverShowsTheirToken(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	p := f.peer(t, "helper", "https://peer.example.com/a2a", nil)
	if !p.HasAuthToken || p.Name != "Helper helper" || len(p.Capabilities) != 2 || !p.Enabled {
		t.Fatalf("created %+v", p)
	}
	raw, _ := json.Marshal(p)
	if strings.Contains(string(raw), "peer-secret-token") {
		t.Fatalf("the token shows: %s", raw)
	}
	row, _, _ := f.st.A2APeer(ctx, "helper")
	if row.AuthTokenSealed != "sealed:peer-secret-token" {
		t.Fatalf("stored token %q", row.AuthTokenSealed)
	}
	plain, local, card := "http://peer.example.com/a2a", "http://127.0.0.1:8080/a2a", "ftp://x/card"
	for _, req := range []PeerRequest{
		{ID: "Bad Id", EndpointURL: &local},
		{ID: "x", EndpointURL: &plain},
		{ID: "x"},
		{ID: "x", EndpointURL: &local, CardURL: &card},
		{ID: "x", EndpointURL: &local, Capabilities: &[]string{"has space"}},
		{ID: "helper", EndpointURL: &local},
	} {
		if _, err := f.d.CreatePeer(ctx, req); err == nil {
			t.Errorf("%+v was registered", req)
		}
	}
	off, empty := false, ""
	p, err := f.d.UpdatePeer(ctx, "helper", PeerRequest{Enabled: &off, AuthToken: &empty, EndpointURL: &local})
	if err != nil || p.Enabled || p.HasAuthToken || p.EndpointURL != local || len(p.Capabilities) != 2 {
		t.Fatalf("update: %+v %v", p, err)
	}
	if err := f.d.DeletePeer(ctx, "helper"); err != nil {
		t.Fatal(err)
	}
	if err := f.d.DeletePeer(ctx, "helper"); !errors.Is(err, errPeerUnknown) {
		t.Fatalf("deleting again: %v", err)
	}
}

func TestProbeReadsThePeersCardAndRecordsAFailure(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	card := `{"protocol":"persona.a2a.v1","id":"helper","name":"Team helper","description":"Sends and reminds",
		"capabilities":["send_message",{"id":"query_context"},{"name":"recall_message"}]}`
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		if r.URL.Path == "/bad" {
			_, _ = w.Write([]byte(`{"protocol":"other.v9"}`))
			return
		}
		_, _ = w.Write([]byte(card))
	}))
	t.Cleanup(srv.Close)
	cardURL := srv.URL + "/card"
	f.peer(t, "helper", srv.URL, func(r *PeerRequest) { r.CardURL = &cardURL })
	p, err := f.d.Probe(ctx, "helper")
	if err != nil || p.Name != "Team helper" || p.Description != "Sends and reminds" || auth != "Bearer peer-secret-token" ||
		strings.Join(p.Capabilities, ",") != "send_message,query_context,recall_message" || p.CardCheckedAt == nil {
		t.Fatalf("probe: %+v %v (auth %q)", p, err, auth)
	}
	bad := srv.URL + "/bad"
	if _, err := f.d.UpdatePeer(ctx, "helper", PeerRequest{CardURL: &bad}); err != nil {
		t.Fatal(err)
	}
	p, err = f.d.Probe(ctx, "helper")
	var e *Error
	if !errors.As(err, &e) || e.Code != CodeCardFailed || !strings.Contains(p.CardError, "other.v9") || p.Name != "Team helper" {
		t.Fatalf("a wrong card: %+v %v", p, err)
	}
}

func TestADelegationIsPostedOnceAndASyncAnswerReachesTheTodo(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	peer := newPeerServer(t, answerSpec{200, `{"protocol":"persona.a2a.v1","task_id":"{task}","state":"completed",
		"summary":"Reminded the reviewers.","output":{"message_id":"m-1"}}`})
	f.peer(t, "helper", peer.URL, nil)
	res := f.delegate(t, worker, DelegateRequest{PeerID: "helper", Intent: IntentRemindReview, Instruction: "Remind the reviewers of PR 7.",
		Input: json.RawMessage(`{"pr": 7}`)})
	task := res.Task
	if task.State != StateCompleted || task.Summary != "Reminded the reviewers." || string(task.Output) != `{"message_id":"m-1"}` ||
		!strings.HasPrefix(task.ID, "xa2a_") || task.CallbackRef != (CallbackRef{RefTodo, "todo_1"}) || task.FinishedAt == nil {
		t.Fatalf("task: %+v", task)
	}
	seen := peer.seen()
	if len(seen) != 1 {
		t.Fatalf("posted %d times", len(seen))
	}
	env := seen[0].Env
	if seen[0].Auth != "Bearer peer-secret-token" || env.Protocol != Protocol || env.TaskID != task.ID || env.PeerID != "helper" ||
		env.Intent != IntentRemindReview || env.IdempotencyKey != task.IdempotencyKey || string(env.Input) != `{"pr":7}` ||
		env.Constraints != (Constraints{AutonomousSend: true}) || env.Callback.Ref != (CallbackRef{RefTodo, "todo_1"}) ||
		env.Callback.URL != "https://hub.example.com/api/v1/a2a/callbacks/"+task.ID || env.CreatedAt != "2026-12-10T12:00:00Z" {
		t.Fatalf("envelope: %+v", env)
	}
	got := f.router.deliveries()
	if len(got) != 2 || got[0].Kind != "note" || got[0].To != "todo_1" || !strings.Contains(got[0].Text, "Reminded the reviewers.") ||
		got[1].Kind != "wake" || got[1].To != "todo_1" || got[1].Once != "xa2a-"+task.ID+"-2" ||
		!strings.HasPrefix(got[1].Text, "<persona-peer-task />\ntask="+task.ID+" peer=helper state=completed") {
		t.Fatalf("routed: %+v", got)
	}
	again := f.delegate(t, worker, DelegateRequest{PeerID: "helper", Intent: IntentRemindReview, Instruction: "Remind the reviewers of PR 7.",
		Input: json.RawMessage(`{"pr": 7}`)})
	if !again.Duplicate || again.Task.ID != task.ID || len(peer.seen()) != 1 || len(f.router.deliveries()) != 2 {
		t.Fatalf("the same request again: %+v, %d posts", again, len(peer.seen()))
	}
	_, err := f.d.Delegate(context.Background(), worker, DelegateRequest{PeerID: "helper", Instruction: "Something else",
		IdempotencyKey: task.IdempotencyKey})
	var e *Error
	if !errors.As(err, &e) || e.Code != CodeIdempotencyConflict {
		t.Fatalf("a reused key: %v", err)
	}
}

func TestAnAcceptedTaskIsSettledByItsCallbackOnce(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	peer := newPeerServer(t, answerSpec{202, `{"protocol":"persona.a2a.v1","task_id":"{task}","state":"accepted","external_task_id":"ext-9"}`})
	f.peer(t, "helper", peer.URL, nil)
	main := Origin{Kind: OriginAssistant, MachineID: "box", SessionID: "main-s"}
	task := f.delegate(t, main, DelegateRequest{PeerID: "helper", Intent: IntentSendMessage, Instruction: "Tell the team the build is green."}).Task
	if task.State != StateAccepted || task.ExternalTaskID != "ext-9" || task.CallbackRef != (CallbackRef{RefConversation, "box/main-s"}) {
		t.Fatalf("accepted: %+v", task)
	}
	if len(f.router.deliveries()) != 0 {
		t.Fatal("an accepted task was routed")
	}
	rep := Report{Protocol: Protocol, TaskID: task.ID, IdempotencyKey: "cb-1", State: StateNeedsInput, Summary: "Which channel?"}
	got, dup, err := f.d.Callback(ctx, task.ID, rep, nil)
	if err != nil || dup || got.State != StateNeedsInput {
		t.Fatalf("needs_input: %+v %v %v", got, dup, err)
	}
	rep.IdempotencyKey, rep.State, rep.Summary = "cb-2", StateCompleted, "Posted to the team channel."
	if got, _, err = f.d.Callback(ctx, task.ID, rep, nil); err != nil || got.State != StateCompleted {
		t.Fatalf("completed: %+v %v", got, err)
	}
	if _, dup, err := f.d.Callback(ctx, task.ID, rep, nil); err != nil || !dup {
		t.Fatalf("the same callback again: dup=%v %v", dup, err)
	}
	rep.IdempotencyKey = "cb-3"
	var e *Error
	if _, _, err := f.d.Callback(ctx, task.ID, rep, nil); !errors.As(err, &e) || e.Code != CodeWrongState {
		t.Fatalf("a callback after the end: %v", err)
	}
	sends := f.router.deliveries()
	if len(sends) != 2 || sends[0].To != "box/main-s" || !strings.Contains(sends[0].Text, "state=needs_input") ||
		!strings.Contains(sends[0].Text, "Answer the peer with a2a_send") || !strings.Contains(sends[1].Text, "state=completed") ||
		sends[0].Once == sends[1].Once {
		t.Fatalf("routed: %+v", sends)
	}
	d, err := f.d.Get(ctx, task.ID)
	if err != nil || len(d.Events) != 4 || d.Events[1].Source != "dispatch" || d.Events[1].HTTPStatus != 202 || d.Events[3].Source != "callback" {
		t.Fatalf("history: %+v %v", d.Events, err)
	}
	for _, bad := range []Report{
		{Protocol: "other", IdempotencyKey: "k", State: StateCompleted},
		{Protocol: Protocol, IdempotencyKey: "k", State: "done"},
		{Protocol: Protocol, State: StateCompleted},
		{Protocol: Protocol, TaskID: "xa2a_other", IdempotencyKey: "k", State: StateCompleted},
	} {
		if _, _, err := f.d.Callback(ctx, task.ID, bad, nil); !errors.As(err, &e) || e.Code != CodeInvalid {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	if _, _, err := f.d.Callback(ctx, "xa2a_missing", Report{Protocol: Protocol, IdempotencyKey: "k", State: StateFailed}, nil); !errors.Is(err, errNotFound) {
		t.Fatalf("a callback for no task: %v", err)
	}
}

func TestACredentialBlocksTheTaskBeforeItLeaves(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	peer := newPeerServer(t, answerSpec{202, `{}`})
	f.peer(t, "helper", peer.URL, nil)
	for i, text := range []string{"Use password: hunter2hunter2 to log in", "token ghp_abcdefghijklmnopqrstuvwxyz0123456789"} {
		task := f.delegate(t, worker, DelegateRequest{PeerID: "helper", Instruction: text}).Task
		if task.State != StateBlockedDLP || task.PolicyRule != RuleCredential || task.FinishedAt == nil {
			t.Fatalf("%d: %+v", i, task)
		}
	}
	task := f.delegate(t, worker, DelegateRequest{PeerID: "helper", Instruction: "Look it up",
		Input: json.RawMessage(`{"auth":"Authorization: Bearer abcdefghijklmnop"}`)}).Task
	if task.State != StateBlockedDLP {
		t.Fatalf("a credential in the input: %+v", task)
	}
	if len(peer.seen()) != 0 || len(f.router.deliveries()) != 0 {
		t.Fatalf("a blocked task left: %d posts", len(peer.seen()))
	}
}

func TestEachPeerHasASlidingWindowBudget(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	peer := newPeerServer(t, answerSpec{202, `{}`})
	f.peer(t, "helper", peer.URL, func(r *PeerRequest) { n := 8; r.MaxPerHour = &n })
	send := func(i int) error {
		_, err := f.d.Delegate(context.Background(), worker, DelegateRequest{PeerID: "helper", Instruction: "task " + string(rune('a'+i))})
		return err
	}
	for i := range 6 {
		if err := send(i); err != nil {
			t.Fatalf("task %d: %v", i, err)
		}
	}
	var e *Error
	if err := send(6); !errors.As(err, &e) || e.Code != CodeRateLimited || e.Status != http.StatusTooManyRequests {
		t.Fatalf("the seventh in a minute: %v", err)
	}
	f.clock.advance(2 * time.Minute)
	for i := 6; i < 8; i++ {
		if err := send(i); err != nil {
			t.Fatalf("task %d after a minute: %v", i, err)
		}
	}
	if err := send(8); !errors.As(err, &e) || e.Code != CodeRateLimited || !strings.Contains(e.Error(), "hour") {
		t.Fatalf("the ninth in an hour: %v", err)
	}
	if len(peer.seen()) != 8 {
		t.Fatalf("posted %d", len(peer.seen()))
	}
}

func TestAPeerThatCannotAnswerIsTriedAgainAndARefusalFails(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	peer := newPeerServer(t, answerSpec{503, `busy`}, answerSpec{200, `{"protocol":"persona.a2a.v1","state":"failed","error":"no such channel"}`})
	f.peer(t, "helper", peer.URL, nil)
	task := f.delegate(t, worker, DelegateRequest{PeerID: "helper", Instruction: "Post it"}).Task
	if task.State != StatePending || task.Attempt != 1 || task.NextAttemptAt == nil || !strings.Contains(task.Error, "HTTP 503") {
		t.Fatalf("after a 503: %+v", task)
	}
	f.d.Sweep(ctx)
	if len(peer.seen()) != 1 {
		t.Fatal("a task was posted again before its time")
	}
	f.clock.advance(31 * time.Second)
	f.d.Sweep(ctx)
	got, _ := f.d.Get(ctx, task.ID)
	if got.State != StateFailed || got.Error != "no such channel" || len(peer.seen()) != 2 || peer.seen()[1].Env.IdempotencyKey != task.IdempotencyKey {
		t.Fatalf("after the retry: %+v", got.Task)
	}
	refuser := newPeerServer(t, answerSpec{403, `{"error":"not allowed for this caller"}`})
	f.peer(t, "strict", refuser.URL, nil)
	task = f.delegate(t, worker, DelegateRequest{PeerID: "strict", Instruction: "Post it"}).Task
	if task.State != StateFailed || !strings.Contains(task.Error, "HTTP 403 not allowed for this caller") {
		t.Fatalf("a refusal: %+v", task)
	}
	off := false
	if _, err := f.d.UpdatePeer(ctx, "strict", PeerRequest{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	var e *Error
	if _, err := f.d.Delegate(ctx, worker, DelegateRequest{PeerID: "strict", Instruction: "Again"}); !errors.As(err, &e) || e.Code != CodePeerDisabled {
		t.Fatalf("a disabled peer: %v", err)
	}
}

func TestNewsGoesWhereTheCallbackRefSays(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	peer := newPeerServer(t, answerSpec{202, `{}`})
	f.peer(t, "helper", peer.URL, nil)
	f.router.decisions["odc_1"] = "todo_7"
	inbox := f.delegate(t, worker, DelegateRequest{PeerID: "helper", Instruction: "Answer them", CallbackRef: &CallbackRef{RefInbox, "http:abc"}}).Task
	decision := f.delegate(t, worker, DelegateRequest{PeerID: "helper", Instruction: "Check it", CallbackRef: &CallbackRef{RefDecision, "odc_1"}}).Task
	orphan := f.delegate(t, worker, DelegateRequest{PeerID: "helper", Instruction: "Check more", CallbackRef: &CallbackRef{RefDecision, "odc_2"}}).Task
	failing := f.delegate(t, worker, DelegateRequest{PeerID: "helper", Instruction: "Answer others", CallbackRef: &CallbackRef{RefInbox, "http:def"}}).Task
	mainRef := f.delegate(t, Origin{Kind: OriginAssistant}, DelegateRequest{PeerID: "helper", Instruction: "From main"}).Task
	if mainRef.CallbackRef != (CallbackRef{RefConversation, MainConversation}) {
		t.Fatalf("an origin without a session: %+v", mainRef.CallbackRef)
	}
	report := func(id, state, summary string) {
		t.Helper()
		if _, _, err := f.d.Callback(ctx, id, Report{Protocol: Protocol, IdempotencyKey: "k-" + id, State: state, Summary: summary}, nil); err != nil {
			t.Fatal(err)
		}
	}
	report(inbox.ID, StateCompleted, "Replied in the thread.")
	report(decision.ID, StateCompleted, "Checked.")
	report(orphan.ID, StateFailed, "")
	report(failing.ID, StateFailed, "Could not post.")
	report(mainRef.ID, StateCompleted, "Done.")
	f.inbox.mu.Lock()
	links := strings.Join(f.inbox.links, "\n")
	f.inbox.mu.Unlock()
	want := `http:abc ` + inbox.ID + ` pending "" ` + "\n" + `http:def ` + failing.ID + ` pending "" ` + "\n" +
		`http:abc ` + inbox.ID + ` completed "Replied in the thread." peer:helper` + "\n" +
		`http:def ` + failing.ID + ` failed "Could not post." peer:helper`
	if links != want {
		t.Fatalf("inbox links:\n%s\nwant\n%s", links, want)
	}
	var kinds []string
	for _, d := range f.router.deliveries() {
		kinds = append(kinds, d.Kind+":"+d.To)
	}
	if got := strings.Join(kinds, " "); got != "evidence:odc_1 wake:todo_7 evidence:odc_2 send:main send:box/s1 send:main" {
		t.Fatalf("routed %s", got)
	}
	for _, id := range []string{inbox.ID, decision.ID, failing.ID} {
		if got, _ := f.d.Get(ctx, id); got.RouteTarget == "" || got.RoutedAt == nil {
			t.Errorf("%s has no route recorded: %+v", id, got.Task)
		}
	}
}

func TestAFailedRouteIsTriedAgainBySweep(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	peer := newPeerServer(t, answerSpec{200, `{"protocol":"persona.a2a.v1","state":"completed","summary":"ok"}`})
	f.peer(t, "helper", peer.URL, nil)
	f.router.failSend = true
	task := f.delegate(t, Origin{Kind: OriginAssistant}, DelegateRequest{PeerID: "helper", Instruction: "Go"}).Task
	if got, _ := f.d.Get(ctx, task.ID); got.RoutedAt != nil {
		t.Fatal("a failed route was recorded")
	}
	f.router.mu.Lock()
	f.router.failSend = false
	f.router.mu.Unlock()
	f.d.Sweep(ctx)
	if len(f.router.deliveries()) != 0 {
		t.Fatal("the route was tried again at once")
	}
	f.clock.advance(routeRetry + time.Second)
	f.d.Sweep(ctx)
	f.d.Sweep(ctx)
	if got, _ := f.d.Get(ctx, task.ID); got.RoutedAt == nil || len(f.router.deliveries()) != 1 {
		t.Fatalf("after the retry: %+v, %d sent", got.Task, len(f.router.deliveries()))
	}
}

func TestTheOwnerCancelsATaskQuietly(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	peer := newPeerServer(t, answerSpec{202, `{}`})
	f.peer(t, "helper", peer.URL, nil)
	task := f.delegate(t, worker, DelegateRequest{PeerID: "helper", Instruction: "Go"}).Task
	got, err := f.d.Cancel(ctx, task.ID)
	if err != nil || got.State != StateCancelled {
		t.Fatalf("cancel: %+v %v", got, err)
	}
	f.d.Sweep(ctx)
	if len(f.router.deliveries()) != 0 {
		t.Fatal("the owner's own cancel was routed")
	}
	if _, err := f.d.Cancel(ctx, task.ID); err == nil {
		t.Fatal("a cancelled task was cancelled again")
	}
}
