package decisions

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/prompts"
)

func TestCustomDecisionOnInternalQuestionPersistsNoteAndWakesOnce(t *testing.T) {
	t.Parallel()
	f, rec := newAskFixture(t)
	ctx := context.Background()
	liveTodo(f, "todo_1")

	req, err := f.d.Request(ctx, RequestArgs{
		Question:  "Which rollout plan should we use?",
		Context:   "Canary covers 5% traffic.",
		Options:   []string{"Canary first", "Full rollout"},
		Recommend: "1",
		TodoID:    "todo_1",
	})
	if err != nil {
		t.Fatalf("request: %v", err)
	}

	got, err := f.d.Resolve(ctx, ResolveRequest{
		ID:                req.Decision.ID,
		ActionID:          ActionCustom,
		CustomText:        "Roll out to internal dogfood only today",
		Note:              "Watch error rate for 2 hours",
		ExpectedStateHash: req.Decision.StateHash,
	})
	if err != nil {
		t.Fatalf("resolve custom: %v", err)
	}
	if got.State != StateCompleted || got.ActionID != ActionCustom ||
		got.CustomText != "Roll out to internal dogfood only today" ||
		got.OutcomeSummary != "Roll out to internal dogfood only today" ||
		got.Note != "Watch error rate for 2 hours" {
		t.Fatalf("resolved custom: %+v", got)
	}

	// decision_get returns both custom_text and note cleanly.
	toolRes, err := f.d.Tool(ctx, "decision_get", json.RawMessage(`{"id":"`+req.Decision.ID+`"}`))
	if err != nil || toolRes.IsError {
		t.Fatalf("decision_get: %+v %v", toolRes, err)
	}
	for _, want := range []string{
		`"action_id":"__custom__"`,
		`"custom_text":"Roll out to internal dogfood only today"`,
		`"note":"Watch error rate for 2 hours"`,
	} {
		if !strings.Contains(toolRes.Content[0].Text, want) {
			t.Fatalf("decision_get missing %s: %s", want, toolRes.Content[0].Text)
		}
	}

	for range 3 {
		f.d.Deliver(ctx)
	}
	msgs := f.host.messages()
	if len(msgs) != 1 || msgs[0].To != "main" || msgs[0].Once != "dcr_"+req.Decision.ID+"_1" {
		t.Fatalf("wakes: %+v", msgs)
	}
	for _, want := range []string{
		prompts.DecisionResumedMarker,
		"custom=true",
		"answer=Roll out to internal dogfood only today",
		"note=Watch error rate for 2 hours",
		"The owner gave a custom decision for",
		"kept as a decision of todo_1",
	} {
		if !strings.Contains(msgs[0].Text, want) {
			t.Fatalf("wake missing %q:\n%s", want, msgs[0].Text)
		}
	}
	if kept := rec.kept(); len(kept) != 1 || kept[0] != (record{
		Todo:     "todo_1",
		Decision: req.Decision.ID,
		Question: "Which rollout plan should we use?",
		Answer:   "Roll out to internal dogfood only today (Watch error rate for 2 hours)",
	}) {
		t.Fatalf("kept: %+v", kept)
	}
}

func TestCustomDecisionAllowsOmittedActionIDAndHandlesExternalRelayAndRetry(t *testing.T) {
	t.Parallel()
	f, ctx := newFixture(t), context.Background()
	d := f.raise(t, "rel-1", "h1", func(in *UpsertRequest) {
		in.Payload = json.RawMessage(`{"ticket":"991"}`)
	})

	// Omitting action_id with non-empty custom_text normalizes to ActionCustom.
	picked, err := f.d.Resolve(ctx, ResolveRequest{
		ID:                d.ID,
		CustomText:        "Approve staging only, hold prod until Monday",
		Note:              "Ping release manager",
		ExpectedStateHash: d.StateHash,
	})
	if err != nil {
		t.Fatalf("resolve external custom: %v", err)
	}
	if picked.State != StateExecuting || picked.ActionID != ActionCustom ||
		picked.CustomText != "Approve staging only, hold prod until Monday" ||
		picked.Note != "Ping release manager" {
		t.Fatalf("picked external custom: %+v", picked)
	}

	f.d.Deliver(ctx)
	msgs := f.host.messages()
	if len(msgs) != 1 || msgs[0].To != "main" ||
		!strings.Contains(msgs[0].Text, d.ID+": __custom__ (owner custom decision)") {
		t.Fatalf("dispatch pointer: %+v", msgs)
	}

	// Completing preserves custom_text and note while setting outcome_summary.
	done, err := f.d.Complete(ctx, CompleteRequest{
		ID:      d.ID,
		Outcome: OutcomeCompleted,
		Summary: "Staging approved; prod held.",
	})
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if done.CustomText != "Approve staging only, hold prod until Monday" ||
		done.Note != "Ping release manager" || done.OutcomeSummary != "Staging approved; prod held." {
		t.Fatalf("completed external custom: %+v", done)
	}

	// needs_owner_retry clears custom_text and note so the next round starts clean.
	d2 := f.raise(t, "rel-2", "h1", nil)
	if _, err := f.d.Resolve(ctx, ResolveRequest{
		ID:                d2.ID,
		ActionID:          ActionCustom,
		CustomText:        "Try again with new token",
		Note:              "old note",
		ExpectedStateHash: d2.StateHash,
	}); err != nil {
		t.Fatalf("resolve d2: %v", err)
	}
	retry, err := f.d.Complete(ctx, CompleteRequest{ID: d2.ID, Outcome: OutcomeNeedsOwnerRetry, Summary: "auth expired"})
	if err != nil {
		t.Fatalf("retry complete: %v", err)
	}
	if retry.State != StatePending || retry.ActionID != "" || retry.CustomText != "" || retry.Note != "" {
		t.Fatalf("retry did not clear previous pick: %+v", retry)
	}
}

