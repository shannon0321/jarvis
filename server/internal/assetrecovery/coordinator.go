package assetrecovery

import (
	"context"
	"errors"
)

// Operations supplies the native Codex thread calls used by Execute.
type Operations struct {
	Rollback         func(ctx context.Context) error
	StartCleanThread func(ctx context.Context) (string, error)
	SendRetry        func(ctx context.Context, strategy, threadID string) error
}

// Result records how Execute isolated the failed turn and whether the retry started.
type Result struct {
	Strategy    string
	ThreadID    string
	Outcome     string
	RollbackErr error
	Err         error
}

// Execute runs rollback-first isolation with clean-thread fallback, then submits
// the retry turn on the resulting clean thread.
func Execute(ctx context.Context, currentThread string, ops Operations) Result {
	if ctx.Err() != nil {
		return Result{Strategy: StrategyNone, Outcome: OutcomeCancelled, Err: ctx.Err()}
	}
	strategy := StrategyRollback
	targetThread := currentThread
	var rollbackErr error
	if ops.Rollback == nil {
		rollbackErr = errors.New("thread rollback unavailable")
	} else {
		rollbackErr = ops.Rollback(ctx)
	}
	if rollbackErr != nil {
		if ctx.Err() != nil {
			return Result{Strategy: StrategyRollback, Outcome: OutcomeCancelled, RollbackErr: rollbackErr, Err: ctx.Err()}
		}
		strategy = StrategyCleanThread
		if ops.StartCleanThread == nil {
			return Result{Strategy: strategy, Outcome: OutcomeFailed, RollbackErr: rollbackErr, Err: errors.New("clean thread fallback unavailable")}
		}
		newThread, err := ops.StartCleanThread(ctx)
		if err != nil {
			outcome := OutcomeFailed
			if ctx.Err() != nil {
				outcome = OutcomeCancelled
			}
			return Result{Strategy: strategy, Outcome: outcome, RollbackErr: rollbackErr, Err: err}
		}
		targetThread = newThread
	}
	if ctx.Err() != nil {
		return Result{Strategy: strategy, ThreadID: targetThread, Outcome: OutcomeCancelled, RollbackErr: rollbackErr, Err: ctx.Err()}
	}
	if ops.SendRetry == nil {
		return Result{Strategy: strategy, ThreadID: targetThread, Outcome: OutcomeFailed, RollbackErr: rollbackErr, Err: errors.New("retry sender unavailable")}
	}
	if err := ops.SendRetry(ctx, strategy, targetThread); err != nil {
		outcome := OutcomeFailed
		if ctx.Err() != nil {
			outcome = OutcomeCancelled
		}
		return Result{Strategy: strategy, ThreadID: targetThread, Outcome: outcome, RollbackErr: rollbackErr, Err: err}
	}
	return Result{
		Strategy:    strategy,
		ThreadID:    targetThread,
		Outcome:     OutcomeRetrying,
		RollbackErr: rollbackErr,
	}
}
