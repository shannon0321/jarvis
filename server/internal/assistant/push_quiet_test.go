package assistant

import (
	"context"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// setQuietForTest makes quietModeOn answer on without the store; nil goes back to reading it.
func (s *Service) setQuietForTest(on *bool) {
	s.pushQuiet.mu.Lock()
	s.pushQuiet.force = on
	s.pushQuiet.mu.Unlock()
}

func pushQuietFor(t *testing.T, s *Service, on bool) {
	t.Helper()
	s.setQuietForTest(&on)
	t.Cleanup(func() { s.setQuietForTest(nil) })
}

func TestEscalateLevel(t *testing.T) {
	for why, want := range map[string]string{"irreversible": "P0", "only_owner_knows": "P1", "": "P1"} {
		if got := supervision.EscalationLevel(why == whyIrreversible, false); got != want {
			t.Errorf("%q: %s, want %s", why, got, want)
		}
		if got := supervision.EscalationLevel(why == whyIrreversible, true); got != "P0" {
			t.Errorf("%q urgent: %s", why, got)
		}
	}
}

// With the switch on a supervised task's conclusion (task_review accepted) posts no card or push: the briefing and the
// board keep it.
func TestQuietConclusionPostsNoCard(t *testing.T) {
	s, f, todo := conclusionService(t, false)
	pushQuietFor(t, s, true)
	waitsForReview(t, s, f, todo.ID, "查了，对方接口不对外开放，直连做不了。")
	waitFor(t, "the review state", func() bool { return todoNow(s, todo.ID).Supervision.State == reviewPending })
	reviewTask(t, s, todo.ID, map[string]any{"close": map[string]any{"outcome": "cannot", "why": "对方接口不对外开放"}})
	waitFor(t, "the accepted conclusion", func() bool { a := askOf(s, todo.ID); return a != nil && a.Conclusion && a.NoCard })
	if a := askOf(s, todo.ID); a == nil || !a.Conclusion || !a.NoCard || a.MessageID != "" {
		t.Fatalf("ask %+v", a)
	}
	for _, p := range f.pushed() {
		t.Fatalf("pushed %+v", p)
	}
}

// With the switch on a "Please verify" ask posts no card and keeps waiting on the board and in the briefing.
func TestQuietPleaseVerifyPostsNoCard(t *testing.T) {
	s, f, todo := conclusionService(t, false)
	pushQuietFor(t, s, true)
	s.ownerVerifiesAll = true
	f.judge = `{"changed":"设置里多了开关","link":"https://hub.example.com/settings","how":"打开设置看开关"}`
	agentTurn(s, f, proto.StatusWorking, "", 0)
	deployedTurn(t, s, f)
	waitFor(t, "the ask", func() bool { a := askOf(s, todo.ID); return a != nil && !a.AskedAt.IsZero() })
	waitFor(t, "the cardless ask", func() bool { a := askOf(s, todo.ID); return a != nil && a.NoCard && a.MessageID == "" })
	if a := askOf(s, todo.ID); !a.NoCard || a.MessageID != "" {
		t.Fatalf("ask %+v", a)
	}
	ctx := context.Background()
	if total := len(s.briefFactsAt(ctx, time.Now(), "").Accept); total != 1 {
		t.Fatalf("%d waiting in the briefing, want 1", total)
	}
}

// A task that failed to start from a side conversation is P1 (23:12 ruling): its push names no level, so the hub
// holds it for the briefing with the switch on.
func TestPlanWaitingForStartIsNotP0(t *testing.T) {
	ctx := context.Background()
	s, f := newTaskService(t)
	f.mu.Lock()
	f.hello.Assistant.MachineID = "box"
	f.devices = []Device{{ID: "box", Name: "Workstation", Online: false}}
	f.mu.Unlock()
	setSettings(t, s, func(v *Settings) { v.Main, v.MachineID = "main1", "box" })
	if _, err := s.toolTaskPlan(ctx, "side1", planArgs()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the push", func() bool { return len(f.pushed()) == 1 })
	if p := f.pushed()[0]; p.Level == assistantwire.LevelP0 || p.Kind != assistantwire.NotifyPush {
		t.Fatalf("plan push %+v", p)
	}
}

// The switch is the hub's hello: QuietPush on is on, an older hub that sends nothing is off.
func TestQuietModeFollowsTheHubsHello(t *testing.T) {
	s, f := newTaskService(t)
	ctx := context.Background()
	if s.quietModeOn(ctx) {
		t.Fatal("on without the hub saying so")
	}
	f.mu.Lock()
	f.hello.QuietPush = true
	f.mu.Unlock()
	if !s.quietModeOn(ctx) {
		t.Fatal("off with the hub's switch on")
	}
}

// A reply reminder is keyed by the question it waits on: the same stop of the same agent is one key, a new question
// (a later stop) another, so the hub never takes an agent's second question for a repeat of its first.
func TestReplyReminderKeyedByQuestion(t *testing.T) {
	at := time.Date(2026, 11, 14, 23, 0, 0, 0, time.UTC)
	a := replyRelatedKey(proto.Session{SessionID: "s1", UpdatedAt: at})
	if a != replyRelatedKey(proto.Session{SessionID: "s1", UpdatedAt: at}) {
		t.Fatal("one question, two keys")
	}
	if a == replyRelatedKey(proto.Session{SessionID: "s1", UpdatedAt: at.Add(time.Minute)}) {
		t.Fatal("two questions of one agent share a key")
	}
	if a == replyRelatedKey(proto.Session{SessionID: "s2", UpdatedAt: at}) {
		t.Fatal("two agents share a key")
	}
}
