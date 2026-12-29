package assistant

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/decisions"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The owner's answer goes into Main as what they type does: at once, into the turn under way when there is one. Only a
// question Main itself waits on, a Main that is not there or a refused send keeps it for the next try.
func TestOwnerDecisionWaitsForMainReceiptWithoutPresenceHold(t *testing.T) {
	for _, mode := range []string{"present", "working", "blocked", "failed", "missing"} {
		t.Run(mode, func(t *testing.T) {
			s, f := newQuietServiceOn(t, todoTestDB(t))
			stopHolds(t, s)
			ctx := t.Context()
			s.UserSpoke(ctx, SessionRef{MachineID: "server", SessionID: "conv1"})
			main := proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle}
			if mode == "working" || mode == "blocked" {
				main.Status = map[string]string{"working": proto.StatusWorking, "blocked": proto.StatusBlocked}[mode]
				f.setSessions("server", main)
			}
			if mode == "failed" {
				f.failAssistant = errors.New("send refused")
			}
			if mode == "missing" {
				f.setSessions("server")
			}
			var attempts []string
			f.onAssistantSend = func(_ *fakeHub, params map[string]any) {
				attempts = append(attempts, params["once_id"].(string))
				in := prompts.DecisionDelivery(proto.Item{Role: "user", Kind: proto.KindText, Text: params["text"].(string)})
				if in == nil || in.State != "decision_resumed" {
					t.Errorf("expected a direct decision receipt, got %+v", in)
				}
			}
			res, err := s.decisions.Request(ctx, decisions.RequestArgs{Question: "Proceed?", Options: []string{"Proceed", "Wait"}})
			if err != nil {
				t.Fatal(err)
			}
			d := res.Decision
			if _, err := s.decisions.Resolve(ctx, decisions.ResolveRequest{ID: d.ID, ActionID: "o1", ExpectedStateHash: d.StateHash}); err != nil {
				t.Fatal(err)
			}
			s.decisions.Deliver(ctx)
			if mode != "present" && mode != "working" {
				got, err := s.decisions.Get(ctx, d.ID)
				if err != nil || got.ResumeStatus != "pending" || got.ResumedAt != nil || f.sentTo("conv1") != 0 || len(queuedRelays(s, "conv1")) != 0 {
					t.Fatalf("before receipt: status=%q resumed=%v sends=%d queued=%d err=%v", got.ResumeStatus, got.ResumedAt, f.sentTo("conv1"), len(queuedRelays(s, "conv1")), err)
				}
				main.Status = proto.StatusIdle
				f.setSessions("server", main)
				f.failAssistant = nil
				s.decisions.Deliver(ctx)
			}
			s.decisions.Deliver(ctx)
			got, err := s.decisions.Get(ctx, d.ID)
			if err != nil || got.ResumeStatus != "delivered" || got.ResumedAt == nil || f.sentTo("conv1") != 1 || len(queuedRelays(s, "conv1")) != 0 {
				t.Fatalf("after receipt: status=%q sends=%d queued=%d err=%v", got.ResumeStatus, f.sentTo("conv1"), len(queuedRelays(s, "conv1")), err)
			}
			if len(attempts) == 0 || attempts[0] == "" || mode == "failed" && (len(attempts) != 2 || attempts[0] != attempts[1]) {
				t.Fatalf("delivery identities: %v", attempts)
			}
		})
	}
}

// listIDs are the to-do ids a todo_list answer lists, in order.
func listIDs(text string) string {
	var out []string
	for _, m := range regexp.MustCompile(`(?m)^- (todo_\w+) `).FindAllStringSubmatch(text, -1) {
		out = append(out, m[1])
	}
	return strings.Join(out, " ")
}

