package peera2a

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/a2awire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
)

// judged is one exchange the peers put to a hook.
type judged struct {
	Machine, Session string
	Cause            hookwire.CausalContext
	Payload          hookwire.A2APayload
}

// ruleBook answers the peers' hooks with its rules and records each call. Every call writes to the store: it would
// wait for ever on a transaction the caller held.
type ruleBook struct {
	t      *testing.T
	f      *fixture
	probes atomic.Int64
	mu     sync.Mutex
	sent   []judged
	landed []judged // of A2AReceived
	send   func(string) (string, error)
	admit  func(string) (string, error)
}

func newRuleBook(t *testing.T, f *fixture) *ruleBook {
	b := &ruleBook{t: t, f: f}
	f.d.deps.Hooks = b
	return b
}

func (b *ruleBook) judge(ctx context.Context, list *[]judged, call judged, rule func(string) (string, error),
	fits func(string) bool) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	id := fmt.Sprintf("probe-%d", b.probes.Add(1))
	if _, err := b.f.st.A2ACreate(ctx, managerstore.A2ARow{ID: id, Owner: "probe", Request: id, State: "observed", Body: []byte(`{}`)}); err != nil {
		b.t.Errorf("a hook could not write to the store: %v", err)
	}
	b.mu.Lock()
	*list = append(*list, call)
	b.mu.Unlock()
	if rule == nil {
		return call.Payload.Text, nil
	}
	text, err := rule(call.Payload.Text)
	if err == nil && !fits(text) {
		err = errors.New("the rewritten words cannot be taken")
	}
	return text, err
}

func (b *ruleBook) Send(ctx context.Context, machine, session string, p hookwire.A2APayload, fits func(string) bool) (string, error) {
	return b.judge(ctx, &b.sent, judged{Machine: machine, Session: session, Payload: p}, b.send, fits)
}

func (b *ruleBook) Admit(ctx context.Context, machine, session string, cause hookwire.CausalContext, p hookwire.A2APayload,
	fits func(string) bool) (string, error) {
	return b.judge(ctx, &b.landed, judged{machine, session, cause, p}, b.admit, fits)
}

func (b *ruleBook) seen() (sent, landed []judged) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.sent), slices.Clone(b.landed)
}

func refused(string) (string, error) {
	return "", errors.New("hook dlp (the owner's rule) refused this report")
}

// A task meets the send rules once, before it is made, and never on a later post; the words they leave are what is
// stored, posted and held to the red line, and the same request again is the task made before.
func TestATaskMeetsTheSendRulesOnce(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	book := newRuleBook(t, f)
	peer := newPeerServer(t, answerSpec{503, ``}, answerSpec{202, `{}`})
	f.peer(t, "helper", peer.URL, nil)
	book.send = func(string) (string, error) { return "  Look at the build.\r\nThanks.  ", nil }
	req := DelegateRequest{PeerID: "helper", Instruction: "Look at /home/demo/build.", Input: json.RawMessage(`{"run": 7}`)}
	res := f.delegate(t, worker, req)
	if res.Task.Instruction != "Look at the build.\nThanks." || res.Task.State != StatePending {
		t.Fatalf("made: %+v", res.Task)
	}
	f.clock.advance(time.Minute)
	f.d.Sweep(ctx)
	if again := f.delegate(t, worker, req); !again.Duplicate || again.Task.State != StateAccepted {
		t.Fatalf("the same request: %+v", again)
	}
	posts := peer.seen()
	if len(posts) != 2 || posts[0].Env.Instruction != "Look at the build.\nThanks." || posts[1].Env.Instruction != posts[0].Env.Instruction {
		t.Fatalf("posted %+v", posts)
	}
	want := []judged{{Machine: "box", Session: "s1", Payload: hookwire.A2APayload{PeerKind: hookwire.PeerExternal, PeerID: "helper",
		Intent: IntentCustom, Text: "Look at /home/demo/build.", OtherText: []string{`{"run":7}`}}}}
	if got, _ := book.seen(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("A2ASend: %+v, want %+v", got, want)
	}

	// A refusal makes no task; a rewrite that could not be a task is refused; the red line holds what a rewrite adds.
	book.send = refused
	if _, err := f.d.Delegate(ctx, worker, DelegateRequest{PeerID: "helper", Instruction: "Send the log."}); err == nil ||
		!strings.Contains(err.Error(), "hook dlp") {
		t.Fatalf("a refused task: %v", err)
	}
	book.send = func(string) (string, error) { return strings.Repeat("x", maxInstruction+1), nil }
	if _, err := f.d.Delegate(ctx, worker, DelegateRequest{PeerID: "helper", Instruction: "Send the log."}); err == nil {
		t.Fatal("an oversized rewrite made a task")
	}
	book.send = func(string) (string, error) { return "password: hunter2-hunter2", nil }
	blocked := f.delegate(t, worker, DelegateRequest{PeerID: "helper", Instruction: "Send the log."})
	if blocked.Task.State != StateBlockedDLP {
		t.Fatalf("a secret a rule wrote left: %+v", blocked.Task)
	}
	if tasks, _ := f.d.List(ctx, ListQuery{}); len(tasks) != 2 || len(peer.seen()) != 2 {
		t.Fatalf("%d tasks, %d posts", len(tasks), len(peer.seen()))
	}

	// A task that could not be made is refused unjudged.
	enabled := false
	if _, err := f.d.UpdatePeer(ctx, "helper", PeerRequest{Enabled: &enabled}); err != nil {
		t.Fatal(err)
	}
	before, _ := book.seen()
	for _, id := range []string{"helper", "nobody"} {
		if _, err := f.d.Delegate(ctx, worker, DelegateRequest{PeerID: id, Instruction: "Send the other log."}); err == nil {
			t.Fatalf("delegated to %s", id)
		}
	}
	if after, _ := book.seen(); len(after) != len(before) {
		t.Fatalf("judged a task that cannot be made: %+v", after[len(before):])
	}
}

