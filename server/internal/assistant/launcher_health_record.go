package assistant

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/assistant/usagelimit"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// launcherSetupChanged: a save of a managed launcher changed what decides whether its requests get through (its key,
// gateway, auth, model, headers, environment or the computer it sends through), so how it failed before says nothing
// of it now.
func launcherSetupChanged(old, saved storedLauncher) bool {
	return old.KeySealed != saved.KeySealed || old.BaseURL != saved.BaseURL || old.Auth != saved.Auth || old.Model != saved.Model ||
		old.HeadersSealed != saved.HeadersSealed || old.EnvSealed != saved.EnvSealed || old.ViaMachine != saved.ViaMachine
}

// launcherLimitTurnSettled is launcherLimitTurnEnded once the turn stayed still: after its sleep, or afterSettle's
// timer.
func (s *Service) launcherLimitTurnSettled(ctx context.Context, machine, sid string) {
	// As the node lists it, when the fleet is here: the fields below are the node's, and the decorated copy
	// session.get answers with costs a pass over the machine's whole list.
	sess, ok := s.nodeSession(machine, sid)
	if !s.fleetOn() {
		sess, ok = s.session(ctx, machine, sid)
	}
	if !ok || sess.Launcher == "" {
		return
	}
	lim := limitOfTurn(sess)
	reset, _ := usagelimit.Reset(lim)
	s.catalog.ObserveLimit(ctx, machine, sess.Launcher, lim, reset)
}

// limitOfTurn is sess's latest turn error decorated with what it says of a usage limit (usagelimit.Decorate): the node's
// word, else Claude Code's last words when they are the error. Whatever sess's state now, unlike the lists'
// turnError: a background task wakes an agent its limit stopped again and again, and it counts as working meanwhile.
func limitOfTurn(sess proto.Session) proto.Session {
	out := proto.Session{Model: sess.Model, TurnErrorResetsAt: sess.TurnErrorResetsAt, UpdatedAt: sess.UpdatedAt}
	out.TurnError, out.TurnErrorKind = latestTurnError(sess)
	usagelimit.Decorate(&out)
	return out
}

func startRefused(err error) bool   { return models.StartRefused(err) }
func startWaitEnded(err error) bool { return models.StartWaitEnded(err) }
func startStalled(err error) bool   { return models.StartStalled(err) }

// healthResult adapts readiness check results and existing observations.
type healthResult struct {
	ok                 bool
	kind, agent, model string
	millis             int
	err, source        string
	resetsAt           *time.Time
	at                 time.Time
	observed           *LauncherHealth
}

func (s *Service) recordHealth(ctx context.Context, machine, launcher string, r healthResult) LauncherHealth {
	return s.catalog.RecordHealth(ctx, machine, launcher, models.HealthObservation{
		OK: r.ok, Kind: r.kind, Agent: r.agent, Model: r.model, Millis: r.millis, Error: r.err, Source: r.source,
		ResetsAt: r.resetsAt, At: r.at, Observed: r.observed,
	})
}
