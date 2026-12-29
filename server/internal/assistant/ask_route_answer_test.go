package assistant

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/decisions"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestProgressPreservesPendingWorkerReport(t *testing.T) {
	for _, kind := range []string{"question", "blocked"} {
		t.Run(kind, func(t *testing.T) {
			s, f, _ := newSupervisedServiceOn(t, todoTestDB(t))
			holdDigests(s)
			for _, report := range []map[string]string{
				{"kind": kind, "text": "Route the browser request"},
				{"kind": "progress", "text": "Continuing the local checks"},
			} {
				if res := s.agentTool(t.Context(), "box", "s1", "report_to_supervisor", mustJSON(report)); res.IsError {
					t.Fatal(resultText(res))
				}
			}
			s.sendDigest(t.Context())
			if got := f.notices(); len(got) != 1 || !strings.Contains(got[0], "Route the browser request") {
				t.Fatalf("Main got %q", got)
			}
		})
	}
}

func TestSupervisedDecisionRoundTrip(t *testing.T) {
	for name, custom := range map[string]string{"preset": "", "custom": "Use the other computer and reuse the existing session."} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			ft := newFleetTestOn(t, todoTestDB(t))
			s := ft.s
			ft.f.mu.Lock()
			ft.f.hello.Assistant.MachineID = "mac"
			ft.f.known[supervisorQuestionMain] = true
			ft.f.mu.Unlock()
			holdDigests(s)
			task := supervisorQuestionTodo(t, ft, sourceLeader, false)
			ref := leaderRef("mac", supervisorQuestionAgent)
			if _, _, err := s.updateSupervision(ctx, task.ID, func(v *Supervision) bool { v.Supervisor, v.Above = ref, supervisorQuestionMain; return true }); err != nil {
				t.Fatal(err)
			}
			ix := testNativeQuestion(t, "mac", supervisorQuestionWorker, "", askUserArgs)
			done := startSupervisorQuestion(t, ft, ix)
			call := func(session, name string, args any) proto.ToolResult {
				return s.mcpCall(ctx, "mac", session, name, mustJSON(args), session == supervisorQuestionMain)
			}
			request := map[string]any{"todo_id": task.ID, "question": "Start the trial?", "options": []string{"Start now", "Wait"}, "recommend": "Wait"}
			for _, id := range []string{supervisorQuestionWorker, supervisorQuestionAgent} {
				if res := call(id, "decision_request", request); !res.IsError {
					t.Fatalf("lower role asked owner: %s", resultText(res))
				}
			}
			if res := call(supervisorQuestionAgent, "ask_escalate", map[string]any{"todo_id": task.ID, "reason": "May we start the trial?", "recommend": "Wait"}); res.IsError {
				t.Fatal(resultText(res))
			}
			s.sendDigest(ctx)
			if got := ft.f.noticesTo(supervisorQuestionMain); len(got) != 1 || !strings.Contains(got[0], "May we start the trial?") || strings.Contains(got[0], ix.ID) {
				t.Fatalf("Main must see only its supervisor's report: %q", got)
			}
			answer := map[string]any{"session_id": ix.SessionID, "interaction_id": ix.ID, "answers": map[string]string{"1": "No"}}
			if res := call(supervisorQuestionMain, "interaction_answer", answer); !res.IsError {
				t.Fatal("Main bypassed supervisor")
			}
			w := httptest.NewRecorder()
			s.fleetHandler(http.NotFoundHandler()).ServeHTTP(w, httptest.NewRequest("POST", "/api/v1/interactions/"+ix.ID+"/resolve", strings.NewReader(`{"answers":{"Push it to beta?":"Yes"}}`)))
			if w.Code == http.StatusOK {
				t.Fatal("stale owner card answered worker")
			}
			res := call(supervisorQuestionMain, "decision_request", request)
			if res.IsError {
				t.Fatal(resultText(res))
			}
			var created decisions.UpsertResult
			if err := json.Unmarshal([]byte(res.Content[0].Text), &created); err != nil {
				t.Fatal(err)
			}
			d := created.Decision
			pick, want := "o2", "Wait"
			if custom != "" {
				pick, want = decisions.ActionCustom, custom
			}
			if _, err := s.decisions.Resolve(ctx, decisions.ResolveRequest{ID: d.ID, ActionID: pick, CustomText: custom, ExpectedStateHash: d.StateHash}); err != nil {
				t.Fatal(err)
			}
			s.decisions.Deliver(ctx)
			s.decisions.Deliver(ctx)
			got := ft.f.noticesTo(supervisorQuestionMain)
			if len(got) != 2 || !strings.Contains(got[1], want) || strings.Contains(got[1], "custom=true") != (custom != "") || len(done) != 0 {
				t.Fatalf("Main wakes %q, worker answers %d", got, len(done))
			}
			if wake := prompts.DecisionDelivery(proto.Item{Role: "user", Kind: proto.KindText, Text: got[1]}); wake == nil || wake.State != "decision_resumed" {
				t.Fatalf("unexpected delivery: %q", got)
			}
			if res := call(supervisorQuestionMain, "agent_send", map[string]any{"session_id": ix.SessionID, "text": "Skip a level"}); !res.IsError {
				t.Fatal("Main sent a decision around the supervisor")
			}
			if res := call(supervisorQuestionMain, "agent_send", map[string]any{"session_id": supervisorQuestionAgent, "text": "Hold the trial for now."}); res.IsError {
				t.Fatal(resultText(res))
			}
			if res := call(supervisorQuestionAgent, "interaction_answer", answer); res.IsError {
				t.Fatal(resultText(res))
			}
			if r := nativeQuestionResult(t, done); r.Answers["Push it to beta?"] != "No" || r.AnsweredBy != proto.AnsweredByAssistant {
				t.Fatalf("worker answer %+v", r)
			}
			if res := call(supervisorQuestionAgent, "interaction_answer", answer); !res.IsError {
				t.Fatal("card answered twice")
			}
			s.decisions.Deliver(ctx)
			if got := ft.f.noticesTo(supervisorQuestionMain); len(got) != 2 {
				t.Fatalf("duplicate wake: %q", got)
			}
		})
	}
}

