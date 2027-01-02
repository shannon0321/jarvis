package assistant

import (
	"cmp"
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/quota"
)

// QuotaLauncherInfo describes a non-hidden launcher with a gateway address eligible for sidebar usage/quota polling.
type QuotaLauncherInfo struct {
	Name        string
	DisplayName string
	AgentType   string
	BaseURL     string
	Machine     string
}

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

// QuotaLaunchers returns all non-hidden launchers with a gateway BaseURL (managed or ~/.zshrc), excluding official
// prepaid-balance providers already polled by LauncherBalances.
func (s *Service) QuotaLaunchers(ctx context.Context) ([]QuotaLauncherInfo, bool) {
	stored, known := s.storedLaunchersKnown(ctx)
	if !known {
		return nil, false
	}
	zshrc, _ := s.zshrcLaunchersLastSeen(ctx)
	views := s.launcherViewsFrom(ctx, zshrc, stored)
	out := make([]QuotaLauncherInfo, 0, len(views))
	seen := map[string]bool{}
	for _, v := range views {
		if v.Hidden || strings.TrimSpace(v.BaseURL) == "" || seen[v.Name] {
			continue
		}
		if _, isOfficialBalance := officialBalanceProvider(v.BaseURL); isOfficialBalance {
			continue
		}
		seen[v.Name] = true
		machine := ""
		if len(v.Machines) > 0 {
			machine = v.Machines[0]
		}
		out = append(out, QuotaLauncherInfo{
			Name:        v.Name,
			DisplayName: strings.TrimSpace(v.DisplayName),
			AgentType:   cmp.Or(v.AgentType, v.Agent, "claude"),
			BaseURL:     strings.TrimSpace(v.BaseURL),
			Machine:     machine,
		})
	}
	return out, true
}

// ReadLauncherQuota reads one launcher's gateway quota using the shared catalog quota cache.
func (s *Service) ReadLauncherQuota(ctx context.Context, name, machine string, refresh bool) (models.QuotaEntry, error) {
	return s.catalog.Quota(ctx, name, machine, refresh)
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
