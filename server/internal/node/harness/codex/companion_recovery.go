package codex

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assetrecovery"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const restrictedRecoveryStepTimeout = 30 * time.Second

type activeRecovery struct {
	ctx           context.Context
	cancel        context.CancelFunc
	failedTurn    string
	originalError string
	decision      assetrecovery.Decision
}

type recoverySnapshot struct {
	binding    *proto.LaunchBinding
	sessionID  string
	launcher   string
	threadID   string
	cwd        string
	model      string
	effort     string
	tier       string
	mode       string
	turns      []string
	images     []proto.Image
	failedTurn string
	attempt    int
	maxRetries int
	entities   []string
}

func (r *Runtime) resolveRestrictedMatcher(launcher string, override *launchpolicy.RestrictedAssetRecovery) *assetrecovery.Matcher {
	if override != nil {
		matcher, err := assetrecovery.Compile(*override)
		if err != nil {
			r.logf("%s: restricted asset recovery disabled for launcher %q: %v", r.cfg.Dialect, launcher, err)
			return nil
		}
		return matcher
	}
	if r.cfg.ResolveRestrictedAssetRecovery == nil {
		return nil
	}
	cfg, ok, err := r.cfg.ResolveRestrictedAssetRecovery(launcher)
	if err != nil {
		r.logf("%s: restricted asset recovery disabled for launcher %q: %v", r.cfg.Dialect, launcher, err)
		return nil
	}
	if !ok {
		return nil
	}
	matcher, err := assetrecovery.Compile(cfg)
	if err != nil {
		r.logf("%s: restricted asset recovery disabled for launcher %q: %v", r.cfg.Dialect, launcher, err)
		return nil
	}
	return matcher
}

func (r *Runtime) logf(format string, args ...any) {
	if r.cfg.Logf != nil {
		r.cfg.Logf(format, args...)
	}
}

func (r *Runtime) reportRestrictedAssetEvent(ev assetrecovery.Event) {
	if r.cfg.OnRestrictedAssetRecovery != nil {
		r.cfg.OnRestrictedAssetRecovery(ev)
	}
}

func (r *Runtime) runRestrictedAssetRecovery(ctx context.Context, s *companionSession, app *companion, rec *activeRecovery) {
	defer rec.cancel()
	s.op.Lock()
	defer s.op.Unlock()

	r.mu.Lock()
	if s.recovery != rec || s.process != app || s.row.Status == proto.StatusOffline || s.row.Archived {
		if s.recovery == rec {
			s.recovery = nil
		}
		r.mu.Unlock()
		return
	}
	snap := recoverySnapshot{
		binding:    contextpolicy.Binding(s.row),
		sessionID:  s.row.SessionID,
		launcher:   s.row.Launcher,
		threadID:   s.row.SourceThreadID,
		cwd:        s.row.Cwd,
		model:      s.row.Model,
		effort:     s.row.Effort,
		tier:       s.row.ServiceTier,
		mode:       s.row.PermissionMode,
		turns:      slices.Clone(s.turns),
		images:     s.restrictedState.ActiveImages(),
		failedTurn: rec.failedTurn,
		attempt:    rec.decision.Attempt,
		maxRetries: rec.decision.MaxRetries,
		entities:   slices.Clone(rec.decision.Entities),
	}
	r.mu.Unlock()

	r.logf("%s: session %s: restricted asset policy rejection matched (attempt %d/%d, entities=%d); attempting thread rollback",
		r.cfg.Dialect, snap.sessionID, snap.attempt, snap.maxRetries, len(snap.entities))

	result := assetrecovery.Execute(ctx, snap.threadID, assetrecovery.Operations{
		Rollback: func(opCtx context.Context) error {
			err := r.rollbackFailedTurn(opCtx, s, app, rec, snap)
			if err != nil && opCtx.Err() == nil {
				r.logf("%s: session %s: thread rollback unavailable (%v); falling back to clean thread on same model",
					r.cfg.Dialect, snap.sessionID, err)
			}
			return err
		},
		StartCleanThread: func(opCtx context.Context) (string, error) {
			return r.startCleanRecoveryThread(opCtx, s, app, rec, snap)
		},
		SendRetry: func(opCtx context.Context, strategy, threadID string) error {
			return r.sendRecoveryTurn(opCtx, s, app, rec, snap, strategy, threadID)
		},
	})

	event := assetrecovery.Event{
		SessionID:   snap.sessionID,
		Launcher:    snap.launcher,
		Model:       snap.model,
		Effort:      snap.effort,
		ThreadID:    snap.threadID,
		FailedTurn:  snap.failedTurn,
		Strategy:    result.Strategy,
		Outcome:     result.Outcome,
		Attempt:     snap.attempt,
		MaxRetries:  snap.maxRetries,
		EntityCount: len(snap.entities),
	}
	if result.Strategy == assetrecovery.StrategyCleanThread && result.ThreadID != "" {
		event.NewThreadID = result.ThreadID
	}
	if result.Outcome == assetrecovery.OutcomeRetrying {
		r.logf("%s: session %s: restricted asset recovery retrying via %s (attempt %d/%d, entities=%d)",
			r.cfg.Dialect, snap.sessionID, result.Strategy, snap.attempt, snap.maxRetries, len(snap.entities))
		r.reportRestrictedAssetEvent(event)
		return
	}

	if result.Err != nil {
		event.Reason = result.Err.Error()
	}
	r.finishFailedRecovery(s, rec, result.Strategy, result.Outcome, result.Err)
	r.reportRestrictedAssetEvent(event)
}

