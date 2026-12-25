package assistant

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

func briefFallbackFacts() *briefFacts {
	now := time.Now().UTC()
	return &briefFacts{At: now, l: i18n.ZhHans, web: testWeb, loc: time.UTC, Changed: map[string]string{}, Asks: map[string]acceptAsk{},
		Directions: []prompts.BriefDirection{{ID: "main", Name: "Main", Owner: true, Open: 1, Link: testWeb + "/persona/main",
			Waits: []prompts.BriefWait{{TodoID: "todo-stopped", Title: "Stopped on quota", Kind: "stalled", Since: now.Add(-time.Hour),
				WaitingOn: "technical", Link: testWeb + "/todos/todo-stopped", Line: "Stopped on quota · stopped for 1 hour"}}}}}
}

func attachBriefFallback(s *Service, session, label string, fallbackOnly bool) {
	s.brief.Start(session, briefFallbackFacts(), label, fallbackOnly)
	s.brief.Attach(session, session)
}

func initBriefFallbackState(s *Service) {
	s.fleet.mu.Lock()
	s.fleet.interactions = map[string]*pending{}
	s.fleet.mu.Unlock()
	todoEdit := s.todos.Edit()
	todoEdit.SetLoaded(true)
	todoEdit.Close()
	s.accept.mu.Lock()
	s.accept.loaded, s.accept.asks = true, map[string]*acceptAsk{}
	s.accept.mu.Unlock()
	s.fleetUp.Store(true)
}

