package node

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The configured model's failure classes as the recovery marker names them (#7824).
func TestModelRecoveryReason(t *testing.T) {
	for _, c := range []struct{ text, want string }{
		{"API Error: Opus 5.5's safeguards flagged this message (https://www.anthropic.com/legal/aup).", proto.ModelRecoveryReasonSafeguards},
		{"API Error: Request rejected (429) · upstream account quota usage limit has been reached; an account becomes available again at 15:48 UTC (in 32m)", proto.ModelRecoveryReasonQuota},
		{`API Error: 429 {"error":{"code":"quota_exhausted","message":"..."}}`, proto.ModelRecoveryReasonQuota},
		{"API Error: Request rejected (429) · Too many requests", proto.ModelRecoveryReasonRateLimit},
		{"API Error: 529 overloaded", proto.ModelRecoveryReasonServer},
		{"API Error: 503 no eligible upstream account is currently available", proto.ModelRecoveryReasonServer},
		{"There's an issue with the selected model (x). It may not exist or you may not have access to it.", proto.ModelRecoveryReasonUnavailable},
	} {
		if got := ModelRecoveryReason(c.text); got != c.want {
			t.Errorf("%q: reason %q, want %q", c.text, got, c.want)
		}
	}
}

// A gateway names when an exhausted account is back; the bare clock form is the next such moment in UTC, the dated
// form is read as written. Other words name no time.
func TestGatewayAvailableAgain(t *testing.T) {
	at := time.Date(2026, 11, 14, 15, 16, 0, 0, time.UTC)
	for _, c := range []struct {
		text string
		want time.Time
		ok   bool
	}{
		{"an account becomes available again at 15:48 UTC (in 32m)", time.Date(2026, 11, 14, 15, 48, 0, 0, time.UTC), true},
		{"an account becomes available again at 09:00 UTC (in 17h44m)", time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC), true},
		{"available again at 2026-11-17 04:03 UTC (in 2d12h)", time.Date(2026, 11, 17, 4, 3, 0, 0, time.UTC), true},
		{"API Error: Rate limit reached", time.Time{}, false},
		{"available again at 25:00 UTC", time.Time{}, false},
	} {
		got, ok := GatewayAvailableAgain(c.text, at)
		if ok != c.ok || !got.Equal(c.want) {
			t.Errorf("%q: %v %v, want %v %v", c.text, got, ok, c.want, c.ok)
		}
	}
}

// recoveryTestNode is a node with conversation id recorded as the main conversation on launcher "claude" asking for
// primary-model, and recovery pinned to an ordered list primary → fallback → last, with sends captured.
func recoveryTestNode(t *testing.T, id string, isMain, followsSetting bool) (*Node, chan modelExecution) {
	t.Helper()
	models, send := assistantRecoveryModels, assistantRecoverySend
	t.Cleanup(func() { assistantRecoveryModels, assistantRecoverySend = models, send })
	assistantRecoveryModels = func(*Node, *assistantProc, string) proto.LauncherModels {
		return proto.LauncherModels{Models: []proto.AgentModel{{ID: "primary-model"}, {ID: "fallback-model"}, {ID: "last-model"}}}
	}
	sent := make(chan modelExecution, 8)
	assistantRecoverySend = func(_ context.Context, _ *Node, _ *assistantProc, _, _ string, execution modelExecution) error {
		sent <- execution
		return nil
	}

	n := assistantNode(t)
	n.state.Put(id, sessions.Record{Launcher: "claude", Cwd: t.TempDir(), Model: "primary-model", IsMain: isMain, FollowsSetting: followsSetting})
	return n, sent
}

func waitRecoverySend(t *testing.T, sent chan modelExecution) modelExecution {
	t.Helper()
	select {
	case e := <-sent:
		return e
	case <-time.After(3 * time.Second):
		t.Fatal("no recovery send")
	}
	return modelExecution{}
}