func (r *Runtime) rollbackFailedTurn(ctx context.Context, s *companionSession, app *companion, rec *activeRecovery, snap recoverySnapshot) error {
	stepCtx, cancel := context.WithTimeout(ctx, restrictedRecoveryStepTimeout)
	defer cancel()
	var response threadReply
	if err := app.wire.Call(stepCtx, "thread/rollback", map[string]any{"threadId": snap.threadID, "numTurns": 1}, &response); err != nil {
		return err
	}
	if response.Thread.ID == snap.threadID && (response.TurnsCursor != "" || len(snap.turns) > 1 && len(response.Thread.Turns) == 0) {
		if loaded, err := app.loadTurns(stepCtx, snap.threadID); err == nil {
			response.Thread.Turns = loaded
		}
	}
	retainedIDs := make([]string, 0, len(response.Thread.Turns))
	for _, turn := range response.Thread.Turns {
		retainedIDs = append(retainedIDs, turn.ID)
	}
	if !assetrecovery.RollbackValid(snap.threadID, response.Thread.ID, snap.failedTurn, snap.turns, retainedIDs) {
		return errors.New("invalid rollback response")
	}
	history := r.projectHistory(response.Thread.Turns)
	r.mu.Lock()
	if s.recovery != rec || ctx.Err() != nil || s.row.Status == proto.StatusOffline {
		r.mu.Unlock()
		return cmp.Or(ctx.Err(), context.Canceled)
	}
	unknown := app.restoreLocked(s, history)
	r.upsertLocked(s, -1, assetrecovery.NoticeItem(r.cfg.Clock.Now(), r.cfg.Dialect, assetrecovery.StrategyRollback, snap.attempt, snap.maxRetries, len(snap.entities)))
	r.keepLocked()
	r.publishLocked()
	r.mu.Unlock()
	for _, item := range unknown {
		r.unhandled(s, "thread/rollback", item.Type, "unknown_or_malformed_item")
	}
	return nil
}

