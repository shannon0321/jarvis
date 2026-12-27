package codex

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestIdleServerResumesOnceWithTheSameThreadAndReceipts(t *testing.T) {
	f := newStoreFixture(t, Config{})
	started := f.call("session.start", map[string]any{"prompt": "one", "client_msg_id": "first"})
	app := f.spawned()
	id := envOf(app.launch, "PERSONA_SESSION_ID")
	app.app.answer(app.app.receive("thread/start"), map[string]any{"thread": map[string]any{"id": "thread-main"}})
	first := app.app.receive("turn/start")
	app.app.answer(first, map[string]any{"turn": map[string]string{"id": "t"}})
	<-started
	r := f.driver
	now := r.cfg.Clock.Now()
	r.reapIdle(now.Add(time.Hour), time.Minute)
	app.app.onThread("turn/completed", map[string]any{"turn": map[string]string{"id": "t", "status": "completed"}})
	f.listed(func(s listedRow) bool { return s.SessionID == id && s.Status == proto.StatusWorking })
	f.listed(func(s listedRow) bool { return s.SessionID == id && s.Status == proto.StatusIdle })
	r.reapIdle(now, time.Minute)
	r.reapIdle(now.Add(time.Minute), time.Minute)
	off := f.listed(func(s listedRow) bool { return s.SessionID == id && s.Status == proto.StatusOffline })
	if off.Capabilities.StopCause != proto.StopIdle || off.TurnError != "" {
		t.Fatalf("idle retirement: cause %q, error %q", off.Capabilities.StopCause, off.TurnError)
	}
	results := make(chan error, 3)
	for _, msg := range []string{"first", "next", "next"} {
		go func() {
			results <- f.node.Call(f.ctx, "session.send", map[string]string{"session_id": id, "client_msg_id": msg, "text": msg}, nil)
		}()
	}
	next := f.spawned()
	var req struct{ ThreadID string }
	resume := next.app.receive("thread/resume")
	if json.Unmarshal(resume.Params, &req) != nil || req.ThreadID != "thread-main" || envOf(next.launch, "PERSONA_SESSION_ID") != id {
		t.Fatal("lost identity")
	}
	next.app.answer(resume, map[string]any{"thread": map[string]string{"id": "thread-main"}})
	second := next.app.receive("turn/start")
	var input struct{ Input []struct{ Text string } }
	if json.Unmarshal(second.Params, &input) != nil || len(input.Input) != 1 || input.Input[0].Text != "next" {
		t.Fatalf("wrong input: %s", second.Params)
	}
	next.app.answer(second, map[string]any{"turn": map[string]string{"id": "t2"}})
	resumed := f.listed(func(s listedRow) bool { return s.SessionID == id && s.Status == proto.StatusWorking })
	if resumed.Capabilities.StopCause != proto.StopUnknown {
		t.Fatal("the resumed turn retained a stop cause")
	}
	for range 3 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	next.app.onThread("turn/completed", map[string]any{"turn": map[string]string{"id": "t2", "status": "completed"}})
	f.listed(func(s listedRow) bool { return s.SessionID == id && s.Status == proto.StatusIdle })
	if err := f.node.Call(f.ctx, "session.close", map[string]any{"session_id": id, "only_idle": true}, nil); err != nil {
		t.Fatal(err)
	}
	retired := f.listed(func(s listedRow) bool { return s.SessionID == id && s.Status == proto.StatusOffline })
	if retired.Capabilities.StopCause != proto.StopIdle || retired.TurnError != "" {
		t.Fatalf("quiet retirement: cause %q, error %q", retired.Capabilities.StopCause, retired.TurnError)
	}
	reopen := f.call("session.start", map[string]any{"resume_session_id": id})
	reopened := f.spawned()
	reopened.app.answer(reopened.app.receive("thread/resume"), map[string]any{"thread": map[string]string{"id": "thread-main"}})
	if row := <-reopen; row.Status != proto.StatusIdle || row.Capabilities.StopCause != proto.StopUnknown {
		t.Fatalf("resume without input: status %q cause %q", row.Status, row.Capabilities.StopCause)
	}
	r.reapIdle(r.cfg.Clock.Now().Add(time.Hour), time.Minute)
	off = f.listed(func(s listedRow) bool { return s.SessionID == id && s.Status == proto.StatusOffline })
	if off.Capabilities.StopCause != proto.StopIdle {
		t.Fatalf("a resume without input lost the completion: %q", off.Capabilities.StopCause)
	}
	if err := f.node.Call(f.ctx, "session.close", map[string]string{"session_id": id}, nil); err != nil {
		t.Fatal(err)
	}
	if row := f.listed(func(s listedRow) bool { return s.SessionID == id }); row.Capabilities.StopCause != proto.StopUnknown {
		t.Fatal("an explicit close kept an earlier idle stop")
	}
}