// The 23:20 regression: a safeguards refusal on the main conversation's configured model moves it to the next model,
// and the move is recorded where every client reads it, with the configured model, the model now answering and why.
// Before #7824 the node switched silently and the apps said no other model was used.
func TestProtectedConversationsNeverRecoverOnAnotherModel(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	for _, role := range []struct {
		name         string
		main, leader bool
	}{
		{"main", true, false}, {"supervisor", false, true},
	} {
		for _, failure := range []string{
			"API Error: 429 Too many requests",
			"API Error: Request rejected (429) · upstream account quota usage limit has been reached; an account becomes available again at 23:59 UTC (in 32m)",
			"API Error: safeguards flagged this message",
			"API Error: 503 unavailable",
		} {
			t.Run(role.name+"/"+failure, func(t *testing.T) {
				n, sent := recoveryTestNode(t, id, role.main, role.leader)
				p := &assistantProc{id: id, agent: "claude", launcher: "claude", model: modelExecution{Model: "primary-model"}}
				n.procs[id] = p
				// Exercise repeated failures, including the old exhausted same-model budget.
				for attempt := 0; attempt < 3; attempt++ {
					if n.recoverAssistantResult(p, true, failure, proto.TurnErrorTransient, assistantRecordKind) {
						t.Fatal("protected failure entered automatic model recovery")
					}
				}
				if p.model.Model != "primary-model" || n.modelRecovery(id) != nil || n.recoveries[id] != nil || len(sent) != 0 {
					t.Fatal("protected failure changed model or queued an immediate retry")
				}
			})
		}
	}
}

// An older recovery write must not finish after a newer one and leave the durable store saying the old model.
func TestModelRecoveryPersistenceSerializesConcurrentWriters(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	n, _ := recoveryTestNode(t, id, true, false)
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(releaseFirst) }) }
	defer unblock()
	var mu sync.Mutex
	var durable *proto.ModelRecovery
	n.state.SetPersistence(func(_ string, v sessions.Record) {
		if v.ModelRecovery != nil && v.ModelRecovery.To == "first-model" {
			close(firstStarted)
			<-releaseFirst
		}
		mu.Lock()
		durable = v.ModelRecovery
		mu.Unlock()
	})
	firstDone := make(chan struct{})
	go func() {
		n.putModelRecovery(id, &proto.ModelRecovery{From: "primary-model", To: "first-model"})
		close(firstDone)
	}()
	select {
	case <-firstStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("the first recovery write did not reach persistence")
	}
	secondDone := make(chan struct{})
	go func() {
		n.putModelRecovery(id, &proto.ModelRecovery{From: "primary-model", To: "second-model"})
		close(secondDone)
	}()
	waitRecovery(t, "the newer in-memory marker", func() bool {
		r := n.modelRecovery(id)
		return r != nil && r.To == "second-model"
	})
	select {
	case <-secondDone: // the old, unordered implementation can finish before the first
	case <-time.After(100 * time.Millisecond): // the serialized implementation waits here
	}
	unblock()
	for name, done := range map[string]chan struct{}{"first": firstDone, "second": secondDone} {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatalf("the %s recovery write did not finish", name)
		}
	}
	if r := n.modelRecovery(id); r == nil || r.To != "second-model" {
		t.Fatalf("in-memory marker %+v", r)
	}
	if st, _ := n.state.Get(id); st.ModelRecovery == nil || st.ModelRecovery.To != "second-model" {
		t.Fatalf("session marker %+v", st.ModelRecovery)
	}
	mu.Lock()
	defer mu.Unlock()
	if durable == nil || durable.To != "second-model" {
		t.Fatalf("durable marker %+v: an older write finished last", durable)
	}
}

