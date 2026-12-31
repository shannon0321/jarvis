package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/decisions"
	"github.com/shannon0321/jarvis/server/internal/assistant/rollover"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestSessionRolloverToolOnlyAuthorizedForMainConversation(t *testing.T) {
	s, f := newQuietServiceOn(t, todoTestDB(t))
	ctx := t.Context()
	f.setSessions("server",
		proto.Session{SessionID: "main-1", Assistant: true, Status: proto.StatusWorking},
		proto.Session{SessionID: "side-1", Assistant: true, Status: proto.StatusWorking},
	)
	setSettings(t, s, func(v *Settings) { v.MachineID, v.Main = "server", "main-1" })

	mainTools, _, err := s.sessionMCPToolsChecked(ctx, "server", "main-1", true, false)
	if err != nil {
		t.Fatalf("main tools: %v", err)
	}
	idx := slices.IndexFunc(mainTools, func(tl proto.Tool) bool { return tl.Name == rollover.ToolName })
	if idx < 0 {
		t.Fatal("main conversation catalog missing session_rollover")
	}
	if !mainTools[idx].DeferLoading {
		t.Fatal("session_rollover should be deferred behind persona_call so eager bytes stay lean")
	}

	sideTools, _, err := s.sessionMCPToolsChecked(ctx, "server", "side-1", true, false)
	if err != nil {
		t.Fatalf("side tools: %v", err)
	}
	if slices.ContainsFunc(sideTools, func(tl proto.Tool) bool { return tl.Name == rollover.ToolName }) {
		t.Fatal("non-main assistant conversation must not receive session_rollover")
	}

	workerTools, _, err := s.sessionMCPToolsChecked(ctx, "server", "worker-1", false, false)
	if err != nil {
		t.Fatalf("worker tools: %v", err)
	}
	if slices.ContainsFunc(workerTools, func(tl proto.Tool) bool { return tl.Name == rollover.ToolName }) {
		t.Fatal("worker conversation must not receive session_rollover")
	}

	res := s.mcpCall(ctx, "server", "side-1", rollover.ToolName, json.RawMessage(`{"active_tasks_summary":"x"}`), true)
	if !res.IsError {
		t.Fatalf("side conversation unexpectedly invoked session_rollover: %+v", res)
	}
}

