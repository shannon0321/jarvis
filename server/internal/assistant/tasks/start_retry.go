package tasks

import (
	"context"
	"errors"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// RetryRequest describes the current task and the failed start the caller saw.
type RetryRequest struct {
	Todo, Origin     string
	DoneAt           *time.Time
	StartFailedAt    *time.Time // nil unless its start failed
	FailedAt         time.Time  // the failure the caller saw; zero: whichever is current
	Answer, Launcher bool
}

type RetryAction uint8

const (
	RetryLaunch RetryAction = iota
	RetryAsIs
	RetryContinue
	RetryForbidden
	RetryAnswerNotWaiting
)

// BeginRetry admits one launch for a retryable failure. A stale request returns
// the current task without acquiring a claim or resuming its agent.
func (d *Domain) BeginRetry(r RetryRequest) (*Start, RetryAction) {
	if r.Origin == "" {
		return nil, RetryForbidden
	}
	if !r.FailedAt.IsZero() && (r.StartFailedAt == nil || !r.StartFailedAt.Equal(r.FailedAt)) {
		return nil, RetryAsIs
	}
	if r.DoneAt == nil && r.StartFailedAt == nil {
		switch {
		case r.Answer:
			return nil, RetryAnswerNotWaiting
		case r.Launcher:
			return nil, RetryAsIs
		default:
			return nil, RetryContinue
		}
	}
	var busy bool
	if r.StartFailedAt != nil {
		if start, claimed := d.ClaimStart(r.Todo); claimed {
			return start, RetryLaunch
		}
		busy = true
	} else {
		_, busy = d.StartStatus(r.Todo)
	}
	switch {
	case r.Answer:
		return nil, RetryAnswerNotWaiting
	case busy:
		return nil, RetryAsIs
	default:
		return nil, RetryForbidden
	}
}

// LaunchResult describes what the first start proved about delivery. A
// reconnect without the agent is a stronger observation than transport loss.
type LaunchResult struct {
	Machine, Session string
	Err              error
	NoReplay         bool
	LinkRecovered    bool
	Unknown          bool
	Parked           bool
	Offline          bool
}

type LaunchAttempt interface {
	Start(context.Context) LaunchResult
	MoveFlexible(context.Context) bool
	Machine() string
	WaitForMachine(context.Context)
}

// StartWithRetry permits one additional launch under an observed safe
// outcome. The caller owns its original deadline and any renewed deadline
// returned after a confirmed reconnect.
func (d *Domain) StartWithRetry(ctx context.Context, attempt LaunchAttempt, todo string, timeout, delay time.Duration) (context.Context, context.CancelFunc, LaunchResult) {
	result := attempt.Start(ctx)
	if result.NoReplay || result.Err == nil {
		return ctx, nil, result
	}
	if result.LinkRecovered {
		d.logf("task %s: start: %v; the link to %s dropped and came back without the agent; starting once more", todo, result.Err, attempt.Machine())
		recovered, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
		return recovered, cancel, attempt.Start(recovered)
	}
	if ctx.Err() != nil || result.Parked || result.Unknown {
		return ctx, nil, result
	}
	if !TransientStartError(result.Err) && !attempt.MoveFlexible(ctx) {
		return ctx, nil, result
	}
	if result.Offline {
		d.logf("task %s: start: %v; retrying once %s is back", todo, result.Err, attempt.Machine())
	} else {
		d.logf("task %s: start: %v; retrying", todo, result.Err)
	}
	if !waitFor(ctx, delay) {
		return ctx, nil, result
	}
	if result.Offline {
		attempt.WaitForMachine(ctx)
		if ctx.Err() != nil {
			return ctx, nil, result
		}
	}
	return ctx, nil, attempt.Start(ctx)
}

func TransientStartError(err error) bool {
	var remote *rpc.Error
	return errors.Is(err, rpc.ErrClosed) || errors.Is(err, apierr.ErrOffline) ||
		errors.As(err, &remote) && (remote.Message == rpc.ErrClosed.Error() || remote.Code == proto.CodeTerminalNotReady)
}

func waitFor(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// AdoptionWindow bounds the inventory reads used to reconcile a possible start.
type AdoptionWindow struct {
	Minimum, Poll, Final time.Duration
	Until                time.Time
}

// ReconcileStart observes an existing session after a launch with a missing reply.
func (d *Domain) ReconcileStart(ctx context.Context, window AdoptionWindow, lookup func(context.Context) (proto.Session, bool)) (proto.Session, bool) {
	wait := max(window.Minimum, window.Until.Sub(d.now()))
	poll, cancel := context.WithTimeout(context.WithoutCancel(ctx), wait)
	defer cancel()
	for {
		if session, ok := lookup(poll); ok {
			return session, true
		}
		if poll.Err() != nil || !waitFor(poll, window.Poll) {
			break
		}
	}
	if window.Until.IsZero() {
		return proto.Session{}, false
	}
	// A final bounded lookup after the deadline can see a launch missed by the last in-budget read.
	final, finish := context.WithTimeout(context.WithoutCancel(ctx), window.Final)
	defer finish()
	return lookup(final)
}