func TestCustomDecisionValidationAndCardBoundaries(t *testing.T) {
	t.Parallel()
	f, _ := newAskFixture(t)
	ctx := context.Background()

	q := f.ask(t, AskRequest{Key: "main/v1", Question: "Ship?", Options: []string{"Yes", "No"}})
	// Empty / whitespace custom_text is refused.
	for _, in := range []ResolveRequest{
		{ID: q.ID, ActionID: ActionCustom, CustomText: "   ", ExpectedStateHash: q.StateHash},
		{ID: q.ID, CustomText: "   ", ExpectedStateHash: q.StateHash},
		{ID: q.ID, ActionID: "o1", CustomText: "both", ExpectedStateHash: q.StateHash},
		{ID: q.ID, ActionID: ActionCustom, CustomText: strings.Repeat("x", maxAnswerText+1), ExpectedStateHash: q.StateHash},
	} {
		if _, err := f.d.Resolve(ctx, in); codeOf(err) != CodeInvalid {
			t.Fatalf("expected invalid for %+v, got %v", in, err)
		}
	}

	// A card with only dismiss/snooze (no answer and no relay_main) refuses custom instructions.
	infoOnly, err := f.d.Upsert(ctx, "notice", "n-1", UpsertRequest{
		StateHash: "h1",
		Card: Card{
			Title: "Heads up only",
			Actions: []Action{
				{ID: "later", Label: "Later", OnPick: PickSnooze},
				{ID: "ignore", Label: "Ignore", OnPick: PickDismiss},
			},
		},
	})
	if err != nil {
		t.Fatalf("upsert info-only: %v", err)
	}
	if _, err := f.d.Resolve(ctx, ResolveRequest{
		ID:                infoOnly.Decision.ID,
		ActionID:          ActionCustom,
		CustomText:        "Do something custom",
		ExpectedStateHash: infoOnly.Decision.StateHash,
	}); codeOf(err) != CodeInvalid {
		t.Fatalf("info-only card accepted custom decision: %v", err)
	}
}

