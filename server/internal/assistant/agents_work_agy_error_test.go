package assistant

import (
	"context"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func agyFailedTurn(id, errText, kind, code string) proto.Session {
	c := apiErrorTurn(id, errText)
	c.Agent = "agy"
	c.AgentLabel = "Antigravity"
	c.Model = "example-model"
	c.TurnErrorKind = kind
	c.TurnErrorCode = code
	return c
}

func TestModelFailuresDoNotCreateManagerWakes(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  string
		kind string
		code string
	}{
		{"unavailable 503", "UNAVAILABLE: HTTP 503 Service Unavailable", proto.TurnErrorTransient, "agy_turn_failed"},
		{"deadline exceeded", "DEADLINE_EXCEEDED: context deadline exceeded", "", "agy_turn_failed"},
		{"internal error", "INTERNAL: internal server error", "", "agy_turn_failed"},
		{"legacy opaque fallback", i18n.T(i18n.ZhHans, "rpc-errors.agy_turn_failed"), "", "agy_turn_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f := workService(t)
			ctx := context.Background()
			c := agyFailedTurn("s1", tc.err, tc.kind, tc.code)
			f.setSessions("box", c)
			triage(t, s, "s1")

			e := entryOf(t, s, "s1")
			if e.Work.On != proto.WaitTransient || e.WakeAt != nil || len(s.workCards()) != 0 {
				t.Fatalf("transient failure created a manager action: entry=%+v cards=%+v", e, s.workCards())
			}
			s.workTick(ctx, time.Now().Add(time.Hour))
			if got := f.sentToAgents(); len(got) != 0 {
				t.Fatalf("manager continued the turn: %v", got)
			}
		})
	}
}

func TestNonTransientErrorDoesNotAutoRetryOrOpenSyntheticCard(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  string
		kind string
	}{
		{"privacy compliance 409", "HTTP 409: Blocked by privacy compliance check", proto.TurnErrorUser},
		{"unauthenticated", "UNAUTHENTICATED: OAuth token expired", proto.TurnErrorUser},
		{"usage limit without reset", "Individual quota reached (RESOURCE_EXHAUSTED)", proto.TurnErrorUsageLimit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f := workService(t)
			c := agyFailedTurn("s1", tc.err, tc.kind, "agy_turn_failed")
			f.setSessions("box", c)
			triage(t, s, "s1")

			e := entryOf(t, s, "s1")
			cards := s.workCards()
			if e.WakeAt != nil || e.Work.On != proto.WaitUser || len(cards) != 0 {
				t.Fatalf("non-transient error should pause without auto-retry or synthetic card: entry=%+v cards=%+v", e, cards)
			}
		})
	}
}

func TestSupervisedModelErrorDoesNotOpenSyntheticCard(t *testing.T) {
	ft := newFleetTestNoStore(t)
	s := ft.s
	s.work.switches = &TriageSwitches{Enabled: true, AutoContinue: true, Wake: true, Decide: true}
	putTodo(s, Todo{
		ID:          "todo_sup",
		Title:       "Supervised task",
		Supervision: &Supervision{Supervisor: "conv-sup"},
		Agents:      []TodoAgent{{MachineID: "mac", SessionID: "s1"}},
	})
	c := agyFailedTurn("s1", "HTTP 409: Blocked by privacy compliance check", proto.TurnErrorUser, "agy_turn_failed")
	c.MachineID = "mac"
	ft.d.setSessions("mac", []proto.Session{c})

	ctx := context.Background()
	s.triageTurn(ctx, s.newWorkView(ctx), "mac", c)
	if cards := s.workCards(); len(cards) != 0 {
		t.Fatalf("expected 0 synthetic cards, got %+v", cards)
	}
}

func TestLegacyModelErrorCardLabelsStillResolveCleanly(t *testing.T) {
	for _, tc := range []struct {
		name     string
		label    string
		wantSent bool
		wantLine string
	}{
		{"zh legacy handled", answerHandled, true, ""},
		{"en legacy handled", "Fixed, go on", true, ""},
		{"zh legacy skip", answerSkip, false, "你说先不管"},
		{"en legacy skip", "Leave it", false, "你说先不管"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f := workService(t)
			c := agyFailedTurn("s1", "HTTP 401: Unauthorized", proto.TurnErrorUser, "agy_turn_failed")
			f.setSessions("box", c)
			triage(t, s, "s1")
			e := entryOf(t, s, "s1")
			id := s.openCard("box", c, e.Work)
			e.InteractionID, e.Work.InteractionID = id, id
			s.putWork(context.Background(), e)
			card := s.workCards()[0]
			q := card.Questions[0].Question
			answerCard(t, s, card.ID, proto.Resolution{Answers: map[string]string{q: tc.label}})
			got := f.sentToAgents()
			if tc.wantSent {
				if len(got) != 1 || got[0] != "s1: Continue" {
					t.Fatalf("legacy label %q sent = %v", tc.label, got)
				}
			} else {
				e := entryOf(t, s, "s1")
				if len(got) != 0 || !e.Work.Deferred || e.Work.Line != tc.wantLine {
					t.Fatalf("legacy skip %q: sent=%v entry=%+v", tc.label, got, e)
				}
			}
		})
	}
}