// "What of last week is still not done?" is one todo_list call: the window, the order, the excluded projects, the
// repositories and the owner's own to-dos filter it, every line says when it was made and changed with its stage and
// PR, and the cursor pages on.
func TestTodoListAnswersWhatIsUnfinishedFromLastWeek(t *testing.T) {
	s := newTodoEnv(t, nil).s
	ctx := t.Context()
	if err := s.ensureTodosLoaded(ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	day := 24 * time.Hour
	doneAt := ago(7 * day)
	rows := []Todo{
		{ID: "todo_billing", Title: "Migrate billing", Project: "billing", Origin: "conv1", CreatedAt: ago(9 * day), UpdatedAt: ago(8 * day),
			Stage: "review", PRURL: "https://github.com/acme/billing/pull/42"},
		{ID: "todo_deploy", Title: "Fix the flaky deploy", Project: "atlas", Origin: "conv1", CreatedAt: ago(10 * day), UpdatedAt: ago(6 * day)},
		{ID: "todo_shipped", Title: "Shipped last week", Origin: "conv1", CreatedAt: ago(9 * day), UpdatedAt: ago(7 * day), DoneAt: &doneAt},
		{ID: "todo_today", Title: "Call the bank", RemindAt: new(ago(time.Minute)), CreatedAt: ago(day), UpdatedAt: ago(time.Hour)},
		{ID: "todo_ancient", Title: "Renew the domain", RemindAt: new(ago(-time.Hour)), CreatedAt: ago(40 * day), UpdatedAt: ago(30 * day)},
	}
	for i := range rows {
		putTestTodo(s, &rows[i])
	}
	list := func(args string) string {
		t.Helper()
		out, err := s.listToolTodos(ctx, json.RawMessage(args), "")
		if err != nil {
			t.Fatalf("%s: %v", args, err)
		}
		return out
	}
	for _, tc := range []struct{ args, want string }{
		{`{"since":"14d","until":"5d","sort":"updated"}`, "todo_deploy todo_billing"},
		{`{"since":"14d","until":"5d","exclude_project":"billing"}`, "todo_deploy"},
		{`{"since":"14d","until":"5d","exclude_project":["billing","atlas"]}`, ""},
		{`{"status":"all","since":"14d","until":"5d","sort":"done"}`, "todo_shipped"}, // the window bounds done_at
		{`{"has_repos":true}`, "todo_billing"},
		{`{"needs_owner":true}`, "todo_today"},
		{`{"needs_owner":false,"sort":"created"}`, "todo_billing todo_deploy todo_ancient"},
		{`{"since":"2d"}`, "todo_today"},
	} {
		if got := listIDs(list(tc.args)); got != tc.want {
			t.Fatalf("%s: %q, want %q", tc.args, got, tc.want)
		}
	}
	loc := s.location(ctx)
	out := list(`{"has_repos":true}`)
	for _, want := range []string{"project billing", "created " + rows[0].CreatedAt.In(loc).Format("2006-01-02"),
		"updated " + rows[0].UpdatedAt.In(loc).Format("2006-01-02 15:04"), "stage review", "PR billing#42"} {
		if !strings.Contains(out, want) {
			t.Fatalf("the line lacks %q: %s", want, out)
		}
	}
	if out := list(`{"needs_owner":true}`); strings.Count(out, "needs owner: personal") != 1 {
		t.Fatalf("the owner's own to-dos do not say why: %s", out)
	}
	first := list(`{"sort":"updated","limit":2}`)
	if listIDs(first) != "todo_today todo_deploy" || !strings.Contains(first, `cursor="o2"`) {
		t.Fatalf("first page: %s", first)
	}
	if next := list(`{"sort":"updated","limit":2,"cursor":"o2"}`); listIDs(next) != "todo_billing todo_ancient" || !strings.Contains(next, "4 to-do(s), 3–4 shown") {
		t.Fatalf("second page: %s", next)
	}
	if _, err := s.listToolTodos(ctx, json.RawMessage(`{"since":"yesterday"}`), ""); err == nil || !strings.Contains(err.Error(), `since "yesterday"`) {
		t.Fatalf("an unreadable since: %v", err)
	}
}

// A supervisor's open question reaches Main as a report, which no card carries. Main's ask_escalate puts it in the
// owner's queue with its options instead of refusing; the owner's answer is kept on the task, ends the question and
// wakes the supervisor with it, and the task lists as waiting on the owner meanwhile.
func TestAskEscalateQueuesAnOpenQuestionThatNoCardCarries(t *testing.T) {
	s, f, root, _ := escalatingLeader(t)
	ctx := t.Context()
	question := "Ship the release on Friday, or wait for the security audit?"
	escalate(t, s, "question", question)
	args := map[string]any{"todo_id": root.ID, "reason": "The release date is the owner's call", "recommend": "2",
		"options": []string{"Ship on Friday", "Wait for the audit"}}
	out, err := runJSON(t, s, "conv1", "ask_escalate", args)
	if err != nil || !strings.Contains(out, "went to the owner's Needs you list as odc_") || !strings.Contains(out, "Don't wait for it") {
		t.Fatalf("ask_escalate: %q %v", out, err)
	}
	list, err := s.decisions.List(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("queue: %+v %v", list, err)
	}
	d := list[0]
	if d.Source != decisions.InternalSource || d.TodoID != root.ID || d.State != decisions.StatePending || d.Card.Title != "The release date is the owner's call" ||
		d.Card.Summary != question || d.Card.Recommend != "o2" || len(d.Card.Actions) != 2 {
		t.Fatalf("queued: %+v", d)
	}
	if again, err := runJSON(t, s, "conv1", "ask_escalate", args); err != nil || !strings.Contains(again, "is refreshed") {
		t.Fatalf("asking again: %q %v", again, err)
	}
	if waiting, _ := s.listToolTodos(ctx, json.RawMessage(`{"needs_owner":true}`), ""); !strings.Contains(waiting, root.ID) ||
		!strings.Contains(waiting, "needs owner: decision, question") {
		t.Fatalf("the task does not list as waiting on the owner: %s", waiting)
	}

	if _, err := s.decisions.Resolve(ctx, decisions.ResolveRequest{ID: d.ID, ActionID: "o2", Note: "the audit ends Tuesday", ExpectedStateHash: d.StateHash}); err != nil {
		t.Fatal(err)
	}
	s.decisions.Deliver(ctx)
	waitFor(t, "the supervisor's wake", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, a := range f.sentOnce {
			text, _ := a["text"].(string)
			if a["session_id"] == "s1" && strings.Contains(text, "answer=Wait for the audit note=the audit ends Tuesday") &&
				strings.Contains(text, "kept as a decision of "+root.ID) {
				return true
			}
		}
		return false
	})
	kept, err := s.todoDB().ListTodoDecisions(ctx, root.ID, false)
	if err != nil || len(kept) != 1 || kept[0].Source != managerstore.DecisionManual || kept[0].SourceMessage != d.ID ||
		kept[0].Choice != "Wait for the audit (the audit ends Tuesday)" || kept[0].Question != "The release date is the owner's call" {
		t.Fatalf("kept: %+v %v", kept, err)
	}
	if e := todoNow(s, root.ID).Supervision.Escalation; e != nil {
		t.Fatalf("the owner's answer left the question open: %+v", e)
	}
	for _, text := range f.noticesTo("conv1") {
		if strings.Contains(text, "<persona-decision />") {
			t.Fatalf("the answer was relayed through the main conversation: %q", text)
		}
	}
	s.decisions.Deliver(ctx)
	if kept, _ := s.todoDB().ListTodoDecisions(ctx, root.ID, true); len(kept) != 1 {
		t.Fatalf("a second delivery kept the answer again: %+v", kept)
	}
}