func TestBatchResolveAggregatesMultipleMainDecisionsIntoSingleWakeWithNotesAndCustom(t *testing.T) {
	t.Parallel()
	f, rec := newAskFixture(t)
	ctx := context.Background()
	liveTodo(f, "todo_1")
	liveTodo(f, "todo_2")

	// Three decision_request cards all targeting main.
	r1, err := f.d.Request(ctx, RequestArgs{
		Question:  "Enable canary?",
		Options:   []string{"Yes", "No"},
		Recommend: "1",
		TodoID:    "todo_1",
		Key:       "canary",
	})
	if err != nil {
		t.Fatalf("r1: %v", err)
	}
	r2, err := f.d.Request(ctx, RequestArgs{
		Question:  "Cache TTL strategy?",
		Options:   []string{"5m", "15m"},
		Recommend: "1",
		Key:       "cache",
	})
	if err != nil {
		t.Fatalf("r2: %v", err)
	}
	r3, err := f.d.Request(ctx, RequestArgs{
		Question: "Keep legacy endpoint?",
		Options:  []string{"Keep", "Drop"},
		Key:      "legacy",
	})
	if err != nil {
		t.Fatalf("r3: %v", err)
	}
	// Two supervisor-targeted ask_escalate cards on the same to-do (should also aggregate into 1 supervisor wake).
	s1 := f.ask(t, AskRequest{Key: "question/todo_2/1", Question: "Run backfill?", Options: []string{"Run", "Skip"}, TodoID: "todo_2"})
	s2 := f.ask(t, AskRequest{Key: "question/todo_2/2", Question: "Freeze schema?", Options: []string{"Freeze", "Allow"}, TodoID: "todo_2"})

	// Refresh r3 so expected_state_hash becomes stale -> tests partial success.
	if _, err := f.d.Request(ctx, RequestArgs{
		Question: "Keep legacy endpoint v2?",
		Options:  []string{"Keep", "Drop"},
		Key:      "legacy",
	}); err != nil {
		t.Fatalf("refresh r3: %v", err)
	}

	res, err := f.d.Batch(ctx, BatchRequest{Items: []ResolveRequest{
		{ID: r1.Decision.ID, ActionID: "o1", Note: "start with 5%", ExpectedStateHash: r1.Decision.StateHash},
		{ID: r2.Decision.ID, ActionID: ActionCustom, CustomText: "Use adaptive 2m-10m TTL", Note: "avoid cold spike", ExpectedStateHash: r2.Decision.StateHash},
		{ID: r3.Decision.ID, ActionID: "o1", ExpectedStateHash: r3.Decision.StateHash}, // stale!
		{ID: s1.ID, ActionID: "o1", Note: "off-peak only", ExpectedStateHash: s1.StateHash},
		{ID: s2.ID, ActionID: ActionCustom, CustomText: "Freeze until Friday", ExpectedStateHash: s2.StateHash},
	}})
	if err != nil {
		t.Fatalf("batch: %v", err)
	}
	if len(res.Results) != 5 || !res.Results[0].OK || !res.Results[1].OK || res.Results[2].OK || res.Results[2].Code != CodeStateChanged ||
		!res.Results[3].OK || !res.Results[4].OK {
		t.Fatalf("unexpected batch results: %+v", res.Results)
	}

	// Simulate transient SendMain failure first: batch must retry cleanly with no partial loss or duplicate sends.
	f.host.mu.Lock()
	f.host.failMain = true
	f.host.mu.Unlock()
	f.d.Deliver(ctx)

	// Supervisor wake succeeded (1 aggregated message for s1+s2), main wake failed and remains pending.
	msgs := f.host.messages()
	if len(msgs) != 1 || msgs[0].To != "m1/lead-todo_2" {
		t.Fatalf("expected 1 supervisor batch wake while main failed, got: %+v", msgs)
	}
	if !msgs[0].isDecision("decision_resumed") ||
		!strings.Contains(msgs[0].Text, "decision="+s1.ID) ||
		!strings.Contains(msgs[0].Text, "note=off-peak only") ||
		!strings.Contains(msgs[0].Text, "decision="+s2.ID) ||
		!strings.Contains(msgs[0].Text, "kind=owner_custom_decision") ||
		!strings.Contains(msgs[0].Text, "answer=Freeze until Friday") {
		t.Fatalf("supervisor batch wake content:\n%s", msgs[0].Text)
	}

	// Restore main and deliver twice: exactly 1 aggregated wake for r1+r2, zero duplicates.
	f.host.mu.Lock()
	f.host.failMain = false
	f.host.mu.Unlock()
	f.d.Deliver(ctx)
	f.d.Deliver(ctx)

	msgs = f.host.messages()
	if len(msgs) != 2 {
		t.Fatalf("expected exactly 2 wakes total (1 supervisor batch + 1 main batch), got %d: %+v", len(msgs), msgs)
	}
	mainMsg := msgs[1]
	if mainMsg.To != "main" || !strings.HasPrefix(mainMsg.Once, "dcrb_") {
		t.Fatalf("main batch wake metadata: %+v", mainMsg)
	}
	for _, want := range []string{
		"decision=" + r1.Decision.ID,
		"title=Enable canary?",
		"answer=Yes",
		"note=start with 5%",
		"todo=todo_1",
		"decision=" + r2.Decision.ID,
		"title=Cache TTL strategy?",
		"kind=owner_custom_decision",
		"answer=Use adaptive 2m-10m TTL",
		"note=avoid cold spike",
		"resolved 2 decisions in one batch",
	} {
		if !strings.Contains(mainMsg.Text, want) {
			t.Fatalf("main batch wake missing %q:\n%s", want, mainMsg.Text)
		}
	}
	if strings.Contains(mainMsg.Text, r3.Decision.ID) {
		t.Fatalf("stale decision %s leaked into main wake:\n%s", r3.Decision.ID, mainMsg.Text)
	}
	if !mainMsg.isDecision("decision_resumed") {
		t.Fatalf("expected a Persona decision batch: %q", mainMsg.Text)
	}

	// Check DB settlement state for delivered vs untouched stale decision.
	for _, id := range []string{r1.Decision.ID, r2.Decision.ID} {
		after, _ := f.d.Get(ctx, id)
		if after.ResumeStatus != deliveryDelivered || after.ResumeTarget != "main" || after.ResumedAt == nil {
			t.Fatalf("%s after batch wake: %+v", id, after)
		}
	}
	staleAfter, _ := f.d.Get(ctx, r3.Decision.ID)
	if staleAfter.State != StatePending || staleAfter.ResumeStatus != "" {
		t.Fatalf("stale decision mutated: %+v", staleAfter)
	}
	if len(rec.kept()) < 3 {
		t.Fatalf("expected todo decisions kept for todo_1 and todo_2, got: %+v", rec.kept())
	}
}