func TestSessionRolloverEndToEndDeferredCutoverAndZeroLossReplay(t *testing.T) {
	s, f := newQuietServiceOn(t, todoTestDB(t))
	ctx := t.Context()
	f.answerNode("assistant.segment.check", func(string, json.RawMessage) (any, error) {
		return nil, &rpc.Error{Message: "unknown method assistant.segment.check"}
	})
	f.setSessions("server",
		proto.Session{SessionID: "main-1", Assistant: true, Status: proto.StatusIdle, ContextTokens: 140_000, ContextWindow: 200_000},
		proto.Session{SessionID: "worker-1", Assistant: false, Status: proto.StatusWorking, Title: "Auth refactor"},
	)
	f.known["main-1"] = true
	setSettings(t, s, func(v *Settings) { v.MachineID, v.Main = "server", "main-1" })

	// Create an open todo owned by main-1 with a bound agent.
	now := time.Now().UTC()
	if _, err := s.insertTodo(ctx, managerstore.TodoRow{
		ID: "todo_j5", Title: "Verify rollover handover", Origin: "main-1", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("insertTodo: %v", err)
	}

	// Put a large stale image item into main-1's transcript before rollover.
	secretBlob := strings.Repeat("STALEIMAGEBYTES", 500)
	f.mu.Lock()
	f.items = []proto.Item{
		{ID: "u_1", Seq: 1, Role: "user", Kind: proto.KindText, Text: "Keep decision verbatim: ship clean rollover"},
		{ID: "img_1", Seq: 2, Role: "user", Kind: proto.KindImage, Image: &proto.Image{Mime: "image/png", Width: 1024, Height: 768, Size: 55000, Data: secretBlob}},
		{ID: "a_1", Seq: 3, Role: "assistant", Kind: proto.KindText, Text: "Understood, rolling over at turn end."},
	}
	f.mu.Unlock()

	// Mid-turn MCP call arms rollover without switching Main yet.
	res := s.mcpCall(ctx, "server", "main-1", rollover.ToolName, json.RawMessage(`{
		"user_decisions_verbatim": ["Ship clean rollover without stale screenshot bytes"],
		"active_tasks_summary": "Completing Track J5 rollover verification",
		"non_negotiable_rules": ["Zero message loss during cutover"],
		"waiting_for_user": ["None"],
		"reason": "context aging"
	}`), true)
	if res.IsError {
		t.Fatalf("session_rollover failed: %+v", res)
	}
	if got := s.settings(ctx).Main; got != "main-1" {
		t.Fatalf("Main switched prematurely mid-turn to %q", got)
	}

	// Queue an async relay (e.g. supervision/decision callback) while the closing turn finishes.
	s.queueRelay("main-1", relayMsg{
		OnceID: "dec_relay_1", From: "decisions", FromTitle: "Persona", Tool: taskEndTool,
		Text: "Owner resolved external decision odc_9", At: time.Now().UTC(),
	})

	// Simulate a late user message arriving in main-1's transcript after Watermark (Seq > 3).
	f.mu.Lock()
	f.items = append(f.items, proto.Item{ID: "u_late", Seq: 4, Role: "user", Kind: proto.KindText, Text: "Also check canary metrics"})
	f.mu.Unlock()

	// Turn ends -> deferred cutover executes atomically.
	out := s.rollover.OnTurnEnded(ctx, "server", "main-1")
	if !out.Executed || out.Failed || out.NewSessionID == "" || out.NewSessionID == "main-1" {
		t.Fatalf("unexpected cutover outcome: %+v", out)
	}
	newID := out.NewSessionID

	if cfg := s.settings(ctx); cfg.Main != newID {
		t.Fatalf("Settings.Main = %q, want %q", cfg.Main, newID)
	} else if len(cfg.Former) == 0 || cfg.Former[0].SessionID != "main-1" {
		t.Fatalf("Settings.Former missing main-1: %+v", cfg.Former)
	}
	if !s.isArchived("main-1") {
		t.Fatal("previous main session should be archived after rollover")
	}

	// Open main todo must have been handed over to the new main session.
	if todo, ok := s.todoNow("todo_j5"); !ok || todo.Origin != newID {
		t.Fatalf("todo_j5 origin = %q (ok=%v), want %q", todo.Origin, ok, newID)
	}

	// Late caller that cached main-1 must be redirected to newID via CutoverTarget.
	s.queueRelay("main-1", relayMsg{OnceID: "late_cached", From: "supervise", FromTitle: "Persona", Tool: taskEndTool, Text: "Late signal", At: time.Now().UTC()})
	s.relays.mu.Lock()
	oldLen, newLen := len(s.relays.st.Queue["main-1"]), len(s.relays.st.Queue[newID])
	s.relays.mu.Unlock()
	if oldLen != 0 {
		t.Fatalf("stale main-1 queue should remain empty after cutover, got %d", oldLen)
	}
	if newLen == 0 {
		t.Fatalf("expected late relay redirected to %s queue", newID)
	}

	// Verify the new session received the replayed post-watermark message AND the rollover seed without image bytes!
	f.mu.Lock()
	sends := append([]map[string]any(nil), f.sends...)
	events := append([]string(nil), f.events...)
	f.mu.Unlock()

	foundSeededReplay := false
	for _, p := range sends {
		sid, _ := p["session_id"].(string)
		text, _ := p["text"].(string)
		if strings.Contains(text, "STALEIMAGEBYTES") {
			t.Fatalf("stale binary image bytes leaked into send: %v", p)
		}
		if sid == newID && strings.Contains(text, "Also check canary metrics") && strings.Contains(text, "Ship clean rollover without stale screenshot bytes") && strings.Contains(text, "session/server/main-1") {
			foundSeededReplay = true
		}
	}
	if !foundSeededReplay {
		t.Fatalf("expected first replayed message to %s to carry rollover seed + post-watermark text; sends=%+v", newID, sends)
	}
	if !slices.Contains(events, "session_rollover") {
		t.Fatalf("expected session_rollover system event broadcast, got %v", events)
	}
}

func TestTaskReviewUsesMainAuthorityWhenItsSessionAlsoHasALeaderLink(t *testing.T) {
	s, _ := newQuietServiceOn(t, todoTestDB(t))
	ctx := t.Context()
	root, err := s.createTodo(ctx, "Legacy leader link", "", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.linkTodoAgentWithSource(ctx, root.ID, "server", "conv1", root.Title, "", "claude", "", sourceLeader, ""); err != nil {
		t.Fatal(err)
	}
	task := onBoxTask(t, s, "review-worker", "conv1", false, "Verify the worker result")
	workerReportedDone(t, s, task.ID)
	result := s.mcpCall(ctx, "server", "conv1", "task_review", mustJSON(acceptEveryCriterion(todoNow(s, task.ID))), true)
	current := todoNow(s, task.ID)
	if result.IsError || current.DoneAt == nil || current.DoneBy != managerstore.DoneByReview || current.AwaitingMain() {
		t.Fatalf("Main did not close its own task: %s, done=%v, awaiting=%v", resultText(result), current.DoneAt, current.AwaitingMain())
	}
	if last := current.Supervision.LastReview(); last == nil || last.Reviewer != "conv1" || last.Verdict != reviewAccepted {
		t.Fatalf("Main review = %+v", last)
	}
}

func TestTaskReviewFollowsMainRolloverHandover(t *testing.T) {
	s, f := newQuietServiceOn(t, todoTestDB(t))
	ctx := t.Context()
	f.answerNode("assistant.segment.check", func(string, json.RawMessage) (any, error) {
		return nil, &rpc.Error{Message: "unknown method assistant.segment.check"}
	})
	f.setSessions("box", boxAgent("worker-accept"), boxAgent("worker-close"), boxAgent("worker-rework"), boxAgent("worker-wait"))
	accept := onBoxTask(t, s, "worker-accept", "conv1", false, "Verify the worker result")
	closeTask := onBoxTask(t, s, "worker-close", "conv1", false, "Verify the worker result")
	rework := onBoxTask(t, s, "worker-rework", "conv1", false, "Verify the worker result")
	wait := onBoxTask(t, s, "worker-wait", "conv1", false, "Verify the worker result")
	// Older owner-created tasks can have a supervisor without a dispatch origin.
	if err := s.setTodoOrigin(ctx, accept.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.updateSupervision(ctx, accept.ID, func(v *Supervision) bool {
		v.Supervisor = "supervisor:conv1"
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.rollover.RequestRollover(ctx, "server", "conv1", rollover.Request{HandoffBrief: rollover.HandoffBrief{Notes: "Review the open tasks."}}); err != nil {
		t.Fatal(err)
	}
	out := s.rollover.OnTurnEnded(ctx, "server", "conv1")
	if !out.Executed || out.Failed || out.NewSessionID == "" || out.NewSessionID == "conv1" {
		t.Fatalf("rollover: %+v", out)
	}
	for _, tc := range []struct {
		task    Todo
		origin  string
		args    map[string]any
		verdict string
		done    bool
	}{
		{accept, "", acceptEveryCriterion(todoNow(s, accept.ID)), reviewAccepted, true},
		{closeTask, out.NewSessionID, withTodo(closeTask.ID, map[string]any{"close": map[string]any{"outcome": "unwanted", "why": "Request withdrawn"}}), reviewCancelled, true},
		{rework, out.NewSessionID, reworkOneGap(rework.ID, "Include the verification output"), reviewRework, false},
		{wait, out.NewSessionID, withTodo(wait.ID, map[string]any{"wait": map[string]any{"in": "2h", "note": "Check for the result"}}), reviewParked, false},
	} {
		t.Run(tc.verdict, func(t *testing.T) {
			before := todoNow(s, tc.task.ID)
			if before.Origin != tc.origin || before.Supervision.Supervisor != out.NewSessionID {
				t.Fatalf("handover ownership: origin=%q supervisor=%q", before.Origin, before.Supervision.Supervisor)
			}
			old := s.mcpCall(ctx, "server", "conv1", "task_review", mustJSON(tc.args), true)
			if !old.IsError {
				t.Fatalf("former Main kept review authority: %s", resultText(old))
			}
			result := s.mcpCall(ctx, "server", out.NewSessionID, "task_review", mustJSON(tc.args), true)
			current := todoNow(s, tc.task.ID)
			if result.IsError || (current.DoneAt != nil) != tc.done || current.AwaitingMain() {
				t.Fatalf("new Main review: %s, done=%v, awaiting=%v", resultText(result), current.DoneAt, current.AwaitingMain())
			}
			if last := current.Supervision.LastReview(); last == nil || last.Reviewer != out.NewSessionID || last.Verdict != tc.verdict {
				t.Fatalf("new Main review = %+v", last)
			}
		})
	}
}

func TestTaskReviewUsesTheActiveLogicalMainAfterRollover(t *testing.T) {
	s, _, _, conversation, _ := idleRolloverHistory(t)
	ctx := t.Context()
	active, ok := conversation.Active()
	if !ok {
		t.Fatal("rollover has no active segment")
	}
	task := onBoxTask(t, s, "logical-review-worker", conversation.SessionID, false, "Verify the result")
	args := mustJSON(acceptEveryCriterion(todoNow(s, task.ID)))
	review := func(machine, session string) proto.ToolResult {
		return s.Tool(ctx, ToolCall{Name: "task_review", MachineID: machine, SessionID: session, Arguments: args})
	}
	if res := review(conversation.MachineID, conversation.SessionID); !res.IsError || todoNow(s, task.ID).DoneAt != nil {
		t.Fatalf("retired segment could review: %s", resultText(res))
	}
	workerReportedDone(t, s, task.ID)
	result := review(active.MachineID, active.SessionID)
	current := todoNow(s, task.ID)
	if result.IsError || current.DoneAt == nil || current.AwaitingMain() {
		t.Fatalf("active segment did not close the task: %s, done=%v, awaiting=%v", resultText(result), current.DoneAt, current.AwaitingMain())
	}
	if last := current.Supervision.LastReview(); last == nil || last.Reviewer != conversation.SessionID || last.Verdict != reviewAccepted {
		t.Fatalf("review did not use the logical Main identity: %+v", last)
	}
}

func TestAFailedSessionRolloverKeepsMain(t *testing.T) {
	s, f := newQuietServiceOn(t, todoTestDB(t))
	ctx := t.Context()
	f.answerNode("assistant.segment.check", func(string, json.RawMessage) (any, error) {
		return nil, &rpc.Error{Message: "unknown method assistant.segment.check"}
	})
	f.setSessions("server",
		proto.Session{SessionID: "main-1", Assistant: true, Status: proto.StatusIdle, ContextTokens: 136_000, ContextWindow: 200_000},
	)
	f.known["main-1"] = true
	setSettings(t, s, func(v *Settings) { v.MachineID, v.Main = "server", "main-1" })

	// Arm rollover, then fail node start -> verify fail-open preserves main-1!
	if res := s.mcpCall(ctx, "server", "main-1", rollover.ToolName, json.RawMessage(`{"active_tasks_summary":"keep running"}`), true); res.IsError {
		t.Fatalf("session_rollover failed: %+v", res)
	}
	f.answerNode(DeviceAssistantSend, func(string, json.RawMessage) (any, error) {
		return nil, errors.New("simulated runtime start failure")
	})
	out := s.rollover.OnTurnEnded(ctx, "server", "main-1")
	if !out.Executed || !out.Failed {
		t.Fatalf("expected fail-open failure outcome, got %+v", out)
	}
	if got := s.settings(ctx).Main; got != "main-1" {
		t.Fatalf("Settings.Main changed on failed cutover: %q", got)
	}
}

func TestFreshMainKeepsPublicHistoryAndDeliversCheckpointOnce(t *testing.T) {
	s, f, store, rt := historyFixture(t)
	ctx := t.Context()
	row := proto.Session{SessionID: "main-chat", Assistant: true, Status: proto.StatusIdle, Agent: "agy", Launcher: "agy", SourceKind: proto.SourceRuntime, SourceInstanceID: "agy", Model: "model-a", Effort: "high", ContextWindow: 1048576, ContextTokens: 809861}
	f.setSessions("server", row)
	setSettings(t, s, func(v *Settings) { v.MainCompactWindow = proto.Int(900000) })
	f.answerNode("assistant.segment.check", func(string, json.RawMessage) (any, error) {
		return segmentTarget{Registered: true, Engine: "agy|runtime:agy", Prepare: true}, nil
	})
	f.answerNode("assistant.segment.prepare", func(_ string, raw json.RawMessage) (any, error) {
		var p map[string]any
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if p["is_main"] != true || p["main_compact_window"] != float64(900000) || p["launcher"] != "agy" || p["model"] != "model-a" || p["effort"] != "high" || p["text"] != nil || p["session_id"] != nil {
			t.Error("segment did not inherit execution into a clean main")
		}
		return map[string]any{"session_id": "fresh", "prepared": true}, nil
	})
	for _, method := range []string{"assistant.segment.restore", "assistant.segment.retire"} {
		f.answerNode(method, func(string, json.RawMessage) (any, error) { return map[string]bool{"ok": true}, nil })
	}
	var closed []string
	f.answerNode("session.close", func(_ string, raw json.RawMessage) (any, error) {
		var p struct {
			ID string `json:"session_id"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		closed = append(closed, p.ID)
		return map[string]bool{"ok": true}, nil
	})
	now := time.Now().UTC()
	if _, err := s.insertTodo(ctx, managerstore.TodoRow{ID: "task", Title: "Check staging", Origin: row.SessionID, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.putTaskBrief(ctx, briefRecord{Goal: "Check staging"}, "task"); err != nil {
		t.Fatal(err)
	}
	const choice = "Keep  production unchanged.\nPreserve <flags> & whitespace."
	current := managerstore.TodoDecisionRow{ID: "decision", TodoID: "task", Question: "Rollout?", Choice: choice,
		Source: managerstore.DecisionManual, SourceMachine: "desk", SourceSession: "origin", SourceMessage: "message-1", CreatedAt: now}
	if _, err := store.InsertTodoDecision(ctx, current); err != nil {
		t.Fatal(err)
	}
	if _, err := s.insertTodo(ctx, managerstore.TodoRow{ID: "finished", Title: "Earlier work", Origin: row.SessionID, CreatedAt: now.Add(-48 * time.Hour), UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.InsertTodoDecision(ctx, managerstore.TodoDecisionRow{ID: "earlier", TodoID: "finished", Choice: "Historical choice.", Source: managerstore.DecisionManual, CreatedAt: now.Add(-36 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.editTodo(ctx, "finished", managerstore.TodoEdit{Done: new(true)}); err != nil {
		t.Fatal(err)
	}
	rules := rulesKnowledge(t, s)
	const standing = "Retain the staging snapshot."
	ownerRule(t, rules, "snapshot", standing, "dispatch")
	if err := store.PutKnowledgeRead(ctx, "server", row.SessionID, "knowledge/entities/repos/billing_server.md", now); err != nil {
		t.Fatal(err)
	}
	old := managerstore.ExternalDecision{ID: "odc_example", Source: decisions.InternalSource, DedupeKey: "example", StateHash: "example", State: "completed", Epoch: 1, ResumePolicy: "wake_main", ResumeStatus: "delivered", ResumeDeliveryID: "dcr_odc_example_1", ResumeTarget: "main", ResumedAt: &now, CreatedAt: now, UpdatedAt: now}
	if err := store.DecisionTransaction(ctx, func(tx *managerstore.DecisionTx) error { return tx.InsertDecision(old) }); err != nil {
		t.Fatal(err)
	}
	rt.items[2].Text = prompts.RenderDecisionAnswered(prompts.DecisionAnswered{ID: old.ID, Question: "Earlier?", Answer: "Already done"})
	rt.items[2].ClientMsgID = "segment-once:" + old.ResumeDeliveryID
	rt.items[4].Text = "Do not publish. " + strings.Repeat("whole ", 100) + "end of quote"
	s.rollover.OnTurnEnded(ctx, "server", row.SessionID)
	if len(f.sends) != 1 || f.sends[0]["session_id"] != row.SessionID || !strings.Contains(f.sends[0]["text"].(string), "session_rollover") {
		t.Fatalf("old agent never asked, sends=%d", len(f.sends))
	}
	if res := s.mcpCall(ctx, "server", row.SessionID, rollover.ToolName, json.RawMessage(`{"notes":"Next verify the cache.","active_tasks_summary":"Review tests."}`), true); res.IsError {
		t.Fatalf("handoff rejected: %v", res)
	}
	out := s.rollover.OnTurnEnded(ctx, "server", row.SessionID)
	if out.Failed || !out.Auto || !out.Executed {
		t.Fatalf("begin switch: %+v", out)
	}
	c, err := store.LogicalConversation(ctx, "server", row.SessionID)
	if err != nil || c == nil || c.Switch == nil || c.Switch.Phase != "preparing" {
		t.Fatalf("no durable intent: %v", err)
	}
	f.mu.Lock()
	events := slices.Clone(f.events)
	f.mu.Unlock()
	if !out.SegmentPending || !slices.Contains(events, "session_rollover") {
		t.Fatalf("pending=%v events=%v", out.SegmentPending, events)
	}
	op := c.Switch.OperationID
	seed, _, err := store.ConversationPreparation(ctx, "server", row.SessionID, op)
	if err != nil || len(seed) == 0 {
		t.Fatalf("handoff not durable with intent: %v", err)
	}
	for _, id := range []string{"first", "second"} {
		p, _ := json.Marshal(map[string]any{"session_id": row.SessionID, "text": id, "client_msg_id": id, proto.FeatureDirectUserSend: true})
		if _, handled, err := s.logicalCall(ctx, "server", DeviceAssistantSend, p); err != nil || !handled {
			t.Fatalf("input %s: %v", id, err)
		}
	}
	if err = s.advanceLogicalConversation(ctx, store, c); err != nil {
		t.Fatal(err)
	}
	c, err = store.LogicalConversation(ctx, "server", row.SessionID)
	if err != nil || c == nil || c.Epoch != 2 || c.Switch != nil || len(c.Segments) != 2 || c.Segments[1].SessionID != "fresh" || c.Segments[1].Offset != 6 || s.settings(ctx).Main != row.SessionID || s.isArchived(row.SessionID) {
		t.Fatalf("public history discontinuous: %v", err)
	}
	if len(closed) != 0 || !c.Segments[0].ClosePending {
		t.Fatalf("source closed before successor acceptance or lost its retirement intent: %v", closed)
	}
	if err := s.advanceLogicalConversation(ctx, store, c); err != nil {
		t.Fatal(err)
	}
	c, err = store.LogicalConversation(ctx, "server", row.SessionID)
	if err != nil || len(closed) != 1 || closed[0] != row.SessionID || c.Segments[0].ClosePending || c.Segments[1].SessionID != "fresh" {
		t.Fatalf("source process close did not settle: closed=%v, conversation=%+v, err=%v", closed, c, err)
	}
	if err = s.drainLogicalInput(ctx, store, c); err != nil {
		t.Fatal(err)
	}
	if len(f.sends) != 3 || f.sends[1]["session_id"] != "fresh" || f.sends[2]["text"] != "second" {
		t.Fatalf("delivery count=%d", len(f.sends))
	}
	s.decisions.Deliver(ctx)
	if len(f.sends) != 3 {
		t.Fatal("re-delivered an already settled decision")
	}
	first := f.sends[1]["text"].(string)
	replay := []proto.Item{
		{ID: "closing", Seq: 1, Role: "user", Kind: proto.KindText, Text: f.sends[0]["text"].(string)},
		{ID: c.Segments[1].ItemID("first"), Seq: 2, Role: "user", Kind: proto.KindText, Text: first},
	}
	s.receipts("server", row.SessionID).Attach(ctx, replay)
	if replay[0].Receipt != nil {
		t.Fatal("the request for a brief is not the successor handoff")
	}
	if replay[1].Receipt == nil {
		t.Fatal("missing persisted handoff")
	}
	snapshot := replay[1].Receipt.Handoff
	if snapshot == nil || snapshot.Checkpoint != op || snapshot.ContextPercent != 100 || snapshot.FromSegment != c.Segments[0].ID || snapshot.ToSegment != c.Segments[1].ID || len(snapshot.Sections) == 0 {
		t.Fatalf("snapshot=%+v", snapshot)
	}
	sections := map[string]string{}
	for _, section := range snapshot.Sections {
		sections[section.Key] = section.Text
	}
	for key, wanted := range map[string][]string{
		"decisions": {choice, "todo/task/decision/decision", "1 older on closed to-dos"},
		"knowledge": {"repo:billing_server"},
	} {
		for _, want := range wanted {
			if strings.Count(first, want) != 1 || strings.Count(sections[key], want) != 1 {
				t.Errorf("expected %q once in prompt and %s receipt, got %q", want, key, sections[key])
			}
		}
	}
	if strings.Contains(first+sections["decisions"], "Historical choice.") || strings.Contains(first+sections["decisions"], "desk/origin/message-1") {
		t.Fatal("handoff copied history or decision provenance")
	}
	rows, err := store.ListTodoDecisions(ctx, current.TodoID, true)
	if err != nil || len(rows) != 1 || rows[0].ID != current.ID || rows[0].Choice != choice || rows[0].Source != current.Source ||
		rows[0].SourceMachine != current.SourceMachine || rows[0].SourceSession != current.SourceSession || rows[0].SourceMessage != current.SourceMessage || !rows[0].CreatedAt.Equal(now) {
		t.Fatalf("decision no longer resolves to its original row: %+v err=%v", rows, err)
	}
	if strings.Contains(first, old.ID) || strings.Contains(first, "Already done") {
		t.Fatal("quoted a control message in the handoff")
	}
	decision := prompts.PersonaAuthoredText(prompts.RenderDecisionAnswered(prompts.DecisionAnswered{ID: "odc_next", Question: "Next?", Answer: "Continue"}))
	if err := s.call(ctx, "server", DeviceAssistantSend, map[string]any{"session_id": row.SessionID, "text": decision, "once_id": "dcr_odc_next_1"}, nil); err != nil {
		t.Fatal(err)
	}
	if len(f.sends) != 4 || f.sends[3]["session_id"] != "fresh" || f.sends[3]["once_id"] != "dcr_odc_next_1" || f.sends[3]["client_msg_id"] != nil || f.sends[3]["text"] != decision {
		t.Fatal("direct decision lost its internal delivery protocol")
	}
	for _, want := range []string{"Next verify the cache.", choice, "end of quote", "Check staging", "first"} {
		if !strings.Contains(first, want) {
			t.Errorf("missing %q", want)
		}
	}
	if raw, _, err := store.ConversationPreparation(ctx, "server", row.SessionID, op); err != nil || len(raw) > 0 {
		t.Fatalf("handoff retained after receipt: %v", err)
	}
	const added = "Check the release notes."
	ownerRule(t, rules, "release", added, "global")
	var next string
	f.answerNode(DeviceSessionSend, func(_ string, raw json.RawMessage) (any, error) {
		var p struct{ Text string }
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		next = p.Text
		return map[string]bool{"ok": true}, nil
	})
	if err := s.call(ctx, "server", DeviceSessionSend, map[string]any{"session_id": row.SessionID, "text": "Continue."}, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Count(first, standing) != 1 || strings.Contains(next, standing) || strings.Count(next, added) != 1 {
		t.Fatalf("standing rule copies across rollover=%d, new=%d", strings.Count(first+next, standing), strings.Count(next, added))
	}
}

func TestSessionRolloverManualUsesTheDurableSwitchWhenSupported(t *testing.T) {
	s, f, store, _ := historyFixture(t)
	ctx := t.Context()
	f.setSessions("server", proto.Session{SessionID: "main-chat", MachineID: "server", Assistant: true, Status: proto.StatusIdle, Agent: "claude", Launcher: "claude"})
	f.answerNode("assistant.segment.check", func(string, json.RawMessage) (any, error) {
		return segmentTarget{Registered: true, Engine: "claude", Prepare: true}, nil
	})
	if _, err := s.rollover.RequestRollover(ctx, "server", "main-chat", rollover.Request{HandoffBrief: rollover.HandoffBrief{Notes: "Carry this checkpoint."}}); err != nil {
		t.Fatal(err)
	}
	out := s.rollover.OnTurnEnded(ctx, "server", "main-chat")
	c, err := store.LogicalConversation(ctx, "server", "main-chat")
	if out.Failed || out.Auto || !out.SegmentPending || err != nil || c == nil || c.Switch == nil || c.Switch.Phase != "preparing" {
		t.Fatalf("manual rollover did not stage a switch: %+v, conversation=%+v, err=%v", out, c, err)
	}
	if s.settings(ctx).Main != "main-chat" || len(f.sends) != 0 || !slices.Contains(f.events, "session_rollover") {
		t.Fatalf("staging changed the public main or skipped the event: %v, sends=%v, events=%v", s.settings(ctx).Main, f.sends, f.events)
	}
	h, _, err := store.ConversationPreparation(ctx, "server", "main-chat", c.Switch.OperationID)
	if err != nil || !strings.Contains(string(h), "Carry this checkpoint.") {
		t.Fatalf("missing durable checkpoint: %s, %v", h, err)
	}
}

func TestSessionRolloverDoesNotFallbackAfterAnUnconfirmedCapabilityProbe(t *testing.T) {
	s, f, _, _ := historyFixture(t)
	ctx := t.Context()
	f.setSessions("server", proto.Session{SessionID: "main-chat", Assistant: true, Status: proto.StatusIdle})
	f.answerNode("assistant.segment.check", func(string, json.RawMessage) (any, error) {
		return nil, context.DeadlineExceeded
	})
	if _, err := s.rollover.RequestRollover(ctx, "server", "main-chat", rollover.Request{Reason: "Make room"}); err != nil {
		t.Fatal(err)
	}
	out := s.rollover.OnTurnEnded(ctx, "server", "main-chat")
	if !out.Failed || !errors.Is(out.Err, context.DeadlineExceeded) || s.settings(ctx).Main != "main-chat" || len(f.sends) != 0 {
		t.Fatalf("uncertain probe initiated a legacy start: %+v, main=%s, sends=%v", out, s.settings(ctx).Main, f.sends)
	}
}

func TestLegacyCutoverPersistsReplayAfterRefusalOrLostReply(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{name: "refused", err: &rpc.Error{Code: "busy", Data: json.RawMessage(`{"delivered":"none"}`)}},
		{name: "unconfirmed", err: context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := todoTestDB(t)
			s, f := newQuietServiceOn(t, store)
			ctx := t.Context()
			f.answerNode(DeviceAssistantSend, func(string, json.RawMessage) (any, error) {
				return nil, tc.err
			})
			s.main.Mu.Lock()
			err := s.main.SaveSeed(ctx, store, "main-2", "checkpoint")
			s.main.Mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			host := rolloverHost{s}
			if err := host.DeliverMessage(ctx, "server", "main-2", rollover.PendingMessage{ID: "tail-1", Text: "Late owner message"}); !errors.Is(err, tc.err) {
				t.Fatalf("replay result = %v, want %v", err, tc.err)
			}
			restarted, _ := newQuietServiceOn(t, store)
			restarted.relays.mu.Lock()
			loaded := restarted.relayLocked(ctx)
			queue := append([]relayMsg(nil), restarted.relays.st.Queue["main-2"]...)
			restarted.relays.mu.Unlock()
			if !loaded || len(queue) != 1 || queue[0].OnceID != "tail-1" || queue[0].TriedAt.IsZero() != (tc.name == "refused") {
				t.Fatalf("persisted replay = %+v, queue loaded = %v", queue, loaded)
			}
		})
	}
}

type legacyEchoDevices struct{ *fleetDevs }

func (legacyEchoDevices) NodeAnnounced(_, capability string) bool {
	return capability == nodeproto.SessionEchoStatus
}

func TestLegacyFirstInputRetainsSeedOrHandoffUntilConfirmation(t *testing.T) {
	for _, tc := range []struct {
		name string
		seed bool
		echo bool
	}{
		{name: "v1 seed", seed: true},
		{name: "v1 handoff"},
		{name: "handoff with echo receipts", echo: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := todoTestDB(t)
			s, f := newQuietServiceOn(t, store)
			ctx := t.Context()
			setSettings(t, s, func(v *Settings) { v.Main, v.MachineID = "main-2", "server" })
			const checkpoint = "Keep the earlier checkpoint"
			if tc.seed {
				// Read the original v1 representation, as written by a preceding Manager.
				if err := store.PutSetting(ctx, "assistant.rollover_seeds", map[string]string{"main-2": checkpoint}); err != nil {
					t.Fatal(err)
				}
			} else if err := s.saveHandoff(ctx, mainHandoff{From: "main-1", MachineID: "server", For: "main-2", Summary: checkpoint, Until: time.Unix(1000, 0).UTC()}); err != nil {
				t.Fatal(err)
			}
			var sends []string
			var sendErr error
			f.answerNode(DeviceSessionSend, func(_ string, raw json.RawMessage) (any, error) {
				var p struct{ Text string }
				if err := json.Unmarshal(raw, &p); err != nil {
					return nil, err
				}
				sends = append(sends, p.Text)
				return map[string]bool{"ok": true}, sendErr
			})
			var history []proto.Item
			f.answerNode(DeviceSessionItems, func(string, json.RawMessage) (any, error) {
				return historyPage{Items: history}, nil
			})
			var echoDevices legacyEchoDevices
			if tc.echo {
				echoDevices = legacyEchoDevices{newFleetDevs()}
				echoDevices.add("server", "Test node").call = func(method string, raw json.RawMessage) (any, error) {
					var p proto.SessionEchoParams
					if err := json.Unmarshal(raw, &p); err != nil {
						return nil, err
					}
					if method != proto.MethodSessionEchoStatus || p.SessionID != "main-2" || p.ClientMsgID != "uncertain" {
						t.Fatalf("unexpected receipt lookup: %s, %+v", method, p)
					}
					state := proto.EchoUnknown
					if len(history) != 0 {
						state = proto.EchoSeen
					}
					return proto.SessionEchoStatus{State: state}, nil
				}
				s.devs = echoDevices
			}
			send := func(client string) error {
				p := map[string]any{"session_id": "main-2", "client_msg_id": client, "text": client}
				return s.call(ctx, "server", DeviceSessionSend, p, nil)
			}
			pending := func() bool {
				if tc.seed {
					seed, err := s.main.Seed(ctx, store, "main-2")
					return err == nil && seed == checkpoint
				}
				h, err := s.readHandoff(ctx)
				return err == nil && h.Summary == checkpoint
			}
			refusal := &rpc.Error{Code: "busy", Data: json.RawMessage(`{"delivered":"none"}`)}
			sendErr = refusal
			if err := send("refused"); !errors.Is(err, refusal) || !pending() {
				t.Fatalf("first refusal must preserve context: %v", err)
			}
			sendErr = context.DeadlineExceeded
			if err := send("uncertain"); !errors.Is(err, context.DeadlineExceeded) || !pending() {
				t.Fatalf("lost reply must preserve context: %v", err)
			}
			s.main = mainBook{}
			s.rollover = s.newRolloverDomain()
			sendErr = nil
			if err := send("uncertain"); errCode(err) != assistantwire.CodeDeliveryUnknown || len(sends) != 2 || !pending() {
				t.Fatalf("restart repeated an unconfirmed attempt: err=%v, sends=%v", err, sends)
			}
			if err := send("other"); err != nil || !pending() || len(sends) != 3 || strings.Contains(sends[2], checkpoint) {
				t.Fatalf("new input repeated unconfirmed context: err=%v, sends=%v", err, sends)
			}
			ownerRule(t, rulesKnowledge(t, s), "notify", "Notify the coordinator.", "dispatch")
			history = []proto.Item{{ID: "receipt", Role: "user", ClientMsgID: "uncertain"}}
			if err := send("uncertain"); err != nil || pending() || len(sends) != 3 {
				t.Fatalf("native receipt did not settle the context: err=%v, sends=%v", err, sends)
			}
			if err := send("next"); err != nil || len(sends) != 4 || !strings.Contains(sends[3], "Notify the coordinator.") {
				t.Fatalf("confirming an older input swallowed a newer rule: %v, sends=%v", err, sends)
			}
			if tc.echo && len(echoDevices.callsTo("server", proto.MethodSessionEchoStatus)) != 3 {
				t.Fatal("manager did not reconcile through the announced echo RPC")
			}
			if !strings.Contains(sends[0], checkpoint) || !strings.Contains(sends[1], checkpoint) {
				t.Fatalf("first dispatch and post-refusal dispatch must both carry context: %v", sends)
			}
		})
	}
}

func TestManualMainReplacementWritesTheTaskHandoffAndFirstInput(t *testing.T) {
	for _, action := range []string{"new", "clear"} {
		t.Run(action, func(t *testing.T) {
			s, f := newQuietServiceOn(t, todoTestDB(t))
			ctx := t.Context()
			const old = "old-main"
			setSettings(t, s, func(v *Settings) { v.Main, v.MachineID = old, "server" })
			f.setSessions("server", proto.Session{SessionID: old, Assistant: true, Status: proto.StatusIdle})
			f.answerNode(DeviceAssistantHandoff, func(string, json.RawMessage) (any, error) {
				return mainHandoff{Summary: "Pending follow-up"}, nil
			})
			now := time.Unix(1000, 0).UTC()
			if _, err := s.insertTodo(ctx, managerstore.TodoRow{ID: "todo_example", Title: "Follow up", Origin: old, CreatedAt: now, UpdatedAt: now}); err != nil {
				t.Fatal(err)
			}
			if w := serve(s, "POST", "/api/v1/assistant/main/"+action, `{"expect":"old-main"}`); w.Code != http.StatusOK {
				t.Fatalf("%s request: %d %s", action, w.Code, w.Body)
			}
			sess, err := s.startMain(ctx, StartParams{})
			if err != nil {
				t.Fatal(err)
			}
			h, err := s.readHandoff(ctx)
			if err != nil || (action == "new" && h.For != sess.SessionID) || (action == "clear" && h.From != "") {
				t.Fatalf("pending state after empty start: %+v, err=%v", h, err)
			}
			s.handOverFormerMainTasks(ctx)
			if todo, ok := s.todoNow("todo_example"); !ok || todo.Origin != sess.SessionID {
				t.Fatalf("successor did not take over the open task: %+v", todo)
			}
			var sent string
			f.answerNode(DeviceSessionSend, func(_ string, raw json.RawMessage) (any, error) {
				var p struct{ Text string }
				err := json.Unmarshal(raw, &p)
				sent = p.Text
				return map[string]bool{"ok": true}, err
			})
			p, err := s.SendParams(ctx, SendParams{MachineID: "server", SessionID: sess.SessionID,
				Params: map[string]any{"session_id": sess.SessionID, "client_msg_id": "first", "text": "First owner message"}})
			if err != nil {
				t.Fatal(err)
			}
			if h, _ := s.readHandoff(ctx); action == "new" && h.For != sess.SessionID {
				t.Fatalf("preparing parameters cleared the pending handoff: %+v", h)
			}
			if err := s.call(ctx, "server", DeviceSessionSend, p, nil); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(sent, "First owner message") || strings.Contains(sent, "Pending follow-up") != (action == "new") {
				t.Fatalf("first message after %s: %q", action, sent)
			}
			if h, err := s.readHandoff(ctx); err != nil || h.From != "" {
				t.Fatalf("confirmed first input left a handoff: %+v, err=%v", h, err)
			}
		})
	}
}

func TestLegacyMainDirectStartSeparatesRefusalFromLostReply(t *testing.T) {
	for _, scenario := range []struct {
		name      string
		first     error
		wantRetry bool
	}{
		{name: "refused", first: &rpc.Error{Code: "busy", Data: json.RawMessage(`{"delivered":"none"}`)}, wantRetry: true},
		{name: "unconfirmed", first: context.DeadlineExceeded},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			s, f := newQuietServiceOn(t, todoTestDB(t))
			ctx := t.Context()
			if err := s.saveHandoff(ctx, mainHandoff{From: "old-main", MachineID: "server", Summary: "Prior work", Until: time.Unix(1000, 0).UTC()}); err != nil {
				t.Fatal(err)
			}
			calls := 0
			f.answerNode(DeviceAssistantSend, func(_ string, raw json.RawMessage) (any, error) {
				calls++
				var params struct{ Text string }
				if err := json.Unmarshal(raw, &params); err != nil {
					return nil, err
				}
				if !strings.Contains(params.Text, "Prior work") {
					t.Errorf("first start omitted the handoff: %q", params.Text)
				}
				if calls == 1 {
					return nil, scenario.first
				}
				return map[string]string{"session_id": "successor"}, nil
			})
			if _, err := s.startMain(ctx, StartParams{Text: "Next"}); err == nil {
				t.Fatal("initial start did not report its failure")
			}
			if h, _ := s.readHandoff(ctx); h.Summary != "Prior work" {
				t.Fatalf("failed start cleared its handoff: %+v", h)
			}
			s.main = mainBook{}
			if !scenario.wantRetry {
				if _, err := s.startMain(ctx, StartParams{}); errCode(err) != assistantwire.CodeDeliveryUnknown || calls != 1 {
					t.Fatalf("empty retry bypassed the unconfirmed start: calls=%d, err=%v", calls, err)
				}
				return
			}
			got, err := s.startMain(ctx, StartParams{Text: "Next"})
			if err != nil || got.SessionID != "successor" || calls != 2 {
				t.Fatalf("explicitly refused start could not be retried: %+v, calls=%d, err=%v", got, calls, err)
			}
			if h, err := s.readHandoff(ctx); err != nil || h.From != "" {
				t.Fatalf("acknowledged start retained the handoff: %+v, err=%v", h, err)
			}
		})
	}
}

// The node refuses the brief of an automatic handover for a turn that has just begun, while the list still calls the main
// conversation idle. Nothing is prepared, and the conversation stays open to that turn.
func TestARefusedBriefFreezesNoConversation(t *testing.T) {
	b := newBareSource(t)
	ctx := t.Context()
	b.said(t, "", "> Look at the gateway.", "Done.")
	b.sees(t, true)
	active, _ := b.c.Active()
	full := proto.Session{Assistant: true, Agent: "agy", Launcher: "agy", Status: proto.StatusIdle, ContextWindow: 200_000, ContextTokens: 160_000}
	rows := []proto.Session{full, full}
	rows[0].SessionID, rows[1].SessionID = b.c.SessionID, active.SessionID
	b.f.setSessions(b.c.MachineID, rows...)
	asked := 0
	b.f.answerNode(DeviceAssistantSend, func(string, json.RawMessage) (any, error) {
		asked++
		return nil, &rpc.Error{Code: assistantwire.CodeConversationBusy, Message: "RPC session.send failed (busy)"}
	})
	b.f.answerNode("assistant.segment.check", func(string, json.RawMessage) (any, error) {
		return segmentTarget{Registered: true, Engine: "agy", Prepare: true}, nil
	})
	b.s.rollover.OnTurnEnded(ctx, b.c.MachineID, b.c.SessionID)
	if c, err := b.d.LogicalConversation(ctx, b.c.MachineID, b.c.SessionID); err != nil || asked != 1 || c.Switch != nil || b.s.rollover.State().Pending != nil {
		t.Fatalf("%d requests, handover %+v, %v", asked, c.Switch, err)
	}
}

type rolloverNodes struct{ *fleetDevs }

func (rolloverNodes) NodeAnnounced(_, capability string) bool {
	switch capability {
	case nodeproto.InstructionSync, nodeproto.RuleNotice, nodeproto.RolloverInput:
		return true
	}
	return false
}

func TestMainRolloverKeepsDivergedNotesAndQueuedSupervision(t *testing.T) {
	for _, scenario := range []string{"notes diverged", "managed file changed", "second edit"} {
		t.Run(scenario, func(t *testing.T) {
			replayMainRollover(t, scenario)
		})
	}
}

func replayMainRollover(t *testing.T, scenario string) {
	t.Helper()
	blocked := scenario == "managed file changed"
	s, f, store, _ := historyFixture(t)
	ctx := t.Context()
	const main = "main-chat"
	row := proto.Session{SessionID: main, Assistant: true, Status: proto.StatusIdle, Agent: "agy", Launcher: "agy",
		Cwd: "/home/me/.persona/assistant", ContextWindow: 1_048_576, ContextTokens: 700_000}
	if !blocked {
		row.ContextTokens = 700_231
	}
	setSettings(t, s, func(v *Settings) { v.MainCompactWindow = proto.Int(900_000) })
	nodes := rolloverNodes{newFleetDevs()}
	nodes.add("server", "server").call = func(method string, params json.RawMessage) (any, error) {
		return f.DeviceCall(ctx, DeviceCall{Device: "server", Method: method, Params: params})
	}
	s.devs = nodes
	f.setSessions("server", row)
	nodes.setSessions("server", []proto.Session{row})
	edit := editFrom(assistantwire.NotesVersion{Text: "Original"}, "Local edit")
	ruleNotes(t, s, "Profile edit")
	if scenario == "second edit" {
		base := assistantwire.NotesVersion{Revision: s.settings(ctx).NotesRevision, Text: s.notes(ctx)}
		stubSecondNotesEdit(t, f, editFrom(base, "First notes"), editFrom(base, "Second notes"))
	} else {
		stubInstructionPrepare(f, func(_ string, in *assistantwire.InstructionSync) *assistantwire.InstructionResult {
			if in == nil || in.AcceptedFile != "" {
				t.Fatal("note conflict was overwritten")
			}
			if blocked {
				return &assistantwire.InstructionResult{Conflict: &assistantwire.InstructionConflict{File: "AGENTS.md", Reason: "managed_file_changed"}}
			}
			return &assistantwire.InstructionResult{Edit: &edit}
		})
	}
	f.answerNode("assistant.segment.check", func(string, json.RawMessage) (any, error) {
		return segmentTarget{Registered: true, Engine: "agy|runtime:agy", Prepare: true}, nil
	})
	var starts, retires int
	f.answerNode("assistant.segment.prepare", func(_ string, raw json.RawMessage) (any, error) {
		var p struct{ Cwd string }
		if err := json.Unmarshal(raw, &p); err != nil || p.Cwd != row.Cwd {
			t.Fatalf("candidate workspace = %q, err=%v", p.Cwd, err)
		}
		starts++
		return map[string]any{"session_id": "fresh", "prepared": true}, nil
	})
	f.answerNode("assistant.segment.retire", func(string, json.RawMessage) (any, error) {
		retires++
		return map[string]bool{"ok": true}, nil
	})
	f.answerNode("assistant.segment.restore", func(string, json.RawMessage) (any, error) {
		return map[string]bool{"ok": true}, nil
	})
	s.rollover.OnTurnEnded(ctx, "server", main)
	if len(f.sends) != 1 {
		t.Fatalf("brief requests = %d", len(f.sends))
	}
	id := f.sends[0]["once_id"].(string)
	request := proto.Item{Role: "user", Kind: proto.KindText, ClientMsgID: "segment-once:" + id, Text: f.sends[0]["text"].(string)}
	if src := prompts.ItemSource(request); src == nil || src.Kind != proto.SourceRollover || src.TurnID != id {
		t.Fatalf("handoff attribution = %+v", src)
	}
	ack, err := s.rollover.RequestRollover(ctx, "server", main, rollover.Request{HandoffBrief: rollover.HandoffBrief{Notes: "Check the result."}})
	if err != nil || !ack.Auto || ack.RolloverID != id {
		t.Fatalf("brief receipt = %+v, err=%v", ack, err)
	}
	row.Queued = []string{"A worker finished"}
	f.setSessions("server", row)
	nodes.setSessions("server", []proto.Session{row})
	if out := s.rollover.OnTurnEnded(ctx, "server", main); out.Executed {
		t.Fatalf("cut over before the queued turn finished: %+v", out)
	}
	row.Queued = nil
	f.setSessions("server", row)
	nodes.setSessions("server", []proto.Session{row})
	if out := s.rollover.OnTurnEnded(ctx, "server", main); !out.SegmentPending {
		t.Fatalf("no durable intent: %+v", out)
	}
	c, err := store.LogicalConversation(ctx, "server", main)
	if err != nil || c.Switch == nil || c.Switch.OperationID != id {
		t.Fatalf("switch lost the brief identity: %+v, %v", c, err)
	}
	err = s.call(ctx, "server", DeviceAssistantSend, map[string]any{"session_id": main, "once_id": "worker-result",
		"text": "Review the worker result.", "message_source": &proto.MessageSource{Kind: proto.SourceSupervision, TurnID: "worker-result"}}, nil)
	if err != nil || len(f.sends) != 1 {
		t.Fatalf("supervision bypassed the switch: sends=%d err=%v", len(f.sends), err)
	}
	if blocked {
		if err := s.advanceLogicalConversation(ctx, store, c); err == nil {
			t.Fatal("a managed-file change must block preparation")
		}
		op, err := store.ConversationSwitch(ctx, "server", main, id)
		if err != nil || op.Phase != "rejected" || starts != 0 || retires != 0 {
			t.Fatalf("refusal: %+v, starts=%d retires=%d err=%v", op, starts, retires, err)
		}
		// A replacement Manager sees the same full context, but the failed
		// operation must not ask for a second brief or retire Main.
		restarted := s.newRolloverDomain()
		restarted.OnTurnEnded(ctx, "server", main)
		if restarted.State().Pending != nil || len(f.sends) != 1 {
			t.Fatal("rejected switch triggered another brief after reload")
		}
		return
	}
	if err := s.advanceLogicalConversation(ctx, store, c); err != nil {
		t.Fatalf("rollover blocked before candidate start: %v", err)
	}
	c, err = store.LogicalConversation(ctx, "server", main)
	wantNotes := "Profile edit"
	if scenario == "second edit" {
		wantNotes = "First notes"
	}
	if err != nil || c.Epoch != 2 || c.Switch != nil || starts != 1 || retires != 1 || len(f.sends) != 2 ||
		f.sends[1]["session_id"] != "fresh" || f.sends[1]["client_msg_id"] != "segment-once:worker-result" || s.notes(ctx) != wantNotes {
		t.Fatalf("epoch=%d switch=%+v starts=%d retires=%d sends=%d err=%v", c.Epoch, c.Switch, starts, retires, len(f.sends), err)
	}
	first := f.sends[1]["text"].(string)
	for _, want := range []string{"automatic rollover at 100% (700231/700000 tokens)", `checkpoint="` + id + `"`, "Check the result.", "Review the worker result."} {
		if strings.Count(first, want) != 1 {
			t.Errorf("expected %q once on the new segment", want)
		}
	}
	if err := s.call(ctx, "server", DeviceAssistantSend, map[string]any{"session_id": main, "once_id": "another-result", "text": "Read the second result."}, nil); err != nil || len(f.sends) != 3 || f.sends[2]["text"] != "Read the second result." {
		t.Fatalf("next input must be delivered alone: sends=%d err=%v", len(f.sends), err)
	}
}