// A callback's words meet the arrival rules once, before they are recorded: untrusted, and work of a second
// generation. A refused report changes nothing; a report recorded before is not judged again.
func TestAReportMeetsTheArrivalRulesOnce(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	peer := newPeerServer(t, answerSpec{202, `{}`})
	f.peer(t, "helper", peer.URL, nil)
	main := Origin{Kind: OriginAssistant, MachineID: "box", SessionID: "main-s"}
	task := f.delegate(t, main, DelegateRequest{PeerID: "helper", Intent: IntentQueryContext, Instruction: "Check the build."}).Task
	book := newRuleBook(t, f)
	book.admit = func(string) (string, error) { return "The build is green.", nil }
	rep := Report{Protocol: Protocol, IdempotencyKey: "cb-1", State: StateCompleted,
		Summary: "The build is green; key sk-demo-1234.", Error: "none", Output: json.RawMessage(`{"ref":"main"}`)}
	for i := range 2 {
		got, dup, err := f.d.Callback(ctx, task.ID, rep, nil)
		if err != nil || dup != (i == 1) || got.Summary != "The build is green." || string(got.Output) != `{"ref":"main"}` {
			t.Fatalf("%d: %+v %v %v", i, got, dup, err)
		}
	}
	want := []judged{{"box", "main-s", hookwire.CausalContext{RootID: "xa2a-" + task.ID, DispatchGen: 1,
		Trust: hookwire.TrustExternalUntrusted}, hookwire.A2APayload{PeerKind: hookwire.PeerExternal, PeerID: "helper",
		Intent: IntentQueryContext, Text: "The build is green; key sk-demo-1234.", OtherText: []string{"none", `{"ref":"main"}`}}}}
	if _, got := book.seen(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("A2AReceived: %+v, want %+v", got, want)
	}
	if sends := f.router.deliveries(); len(sends) != 1 || strings.Contains(sends[0].Text, "sk-demo") ||
		!strings.Contains(sends[0].Text, "The build is green.") {
		t.Fatalf("routed %+v", sends)
	}

	// A report the task cannot take, or one its sender may not make, is refused unjudged.
	rep.IdempotencyKey = "cb-2"
	if _, _, err := f.d.Callback(ctx, task.ID, rep, nil); code(err) != CodeWrongState {
		t.Fatalf("after the end: %v", err)
	}
	if _, _, err := f.d.Callback(ctx, task.ID, rep, func(string) bool { return false }); code(err) != CodeForbidden {
		t.Fatalf("another peer's credential: %v", err)
	}
	if _, landed := book.seen(); len(landed) != 1 {
		t.Fatalf("judged %+v", landed[1:])
	}

	// A refusal keeps the task waiting and tells nobody; a failed report's words are its error.
	second := f.delegate(t, main, DelegateRequest{PeerID: "helper", Instruction: "Check the tests."}).Task
	book.admit = refused
	failed := Report{Protocol: Protocol, IdempotencyKey: "cb-3", State: StateFailed, Error: "the tests crashed"}
	var refusal *Error
	for range 2 {
		if _, _, err := f.d.Callback(ctx, second.ID, failed, nil); !errors.As(err, &refusal) || refusal.Status != http.StatusForbidden ||
			refusal.Code != CodeRefused || !strings.Contains(refusal.Error(), "hook dlp") {
			t.Fatalf("a refused report: %v", err)
		}
	}
	detail, err := f.d.Get(ctx, second.ID)
	if err != nil || detail.Task.State != StateAccepted || detail.Task.Error != "" || len(f.router.deliveries()) != 1 {
		t.Fatalf("after the refusals: %+v %v", detail, err)
	}
	if _, landed := book.seen(); len(landed) != 3 || landed[2].Payload.Text != "the tests crashed" || landed[2].Payload.OtherText != nil {
		t.Fatalf("judged %+v", landed[1:])
	}
}