func TestBriefFallbackDeduplicatesOccurrenceAcrossRetryAndRestart(t *testing.T) {
	ctx := context.Background()
	st := &memStore{}
	f := newFakeHub().withMachine()
	s := newServiceOn(t, f, st)
	initBriefFallbackState(s)
	due := time.Date(2026, 11, 18, 9, 0, 0, 0, time.UTC)
	run := schedule.ScheduleRun{ID: "run-first", RefID: "morning", SessionID: "s-morning", Due: due}
	task := schedule.Task{ID: "morning", Title: "Morning briefing", Facts: true}

	attachBriefFallback(s, run.SessionID, task.Title, false)
	s.briefFallback(ctx, run, task)
	waitFor(t, "the first fallback notification", func() bool { return len(f.pushed()) == 1 })
	header := i18n.T(i18n.ZhHans, "assistant-briefing.fallback_header")
	first := f.pushed()[0]
	if !strings.HasPrefix(first.Body, header+"\n") || !strings.Contains(first.Body, "Stopped on quota") ||
		first.ID != "ntf_brief_fallback_"+briefFallbackID(run) {
		t.Fatalf("first fallback = %+v", first)
	}

	run.ID = "run-automatic-retry"
	attachBriefFallback(s, run.SessionID, task.Title, false)
	s.briefFallback(ctx, run, task)
	if got := len(f.pushed()); got != 1 {
		t.Fatalf("automatic retry sent %d notifications, want one", got)
	}

	sc := snapshotSchedule(s, ctx)

	sc.runs = make([]schedule.ScheduleRun, schedule.MaxRuns+10)
	for i := range sc.runs {
		sc.runs[i] = schedule.ScheduleRun{ID: fmt.Sprintf("old-%d", i), RefID: "other", Status: schedule.RunOK, Due: due, StartedAt: due}
	}
	seedSchedule(s, sc)

	s.sched.RecordRun(schedule.ScheduleRun{RefID: "other", Status: schedule.RunOK, Due: due, StartedAt: due})

	restarted := newServiceOn(t, f, st)
	initBriefFallbackState(restarted)
	attachBriefFallback(restarted, run.SessionID, task.Title, false)
	restarted.briefFallback(ctx, run, task)
	if got := len(f.pushed()); got != 1 {
		t.Fatalf("restart and run-history trimming resent the occurrence: %d notifications", got)
	}

	nextDue := run
	nextDue.Due = due.Add(24 * time.Hour)
	attachBriefFallback(restarted, nextDue.SessionID, task.Title, false)
	restarted.briefFallback(ctx, nextDue, task)
	waitFor(t, "the next scheduled occurrence", func() bool { return len(f.pushed()) == 2 })
	otherRoutine := run
	otherRoutine.RefID = "evening"
	otherTask := schedule.Task{ID: "evening", Title: "Evening review", Facts: true}
	attachBriefFallback(restarted, otherRoutine.SessionID, otherTask.Title, false)
	restarted.briefFallback(ctx, otherRoutine, otherTask)
	waitFor(t, "another routine at the same due", func() bool { return len(f.pushed()) == 3 })

	missing := run
	missing.RefID, missing.SessionID = "missing-facts", "s-missing"
	missingTask := schedule.Task{ID: missing.RefID, Title: "Missing facts", Facts: true}
	restarted.briefFallback(ctx, missing, missingTask)
	attachBriefFallback(restarted, missing.SessionID, missingTask.Title, false)
	restarted.briefFallback(ctx, missing, missingTask)
	waitFor(t, "a retry after facts became available", func() bool { return len(f.pushed()) == 4 })

	storeFailure := run
	storeFailure.RefID, storeFailure.SessionID = "store-failure", "s-store-failure"
	storeTask := schedule.Task{ID: storeFailure.RefID, Title: "Store failure", Facts: true}
	attachBriefFallback(restarted, storeFailure.SessionID, storeTask.Title, false)
	st.mu.Lock()
	st.failPut = errors.New("database unavailable")
	st.mu.Unlock()
	restarted.briefFallback(ctx, storeFailure, storeTask)
	if got := len(f.pushed()); got != 4 {
		t.Fatalf("an unremembered fallback went out: %d notifications", got)
	}
	st.mu.Lock()
	st.failPut = nil
	st.mu.Unlock()
	restarted.briefFallback(ctx, storeFailure, storeTask)
	waitFor(t, "the retry after the receipt write recovered", func() bool { return len(f.pushed()) == 5 })

	ordinary := run
	ordinary.RefID, ordinary.SessionID = "ordinary-patrol", "s-ordinary"
	attachBriefFallback(restarted, ordinary.SessionID, "Ordinary patrol", false)
	restarted.briefFallback(ctx, ordinary, schedule.Task{ID: ordinary.RefID, Title: "Ordinary patrol"})
	if got := len(f.pushed()); got != 5 {
		t.Fatalf("an ordinary patrol was rerouted through the briefing fallback: %d", got)
	}
}