// Without a card and without an open question, ask_escalate refuses as before; and only Main hands a question to the
// owner's queue: the supervisor's own call still refuses.
func TestAskEscalateWithNothingToHandOverRefusesAsBefore(t *testing.T) {
	s, _, root, _ := escalatingLeader(t)
	args := map[string]any{"todo_id": root.ID, "reason": "Owner approval required", "recommend": "Approve"}
	if _, err := runJSON(t, s, "conv1", "ask_escalate", args); err == nil || !strings.Contains(err.Error(), "has no card waiting that the user has not been told of") {
		t.Fatalf("no card, no question: %v", err)
	}
	escalate(t, s, "question", "Approve the scope?")
	if res := leaderCall(s, "ask_escalate", args); !res.IsError || !strings.Contains(resultText(res), "has no card waiting") {
		t.Fatalf("the supervisor's own call: %s", resultText(res))
	}
	if list, _ := s.decisions.List(t.Context()); len(list) != 0 {
		t.Fatalf("queued without Main: %+v", list)
	}
	if _, err := runJSON(t, s, "conv1", "ask_escalate", map[string]any{"todo_id": root.ID, "reason": "Approve the scope?"}); err == nil ||
		!strings.Contains(err.Error(), "options must hold 1 to 4 answers") {
		t.Fatalf("no options and no recommendation: %v", err)
	}
}