func TestSupervisorDecidesOnlyItsWorkersApproval(t *testing.T) {
	for _, kind := range []string{proto.IxPermission, proto.IxPlan} {
		t.Run(kind, func(t *testing.T) {
			ft, ix := quietWorkerPrompt(t)
			task := onlyTodo(ft.s)
			if _, _, err := ft.s.updateSupervision(t.Context(), task.ID, func(v *Supervision) bool {
				v.Supervisor, v.Above = leaderRef("mac", supervisorQuestionAgent), supervisorQuestionMain
				return true
			}); err != nil {
				t.Fatal(err)
			}
			ix.Kind = kind
			if kind == proto.IxPlan {
				ix.ToolName, ix.Plan = "ExitPlanMode", "Run the checks"
				ix.ToolInput = nil
			}
			done := startSupervisorQuestion(t, ft, ix)
			if _, ok := answerAs(t, ft, supervisorQuestionMain, ix, "Allow", ""); ok {
				t.Fatal("Main bypassed the supervisor")
			}
			if r := ft.s.mcpCall(t.Context(), "mac", supervisorQuestionAgent, "interaction_answer", approvalArgs(t, ix, "Allow", "Authorized"), false); r.IsError {
				t.Fatal(resultText(r))
			}
			got := nativeQuestionResult(t, done)
			if got.AnsweredBy != proto.AnsweredByAssistant || kind == proto.IxPermission && !got.Allowed() || kind == proto.IxPlan && (got.Approve == nil || !*got.Approve) {
				t.Fatalf("decision: %+v", got)
			}
		})
	}
}

func TestManagedToolCannotProxyLiveOwnerConsent(t *testing.T) {
	ft, ix := quietWorkerPrompt(t)
	for _, kind := range []string{proto.IxQuestion, proto.IxPermission, proto.IxPlan} {
		card := ix
		card.Kind, card.HookRoute = kind, "ask_owner"
		card.Questions = []proto.Question{{Question: "Continue?"}}
		card.ExpiresAt = time.Now().Add(-time.Second)
		if _, err := ft.s.waitCard(t.Context(), card, nil, cardOfAgent); err == nil || !strings.Contains(err.Error(), "report_to_supervisor") || len(ft.s.pendingInteractions()) != 0 {
			t.Errorf("hook-only %s: %v", kind, err)
		}
	}
	if _, err := ft.s.waitCard(t.Context(), ix, nil, cardOfManager); err == nil || !strings.Contains(err.Error(), "report_to_supervisor") || len(ft.s.pendingInteractions()) != 0 {
		t.Fatalf("brokered confirmation: %v", err)
	}
}

