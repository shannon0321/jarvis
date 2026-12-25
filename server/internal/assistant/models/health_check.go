package models

import (
	"cmp"
	"context"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ProbeLauncherHealth runs launchers.check for launcher on machine; false when the machine could not be asked (no result).
func (s *Domain) ProbeLauncherHealth(ctx context.Context, machine, launcher string) (HealthObservation, bool) {
	if proto.IsExternalLauncher(launcher) {
		return HealthObservation{}, false // no automatic calls to an opt-in, main-chat-only source
	}
	ctx, cancel := context.WithTimeout(ctx, HealthCheckTimeout)
	defer cancel()
	observed, _ := s.Health(ctx, machine, launcher)
	model := ""
	if observed.Kind == ErrKindUsageLimit && observed.Unusable(s.now()) {
		if families := observed.limitModels(); len(families) > 0 {
			model = families[0]
		}
	}
	res, err := s.nodes.CheckLauncher(ctx, machine, launcher, model)
	if err != nil {
		s.logf("launcher health: check %s on %s: %v", launcher, machine, err)
		return HealthObservation{}, false
	}
	return HealthObservation{OK: res.OK, Kind: res.Kind, Agent: res.Agent, Model: cmp.Or(res.Model, model), Millis: res.Millis, Error: res.Error, Source: HealthSourceCheck, Observed: &observed}, true
}
