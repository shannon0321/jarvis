package assistant

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/assistant/recovery"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func (s *Service) launcherHealthRoutes() {
	s.handle("GET /api/v1/launchers/health", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		apierr.WriteJSON(w, map[string]any{"records": s.healthRecords(r.Context(), q.Get("state"), q.Get("machine"))})
	})
	// A check now: of one launcher on one machine, all of a machine's, or every reachable machine's.
	s.handle("POST /api/v1/launchers/health/check", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
		defer cancel()
		q := r.URL.Query()
		machine, launcher := q.Get("machine"), q.Get("launcher")
		var out []LauncherHealth
		for _, d := range s.devices(ctx) {
			if (machine != "" && d.ID != machine) || !d.Reachable {
				continue
			}
			out = append(out, s.checkMachine(ctx, d, launcher)...)
		}
		if out == nil {
			out = []LauncherHealth{}
		}
		apierr.WriteJSON(w, map[string]any{"records": out})
	})
}

// LauncherHealth is the health record returned by launcher routes and tool views.
type LauncherHealth = models.LauncherHealth

const (
	healthOK      = models.HealthOK
	healthFailing = models.HealthFailing
	healthBlocked = models.HealthBlocked

	errKindOnboarding    = models.ErrKindOnboarding
	errKindModelRoute    = models.ErrKindModelRoute
	errKindAuth          = models.ErrKindAuth
	errKindCLIOutdated   = models.ErrKindCLIOutdated
	errKindTimeout       = models.ErrKindTimeout
	errKindOther         = models.ErrKindOther
	errKindUsageLimit    = models.ErrKindUsageLimit
	errKindUpstream      = models.ErrKindUpstream
	errKindNotInTerminal = models.ErrKindNotInTerminal

	healthStale         = models.HealthStale
	healthLimitMax      = models.HealthLimitMax
	healthCheckTimeout  = models.HealthCheckTimeout
	healthSourceCheck   = models.HealthSourceCheck
	healthSourceStart   = models.HealthSourceStart
	healthSourceSession = models.HealthSourceSession
)

func (s *Service) newModelsDomain() *models.Domain {
	return models.New(s.modelsDependencies())
}

func (s *Service) modelsDependencies() models.Dependencies {
	return models.Dependencies{
		Metadata: builtinModels, Quota: launcherQuotaSource{s}, Publication: launcherPublication{s},
		Probe: providerProbes{s}, ProbeTimeout: 30 * time.Second, CapabilitiesTimeout: 5 * time.Second,
		Presets: launcherPresetsSource{s}, BuiltinPresets: builtinPresetsJSON,
		Store: storeOf[models.Store](s), Nodes: launcherHealthNodes{s}, Now: time.Now,
		Logf:           func(format string, args ...any) { s.logf(format, args...) },
		HistoryTimeout: historyTimeout, Changes: launcherHealthEvents{s},
		StartTransportError: func(err error) bool { return transientStartErr(err) || errors.Is(err, ErrNoDevice) },
		MissingCode:         recovery.MissingCode,
	}
}

type launcherHealthNodes struct{ s *Service }

func (n launcherHealthNodes) CheckLauncher(ctx context.Context, machine, name, model string) (proto.LauncherCheck, error) {
	params := n.s.launcherParams(ctx, machine, name, map[string]any{})
	if model != "" {
		params["model"] = model
	}
	var res proto.LauncherCheck
	err := n.s.call(ctx, machine, assistantwire.DeviceLaunchersCheck, params, &res)
	return res, err
}

type launcherHealthEvents struct{ s *Service }

func (e launcherHealthEvents) HealthChanged(ctx context.Context, row LauncherHealth) {
	e.s.event(ctx, map[string]any{"type": "launcher_health", "record": row})
}

func (s *Service) healthRecords(ctx context.Context, state, machine string) []LauncherHealth {
	return s.catalog.Records(ctx, state, machine)
}

func (s *Service) launcherHealth(ctx context.Context, machine, launcher string) (LauncherHealth, bool) {
	return s.catalog.Health(ctx, machine, launcher)
}

func (s *Service) launcherUnusable(ctx context.Context, machine, launcher string) (LauncherHealth, bool) {
	return s.catalog.Unusable(ctx, machine, launcher)
}

// launcherUnusableFor is launcherUnusable for a start that runs model there ("": the launcher's default), which another
// model's used-up quota does not stop.
func (s *Service) launcherUnusableFor(ctx context.Context, machine, launcher, model string) (LauncherHealth, bool) {
	r, bad := s.launcherUnusable(ctx, machine, launcher)
	if !bad || r.ModelLimits() == nil {
		return r, bad
	}
	aliases, defaultModel := s.launcherModelResolution(ctx, machine, launcher)
	model = cmp.Or(model, defaultModel)
	return r, r.UnusableFor(cmp.Or(aliases[model], model), time.Now())
}

func (s *Service) forgetLauncherFailures(ctx context.Context, launcher string) {
	s.catalog.ForgetFailures(ctx, launcher)
}

func (s *Service) recordStartSuccess(ctx context.Context, machine, launcher string) {
	s.catalog.RecordStartSuccess(ctx, machine, launcher)
}

func (s *Service) recordStartFailure(ctx context.Context, machine, launcher string, err error) {
	s.catalog.RecordStartFailure(ctx, machine, launcher, err)
}

func (s *Service) recordTestPassed(ctx context.Context, machine, launcher string, res proto.LauncherCheck, observed LauncherHealth) {
	s.catalog.RecordTestPassed(ctx, machine, launcher, res, observed)
}

func (s *Service) StartEnded(ctx context.Context, report StartEnded) {
	s.catalog.StartEnded(ctx, report)
}

func (s *Service) followStarts(ctx context.Context, device DeviceSessions) {
	s.catalog.FollowStarts(ctx, device)
}

func cleanCheck(c *proto.LauncherCheck)        { models.CleanCheck(c) }
func classifyLauncherError(text string) string { return models.ClassifyLauncherError(text) }

func (s *Service) probeLauncherHealth(ctx context.Context, machine, launcher string) (models.HealthObservation, bool) {
	return s.catalog.ProbeLauncherHealth(ctx, machine, launcher)
}

func launcherResetNote(r LauncherHealth) string {
	reset, ok := r.LimitReset()
	if !ok {
		return ""
	}
	return fmt.Sprintf("resets_at=%s, %s", reset.UTC().Format(time.RFC3339), until(reset))
}
