package assistant

import (
	"context"
	"net/http"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/quota"
)

type launcherQuotaSource struct{ s *Service }

func (q launcherQuotaSource) Gateway(ctx context.Context, name, machine string) (models.Gateway, error) {
	return q.s.launcherGateway(ctx, name, machine)
}

func (q launcherQuotaSource) ReadQuota(ctx context.Context, name string, gateway models.Gateway) (quota.Report, error) {
	var res struct {
		Report quota.Report `json:"report"`
	}
	params := map[string]any{"name": name, "machine": gateway.Machine, "base_url": gateway.BaseURL, "tz": q.s.location(ctx).String()}
	err := q.s.appCall(ctx, AppPlugins, assistantwire.PluginsQuota, params, &res)
	return res.Report, err
}

func (s *Service) launcherQuotaRoutes() {
	s.handle("GET /api/v1/launchers/{name}/quota", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
		defer cancel()
		e, err := s.catalog.Quota(ctx, r.PathValue("name"), r.URL.Query().Get("machine"), r.URL.Query().Get("refresh") == "1")
		if err != nil {
			apierr.Call(w, err)
			return
		}
		out := map[string]any{"machine": e.Machine, "checked_at": e.At.UTC()}
		if e.Cause != nil {
			// Not a failure of this request: the gateway has nothing to read, or said no; the page shows why.
			out["error"] = i18n.Localize(e.Cause, s.requestCtxLang(r.Context()))
			out["unsupported"] = e.Unsupported()
		} else {
			out["quota"] = e.Report
		}
		apierr.WriteJSON(w, out)
	})
}