func TestIdleRetirementProtectsOutstandingWork(t *testing.T) {
	for name, protect := range map[string]func(*Runtime, *companionSession){
		"empty":      func(_ *Runtime, s *companionSession) { s.turns = nil },
		"drain":      func(r *Runtime, s *companionSession) { r.draining = true },
		"card":       func(_ *Runtime, s *companionSession) { s.cards["open"] = activeCard{} },
		"queue":      func(_ *Runtime, s *companionSession) { s.row.Queued = []string{"later"} },
		"background": func(_ *Runtime, s *companionSession) { s.row.BackgroundWorking = true },
		"child":      func(_ *Runtime, s *companionSession) { s.process.threads["child"] = &companionSession{turn: "work"} },
		"input":      func(_ *Runtime, s *companionSession) { s.inputRPC = &companionInput{} },
		"unknown": func(r *Runtime, s *companionSession) {
			s.deliveries["id"] = delivery{unknown: true, until: r.cfg.Clock.Now().Add(time.Minute)}
		},
		"recovery":  func(_ *Runtime, s *companionSession) { s.recovery = &activeRecovery{} },
		"owner":     func(_ *Runtime, s *companionSession) { s.row.Assistant = true },
		"operation": func(_ *Runtime, s *companionSession) { s.op.Lock() },
	} {
		t.Run(name, func(t *testing.T) {
			r := NewRuntime(Config{})
			s := r.newSession(Profile{}, "")
			r.sessions[s.row.SessionID] = s
			s.row.SourceThreadID = "thread"
			s.turns = []string{"previous"}
			s.ready = true
			s.process = &companion{primary: s, threads: map[string]*companionSession{"thread": s}}
			s.process.used.Touch(time.Unix(1, 0))
			protect(r, s)
			r.reapIdle(time.Unix(100, 0), time.Minute)
			if s.process == nil {
				t.Fatal("retired busy server")
			}
		})
	}
}

func TestIdleReaperFencesLateEventsAndDoesNotRebuildUnchangedSummaries(t *testing.T) {
	r := NewRuntime(Config{})
	first, second := r.newSession(Profile{}, ""), r.newSession(Profile{}, "")
	for _, s := range []*companionSession{first, second} {
		r.sessions[s.row.SessionID] = s
		s.ready = true
		s.row.SourceThreadID = "thread"
		s.process = &companion{r: r, primary: s, threads: map[string]*companionSession{"thread": s}}
	}
	r.publishLocked()
	before := second.summary
	first.row.Title = "updated"
	app := first.process
	r.publishChangedLocked(app)
	if &before[0] != &second.summary[0] {
		t.Fatal("unrelated row rebuilt")
	}
	var row proto.Session
	if err := json.Unmarshal(first.summary, &row); err != nil || row.Title != "updated" {
		t.Fatal(err, row.Title)
	}
	if !r.reserveIdleLocked(first, harness.ProcessReaped) {
		t.Fatal("not reserved")
	}
	app.event(Message{Method: "turn/started", Params: json.RawMessage(`{"threadId":"thread","turn":{"id":"late"}}`)})
	app.ended(true)
	if first.turn != "" || first.row.Status != proto.StatusOffline {
		t.Fatal("retired server updated the session")
	}
}

