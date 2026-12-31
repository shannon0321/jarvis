package rollover

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// watchingHost records whether main is handing over at each step of a handover.
type watchingHost struct {
	writingHost
	d      *Domain
	during []bool
}

func (h *watchingHost) look() { h.during = append(h.during, h.d.HandingOver("main")) }

func (h *watchingHost) RequestBrief(ctx context.Context, target SessionTarget, id string) error {
	h.look()
	return h.writingHost.RequestBrief(ctx, target, id)
}

func (h *watchingHost) CreateAndSwitchMain(ctx context.Context, req CutoverRequest) (CutoverResult, error) {
	h.look()
	if _, bounded := ctx.Deadline(); !bounded {
		return CutoverResult{}, errors.New("a switch without a deadline")
	}
	return h.writingHost.CreateAndSwitchMain(ctx, req)
}

func newWatched(clock Clock, store AttemptStore) *watchingHost {
	h := &watchingHost{writingHost: writingHost{fakeHost: &fakeHost{hasMain: true, main: SessionTarget{
		MachineID: "box", SessionID: "main", ContextWindow: 200000, ContextTokens: 160000, Status: proto.StatusIdle}}}}
	h.d = New(Dependencies{Host: h, Clock: clock, Store: store})
	return h
}

func TestHandingOverFromTheBriefRequestToTheSwitch(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newWatched(nil, newMemSeedStore())
		if h.d.HandingOver("main") {
			t.Fatal("handing over before any rollover")
		}
		h.d.OnTurnEnded(t.Context(), "box", "main")
		if !h.d.HandingOver("main") || h.d.HandingOver("other") {
			t.Fatal("the brief is being written: only main hands over")
		}
		if _, err := h.d.RequestRollover(t.Context(), "box", "main", Request{HandoffBrief: HandoffBrief{Notes: "Check."}}); err != nil {
			t.Fatal(err)
		}
		if !h.d.HandingOver("main") {
			t.Fatal("the brief is saved and the turn still runs")
		}
		if out := h.d.OnTurnEnded(t.Context(), "box", "main"); !out.Executed || out.Failed {
			t.Fatalf("switch: %+v", out)
		}
		if len(h.during) != 2 || !h.during[0] || !h.during[1] || h.d.HandingOver("main") {
			t.Fatalf("during the request and the switch: %v; after: %v", h.during, h.d.HandingOver("main"))
		}
	})
}

func TestDeferralDoesNotSpendTheSwitchFailureRetry(t *testing.T) {
	t.Parallel()
	clock := newFakeClock()
	h := newWatched(clock, newMemSeedStore())
	h.d.OnTurnEnded(t.Context(), "box", "main")
	if _, err := h.d.RequestRollover(t.Context(), "box", "main", Request{HandoffBrief: HandoffBrief{Notes: "Check."}}); err != nil {
		t.Fatal(err)
	}
	clock.Advance(time.Minute)
	h.cutoverErr = &rpc.Error{Code: assistantwire.CodeConversationBusy}
	h.d.OnTurnEnded(t.Context(), "box", "main")
	h.cutoverErr = errors.New("connection lost")
	h.d.OnTurnEnded(t.Context(), "box", "main")
	if p := h.d.State().Pending; p == nil || !p.RetryAt.Equal(clock.Now().Add(cooldown)) {
		t.Fatalf("busy admission spent the failure retry: %+v", p)
	}
	clock.Advance(cooldown)
	h.d.OnTurnEnded(t.Context(), "box", "main")
	if h.d.State().Pending != nil {
		t.Fatal("another failure retried without a bound")
	}
}

func TestHandingOverEndsWithoutASwitch(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(*testing.T, *watchingHost, *fakeClock){
		"refused brief request": func(t *testing.T, h *watchingHost, _ *fakeClock) {
			h.refuse = &rpc.Error{Code: assistantwire.CodeConversationBusy}
			h.d.OnTurnEnded(t.Context(), "box", "main")
		},
		"deferred for a turn under way": func(t *testing.T, h *watchingHost, _ *fakeClock) {
			h.cutoverErr = &rpc.Error{Code: assistantwire.CodeConversationBusy}
			h.d.OnTurnEnded(t.Context(), "box", "main")
			h.d.RequestRollover(t.Context(), "box", "main", Request{HandoffBrief: HandoffBrief{Notes: "Check."}})
			h.d.OnTurnEnded(t.Context(), "box", "main")
		},
		"failed switch to be retried, then failed for good": func(t *testing.T, h *watchingHost, clock *fakeClock) {
			h.cutoverErr = errors.New("no computer")
			h.d.OnTurnEnded(t.Context(), "box", "main")
			h.d.RequestRollover(t.Context(), "box", "main", Request{HandoffBrief: HandoffBrief{Notes: "Check."}})
			h.d.OnTurnEnded(t.Context(), "box", "main")
			if p := h.d.State().Pending; p == nil || p.RetryAt.IsZero() || h.d.HandingOver("main") {
				t.Fatalf("waiting for the retry: %+v", p)
			}
			clock.Advance(cooldown)
			h.d.OnTurnEnded(t.Context(), "box", "main")
			if h.d.State().Pending != nil || len(h.cutovers) != 2 || !h.during[len(h.during)-1] {
				t.Fatalf("retry: %d switches, %v", len(h.cutovers), h.during)
			}
		},
		"a turn that never ends": func(t *testing.T, h *watchingHost, clock *fakeClock) {
			h.d.OnTurnEnded(t.Context(), "box", "main")
			clock.Advance(handoverMost - time.Second)
			if !h.d.HandingOver("main") {
				t.Fatal("over too soon")
			}
			clock.Advance(time.Second)
		},
		"a turn that never ends, after a manager restart": func(t *testing.T, h *watchingHost, clock *fakeClock) {
			h.d.OnTurnEnded(t.Context(), "box", "main")
			h.d.stopBriefTimerLocked()
			h.d = New(Dependencies{Host: h, Clock: clock, Store: h.d.store})
			if !h.d.HandingOver("main") {
				t.Fatal("a restored request hands over")
			}
			clock.Advance(handoverMost)
		},
		"a rollover main asked for, whose turn never ends": func(t *testing.T, h *watchingHost, clock *fakeClock) {
			h.main.ContextTokens = 1000
			if _, err := h.d.RequestRollover(t.Context(), "box", "main", Request{Reason: "aging"}); err != nil {
				t.Fatal(err)
			}
			if !h.d.HandingOver("main") {
				t.Fatal("asked for, not yet switched")
			}
			clock.Advance(handoverMost)
		},
	} {
		t.Run(name, func(t *testing.T) {
			clock := newFakeClock()
			h := newWatched(clock, newMemSeedStore())
			end(t, h, clock)
			if h.d.HandingOver("main") {
				t.Fatalf("still handing over: %+v", h.d.State().Pending)
			}
			h.d.stopBriefTimerLocked()
		})
	}
}