// When Main calls decision_request with a linked todo_id that has a live supervisor, the owner's answer is recorded on
// the to-do and delivered back to Main instead of being consumed by the supervisor.
func TestDecisionRequestWithTodoIDRoutesAnswerBackToMain(t *testing.T) {
	s, f, root, _ := escalatingLeader(t)
	ctx := t.Context()
	rawArgs, _ := json.Marshal(map[string]any{
		"question":  "Proceed with canary rollout?",
		"options":   []string{"Proceed now", "Wait"},
		"recommend": "1",
		"todo_id":   root.ID,
	})
	toolRes, err := s.decisions.Tool(ctx, "decision_request", rawArgs)
	if err != nil || toolRes.IsError {
		t.Fatalf("decision_request: %+v %v", toolRes, err)
	}
	var created decisions.UpsertResult
	if err := json.Unmarshal([]byte(toolRes.Content[0].Text), &created); err != nil {
		t.Fatalf("decode tool result: %v (%s)", err, toolRes.Content[0].Text)
	}
	d := created.Decision
	if d.ResumePolicy != decisions.ResumeWakeMain || d.TodoID != root.ID {
		t.Fatalf("queued decision: %+v", d)
	}
	if _, err := s.decisions.Resolve(ctx, decisions.ResolveRequest{
		ID:                d.ID,
		ActionID:          "o1",
		Note:              "verified staging",
		ExpectedStateHash: d.StateHash,
	}); err != nil {
		t.Fatal(err)
	}
	s.decisions.Deliver(ctx)
	waitFor(t, "main receives the owner's answer", func() bool {
		for _, text := range f.noticesTo("conv1") {
			in := prompts.DecisionDelivery(proto.Item{Role: "user", Kind: proto.KindText, Text: text})
			if in != nil && in.State == "decision_resumed" &&
				strings.Contains(text, "answer=Proceed now note=verified staging") &&
				strings.Contains(text, "kept as a decision of "+root.ID) {
				return true
			}
		}
		return false
	})
	f.mu.Lock()
	for _, a := range f.sentOnce {
		if a["session_id"] == "s1" {
			f.mu.Unlock()
			t.Fatalf("supervisor unexpectedly received decision_request answer: %+v", a)
		}
	}
	f.mu.Unlock()
	kept, err := s.todoDB().ListTodoDecisions(ctx, root.ID, false)
	if err != nil || len(kept) != 1 || kept[0].Choice != "Proceed now (verified staging)" {
		t.Fatalf("kept: %+v %v", kept, err)
	}
	after, err := s.decisions.Get(ctx, d.ID)
	if err != nil || after.ResumeTarget != "main" || after.ResumeStatus != "delivered" {
		t.Fatalf("after wake: %+v %v", after, err)
	}
}

func TestTodoListOnlyCountsDuePersonalSomedayRemindersAndOpenDecisions(t *testing.T) {
	s := newTodoEnv(t, todoTestDB(t)).s
	ctx := t.Context()
	if err := s.ensureTodosLoaded(ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	someday, future, past := now.AddDate(0, 1, 0), now.Add(time.Hour), now.Add(-time.Hour)
	for _, row := range []Todo{
		{ID: "todo_no_reminder", Title: "Keep the receipt"},
		{ID: "todo_future", Title: "Check the warranty", RemindAt: &future},
		{ID: "todo_due", Title: "Collect the parcel", RemindAt: &past},
		{ID: "todo_decision", Title: "Approve the order", RemindAt: &future},
	} {
		row.CreatedAt, row.UpdatedAt, row.SomedayUntil = past, past, &someday
		putTestTodo(s, &row)
	}
	if _, err := s.decisions.Request(ctx, decisions.RequestArgs{
		TodoID: "todo_decision", Question: "Approve the order?", Options: []string{"Approve", "Wait"},
	}); err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct{ args, want string }{
		{`{"needs_owner":true}`, "todo_decision todo_due"},
		{`{"needs_owner":false}`, "todo_future todo_no_reminder"},
	} {
		out, err := s.listToolTodos(ctx, json.RawMessage(item.args), "")
		if err != nil {
			t.Fatal(err)
		}
		got := strings.Fields(listIDs(out))
		slices.Sort(got)
		if strings.Join(got, " ") != item.want {
			t.Fatalf("%s: got %q, want %q\n%s", item.args, got, item.want, out)
		}
	}
}