// Every model of the chain failing ends on an exhausted marker: the failure card's cause, reset time and Retry come
// from it, and it is projected without a fallback model so the apps' fallback card does not claim a switch.
func TestRecoveryChainExhausted(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	n, _ := recoveryTestNode(t, id, true, false)
	// Preserve the failure-card projection of records persisted before the no-switch policy.
	reset := time.Now().Add(time.Hour)
	n.recordRecoveryExhausted(id, proto.ModelRecoveryReasonQuota, &reset, []string{"primary-model"})
	r := n.modelRecovery(id)
	if r.Reason != proto.ModelRecoveryReasonQuota || r.ResetsAt == nil || !r.ResetsAt.Equal(reset) {
		t.Fatalf("exhausted marker %+v", r)
	}
	s := proto.Session{SessionID: id}
	n.decorateModelRecovery(&s)
	if s.ModelFallback == nil || !s.ModelFallback.RecoveryExhausted || s.ModelFallback.FallbackModel != "" || s.ModelFallback.RecoveryReset == nil {
		t.Fatalf("projection %+v", s.ModelFallback)
	}
}

// The runtime's own refusal fallback is first-hand evidence and is never replaced by the node's projection.
func TestRuntimeFallbackWinsOverTheProjection(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	n, _ := recoveryTestNode(t, id, true, false)
	n.putModelRecovery(id, &proto.ModelRecovery{From: "primary-model", To: "fallback-model", Reason: proto.ModelRecoveryReasonSafeguards})
	own := &proto.ModelRefusal{Subtype: "model_refusal_fallback", OriginalModel: "primary-model", FallbackModel: "runtime-pick"}
	s := proto.Session{SessionID: id, ModelFallback: own}
	n.decorateModelRecovery(&s)
	if s.ModelFallback != own {
		t.Fatalf("the runtime's record was replaced: %+v", s.ModelFallback)
	}
}

// The marker survives a node restart through the session record (state.load), so the apps still say which model
// answers after a redeploy, and the probe loop can still bring the conversation back.
func TestRecoveryMarkerSurvivesARestart(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	n, _ := recoveryTestNode(t, id, true, false)
	n.putModelRecovery(id, &proto.ModelRecovery{From: "primary-model", To: "fallback-model", Reason: proto.ModelRecoveryReasonQuota})
	st, _ := n.state.Get(id)
	b, err := json.Marshal(map[string]sessions.Record{id: st})
	if err != nil {
		t.Fatal(err)
	}
	restarted := assistantNode(t)
	var loaded map[string]sessions.Record
	if err := json.Unmarshal(b, &loaded); err != nil {
		t.Fatal(err)
	}
	restarted.state.Merge(loaded)
	if r := restarted.modelRecovery(id); r == nil || r.From != "primary-model" || r.To != "fallback-model" {
		t.Fatalf("after a restart: %+v", r)
	}
	if !restarted.recoveryProtected(id) {
		t.Fatal("the main conversation lost its protection")
	}

}

// Compacting a conversation summarizes the refused turns away: the temporary switch ends with them.
func TestCompactionEndsTheRecovery(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	n, _ := recoveryTestNode(t, id, true, false)
	n.putModelRecovery(id, &proto.ModelRecovery{From: "primary-model", To: "fallback-model"})
	n.contextCompacted(id)
	if n.modelRecovery(id) != nil {
		t.Fatal("the marker outlived the compaction")
	}
	if st, _ := n.state.Get(id); st.ModelRecovery != nil {
		t.Fatal("the persisted marker outlived the compaction")
	}
}

func waitRecovery(t *testing.T, what string, ok func() bool) {
	t.Helper()
	waitWithin(t, 3*time.Second, what, ok)
}