func (r *Runtime) startCleanRecoveryThread(ctx context.Context, s *companionSession, app *companion, rec *activeRecovery, snap recoverySnapshot) (string, error) {
	r.mu.Lock()
	if s.recovery != rec || ctx.Err() != nil || s.row.Status == proto.StatusOffline {
		r.mu.Unlock()
		return "", cmp.Or(ctx.Err(), context.Canceled)
	}
	s.rebuildingThread = true
	r.mu.Unlock()

	params := map[string]any{}
	if snap.cwd != "" {
		params["cwd"] = snap.cwd
	}
	if snap.model != "" {
		params["model"] = snap.model
	}
	if snap.tier != "" {
		params["serviceTier"] = snap.tier
	}
	if snap.mode != "" {
		approval, sandbox := nativePolicy(snap.mode)
		params["approvalPolicy"], params["sandbox"] = approval, sandbox
	}
	config, err := ThreadContextConfig(snap.binding, snap.effort)
	if err != nil {
		r.mu.Lock()
		s.rebuildingThread = false
		r.mu.Unlock()
		return "", err
	}
	if len(config) > 0 {
		params["config"] = config
	}

	stepCtx, cancel := context.WithTimeout(ctx, restrictedRecoveryStepTimeout)
	defer cancel()
	var started threadReply
	err = app.wire.Call(stepCtx, "thread/start", params, &started)
	var contextConfig ThreadContext
	if err == nil && started.Thread.ID != "" {
		contextConfig = app.contextSource.ReadThreadContext(stepCtx, app.wire.Call, cmp.Or(started.Thread.Cwd, snap.cwd), config)
	}

	history := r.projectHistory(started.Thread.Turns)
	r.mu.Lock()
	s.rebuildingThread = false
	if err != nil || started.Thread.ID == "" || started.Thread.ID == snap.threadID {
		if s.row.SourceThreadID != snap.threadID && s.row.SourceThreadID != "" {
			delete(app.threads, s.row.SourceThreadID)
		}
		s.row.SourceThreadID = snap.threadID
		app.threads[snap.threadID] = s
		r.mu.Unlock()
		if err != nil {
			return "", err
		}
		return "", errors.New("invalid clean recovery thread response")
	}
	if s.recovery != rec || ctx.Err() != nil || s.row.Status == proto.StatusOffline {
		delete(app.threads, started.Thread.ID)
		s.row.SourceThreadID = snap.threadID
		app.threads[snap.threadID] = s
		r.mu.Unlock()
		return "", cmp.Or(ctx.Err(), context.Canceled)
	}
	delete(app.threads, snap.threadID)
	app.threads[started.Thread.ID] = s
	s.row.SourceThreadID = started.Thread.ID
	s.contextEvents, s.usageTotal = ContextEvents{}, 0
	s.threadPermission = threadPermission(started)
	if snap.model != "" {
		s.row.Model = snap.model
	} else {
		s.row.Model = cmp.Or(started.Model, started.Thread.Model)
	}
	s.contextConfig = contextConfig
	contextConfig.Start(&s.row, started.Thread.ID, snap.binding)
	if snap.effort != "" {
		s.row.Effort = snap.effort
	} else {
		s.row.Effort = started.Effort
	}
	unknown := app.restoreLocked(s, history)
	r.upsertLocked(s, -1, assetrecovery.NoticeItem(r.cfg.Clock.Now(), r.cfg.Dialect, assetrecovery.StrategyCleanThread, snap.attempt, snap.maxRetries, len(snap.entities)))
	r.keepLocked()
	r.publishLocked()
	r.mu.Unlock()
	for _, item := range unknown {
		r.unhandled(s, "thread/start", item.Type, "unknown_or_malformed_item")
	}
	return started.Thread.ID, nil
}

