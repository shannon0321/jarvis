package codex

import (
	"encoding/json"
	"testing"
	"time"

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
}

func TestIdleRetirementProtectsOutstandingWork(t *testing.T) {
	for name, protect := range map[string]func(*Runtime, *companionSession){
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
			s.ready = true
			s.process = &companion{primary: s, threads: map[string]*companionSession{"thread": s}}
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
	if !r.reserveIdleLocked(first) {
		t.Fatal("not reserved")
	}
	app.event(Message{Method: "turn/started", Params: json.RawMessage(`{"threadId":"thread","turn":{"id":"late"}}`)})
	app.ended()
	if first.turn != "" || first.row.Status != proto.StatusOffline {
		t.Fatal("retired server updated the session")
	}
}

func TestCompanionExitKeepsTheLastTurnOutcomeAcrossHandover(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, status, turn, failure string
		cause                       proto.StopCause
	}{
		{"idle", proto.StatusIdle, "", "", proto.StopIdle},
		{"done", proto.StatusDone, "", "", proto.StopIdle},
		{"killed", proto.StatusWorking, "running", "", proto.StopUnknown},
		{"awaiting input", proto.StatusBlocked, "running", "", proto.StopUnknown},
		{"failed before retirement", proto.StatusIdle, "", "turn failed", proto.StopUnknown},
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
			p.ended()
			for _, row := range []proto.Session{s.snapshot(), r.restored(before).snapshot(), r.restored(s.record()).snapshot()} {
				if row.Status != proto.StatusOffline || row.Capabilities.StopCause != tc.cause ||
					(row.TurnError != "") != (tc.cause == proto.StopUnknown) || tc.failure != "" && row.TurnError != tc.failure {
					t.Fatalf("exit: %s, cause %q, error %q", row.Status, row.Capabilities.StopCause, row.TurnError)
				}
			}
			if !r.quietLocked(s) {
				t.Fatal("dead process pinned its runner")
			}
		})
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
	p.ended()
	if s.row.Status != proto.StatusOffline || s.busy(now) {
		t.Fatalf("still busy without a server: %+v", s.row)
	}
	if done := s.row.BackgroundEnded(); len(done) != 1 || done[0].Status != proto.TaskStatusCancelled || done[0].EndedAt == nil {
		t.Fatalf("the command's end is not told: %+v", done)
	}
}