func TestCompanionExitKeepsTheLastTurnOutcomeAcrossHandover(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, status, turn, failure string
		cause                       proto.StopCause
		wantError                   bool
	}{
		{"empty", proto.StatusIdle, "", "", proto.StopUnknown, false},
		{"done", proto.StatusDone, "", "", proto.StopIdle, false},
		{"killed", proto.StatusWorking, "running", "", proto.StopUnknown, true},
		{"awaiting input", proto.StatusBlocked, "running", "", proto.StopUnknown, true},
		{"failed before retirement", proto.StatusIdle, "", "turn failed", proto.StopUnknown, true},
		{"interrupted", proto.StatusInterrupted, "", "", proto.StopUnknown, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := NewRuntime(Config{})
			s := r.newSession(Profile{}, "")
			s.row.SourceThreadID, s.ready = "thread", true
			s.turn, s.row.Status, s.row.TurnError = tc.turn, tc.status, tc.failure
			r.sessions[s.row.SessionID] = s
			p := &companion{r: r, primary: s, threads: map[string]*companionSession{"thread": s}}
			s.process = p
			if tc.turn != "" {
				p.turnStateLocked(s, nativeTurn{ID: tc.turn}, true)
			}
			before := s.record()
			p.ended(true)
			for _, row := range []proto.Session{s.snapshot(), r.restored(before).snapshot(), r.restored(s.record()).snapshot()} {
				if row.Status != proto.StatusOffline || row.Capabilities.StopCause != tc.cause ||
					(row.TurnError != "") != tc.wantError || tc.failure != "" && row.TurnError != tc.failure {
					t.Fatalf("exit: %s, cause %q, error %q", row.Status, row.Capabilities.StopCause, row.TurnError)
				}
			}
			if !r.quietLocked(s) {
				t.Fatal("dead process pinned its runner")
			}
		})
	}
}

func TestNativeChildCompletionSurvivesLaterThreadAvailabilityAndIdleReap(t *testing.T) {
	t.Parallel()
	r := NewRuntime(Config{})
	parent := r.newSession(Profile{}, "")
	parent.row.SourceThreadID, parent.ready = "parent", true
	p := &companion{r: r, primary: parent, threads: map[string]*companionSession{"parent": parent}}
	parent.process = p
	r.sessions[parent.row.SessionID] = parent
	p.childLocked(parent, "child", "Worker", "worker", "", "running", "", "")
	p.event(Message{Method: "turn/started", Params: json.RawMessage(`{"threadId":"child","turn":{"id":"turn"}}`)})
	p.event(Message{Method: "turn/completed", Params: json.RawMessage(`{"threadId":"child","turn":{"id":"turn","status":"completed"}}`)})
	p.event(Message{Method: "thread/status/changed", Params: json.RawMessage(`{"threadId":"child","status":{"type":"idle"}}`)})
	p.event(Message{Method: "thread/status/changed", Params: json.RawMessage(`{"threadId":"child","status":{"type":"notLoaded"}}`)})
	child := p.threads["child"]
	if got := child.snapshot(); got.Status != proto.StatusIdle || got.Capabilities.StopCause != proto.StopUnknown {
		t.Fatalf("live child = %q (%q)", got.Status, got.Capabilities.StopCause)
	}
	if !r.reserveIdleLocked(parent, harness.ProcessReaped) {
		t.Fatal("finished child pinned the app-server")
	}
	p.ended(false) // Closing the retired transport cannot override the receipt.
	if got := child.snapshot(); got.Status != proto.StatusOffline || got.Capabilities.StopCause != proto.StopIdle || got.TurnError != "" {
		t.Fatalf("reaped child = %q (%q), error %q", got.Status, got.Capabilities.StopCause, got.TurnError)
	}
	if parent.row.Capabilities.StopCause != proto.StopUnknown {
		t.Fatal("the empty parent acquired a completed turn")
	}
}