func (r *Runtime) sendRecoveryTurn(ctx context.Context, s *companionSession, app *companion, rec *activeRecovery, snap recoverySnapshot, strategy, threadID string) error {
	r.mu.Lock()
	if s.recovery != rec || ctx.Err() != nil || s.row.Status == proto.StatusOffline {
		r.mu.Unlock()
		return cmp.Or(ctx.Err(), context.Canceled)
	}
	prompt := s.restrictedState.BuildRetryPrompt(strategy == assetrecovery.StrategyCleanThread, snap.entities)
	last := s.lastTurn
	r.mu.Unlock()

	input := make([]map[string]any, 0, 1+len(snap.images))
	input = append(input, map[string]any{"type": "text", "text": prompt, "text_elements": []any{}})
	for _, image := range snap.images {
		if image.Data != "" && strings.HasPrefix(image.Mime, "image/") {
			input = append(input, map[string]any{"type": "image", "url": "data:" + image.Mime + ";base64," + image.Data})
		}
	}
	params := map[string]any{"threadId": threadID, "input": input}
	if r.engine.AppServer.TurnPolicy && snap.mode != "" {
		setTurnPolicy(params, snap.mode)
	}
	if snap.effort != "" {
		params["effort"] = snap.effort
	}
	if snap.model != "" {
		params["model"] = snap.model
	}

	stepCtx, cancel := context.WithTimeout(ctx, restrictedRecoveryStepTimeout)
	defer cancel()
	var reply turnStartReply
	if err := app.wire.Call(stepCtx, "turn/start", params, &reply); err != nil {
		return err
	}

	r.mu.Lock()
	if s.recovery == rec {
		s.recovery = nil
	}
	cancelled := ctx.Err() != nil || s.row.Status == proto.StatusOffline
	id := reply.Turn.ID
	if !cancelled && id != "" && !s.interrupted[id] {
		if s.turn == "" && s.lastTurn == last {
			s.startForegroundTurn(id)
			s.row.SetTurnPhase(proto.TurnPhaseSubmitting, "")
		}
		if s.turn == id {
			s.permissionTurn = id
			s.activePermission = snap.mode
			if !r.engine.AppServer.TurnPolicy {
				s.activePermission = s.threadPermission
			}
		}
		s.applyModel(cmp.Or(snap.model, reply.Model))
		if snap.effort != "" {
			s.row.Effort = snap.effort
		} else if reply.Effort != "" {
			s.row.Effort = reply.Effort
		}
		r.keepLocked()
		r.publishLocked()
	}
	r.mu.Unlock()
	if cancelled {
		if id != "" && app.ctx.Err() == nil {
			stopCtx, stopCancel := context.WithTimeout(app.ctx, 5*time.Second)
			_ = app.wire.Call(stopCtx, "turn/interrupt", map[string]string{"threadId": threadID, "turnId": id}, nil)
			stopCancel()
		}
		return cmp.Or(ctx.Err(), context.Canceled)
	}
	return nil
}

func (r *Runtime) finishFailedRecovery(s *companionSession, rec *activeRecovery, strategy, outcome string, err error) {
	r.mu.Lock()
	stillOwned := s.recovery == rec
	if stillOwned {
		s.recovery = nil
	}
	if stillOwned && outcome != assetrecovery.OutcomeCancelled && s.row.Status != proto.StatusOffline {
		s.turn = ""
		s.row.Status = proto.StatusIdle
		s.row.TurnError = rec.originalError
		s.row.SetStartPhase("")
		s.row.SetTurnPhase("", "")
		s.toolsOver()
		if strategy != assetrecovery.StrategyNone && rec.originalError != "" {
			r.upsertLocked(s, -1, proto.Item{
				TS:   r.cfg.Clock.Now().UTC(),
				Role: "system",
				Kind: proto.KindNotice,
				Text: rec.originalError,
				Facets: &proto.ItemFacets{
					TurnID: rec.failedTurn,
					Notice: &proto.NoticeFacet{Code: proto.NoticeCodeRuntimeError, Severity: proto.NoticeSeverityError},
				},
			})
		}
		if s.liveTurn.Turn > 0 {
			r.notify(proto.EventTurnEnded, proto.TurnBoundary{SessionID: s.row.SessionID, Turn: s.liveTurn.Turn})
		}
		r.keepLocked()
		r.publishLocked()
	}
	sessionID := s.row.SessionID
	r.mu.Unlock()
	if outcome != assetrecovery.OutcomeCancelled {
		r.logf("%s: session %s: restricted asset recovery failed (%v); surfacing original turn error", r.cfg.Dialect, sessionID, err)
	}
}