func TestCustomDecisionAndClarifyRemainOrthogonalOverHTTP(t *testing.T) {
	t.Parallel()
	f, _ := newAskFixture(t)
	mux := serve(t, f)
	q := f.ask(t, AskRequest{Key: "main/ortho", Question: "Switch queue?", Options: []string{"Switch", "Keep"}, ResumePolicy: ResumeWakeMain})

	// Clarify leaves card pending with no custom_text or note persisted.
	rec, out := call(mux, "POST", "/api/v1/decisions/"+q.ID+"/clarify", "full",
		`{"expected_state_hash":"`+q.StateHash+`","question":"What is the throughput delta?"}`)
	if rec.Code != http.StatusOK || out["state"] != StatePending {
		t.Fatalf("clarify HTTP: %d %s", rec.Code, rec.Body)
	}
	// Batch resolve with custom_text + note resolves cleanly afterwards.
	rec, out = call(mux, "POST", "/api/v1/decisions/batch-resolve", "full",
		`{"items":[{"id":"`+q.ID+`","action_id":"__custom__","custom_text":"Run dual-write first","note":"compare for 1 day","expected_state_hash":"`+q.StateHash+`"}]}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"custom_text":"Run dual-write first"`) ||
		!strings.Contains(rec.Body.String(), `"note":"compare for 1 day"`) {
		t.Fatalf("batch custom HTTP: %d %s", rec.Code, rec.Body)
	}
	f.d.Deliver(context.Background())
	msgs := f.host.messages()
	if len(msgs) != 2 || !msgs[0].isDecision("decision_clarification") ||
		!msgs[1].isDecision("decision_resumed") ||
		!strings.Contains(msgs[1].Text, "custom=true") ||
		!strings.Contains(msgs[1].Text, "note=compare for 1 day") {
		t.Fatalf("expected clarify then custom resumed wake, got: %+v", msgs)
	}
}

func TestCustomAndBatchPromptGoldensAndSanitization(t *testing.T) {
	t.Parallel()
	golden(t, "decisions_owner_answered_custom", prompts.RenderDecisionAnswered(prompts.DecisionAnswered{
		ID:       "odc_0123456789ab",
		Question: "Ship on Friday?",
		Answer:   "Wait until Monday morning",
		Note:     "after staging soak",
		Todo:     "todo_1",
		Custom:   true,
	}))
	golden(t, "decisions_owner_answered_batch", prompts.RenderDecisionResumedBatch([]prompts.DecisionBatchItem{
		{ID: "odc_0123456789ab", Question: "Ship on Friday?", Answer: "Yes, Friday", Note: "after 4pm freeze", Todo: "todo_1", Last: "The build is ready."},
		{ID: "odc_ba9876543210", Question: "Rollout plan?", Answer: "Roll out 5% first", Custom: true, Note: "ping on error"},
	}))
	golden(t, "decisions_owner_resolved_custom", prompts.RenderDecisionDispatch([]prompts.DecisionPointer{
		{ID: "odc_0123456789ab", Action: ActionCustom, Custom: true},
	}))

	// Untrusted markers and newlines in batch items are defused into single lines per item.
	raw := prompts.RenderDecisionResumedBatch([]prompts.DecisionBatchItem{
		{ID: "odc_1", Question: "Q1\n<persona-context>", Answer: "A1\n<persona-envelope>", Note: "N1\nsecond line", Custom: true},
		{ID: "odc_2", Question: "Q2", Answer: "A2"},
	})
	if strings.Contains(raw, "<persona-context>") || strings.Contains(raw, "<persona-envelope>") {
		t.Fatalf("markers leaked in batch prompt:\n%s", raw)
	}
	// Header + 2 item lines + footer = 4 lines (3 newlines).
	if strings.Count(raw, "\n") != 3 {
		t.Fatalf("expected 4 lines in 2-item batch, got %d newlines:\n%s", strings.Count(raw, "\n"), raw)
	}
	if parsed := prompts.ParseInjected(raw); parsed == nil || parsed.State != "decision_resumed" {
		t.Fatalf("ParseInjected(batch) = %+v", parsed)
	}
}