func TestBriefNotStartedFallbackDeduplicatesRetryAndRestart(t *testing.T) {
	ctx := context.Background()
	st := &memStore{}
	f := newFakeHub().withMachine()
	f.failAssistant = errors.New("mock launcher unavailable")
	s := newServiceOn(t, f, st)
	initBriefFallbackState(s)
	setSettings(t, s, func(v *Settings) { v.Main = "main" })
	stoppedAt := time.Now().Add(-3 * time.Hour)
	todoEdit := s.todos.Edit()
	todoEdit.Put("todo-stopped", &Todo{ID: "todo-stopped", Origin: "main", Title: "Stopped on quota",
		Agents: []TodoAgent{{MachineID: "server", SessionID: "old-agent", LinkedAt: stoppedAt.Add(-time.Hour), ReleasedAt: &stoppedAt}}})
	todoEdit.Close()
	s.runRetry = 50 * time.Millisecond
	due := time.Date(2026, 11, 18, 9, 0, 0, 0, time.UTC)
	task := schedule.Task{ID: "morning-not-started", Title: "Morning briefing", Prompt: "Give me the briefing", Repeat: schedule.RepeatInterval,
		EveryMinutes: 30, At: time.Now().Add(time.Hour), Enabled: true, MachineID: "server", CreatedBy: "assistant", Facts: true}
	setTasks(s, task)
	if _, err := s.sched.RunTask(task, due, time.Now(), false, false); err == nil {
		t.Fatal("the mock conversation-start failure unexpectedly succeeded")
	}
	waitFor(t, "the not-started fallback", func() bool { return len(f.pushed()) == 1 })
	header := i18n.T(i18n.ZhHans, "assistant-briefing.fallback_header")
	first := f.pushed()[0]
	if !strings.HasPrefix(first.Body, header+"\n") || !strings.Contains(first.Body, "Stopped on quota") || strings.Contains(first.Body, "mock launcher unavailable") {
		t.Fatalf("not-started fallback = %+v", first)
	}
	waitFor(t, "the automatic not-started retry", func() bool {
		s.sched.RunDue(ctx, time.Now())
		sc := snapshotSchedule(s, ctx)

		n := 0
		for _, r := range sc.runs {
			if r.RefID == task.ID && r.Status == schedule.RunFailed {
				n++
			}
		}
		return n >= 2
	})
	if got := len(f.pushed()); got != 1 {
		t.Fatalf("the automatic retry sent %d fallback notifications, want one", got)
	}

	restarted := newServiceOn(t, f, st)
	initBriefFallbackState(restarted)
	if _, err := restarted.sched.RunTask(task, due, time.Now(), false, true); err == nil {
		t.Fatal("the restarted mock conversation-start failure unexpectedly succeeded")
	}
	if got := len(f.pushed()); got != 1 {
		t.Fatalf("a restarted hub resent the occurrence: %d notifications", got)
	}
	sc := snapshotSchedule(restarted, ctx)

	n := 0
	for _, r := range sc.runs {
		if r.RefID == task.ID && r.Status == schedule.RunFailed {
			n++
			if !r.Due.Equal(due) {
				t.Errorf("retry changed scheduled due to %s, want %s", r.Due, due)
			}
		}
	}
	if n != 3 {
		t.Fatalf("failed runs = %d, want first + automatic retry + restarted retry", n)
	}
}

func TestBriefReportFactsAreFallbackOnly(t *testing.T) {
	ctx := context.Background()
	f := newFakeHub().withMachine()
	s := newStorelessService(t, f)
	initBriefFallbackState(s)
	task := schedule.Task{ID: "evening-report", Title: "Evening report", Repeat: schedule.RepeatDaily, Report: true}
	if model := s.briefReportStart(ctx, task, time.Now().UTC()); model != "" {
		t.Fatalf("Report without a north-star store got different model input: %q", model)
	}
	s.briefSent(task.ID, "s-report", false)
	run := s.brief.ForSession("s-report")
	if run == nil || !run.FallbackOnly || run.Facts == nil {
		t.Fatalf("Report has no retained fallback facts: %+v", run)
	}
	if got, claimed := s.briefClaim("s-report", "⏰ Evening report", "report-turn", false); got != nil || claimed {
		t.Fatalf("a successful Report grew a Facts card: %+v (claimed %v)", got, claimed)
	}
	if got := s.briefPush("s-report", i18n.ZhHans, true); got != "" {
		t.Fatalf("a successful Report grew a Facts push: %q", got)
	}
	if got := feedKinds(s, "s-report"); got != "" {
		t.Fatalf("a successful Report grew a normal brief feed: %s", got)
	}

	scheduled := schedule.ScheduleRun{RefID: task.ID, SessionID: "s-report", Due: time.Date(2026, 11, 18, 21, 0, 0, 0, time.UTC)}
	s.briefFallback(ctx, scheduled, task)
	waitFor(t, "the Report fallback", func() bool { return len(f.pushed()) == 1 })
	if body := f.pushed()[0].Body; !strings.HasPrefix(body, i18n.T(i18n.ZhHans, "assistant-briefing.fallback_header")+"\n") {
		t.Fatalf("Report fallback body = %q", body)
	}
}
