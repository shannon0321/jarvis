package tasks

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestTaskRetryClaimsOnlyCurrentFailure(t *testing.T) {
	t.Parallel()
	domain := New(Dependencies{})
	failed := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	request := RetryRequest{Todo: "task", Origin: "conversation", StartFailedAt: &failed, FailedAt: failed.Add(-time.Second)}
	if start, action := domain.BeginRetry(request); start != nil || action != RetryAsIs {
		t.Fatalf("stale retry = %v, %v", start, action)
	}
	request.FailedAt = failed
	start, action := domain.BeginRetry(request)
	if start == nil || action != RetryLaunch {
		t.Fatalf("current retry = %v, %v", start, action)
	}
	request.Answer = true
	if current, action := domain.BeginRetry(request); current != nil || action != RetryAnswerNotWaiting {
		t.Fatalf("second answer = %v, %v", current, action)
	}
	domain.FinishStart(request.Todo, start, proto.Session{}, false)
	request.StartFailedAt = nil
	if current, action := domain.BeginRetry(request); current != nil || action != RetryAsIs {
		t.Fatalf("old failure on a reopened task = %v, %v", current, action)
	}
}

type launchFixture struct {
	run     func(context.Context) LaunchResult
	calls   int
	moves   int
	canMove bool
}

func (a *launchFixture) Start(ctx context.Context) LaunchResult {
	a.calls++
	return a.run(ctx)
}

func (a *launchFixture) MoveFlexible(context.Context) bool {
	a.moves++
	return a.canMove
}

func (*launchFixture) Machine() string                { return "device" }
func (*launchFixture) WaitForMachine(context.Context) {}

func TestTaskLaunchHoldsAmbiguousAndGatedStarts(t *testing.T) {
	t.Parallel()
	failure := errors.New("test launch failure")
	for name, result := range map[string]LaunchResult{
		"ambiguous": {Err: failure, Unknown: true},
		"gated":     {Err: failure, NoReplay: true, LinkRecovered: true},
		"queued":    {Err: failure, Parked: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			domain := New(Dependencies{})
			attempt := &launchFixture{canMove: true, run: func(context.Context) LaunchResult { return result }}
			_, cancel, outcome := domain.StartWithRetry(t.Context(), attempt, "task", time.Minute, time.Second)
			if cancel != nil {
				cancel()
				t.Fatal("the start acquired another deadline")
			}
			if attempt.calls != 1 || attempt.moves != 0 || outcome != result {
				t.Fatalf("calls=%d moves=%d outcome=%+v", attempt.calls, attempt.moves, outcome)
			}
		})
	}
}

func TestTaskLaunchReconnectGetsOneFreshDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		domain := New(Dependencies{Logf: t.Logf})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		attempt := &launchFixture{}
		attempt.run = func(ctx context.Context) LaunchResult {
			if attempt.calls == 1 {
				cancel()
				return LaunchResult{Err: errors.New("test link loss"), LinkRecovered: true}
			}
			deadline, ok := ctx.Deadline()
			if ctx.Err() != nil || !ok || time.Until(deadline) != time.Minute {
				t.Fatalf("retry deadline=%v, present=%v, context error=%v", deadline, ok, ctx.Err())
			}
			return LaunchResult{Machine: "device", Session: "session"}
		}
		next, stop, outcome := domain.StartWithRetry(ctx, attempt, "task", time.Minute, time.Second)
		if stop == nil {
			t.Fatal("the recovered start did not return its cancel function")
		}
		defer stop()
		if attempt.calls != 2 || attempt.moves != 0 || outcome.Session != "session" || next.Err() != nil {
			t.Fatalf("calls=%d moves=%d outcome=%+v context error=%v", attempt.calls, attempt.moves, outcome, next.Err())
		}
	})
}
