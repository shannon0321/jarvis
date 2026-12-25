package assistant

import (
	"context"
	"net/http"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

type providerProbes struct{ s *Service }

func (p providerProbes) StoredProvider(ctx context.Context, name string) (models.ProbeProvider, error) {
	var out models.ProbeProvider
	l, found := p.s.managedNamed(ctx, name)
	if !found {
		return out, i18n.Err("assistant-models_probe.err_no_provider", i18n.Args{"name": name})
	}
	key, err := p.s.openLauncherKey(ctx, l.KeySealed, l.Name, "")
	if err != nil {
		if _, ref := p.s.keyReference(l.KeySealed); ref {
			return out, err
		}
		return out, i18n.Err("assistant-models_probe.err_open_key")
	}
	headers, err := p.s.openKey(l.HeadersSealed)
	if err != nil {
		return out, i18n.Err("assistant-models_probe.err_open_headers")
	}
	return models.ProbeProvider{Launcher: l.ManagedLauncher, ViaMachine: l.ViaMachine, Key: key, Headers: headers}, nil
}

func (p providerProbes) NodeTransport(machine string) http.RoundTripper {
	return viaNode{s: p.s, machine: machine}
}

func (s *Service) providerProbeRoutes() {
	s.handle("POST /api/v1/launchers/test", probeRoute(s, func(ctx context.Context, in models.ProbeInput) models.ProbeTestResult {
		return s.catalog.TestProvider(ctx, in)
	}))
	s.handle("POST /api/v1/launchers/discover", probeRoute(s, func(ctx context.Context, in models.ProbeInput) models.ProbeDiscoveryResult {
		return s.catalog.DiscoverProvider(ctx, in)
	}))
}

func probeRoute[T any](s *Service, run func(context.Context, models.ProbeInput) T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in models.ProbeInput
		if err := decodeBody(w, r, &in, 1<<20); err != nil {
			writeBodyErr(w, err, i18n.Err("assistant-models_probe.err_bad_request"))
			return
		}
		apierr.WriteJSON(w, run(i18n.With(r.Context(), s.requestCtxLang(r.Context())), in))
	}
}