func TestAppServerUsesItsEnginesLifecycleMapping(t *testing.T) {
	t.Parallel()
	engine := harnesspolicy.Engine{ID: "fixture", Family: harnesspolicy.FamilyAppServer, Lifecycle: harnesspolicy.Lifecycle{
		FinishSignal: "settled", PreserveOnIdleReap: true,
	}}
	r := NewRuntime(Config{Dialect: engine.ID})
	r.engine = engine
	r.bridge = harness.NewBridge(harness.BridgeHooks{Lifecycle: engine.Lifecycle})
	s := r.newSession(Profile{}, "")
	s.row.SourceThreadID, s.ready = "fixture-thread", true
	p := &companion{r: r, primary: s, threads: map[string]*companionSession{"fixture-thread": s}}
	s.process = p
	r.sessions[s.row.SessionID] = s
	for _, tc := range []struct{ event, status string }{
		{`{"threadId":"fixture-thread","turn":{"id":"first","status":"completed"}}`, proto.StatusIdle},
		{`{"threadId":"fixture-thread","turn":{"id":"second","status":"settled","error":{"message":"Fixture error"}}}`, proto.StatusIdle},
		{`{"threadId":"fixture-thread","turn":{"id":"third","status":"settled"}}`, proto.StatusDone},
	} {
		p.event(Message{Method: "turn/completed", Params: json.RawMessage(tc.event)})
		if got := s.row.Status; got != tc.status || s.snapshot().Status != proto.StatusIdle {
			t.Fatalf("%s recorded %q, want %q and a public idle row", tc.event, got, tc.status)
		}
	}
	p.childLocked(s, "child", "Worker", "worker", "", "settled", "", "third")
	if child := p.threads["child"]; child.row.Status != proto.StatusDone || s.row.Subagents[0].Running {
		t.Fatal("child did not use the engine's finish signal")
	}
	if !r.reserveIdleLocked(s, harness.ProcessReaped) || s.row.Status != proto.StatusOffline || s.row.Capabilities.StopCause != proto.StopIdle {
		t.Fatalf("fixture reap = %q (%q)", s.row.Status, s.row.Capabilities.StopCause)
	}
}

func TestLegacyCompanionWithoutTurnEvidenceStaysUnknown(t *testing.T) {
	t.Parallel()
	r := NewRuntime(Config{})
	s := r.restored(stored{Session: "worker", Thread: "thread", UpdatedAt: r.cfg.Clock.Now()})
	row := r.restored(s.record()).snapshot()
	if row.Status != proto.StatusOffline || row.Capabilities.StopCause != proto.StopUnknown || row.TurnError != "" {
		t.Fatal("invented a stop outcome for a legacy session")
	}
}

func TestLegacyCompanionKeepsItsRecordedIdleObservation(t *testing.T) {
	t.Parallel()
	r := NewRuntime(Config{})
	s := r.restored(stored{Session: "worker", Thread: "thread", UpdatedAt: r.cfg.Clock.Now(), LastStatus: proto.StatusIdle})
	if row := r.restored(s.record()).snapshot(); row.Status != proto.StatusOffline || row.Capabilities.StopCause != proto.StopIdle || row.TurnError != "" {
		t.Fatalf("legacy idle observation was lost: %+v", row)
	}
}

// A thread whose app-server ended holds no background command: one closed while a command ran counted as busy for good.
func TestAnEndedServerLeavesNoWorkOnItsThreads(t *testing.T) {
	r := NewRuntime(Config{})
	s := r.newSession(Profile{}, "")
	r.sessions[s.row.SessionID] = s
	s.row.SourceThreadID, s.row.Status, s.ready = "thread", proto.StatusIdle, true
	p := &companion{r: r, primary: s, threads: map[string]*companionSession{"thread": s}}
	s.process = p
	s.processIDs["42"] = "item"
	s.row.Background, s.row.BackgroundWorking = []proto.BackgroundTask{{ID: "42", Command: "make watch"}}, true
	s.row.Subagents = []proto.Subagent{{ID: "child", Running: true}}
	now := r.cfg.Clock.Now()
	if !s.busy(now) {
		t.Fatal("a command in the background is no work")
	}
	p.ended(false)
	if s.row.Status != proto.StatusOffline || s.busy(now) {
		t.Fatalf("still busy without a server: %+v", s.row)
	}
	if done := s.row.BackgroundEnded(); len(done) != 1 || done[0].Status != proto.TaskStatusCancelled || done[0].EndedAt == nil {
		t.Fatalf("the command's end is not told: %+v", done)
	}
}