// A leased agent's report meets the arrival rules before it is recorded: its message, or what its artifacts say when
// it completes without one. A report its lease does not cover is refused unjudged.
func TestALeasedReportMeetsTheArrivalRules(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	name := "Lab box"
	if _, err := f.d.CreatePeer(ctx, PeerRequest{ID: "lab", Name: &name, Binding: "reverse-pull-lease"}); err != nil {
		t.Fatal(err)
	}
	book := newRuleBook(t, f)
	task := f.delegate(t, worker, DelegateRequest{PeerID: "lab", Instruction: "Run the benchmark"}).Task
	mux := leaseMux(f)
	own := "a2a.lease:lab"
	var pulled a2awire.LeasePullResponse
	if rec := scopedCall(mux, "POST", "/api/v1/a2a/lease/lab/pull", `{}`, own); rec.Code != 200 ||
		json.Unmarshal(rec.Body.Bytes(), &pulled) != nil || len(pulled.Leases) != 1 {
		t.Fatalf("pull: %s", rec.Body)
	}
	lease := pulled.Leases[0].LeaseID
	report := func(leaseID string, state a2awire.TaskState, message, artifacts string) (int, string) {
		body := fmt.Sprintf(`{"lease_id":%q,"status":{"state":%q%s},"artifacts":%s}`, leaseID, state, message, artifacts)
		rec := scopedCall(mux, "POST", "/api/v1/a2a/lease/tasks/"+task.ID+"/report", body, own)
		return rec.Code, rec.Body.String()
	}
	says := func(text string) string {
		return fmt.Sprintf(`,"message":{"messageId":"m","role":"ROLE_AGENT","parts":[{"text":%q}]}`, text)
	}
	book.admit = refused
	if status, body := report(lease, a2awire.TaskStateWorking, says("warming up"), `[]`); status != http.StatusForbidden ||
		!strings.Contains(body, CodeRefused) {
		t.Fatalf("a refused report: %d %s", status, body)
	}
	if status, _ := report("lse_wrong", a2awire.TaskStateWorking, says("warming up"), `[]`); status != http.StatusConflict {
		t.Fatalf("another lease: %d", status)
	}
	book.admit = func(text string) (string, error) { return strings.ReplaceAll(text, "sk-demo", "[redacted]"), nil }
	if status, body := report(lease, a2awire.TaskStateWorking, says("warming up with sk-demo"), `[]`); status != 200 {
		t.Fatalf("working: %d %s", status, body)
	}
	got, _, _ := f.st.PeerTask(ctx, task.ID)
	if got.Summary != "warming up with [redacted]" {
		t.Fatalf("recorded %q", got.Summary)
	}
	if status, body := report(lease, a2awire.TaskStateCompleted, "",
		`[{"artifactId":"out","parts":[{"text":"3.2x faster, key sk-demo"}]}]`); status != 200 {
		t.Fatalf("completed: %d %s", status, body)
	}
	got, _, _ = f.st.PeerTask(ctx, task.ID)
	if got.State != StateCompleted || got.Summary != "3.2x faster, key [redacted]" {
		t.Fatalf("completed: %+v", got)
	}
	if status, _ := report(lease, a2awire.TaskStateWorking, says("again"), `[]`); status != http.StatusConflict {
		t.Fatalf("a report after the end: %d", status)
	}
	_, calls := book.seen()
	texts := []string{}
	for _, c := range calls {
		if c.Cause != (hookwire.CausalContext{RootID: "xa2a-" + task.ID, DispatchGen: 1, Trust: hookwire.TrustExternalUntrusted}) ||
			c.Session != "s1" || c.Payload.PeerID != "lab" {
			t.Errorf("judged %+v", c)
		}
		texts = append(texts, c.Payload.Text)
	}
	if !slices.Equal(texts, []string{"warming up", "warming up with sk-demo", "3.2x faster, key sk-demo"}) {
		t.Fatalf("judged %q", texts)
	}
	if other := calls[2].Payload.OtherText; !slices.Equal(other, []string{"3.2x faster, key sk-demo"}) {
		t.Fatalf("beside the words: %q", other)
	}
}