func TestMainCannotAskNativelyInBatchedOrMidTurnSupervision(t *testing.T) {
	s, _ := newQuietService(t)
	ix := testNativeQuestion(t, "server", "conv1", "", askUserArgs)
	s.holdPushes(t.Context(), "conv1", "one", "two")
	check := func() {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := s.nativeQuestion(ctx, ix); err == nil || !strings.Contains(err.Error(), "decision_request") {
			t.Fatalf("native bypass: %v", err)
		}
	}
	check()
	s.releasePushes(t.Context(), "conv1")
	key := s.sessionKey("server", "conv1")
	s.supervise.runs.Started(key, time.Now())
	s.supervise.runs.OfferTurn(key, supervision.Targets{"one": {sigWorkerInput}}, nil, true, time.Now())(true)
	check()
	s.supervise.runs.Ended(key, time.Now())
}

func TestNativeSupervisorCardWakesMainAndFollowsHandover(t *testing.T) {
	s, f, task, _ := escalatingLeader(t)
	ix := testNativeQuestion(t, "box", "s1", "", askUserArgs)
	done := make(chan proto.Resolution, 1)
	s.fleet.mu.Lock()
	s.ixMapLocked()[ix.ID] = &pending{ix: ix, done: done}
	s.fleet.mu.Unlock()
	s.announce(ix)
	s.sendDigest(t.Context())
	if got := f.noticesTo(task.Origin); len(got) != 1 || !strings.Contains(got[0], ix.ID) {
		t.Fatalf("supervisor question missed Main: %q", got)
	}
	replaceMain(t, s, f)
	f.mu.Lock()
	f.known["conv2"] = true
	f.mu.Unlock()
	s.handOverMainTasks(t.Context(), task.Origin, "conv2")
	waitFor(t, "pending question delivery", func() bool { return s.taskStarting.Load() == 0 })
	if held := s.heldAsks(task.ID, "conv2"); len(held) != 1 {
		t.Fatalf("handover: holder=%s ledger=%+v", s.cardHolder(t.Context(), ix.ID), todoNow(s, task.ID).Supervision)
	}
	s.sendDigest(t.Context())
	if got := f.noticesTo("conv2"); len(got) != 1 || !strings.Contains(got[0], ix.ID) {
		t.Fatalf("new Main missed the pending card: %q pending=%v queued=%v", got, waitingSignalIDs(s), s.queuedFor("conv2"))
	}
	reply := func(who string) error {
		ctx, err := s.supervisoryAction(t.Context(), "server", who, "box", "s1", ix.CreatedAt)
		if err != nil {
			return err
		}
		_, err = s.answerQuestion(ctx, "box", "s1", ix.ID, map[string]string{"Push it to beta?": "No"}, "")
		return err
	}
	if err := reply(task.Origin); err == nil {
		t.Fatal("old Main answered after handover")
	}
	if err := reply("conv2"); err != nil || len(done) != 1 {
		t.Fatalf("new Main answer: %v, %d deliveries", err, len(done))
	}
}