// A protected send after upgrade clears a saved switch and uses its configured model.
func TestProtectedSendClearsLegacyRecoverySwitch(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	for _, tc := range []struct {
		name             string
		returning, reset bool
		expiredHold      bool
	}{
		{name: "returning", returning: true},
		{name: "reset", reset: true},
		{name: "returning after hold expiry", returning: true, expiredHold: true},
		{name: "reset after hold expiry", reset: true, expiredHold: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n, _ := recoveryTestNode(t, id, true, false)
			marker := &proto.ModelRecovery{From: "primary-model", To: "fallback-model", Reason: proto.ModelRecoveryReasonQuota, Returning: tc.returning}
			if tc.reset {
				past := time.Now().Add(-time.Minute)
				marker.ResetsAt = &past
			}
			n.putModelRecovery(id, marker)
			n.recoveryMarks = nil // also exercise release when only session state carries the marker
			at, until := time.Now(), time.Now().Add(assistantFallbackHold)
			if tc.expiredHold {
				at, until = time.Now().Add(-assistantFallbackHold-time.Minute), time.Now().Add(-time.Minute)
			}
			n.fallbacks = map[string]*assistantFallback{id: {launcher: "claude",
				from: modelExecution{Model: "primary-model"}, to: modelExecution{Model: "fallback-model"}, at: at, until: until}}
			n.unavailable = map[string]time.Time{unavailableKey("claude", "primary-model"): time.Now().Add(time.Hour)}
			sentinel := errors.New("stop after confirmed assistantSend return")
			probeKey := n.home + "\x00claude\x00primary-model"
			modelProbeCache.Lock()
			modelProbeCache.results[probeKey] = modelProbeResult{at: time.Now(), agent: "claude", err: sentinel}
			modelProbeCache.Unlock()
			t.Cleanup(func() {
				modelProbeCache.Lock()
				delete(modelProbeCache.results, probeKey)
				modelProbeCache.Unlock()
			})
			st, _ := n.state.Get(id)
			_, err := n.assistantSend(context.Background(), id, st.Cwd, "claude", "next message", nil, "", "", modelExecution{Model: "primary-model", IsMain: true})
			if !errors.Is(err, sentinel) {
				t.Fatalf("assistantSend did not reach the configured-model check: %v", err)
			}
			if n.modelRecovery(id) != nil {
				t.Fatal("the confirmed return left the recovery marker")
			}
			if st, _ := n.state.Get(id); st.ModelRecovery != nil {
				t.Fatal("the confirmed return left the persisted marker")
			}
			n.mu.Lock()
			_, _, sticky := n.recentFallback(id)
			_, unavailable := n.unavailable[unavailableKey("claude", "primary-model")]
			n.mu.Unlock()
			if sticky {
				t.Fatal("the confirmed return left the fallback hold or sticky record")
			}
			if unavailable {
				t.Fatal("the confirmed return left the unavailable entry")
			}
		})
	}
}

func TestTaskExecutionSkipsConversationRecoveryAtRPCBoundary(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	for _, strict := range []bool{false, true} {
		t.Run(map[bool]string{false: "ordinary recovery", true: "strict task"}[strict], func(t *testing.T) {
			n, _ := recoveryTestNode(t, id, false, true)
			// A persisted marker can survive a restart without an in-memory fallback hold.
			n.putModelRecovery(id, &proto.ModelRecovery{From: "primary-model", To: "fallback-model", Reason: proto.ModelRecoveryReasonQuota})
			primary, fallback := errors.New("primary model reached"), errors.New("fallback model reached")
			modelProbeCache.Lock()
			for model, err := range map[string]error{"primary-model": primary, "fallback-model": fallback} {
				modelProbeCache.results[n.home+"\x00claude\x00"+model] = modelProbeResult{at: time.Now(), agent: "claude", err: err}
			}
			modelProbeCache.Unlock()
			t.Cleanup(func() {
				modelProbeCache.Lock()
				delete(modelProbeCache.results, n.home+"\x00claude\x00primary-model")
				delete(modelProbeCache.results, n.home+"\x00claude\x00fallback-model")
				modelProbeCache.Unlock()
			})
			st, _ := n.state.Get(id)
			_, err := nodeCall(t, n, "assistant.send", map[string]any{
				"session_id": id, "cwd": st.Cwd, "launcher": "claude", "model": "primary-model",
				"text": "next request", "task_execution": strict, "follows_setting": true,
			})
			want := primary
			if !errors.Is(err, want) {
				t.Fatalf("wrong model reached: %v, want %v", err, want)
			}
		})
	}
}