func TestScheduledAssignmentHoldsItsWorkersQuestion(t *testing.T) {
	s, f, task := newSupervisedServiceOn(t, todoTestDB(t))
	holdDigests(s)
	const scheduled = "routine"
	f.mu.Lock()
	f.known[scheduled] = true
	f.mu.Unlock()
	f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle}, proto.Session{SessionID: scheduled, MachineID: "server", Assistant: true, Status: proto.StatusIdle})
	s.originSet(t.Context(), "server", scheduled, OriginTask, "daily", "")
	if _, _, err := s.updateSupervision(t.Context(), task.ID, func(v *Supervision) bool { v.Supervisor = scheduled; return true }); err != nil {
		t.Fatal(err)
	}
	ix := testNativeQuestion(t, "box", "s1", "", askUserArgs)
	s.fleet.mu.Lock()
	s.ixMapLocked()[ix.ID] = &pending{ix: ix, done: make(chan proto.Resolution, 1)}
	s.fleet.mu.Unlock()
	s.announce(ix)
	s.sendDigest(t.Context())
	if got := f.noticesTo(scheduled); len(got) != 1 || !strings.Contains(got[0], ix.ID) || len(f.notices()) != 0 {
		t.Fatalf("scheduled delivery %q; Main %q", got, f.notices())
	}
	ctx, err := s.supervisoryAction(t.Context(), "server", scheduled, "box", "s1", ix.CreatedAt)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.answerQuestion(ctx, "box", "s1", ix.ID, map[string]string{"Push it to beta?": "No"}, ""); !ok || err != nil {
		t.Fatalf("assigned parent reply: %v %v", ok, err)
	}
}

func TestMainSettlesASupervisorReportFromAScheduledOrigin(t *testing.T) {
	s, f, root, _ := escalatingLeader(t)
	ctx := t.Context()
	s.originSet(ctx, "server", "routine", OriginTask, "daily", "")
	if _, _, err := s.updateSupervision(ctx, root.ID, func(v *Supervision) bool { v.Above = "routine"; return true }); err != nil {
		t.Fatal(err)
	}
	escalate(t, s, "question", "Which service?")
	s.sendDigest(ctx)
	if len(f.noticesTo(root.Origin)) != 1 || len(f.noticesTo("routine")) != 0 {
		t.Fatal("question missed Main")
	}
	const reply = "Use staging"
	sent, err := s.supervisoryAction(withAgentSend(ctx, reply), "server", root.Origin, "box", "s1")
	if err != nil {
		t.Fatal(err)
	}
	s.supervisedWriteDelivered(sent, "box", DeviceSessionSend, sendParams("s1", reply, false))
	if q, _ := todoNow(s, root.ID).OpenQuestion(); q != nil {
		t.Fatalf("Main's reply did not settle the question: %+v", q)
	}
}

// A new Main cannot wait for routing, but must collect a question whose
// creator already chose the old Main and still owns the routing lock.
func TestMainHandoverIncludesAnInFlightCard(t *testing.T) {
	s, f, task := newSupervisedServiceOn(t, todoTestDB(t))
	holdDigests(s)
	ctx := t.Context()
	ix := testNativeQuestion(t, "box", "s1", "", askUserArgs)
	p := &pending{ix: ix, done: make(chan proto.Resolution, 1)}
	s.fleet.mu.Lock()
	s.ixMapLocked()[ix.ID] = p
	s.fleet.mu.Unlock()
	s.supervise.routingMu.Lock()
	id, to, ok := s.questionSupervisor(ctx, ix)
	if !ok || id != task.ID || to != "conv1" {
		s.supervise.routingMu.Unlock()
		t.Fatalf("initial route: %s %s", id, to)
	}
	runtimeChats(f, to, "conv2")
	if w := serve(s, "PUT", "/api/v1/assistant", `{"main":"conv2"}`); w.Code != http.StatusOK {
		s.supervise.routingMu.Unlock()
		t.Fatalf("change Main: %d %s", w.Code, w.Body)
	}
	s.fleet.mu.Lock()
	p.route = &askRoute{todo: id, to: to}
	p.ix.SupervisorPending = true
	s.fleet.mu.Unlock()
	former, err := s.supervisoryAction(ctx, "server", to, ix.MachineID, ix.SessionID, ix.CreatedAt)
	if err == nil {
		_, err = s.answerQuestion(former, ix.MachineID, ix.SessionID, ix.ID, map[string]string{"Push it to beta?": "Yes"}, "")
	}
	s.supervise.routingMu.Unlock()
	if err == nil || len(p.done) != 0 {
		t.Fatal("former Main could answer before transfer")
	}
	waitFor(t, "handover finished", func() bool { return s.taskStarting.Load() == 0 })
	if _, ok := s.routedTo(ix.ID, "conv2"); !ok {
		t.Fatal("in-flight card stayed with former Main")
	}
}