// Answering on the configured model after a switch releases the marker from inside clearAssistantRecovery, which holds
// n.mu. That path must not re-lock n.mu (a sync.Mutex is not reentrant): before the fix it deadlocked (#7824).
func TestClearAssistantRecoveryReleasesWithoutDeadlock(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	n, _ := recoveryTestNode(t, id, true, false)
	n.putModelRecovery(id, &proto.ModelRecovery{From: "primary-model", To: "fallback-model", Reason: proto.ModelRecoveryReasonQuota})
	// A reconnect keeps session state but starts with no in-memory recovery markers.
	n.recoveryMarks = nil
	if r := n.modelRecovery(id); r == nil {
		t.Fatal("the state-only marker is not visible before the release")
	}
	// A recovery that switched, now answered on the configured model again.
	p := &assistantProc{id: id, agent: "claude", launcher: "claude", model: modelExecution{Model: "primary-model"}}
	n.procs[id] = p
	n.recoveries = map[string]*assistantTurnRecovery{id: {
		launcher: "claude",
		from:     modelExecution{Model: "primary-model"}, switched: true}}
	done := make(chan struct{})
	go func() {
		n.clearAssistantRecovery(p, true)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("clearAssistantRecovery deadlocked releasing the marker under n.mu")
	}
	if n.modelRecovery(id) != nil {
		t.Fatal("answering on the configured model did not release the marker")
	}
	if st, _ := n.state.Get(id); st.ModelRecovery != nil {
		t.Fatal("the released marker is still persisted")
	}
	n.mu.Lock()
	f := n.fallbacks[id]
	_, _, sticky := n.recentFallback(id)
	n.mu.Unlock()
	if f == nil || f.from.Model != "primary-model" || f.to.Model != "primary-model" || !sticky {
		t.Fatalf("the configured-model answer lost its from→from sticky hold: %+v, sticky %v", f, sticky)
	}
}

// An empty configured model is a valid launcher default, not a reason to skip configured-answer cleanup.
func TestClearAssistantRecoveryAcceptsLauncherDefault(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	n, _ := recoveryTestNode(t, id, true, false)
	n.putModelRecovery(id, &proto.ModelRecovery{From: "", ProbeFrom: "primary-model", To: "fallback-model", Reason: proto.ModelRecoveryReasonServer})
	n.unavailable = map[string]time.Time{unavailableKey("claude", "primary-model"): time.Now().Add(time.Hour)}
	p := &assistantProc{id: id, agent: "claude", launcher: "claude", model: modelExecution{Model: ""}}
	n.procs[id] = p
	n.recoveries = map[string]*assistantTurnRecovery{id: {
		launcher: "claude",
		from:     modelExecution{Model: ""}, switched: true}}
	done := make(chan struct{})
	go func() {
		n.clearAssistantRecovery(p, true)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("clearAssistantRecovery deadlocked on a launcher default")
	}
	if n.modelRecovery(id) != nil {
		t.Fatal("the default marker outlived a configured-default answer")
	}
	if st, _ := n.state.Get(id); st.ModelRecovery != nil {
		t.Fatal("the default marker remains persisted")
	}
	n.mu.Lock()
	_, unavailable := n.unavailable[unavailableKey("claude", "primary-model")]
	f := n.fallbacks[id]
	n.mu.Unlock()
	if unavailable {
		t.Fatal("the concrete default's unavailable record was not released")
	}
	if f == nil || f.from.Model != "" || f.to.Model != "" {
		t.Fatalf("the default answer did not preserve its sticky hold: %+v", f)
	}
}

// Role flags on a fresh execution protect it before the first session state write.
func TestProtectedExecutionBeforeSessionState(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	for _, execution := range []modelExecution{
		{Model: "primary-model", IsMain: true},
		{Model: "primary-model", FollowsSetting: true},
	} {
		n, sent := recoveryTestNode(t, id, false, false)
		p := &assistantProc{id: id, agent: "claude", launcher: "claude", model: execution}
		n.procs[id] = p
		if n.recoverAssistantResult(p, true, "API Error: Request rejected (429) · upstream account quota usage limit has been reached; an account becomes available again at 23:59 UTC (in 32m)", proto.TurnErrorTransient, assistantRecordKind) || len(sent) != 0 {
			t.Fatal("an unpersisted protected role entered quota fallback")
		}
	}
}

func TestQueuedProtectedRecoveryCannotSwitch(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	n, sent := recoveryTestNode(t, id, false, true)
	execution := modelExecution{Model: "primary-model"}
	p := &assistantProc{id: id, agent: "claude", launcher: "claude", model: execution}
	n.procs[id] = p
	r := n.newAssistantRecovery(id, "claude", execution, execution.Model, execution.Model, "")
	n.runAssistantRecovery(p, r, "claude", "", execution, execution.Model, false)
	if p.model.Model != execution.Model || len(sent) != 0 || n.recoveries[id] != nil {
		t.Fatal("a queued legacy recovery switched the protected model")
	}
}

func TestProtectedClaudeQuotaClassificationRetainsResetWait(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	for _, protected := range []bool{false, true} {
		for _, strict := range []bool{false, true} {
			n, _ := recoveryTestNode(t, id, protected, false)
			st, _ := n.state.Get(id)
			st.TaskExecution = strict
			n.state.Put(id, st)
			writeRefusalTranscript(t, n, id, `{"type":"assistant","uuid":"quota","timestamp":"2026-11-20T12:00:00Z","isApiErrorMessage":true,"apiErrorStatus":429,"message":{"role":"assistant","model":"<synthetic>","content":[{"type":"text","text":"API Error: Request rejected (429) · upstream account quota usage limit has been reached; an account becomes available again at 13:00 UTC (in 60m)"}]}}`)
			kinds := n.claudeResultKinds(id)
			want := proto.TurnErrorTransient
			if protected && !strict {
				want = proto.TurnErrorUsageLimit
			}
			if len(kinds) != 2 || kinds[0] != want || kinds[1] != assistantRecordKind {
				t.Fatalf("protected=%v strict=%v: classification %v, want %s", protected, strict, kinds, want)
			}
		}
	}
}

func TestProtectedSendWithoutLegacyRecoveryKeepsSharedAvailability(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	n, _ := recoveryTestNode(t, id, true, false)
	key := unavailableKey("claude", "primary-model")
	n.unavailable = map[string]time.Time{key: time.Now().Add(time.Hour)}
	sentinel := errors.New("configured model selected")
	probeKey := n.home + "\x00claude\x00primary-model"
	modelProbeCache.Lock()
	modelProbeCache.results[probeKey] = modelProbeResult{at: time.Now(), agent: "claude", err: sentinel}
	modelProbeCache.Unlock()
	t.Cleanup(func() {
		modelProbeCache.Lock()
		delete(modelProbeCache.results, probeKey)
		modelProbeCache.Unlock()
	})
	st, _ := n.state.Get(id)
	_, err := n.assistantSend(context.Background(), id, st.Cwd, "claude", "next request", nil, "", "", modelExecution{Model: "primary-model", IsMain: true})
	if !errors.Is(err, sentinel) {
		t.Fatalf("configured model not selected: %v", err)
	}
	n.mu.Lock()
	_, kept := n.unavailable[key]
	n.mu.Unlock()
	if !kept {
		t.Fatal("a protected send without a legacy hold changed shared worker availability")
	}
}

func TestStrictTasksDoNotRestartAfterProviderFailure(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	for _, main := range []bool{false, true} {
		for _, failure := range []string{
			"API Error: 503 unavailable", "API Error: 429 Too many requests",
			"API Error: Request rejected (429) · upstream account quota usage limit has been reached; an account becomes available again at 23:59 UTC (in 32m)",
		} {
			n, sent := recoveryTestNode(t, id, main, !main)
			execution := modelExecution{Strict: true, Model: "primary-model", IsMain: main, FollowsSetting: !main}
			p := &assistantProc{id: id, agent: "claude", launcher: "claude", model: execution}
			n.procs[id] = p
			if n.recoverAssistantResult(p, true, failure, proto.TurnErrorTransient, assistantRecordKind) || len(sent) != 0 || n.procs[id] != p {
				t.Fatalf("strict task scheduled another provider request: %s", failure)
			}
		}
	}
}

func unavailableKey(launcher, model string) string { return launcher + "\x00" + model }
