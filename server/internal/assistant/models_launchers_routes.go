package assistant

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/ai"
	"github.com/shannon0321/jarvis/server/internal/apierr"
	approvalops "github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/launcherdiag"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/modelproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func writeModelSettingsError(w http.ResponseWriter, status int, err error) {
	if code, details := contextpolicy.ErrorDetails(err); code != "" {
		body := apierr.CodeBody(w, http.StatusBadRequest, code, err)
		body["details"] = details
		apierr.WriteBody(w, http.StatusBadRequest, body)
		return
	}
	var ve *proto.ValidationError
	if errors.As(err, &ve) {
		body := apierr.CodeBody(w, http.StatusBadRequest, cmp.Or(ve.Code, "validation_failed"), err)
		body["issues"] = ve.Issues
		apierr.WriteBody(w, http.StatusBadRequest, body)
		return
	}
	apierr.Write(w, status, err)
}

func (s *Service) launcherRoutes() {
	s.handle("GET /api/v1/launchers/descriptors", func(w http.ResponseWriter, _ *http.Request) {
		apierr.WriteJSON(w, map[string]any{
			"descriptors": harnesspolicy.Descriptors(),
			"protocols":   modelproto.Summaries(),
		})
	})
	s.endpointRoutes()
	s.handle("GET /api/v1/launchers", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), launcherSyncTimeout+5*time.Second)
		defer cancel()
		// A last-seen snapshot answers at once; a first-ever list still fills before it answers.
		zshrc, cached := s.zshrcLaunchersLastSeen(ctx)
		if cached {
			s.refreshZshrcLaunchers(r.Context())
		} else {
			zshrc = s.zshrcLaunchers(ctx, true)
		}
		views := s.withLauncherSettings(ctx, s.launcherViewsOf(ctx, zshrc))
		if b, ok := s.builtinClaude(ctx, zshrc); ok {
			views = append(views, b)
		}
		apierr.WriteJSON(w, map[string]any{"launchers": views, "sync": launcherSyncList(zshrc)})
	})
	s.handle("GET /api/v1/launchers/{name}", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		name := r.PathValue("name")
		if b, ok := s.builtinClaude(ctx, s.zshrcLaunchers(ctx, false)); ok && name == b.Name {
			apierr.WriteJSON(w, map[string]any{"launcher": b})
			return
		}
		for _, v := range s.withLauncherSettings(ctx, s.launcherViews(ctx)) {
			if v.Name != name {
				continue
			}
			if machineSource(v.Source) {
				// Every machine at once, the text and the probe apart: a launcher that fetches a token first is slow to
				// probe (the node allows 15 s), and its text should still show.
				v.Definitions, v.Details = map[string]string{}, map[string]proto.LauncherDetail{}
				var mu sync.Mutex
				var wg sync.WaitGroup
				for _, id := range v.Machines {
					wg.Add(2)
					go func() {
						defer wg.Done()
						var res struct {
							Definition string `json:"definition"`
						}
						if err := s.call(ctx, id, assistantwire.DeviceLaunchersShow, map[string]any{"name": name}, &res); err == nil {
							mu.Lock()
							v.Definitions[id] = res.Definition
							mu.Unlock()
						}
					}()
					go func() {
						defer wg.Done()
						var res struct {
							Detail proto.LauncherDetail `json:"detail"`
						}
						if err := s.call(ctx, id, DeviceLaunchersProbe, s.launcherParams(ctx, id, name, map[string]any{}), &res); err == nil {
							mu.Lock()
							v.Details[id] = res.Detail
							mu.Unlock()
						}
					}()
				}
				wg.Wait()
			} else if v.Source == "agy" {
				v.Details = map[string]proto.LauncherDetail{}
				for _, id := range v.Machines {
					l := s.requestCtxLang(ctx)
					models := []proto.LauncherModel{{Role: i18n.T(l, "assistant-models_launchers.role_default"), Env: "Antigravity ACP", Model: v.Model}}
					if res, err := s.askLauncherModels(ctx, id, name, false); err == nil && len(res.Models) > 0 {
						models = nil
						for _, am := range res.Models {
							role := i18n.T(l, "assistant-models_launchers.role_optional")
							if am.Default {
								role = i18n.T(l, "assistant-models_launchers.role_default")
							}
							models = append(models, proto.LauncherModel{Role: role, Env: am.ID, Model: am.Name})
						}
					}
					v.Details[id] = proto.LauncherDetail{
						Agent:  "agy",
						Auth:   "Antigravity OAuth (~/.gemini/antigravity-cli)",
						Models: models,
					}
				}
			}
			apierr.WriteJSON(w, map[string]any{"launcher": v})
			return
		}
		apierr.Write(w, http.StatusNotFound, errors.New("no such launcher"))
	})
	s.handle("POST /api/v1/launchers", func(w http.ResponseWriter, r *http.Request) {
		var in launcherInput
		if err := decodeBody(w, r, &in, 1<<20); err != nil {
			writeBodyErr(w, err, err)
			return
		}
		ctx := r.Context()
		if err := s.presetFill(ctx, &in); err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		in = in.Normalized()
		if in.EndpointID != "" && strings.TrimSpace(in.BaseURL) != "" {
			writeModelSettingsError(w, http.StatusBadRequest, &proto.ValidationError{
				Code: "validation_failed",
				Issues: []proto.ValidationIssue{{
					Field:   "base_url",
					Code:    "conflicting_endpoint_and_base_url",
					Message: "base_url cannot be combined with endpoint_id; endpoint credentials are bound to the endpoint's own URL.",
					Hint:    "Omit base_url to reuse the endpoint's URL, or omit endpoint_id to create a new endpoint.",
				}},
			})
			return
		}
		for _, id := range in.Assign {
			if !slices.Contains(assignablePurposes, id) {
				apierr.Write(w, http.StatusBadRequest, i18n.Err("assistant-models_launchers.err_assign", i18n.Args{"purpose": strconv.Quote(id)}))
				return
			}
		}
		stored, err := s.readStoredLaunchers(ctx)
		if err != nil {
			apierr.Write(w, http.StatusInternalServerError, err)
			return
		}
		views := s.launcherViewsFrom(ctx, s.zshrcLaunchers(ctx, false), stored)
		taken := func(n string) bool {
			return slices.ContainsFunc(views, func(v LauncherView) bool { return v.Name == n })
		}
		if in.Name == "" {
			display := ""
			if in.DisplayName != nil {
				display = strings.TrimSpace(*in.DisplayName)
			}
			var n int
			if in.Preset != "" {
				in.Name, n = launcherNameFor(in.Preset, taken)
				if display == "" {
					d := s.presetDisplayName(ctx, in.Preset, n)
					in.DisplayName = &d
				}
			} else {
				// Without a preset (launcher_auto_name, #5029): named after the display name, else after the gateway's
				// host, which then is the display name too.
				host := models.GatewayHost(strings.TrimSpace(in.BaseURL))
				in.Name, n = customLauncherName(display, host, taken)
				if display == "" && host != "" {
					d := numberedName(host, n)
					in.DisplayName = &d
				}
			}
		}
		if err := s.validateLauncher(ctx, in); err != nil {
			writeModelSettingsError(w, http.StatusBadRequest, err)
			return
		}
		if taken(in.Name) {
			apierr.Write(w, http.StatusConflict, i18n.Err("assistant-models_launchers.err_name_taken", i18n.Args{"name": in.Name}))
			return
		}
		if err := s.sealKeyReferences(ctx, &in, false); err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		l, err := s.saveLauncher(ctx, in, nil)
		if err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, models.ErrAPITransport) || errors.Is(err, models.ErrChatTransport) || errors.Is(err, models.ErrChatLaunchSettings) || errors.Is(err, models.ErrRuntimeHeaders) || errors.Is(err, models.ErrScopeEmpty) {
				status = http.StatusBadRequest
			}
			writeModelSettingsError(w, status, err)
			return
		}
		out := map[string]any{"launcher": s.withLauncherSettings(ctx, []LauncherView{s.launcherView(l)})[0]}
		if in.Assign != nil {
			assigned, kept := s.assignIfDefault(ctx, launcherProvider(l.Name), in.Assign)
			out["assigned"], out["kept"] = assigned, kept
		}
		apierr.WriteJSON(w, out)
	})
	s.handle(assistantwire.LauncherSpeedPatch, func(w http.ResponseWriter, r *http.Request) {
		if !userOnly(w, r) {
			return
		}
		var in struct {
			Speed *string `json:"speed"`
		}
		if err := decodeBody(w, r, &in, 1024); err != nil {
			writeBodyErr(w, err, err)
			return
		}
		if in.Speed == nil {
			writeModelSettingsError(w, http.StatusBadRequest, i18n.Err("assistant-models.err_speed"))
			return
		}
		name, ctx := r.PathValue("name"), r.Context()
		var err error
		if old, ok := s.managedNamed(ctx, name); ok {
			patch := models.SpeedInput(old, *in.Speed)
			if err = s.validateLauncher(ctx, patch); err == nil {
				_, err = s.saveLauncher(ctx, patch, &old)
			}
		} else {
			err = s.catalog.SetLocalSpeed(ctx, s.launcherControl(), name, "", *in.Speed)
		}
		if err != nil {
			writeModelSettingsError(w, http.StatusBadRequest, err)
			return
		}
		apierr.WriteJSON(w, map[string]string{"speed": *in.Speed})
	})
	s.handle("PUT /api/v1/launchers/{name}", func(w http.ResponseWriter, r *http.Request) {
		var in launcherInput
		if err := decodeBody(w, r, &in, 1<<20); err != nil {
			writeBodyErr(w, err, err)
			return
		}
		in.Name = r.PathValue("name")
		in = in.Normalized()
		stored, err := s.readStoredLaunchers(r.Context())
		if err != nil {
			apierr.Write(w, http.StatusInternalServerError, err)
			return
		}
		var old *storedLauncher
		for _, l := range stored {
			if l.Name == in.Name {
				l := l
				old = &l
				break
			}
		}
		if old != nil && in.Agent == "" && in.Kind != "api" {
			in.Agent = old.Agent
		}
		if in.EndpointID != "" && strings.TrimSpace(in.BaseURL) != "" {
			rebindConflict := old == nil || in.EndpointID != cmp.Or(old.EndpointID, models.DefaultEndpointID(old.Name))
			if !rebindConflict {
				p := proto.NormalizeProtocolID(cmp.Or(in.API, old.API))
				if p == "" {
					if desc, ok := harnesspolicy.ResolveHarness(in.Kind, in.Agent); ok {
						p = harnesspolicy.DefaultProtocolOf(desc.ID, old.BaseURL)
					}
				}
				rebindConflict = modelproto.NormalizeBaseURL(string(p), in.BaseURL) != modelproto.NormalizeBaseURL(string(p), old.BaseURL)
			}
			if rebindConflict {
				writeModelSettingsError(w, http.StatusBadRequest, &proto.ValidationError{
					Code: "validation_failed",
					Issues: []proto.ValidationIssue{{
						Field:   "base_url",
						Code:    "conflicting_endpoint_and_base_url",
						Message: "base_url cannot be combined with endpoint_id; update the provider endpoint directly or omit endpoint_id.",
						Hint:    "Use PUT /api/v1/provider-endpoints/{id} to change a shared endpoint's URL.",
					}},
				})
				return
			}
		}
		if err := s.validateLauncher(r.Context(), in); err != nil {
			writeModelSettingsError(w, http.StatusBadRequest, err)
			return
		}
		if old == nil {
			apierr.Write(w, http.StatusNotFound, i18n.Err("assistant-models_launchers.err_not_managed"))
			return
		}
		if err := s.sealKeyReferences(r.Context(), &in, true); err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		saved, err := s.saveLauncher(r.Context(), in, old)
		if err != nil {
			if errors.Is(err, approvalops.ErrStale) {
				apierr.WriteCode(w, http.StatusConflict, "model_config_conflict", i18n.Err("assistant-models.err_conflict"))
				return
			}
			status := http.StatusInternalServerError
			if errors.Is(err, models.ErrChatProtocolChange) || errors.Is(err, models.ErrAPITransport) || errors.Is(err, models.ErrChatTransport) || errors.Is(err, models.ErrChatLaunchSettings) || errors.Is(err, models.ErrRuntimeHeaders) || errors.Is(err, models.ErrScopeEmpty) {
				status = http.StatusBadRequest
			}
			writeModelSettingsError(w, status, err)
			return
		}
		apierr.WriteJSON(w, map[string]any{"launcher": s.withLauncherSettings(r.Context(), []LauncherView{s.launcherView(saved)})[0]})
	})
	s.handle("DELETE /api/v1/launchers/{name}", func(w http.ResponseWriter, r *http.Request) {
		deleted, status, err := s.deleteLauncher(r.Context(), r.PathValue("name"), "")
		if err != nil {
			apierr.Write(w, status, err)
			return
		}
		if deleted {
			apierr.WriteJSON(w, map[string]any{"ok": true, "deleted": true})
			return
		}
		apierr.WriteJSON(w, map[string]any{"ok": true, "hidden": true})
	})
	// "Test": one real request through the launcher on a machine (default: the assistant's).
	s.handle("POST /api/v1/launchers/{name}/check", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if proto.IsExternalLauncher(name) {
			apierr.Write(w, http.StatusBadRequest, i18n.Err("external-adapter.scope_required"))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), healthCheckTimeout)
		defer cancel()
		provider := ModelProvider{ID: launcherProvider(name), Kind: "launcher"}
		for _, l := range s.storedLaunchers(ctx) {
			if l.Name == name && l.Kind == "api" {
				provider.Kind, provider.Model = "api", l.Model
				break
			}
		}
		machine, res, err := s.checkModelProvider(ctx, provider, r.URL.Query().Get("machine"), r.URL.Query().Get("purpose"))
		if err != nil {
			if errors.Is(err, errNoLauncherCheckMachine) {
				apierr.Write(w, http.StatusBadRequest, err)
			} else {
				apierr.Call(w, err)
			}
			return
		}
		out := map[string]any{"check": res}
		if machine != "" {
			out["machine"] = machine
		}
		apierr.WriteJSON(w, out)
	})
	// What still names a launcher as its own (Model configuration's purposes, extensions' too, scheduled tasks, model
	// profiles and their tiers), in words, for the hide confirmation (#4661): hiding an rc-file launcher only takes it
	// out of the pickers, and these keep running on it.
	s.handle("GET /api/v1/launchers/{name}/uses", func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		f, err := s.importHideFacts(ctx, "", nil, s.storedLaunchers(ctx))
		var uses []string
		if err == nil {
			uses, err = s.aliasUses(ctx, f, r.PathValue("name"))
		}
		if err != nil {
			apierr.Call(w, err)
			return
		}
		apierr.WriteJSON(w, map[string]any{"uses": append([]string{}, uses...)})
	})
	s.handle("POST /api/v1/launchers/{name}/restore", func(w http.ResponseWriter, r *http.Request) {
		if _, err := s.catalog.RestoreLauncher(r.Context(), &s.models.mu, r.PathValue("name")); err != nil {
			apierr.Write(w, http.StatusInternalServerError, err)
			return
		}
		apierr.WriteJSON(w, map[string]any{"ok": true})
	})
}

func (s *Service) endpointSpecView(ep models.StoredEndpoint, bindings []string) proto.EndpointSpec {
	var headerNames []string
	if ep.HeadersSealed != "" {
		if raw, err := s.openKey(ep.HeadersSealed); err == nil {
			for _, h := range models.ParseHeaders(raw) {
				headerNames = append(headerNames, h[0])
			}
		}
	}
	return ep.Spec(headerNames, bindings)
}

type endpointInput struct {
	ID             string                       `json:"id"`
	DisplayName    *string                      `json:"display_name"`
	BaseURL        *string                      `json:"base_url"`
	Protocol       *string                      `json:"protocol"`
	ProtocolRoutes *map[proto.ProtocolID]string `json:"protocol_routes"`
	Auth           *string                      `json:"auth"`
	APIKey         *string                      `json:"api_key"`
	Headers        *string                      `json:"headers"`
	Env            *string                      `json:"env"`
	Proxy          *string                      `json:"proxy"`
	NoProxy        *string                      `json:"no_proxy"`
	TimeoutMS      *int                         `json:"timeout_ms"`
	Models         *[]proto.ProviderModel       `json:"models"`
	ViaMachine     *string                      `json:"via_machine"`
}

func (s *Service) endpointRoutes() {
	s.handle("GET /api/v1/provider-endpoints", func(w http.ResponseWriter, r *http.Request) {
		eps, byEP, err := s.catalog.ReadEndpoints(r.Context())
		if err != nil {
			apierr.Write(w, http.StatusInternalServerError, err)
			return
		}
		out := make([]proto.EndpointSpec, 0, len(eps))
		for _, ep := range eps {
			out = append(out, s.endpointSpecView(ep, byEP[ep.ID]))
		}
		apierr.WriteJSON(w, map[string]any{"endpoints": out})
	})
	s.handle("GET /api/v1/provider-endpoints/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		eps, byEP, err := s.catalog.ReadEndpoints(r.Context())
		if err != nil {
			apierr.Write(w, http.StatusInternalServerError, err)
			return
		}
		for _, ep := range eps {
			if ep.ID == id {
				apierr.WriteJSON(w, map[string]any{"endpoint": s.endpointSpecView(ep, byEP[ep.ID])})
				return
			}
		}
		apierr.Write(w, http.StatusNotFound, errors.New("no such endpoint"))
	})
	saveEndpoint := func(w http.ResponseWriter, r *http.Request, isUpdate bool) {
		var in endpointInput
		if err := decodeBody(w, r, &in, 1<<20); err != nil {
			writeBodyErr(w, err, err)
			return
		}
		ctx := r.Context()
		if isUpdate {
			in.ID = r.PathValue("id")
		} else {
			in.ID = strings.TrimSpace(in.ID)
			if in.ID == "" && in.BaseURL != nil {
				if host := models.GatewayHost(*in.BaseURL); host != "" {
					in.ID = "ep_" + strings.NewReplacer(".", "-", ":", "-").Replace(host)
				}
			}
		}
		if !models.ValidEndpointID(in.ID) {
			writeModelSettingsError(w, http.StatusBadRequest, &proto.ValidationError{
				Code:   "validation_failed",
				Issues: []proto.ValidationIssue{{Field: "id", Code: "invalid_id", Message: "Endpoint id must be a non-empty ASCII identifier up to 128 characters."}},
			})
			return
		}
		s.models.mu.Lock()
		locked := true
		defer func() {
			if locked {
				s.models.mu.Unlock()
			}
		}()
		existing, err := s.catalog.ReadEndpoint(ctx, in.ID)
		if err != nil {
			apierr.Write(w, http.StatusInternalServerError, err)
			return
		}
		if isUpdate && existing == nil {
			apierr.Write(w, http.StatusNotFound, errors.New("no such endpoint"))
			return
		}
		if !isUpdate && existing != nil {
			apierr.Write(w, http.StatusConflict, errors.New("endpoint already exists"))
			return
		}
		var prevBase string
		var prevProto proto.ProtocolID
		var prevRoutes map[proto.ProtocolID]string
		now := s.catalog.Now().UTC()
		ep := models.StoredEndpoint{ID: in.ID, Standalone: true, Created: now, Updated: now}
		if existing != nil {
			ep = *existing
			ep.Updated = now
			prevBase, prevProto = existing.BaseURL, existing.Protocol
			prevRoutes = maps.Clone(existing.ProtocolRoutes)
		}
		if in.DisplayName != nil {
			d := strings.TrimSpace(*in.DisplayName)
			if utf8.RuneCountInString(d) > models.MaxDisplayName || strings.IndexFunc(d, unicode.IsControl) >= 0 {
				writeModelSettingsError(w, http.StatusBadRequest, &proto.ValidationError{
					Code: "validation_failed",
					Issues: []proto.ValidationIssue{{
						Field: "display_name", Code: "invalid_display_name",
						Message: fmt.Sprintf("display_name must be at most %d printable characters.", models.MaxDisplayName),
					}},
				})
				return
			}
			ep.DisplayName = d
		}
		if in.Protocol != nil {
			if p := strings.TrimSpace(*in.Protocol); p != "" {
				drv, ok := modelproto.Resolve(p)
				if !ok {
					writeModelSettingsError(w, http.StatusBadRequest, &proto.ValidationError{
						Code: "validation_failed",
						Issues: []proto.ValidationIssue{{
							Field: "protocol", Code: "unknown_protocol", Message: "Unknown protocol " + strconv.Quote(p) + ".",
							AllowedValues: modelproto.IDStrings(),
						}},
					})
					return
				}
				ep.Protocol = drv.ID()
			} else {
				ep.Protocol = ""
			}
		}
		if in.BaseURL != nil {
			if err := models.CheckGateway(*in.BaseURL); err != nil {
				writeModelSettingsError(w, http.StatusBadRequest, models.AsValidationError(err, "base_url", "invalid_base_url"))
				return
			}
			ep.BaseURL = modelproto.NormalizeBaseURL(string(ep.Protocol), *in.BaseURL)
		} else if !isUpdate {
			writeModelSettingsError(w, http.StatusBadRequest, &proto.ValidationError{
				Code:   "validation_failed",
				Issues: []proto.ValidationIssue{{Field: "base_url", Code: "required", Message: "base_url is required."}},
			})
			return
		} else if in.Protocol != nil && ep.BaseURL != "" {
			ep.BaseURL = modelproto.NormalizeBaseURL(string(ep.Protocol), ep.BaseURL)
		}
		if in.ProtocolRoutes != nil {
			if len(*in.ProtocolRoutes) == 0 {
				ep.ProtocolRoutes = nil
			} else {
				routes := map[proto.ProtocolID]string{}
				for k, u := range *in.ProtocolRoutes {
					drv, ok := modelproto.Resolve(string(k))
					if !ok {
						writeModelSettingsError(w, http.StatusBadRequest, &proto.ValidationError{
							Code:   "validation_failed",
							Issues: []proto.ValidationIssue{{Field: "protocol_routes." + string(k), Code: "unknown_protocol", Message: "Unknown protocol in protocol_routes.", AllowedValues: modelproto.IDStrings()}},
						})
						return
					}
					if err := models.CheckGateway(u); err != nil {
						writeModelSettingsError(w, http.StatusBadRequest, models.AsValidationError(err, "protocol_routes."+string(drv.ID()), "invalid_base_url"))
						return
					}
					routes[drv.ID()] = drv.NormalizeBaseURL(u)
				}
				ep.ProtocolRoutes = routes
			}
		}
		if in.Auth != nil {
			a := strings.TrimSpace(*in.Auth)
			if a != "" && a != string(proto.AuthAPIKey) && a != string(proto.AuthBearer) {
				writeModelSettingsError(w, http.StatusBadRequest, &proto.ValidationError{
					Code:   "validation_failed",
					Issues: []proto.ValidationIssue{{Field: "auth", Code: "invalid_auth", Message: "Invalid auth scheme.", AllowedValues: []string{string(proto.AuthAPIKey), string(proto.AuthBearer)}}},
				})
				return
			}
			ep.Auth = proto.AuthScheme(a)
		}
		if in.APIKey != nil && strings.TrimSpace(*in.APIKey) != "" {
			sealed, err := s.sealKey(strings.TrimSpace(*in.APIKey))
			if err != nil {
				apierr.Write(w, http.StatusInternalServerError, err)
				return
			}
			ep.KeySealed = sealed
		}
		if in.Headers != nil {
			if err := models.CheckHeaders(*in.Headers); err != nil {
				writeModelSettingsError(w, http.StatusBadRequest, models.AsValidationError(err, "headers", "invalid_headers"))
				return
			}
			ep.HeadersSealed = ""
			if hd := strings.TrimSpace(*in.Headers); hd != "" {
				sealed, err := s.sealKey(hd)
				if err != nil {
					apierr.Write(w, http.StatusInternalServerError, err)
					return
				}
				ep.HeadersSealed = sealed
			}
		}
		if in.Env != nil {
			if err := models.CheckEnv(*in.Env); err != nil {
				writeModelSettingsError(w, http.StatusBadRequest, models.AsValidationError(err, "env", "invalid_env"))
				return
			}
			ep.EnvSealed = ""
			if ev := strings.TrimSpace(*in.Env); ev != "" {
				sealed, err := s.sealKey(ev)
				if err != nil {
					apierr.Write(w, http.StatusInternalServerError, err)
					return
				}
				ep.EnvSealed = sealed
			}
		}
		if in.Proxy != nil {
			rawProxy := strings.TrimSpace(*in.Proxy)
			if rawProxy != "" {
				u, err := url.Parse(rawProxy)
				if err != nil || u.Host == "" || !slices.Contains([]string{"http", "https", "socks5", "socks5h"}, u.Scheme) {
					writeModelSettingsError(w, http.StatusBadRequest, &proto.ValidationError{
						Code:   "validation_failed",
						Issues: []proto.ValidationIssue{{Field: "proxy", Code: "invalid_proxy", Message: "proxy must be an http, https, socks5, or socks5h URL with a host."}},
					})
					return
				}
				if u.User != nil {
					writeModelSettingsError(w, http.StatusBadRequest, &proto.ValidationError{
						Code:   "validation_failed",
						Issues: []proto.ValidationIssue{{Field: "proxy", Code: "proxy_credentials_forbidden", Message: "proxy URL must not embed credentials."}},
					})
					return
				}
			}
			ep.Proxy = rawProxy
		}
		if in.NoProxy != nil {
			ep.NoProxy = strings.TrimSpace(*in.NoProxy)
		}
		if in.TimeoutMS != nil {
			if *in.TimeoutMS < 0 {
				writeModelSettingsError(w, http.StatusBadRequest, &proto.ValidationError{
					Code:   "validation_failed",
					Issues: []proto.ValidationIssue{{Field: "timeout_ms", Code: "out_of_range", Message: "timeout_ms must be non-negative."}},
				})
				return
			}
			ep.TimeoutMS = *in.TimeoutMS
		}
		if in.Models != nil {
			seen := make(map[string]bool, len(*in.Models))
			cleaned := make([]proto.ProviderModel, 0, len(*in.Models))
			for idx, m := range *in.Models {
				prefix := fmt.Sprintf("models[%d]", idx)
				id := strings.TrimSpace(m.ID)
				if id == "" {
					writeModelSettingsError(w, http.StatusBadRequest, &proto.ValidationError{
						Code:   "validation_failed",
						Issues: []proto.ValidationIssue{{Field: prefix + ".id", Code: "required", Message: "Each model entry requires a non-empty id."}},
					})
					return
				}
				if seen[id] {
					writeModelSettingsError(w, http.StatusBadRequest, &proto.ValidationError{
						Code:   "validation_failed",
						Issues: []proto.ValidationIssue{{Field: prefix + ".id", Code: "duplicate_model", Message: fmt.Sprintf("Model %q is listed more than once.", id)}},
					})
					return
				}
				if m.ContextWindow < 0 {
					writeModelSettingsError(w, http.StatusBadRequest, &proto.ValidationError{
						Code:   "validation_failed",
						Issues: []proto.ValidationIssue{{Field: prefix + ".context_window", Code: "out_of_range", Message: "context_window must be non-negative."}},
					})
					return
				}
				if m.MaxOutputTokens < 0 {
					writeModelSettingsError(w, http.StatusBadRequest, &proto.ValidationError{
						Code:   "validation_failed",
						Issues: []proto.ValidationIssue{{Field: prefix + ".max_output_tokens", Code: "out_of_range", Message: "max_output_tokens must be non-negative."}},
					})
					return
				}
				seen[id] = true
				m.ID, m.Name = id, strings.TrimSpace(m.Name)
				cleaned = append(cleaned, m)
			}
			ep.Models = cleaned
		}
		if in.ViaMachine != nil {
			via := strings.TrimSpace(*in.ViaMachine)
			if via != "" && (s.devs == nil || !s.devs.Has(via)) {
				writeModelSettingsError(w, http.StatusBadRequest, &proto.ValidationError{
					Code:   "validation_failed",
					Issues: []proto.ValidationIssue{{Field: "via_machine", Code: "unknown_machine", Message: "Unknown machine ID " + strconv.Quote(via) + "."}},
				})
				return
			}
			ep.ViaMachine = via
		}
		if err := s.catalog.SaveEndpoint(ctx, ep); err != nil {
			apierr.Write(w, http.StatusInternalServerError, err)
			return
		}
		stored, readErr := s.readStoredLaunchers(ctx)
		var keys []machineKey
		var keyErr, pubErr error
		if readErr == nil {
			keys, keyErr = s.readMachineKeys(ctx)
		}
		if readErr == nil && keyErr == nil {
			pubErr = launcherPublication{s}.ValidateLaunchers(stored, keys)
		}
		if readErr != nil || keyErr != nil || pubErr != nil {
			s.logf("provider-endpoints: saved %s; node publication deferred: read=%v keys=%v validate=%v", ep.ID, readErr, keyErr, pubErr)
		} else {
			s.pushNodeLaunchers(ctx, "", stored, keys)
		}
		var boundNames []string
		if isUpdate {
			ai.ResetGatesForBase(proto.LegacyAPIString(ep.Protocol), ep.BaseURL)
			if prevBase != "" {
				ai.ResetGatesForBase(proto.LegacyAPIString(prevProto), prevBase)
			}
			for p, u := range prevRoutes {
				ai.ResetGatesForBase(proto.LegacyAPIString(p), u)
			}
			for p, u := range ep.ProtocolRoutes {
				ai.ResetGatesForBase(proto.LegacyAPIString(p), u)
			}
			if readErr == nil {
				for _, l := range stored {
					if l.EndpointID == ep.ID {
						ai.ResetGatesForBase(l.API, l.BaseURL)
						ai.ResetGatesForLauncher(l.Name)
						boundNames = append(boundNames, l.Name)
					}
				}
			}
		}
		var bindings []string
		if _, byEP, epErr := s.catalog.ReadEndpoints(ctx); epErr == nil {
			bindings = byEP[ep.ID]
		} else if len(boundNames) > 0 {
			bindings = boundNames
		}
		s.models.mu.Unlock()
		locked = false
		for _, name := range boundNames {
			s.forgetLauncherFailures(ctx, name)
		}
		apierr.WriteJSON(w, map[string]any{"endpoint": s.endpointSpecView(ep, bindings)})
	}
	s.handle("POST /api/v1/provider-endpoints", func(w http.ResponseWriter, r *http.Request) { saveEndpoint(w, r, false) })
	s.handle("PUT /api/v1/provider-endpoints/{id}", func(w http.ResponseWriter, r *http.Request) { saveEndpoint(w, r, true) })
	s.handle("DELETE /api/v1/provider-endpoints/{id}", func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		s.models.mu.Lock()
		deleted, err := s.catalog.DeleteEndpoint(ctx, r.PathValue("id"))
		s.models.mu.Unlock()
		if errors.Is(err, models.ErrEndpointInUse) {
			apierr.WriteCode(w, http.StatusConflict, "endpoint_in_use", err)
			return
		}
		if err != nil {
			apierr.Write(w, http.StatusInternalServerError, err)
			return
		}
		if !deleted {
			apierr.Write(w, http.StatusNotFound, errors.New("no such endpoint"))
			return
		}
		apierr.WriteJSON(w, map[string]any{"ok": true, "deleted": true})
	})
}

// sessionLaunchers is the machine's launchers with the configured ones (hub.json machines[].launchers) applied: a
// configured launcher overrides the CLI (and with it what the sessions can do), the permission modes, base URL and model
// of the one with its name, or adds a wrapper the node does not list.
func sessionLaunchers(discovered, configured []proto.Launcher) []proto.Launcher {
	list := slices.Clone(discovered)
	for _, override := range configured {
		if override.Name == "" || proto.IsExternalLauncher(override.Name) || override.Source == proto.ExternalLauncherSource {
			continue // only this machine's node may advertise an external target
		}
		i := slices.IndexFunc(list, func(l proto.Launcher) bool { return l.Name == override.Name })
		added := i < 0
		if added {
			i, list = len(list), append(list, override)
		}
		l := &list[i]
		l.BaseURL, l.Model = cmp.Or(override.BaseURL, l.BaseURL), cmp.Or(override.Model, l.Model)
		if cli := cmp.Or(override.AgentType, harnesspolicy.LauncherCLI(*l)); added || cli != l.AgentType {
			l.AgentType = cli
			*l = likeItsCLI(*l, discovered)
		}
		if modes := override.PermissionModes; modes != 0 {
			l.PermissionModes = modes
			if l.Harness != nil {
				h := *l.Harness
				h.SupportedPermissionModes, l.Harness = modes.List(), &h
			}
		}
	}
	return list
}

var errUnknownMachine = errors.New("unknown machine")

// pickerTier is a tier of the profile in use with its name: one of the New Agent form's presets where the machine
// starts its launcher, and what Settings › Models says the Agents of tasks run on.
type pickerTier struct {
	ModelTier
	Name string `json:"name"`
}

// profileTiers are the tiers of the profile in use, by name. None when no profile is in use or it cannot be read.
func (s *Service) profileTiers(ctx context.Context) (*ModelProfile, []pickerTier) {
	p, _, err := s.activeModelProfile(ctx)
	if err != nil || p == nil {
		return nil, nil
	}
	var out []pickerTier
	for _, name := range slices.Sorted(maps.Keys(p.Tiers)) {
		if t := p.Tiers[name]; !proto.IsExternalLauncher(t.Launcher) {
			out = append(out, pickerTier{ModelTier: t, Name: name})
		}
	}
	return p, out
}

// pickerTiers are the presets the New Agent form offers on a machine with these launchers: the tiers of the profile
// in use, by name, for launchers the machine has. None when no profile is in use or it cannot be read: the
// form then has no preset row.
func (s *Service) pickerTiers(ctx context.Context, machine string, launchers []proto.Launcher) (*ModelProfile, []pickerTier) {
	p, tiers := s.profileTiers(ctx)
	if p == nil {
		return nil, nil
	}
	hidden := s.hiddenLaunchers(ctx)
	return p, slices.DeleteFunc(tiers, func(t pickerTier) bool {
		return !slices.ContainsFunc(launchers, func(l proto.Launcher) bool { return l.Name == t.Launcher }) &&
			(!slices.Contains(hidden, t.Launcher) || !s.hiddenUsable(ctx, machine, t.Launcher)) // hidden still runs (#4661)
	})
}

// hiddenUsable: machine has hidden launcher name (launchersHere, which a start goes by) and its latest check did not
// fail, as withHealth holds the visible ones.
func (s *Service) hiddenUsable(ctx context.Context, machine, name string) bool {
	_, _, usable := s.hiddenLauncherInventory(ctx, machine, name)
	return usable
}

// hiddenLauncherInventory retains the explicit-hidden read so candidate metadata can come from the same RPC.
func (s *Service) hiddenLauncherInventory(ctx context.Context, machine, name string) (list []proto.Launcher, known, usable bool) {
	if _, bad := s.launcherUnusableFor(ctx, machine, name, ""); bad {
		return nil, false, false
	}
	list, known = s.launchersHere(withUnhidden(ctx, name), machine)
	return list, known, known && slices.ContainsFunc(list, func(l proto.Launcher) bool { return l.Name == name })
}

// machineLauncherRoutes are "New Agent"'s pickers on one machine: its launchers with the agent each starts
// (sessionLaunchers), and a launcher's /model list (node/launcher_models.go; the node keeps a list 10 minutes,
// ?refresh=1 asks the CLI again) with the ids the user typed for it before (models_custom.go).
func (s *Service) machineLauncherRoutes() {
	s.handle("GET /api/v1/machines/{mid}/launchers", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		mid := r.PathValue("mid")
		d, ok := s.device(ctx, mid)
		if !ok {
			apierr.Write(w, http.StatusNotFound, errUnknownMachine)
			return
		}
		purpose := r.URL.Query().Get("purpose")
		var list []proto.Launcher
		var err error
		var unavailable []unavailableLauncher
		var all []proto.Launcher
		switch purpose {
		case "assistant":
			if !d.ExternalInventory {
				// Leave a short window for own-service checks even when the shell uses its full sync timeout.
				ctx = context.WithValue(ctx, pickerDiscoveryDeadline{}, time.Now().Add(launcherSyncTimeout+time.Second))
			}
			all, list, unavailable, err = s.assistantPickerLaunchers(ctx, d, r.URL.Query().Get("refresh") == "1", s.requestLang(r))
		case "task":
			all, err = s.pickerLaunchers(ctx, mid)
			if err == nil {
				list, err = s.assistantLaunchersOf(ctx, mid, all)
				if err == nil {
					unavailable = s.mainChatUnavailable(ctx, mid, all, list, s.requestLang(r))
				}
			}
		default:
			list, err = s.pickerLaunchers(ctx, mid)
			list = slices.DeleteFunc(list, func(l proto.Launcher) bool {
				return proto.IsExternalLauncher(l.Name) || l.Source == proto.ExternalLauncherSource
			})
		}
		if err != nil {
			apierr.Call(w, err)
			return
		}
		// Interactive pickers keep the inventory visible for a retry.
		def := s.pickerDefault(ctx, r, list)
		keep, _ := def["provider"].(string)
		shown := s.withHealth(ctx, mid, list, keep, purpose == "" || purpose == "agent.new" || purpose == "assistant")
		// A Persona-managed provider shows its display name over its ID (launcher_auto_name), and a runtime's provider the
		// name the runtime gives it (Paseo's label, the node's display_name, #8261); tiers and default still name the
		// ID, which clients look up here.
		stored := s.storedLaunchers(ctx)
		for i, l := range shown {
			if proto.IsExternalLauncher(l.Name) && l.External != nil {
				shown[i].DisplayName = l.External.Name
				continue
			}
			j := slices.IndexFunc(stored, func(m storedLauncher) bool { return m.Name == l.Name })
			if j >= 0 && proto.CanonicalLauncherSource(l.Source) == "persona" {
				shown[i].Speed = stored[j].Speed
				shown[i].DisplayName = stored[j].DisplayName
				shown[i].ContextPolicy = stored[j].ContextPolicy
				shown[i].ModelContextPolicies = stored[j].ModelContextPolicies
			} else {
				shown[i].Speed = s.catalog.LocalSpeed(ctx, l.Name)
			}
			shown[i].DisplayName = modelcatalog.DisplayName(l.Name, l.AgentType, shown[i].DisplayName)
		}
		out := map[string]any{"launchers": shown, "default": def}
		if unavailable != nil {
			out["unavailable"] = unavailable
		}
		if purpose == "" || purpose == "agent.new" {
			usable := make([]proto.Launcher, 0, len(shown))
			for _, l := range shown {
				usable = append(usable, l.Launcher)
			}
			if p, tiers := s.pickerTiers(ctx, mid, usable); len(tiers) > 0 {
				out["tiers"], out["tiers_profile"] = tiers, map[string]string{"id": p.ID, "name": p.Name}
			}
			// and the providers left out here for their own-service rule, with why (#8109), as the main chat's has them
			if skipped := s.ownServiceSkipped(ctx, mid, list, s.requestLang(r)); len(skipped) > 0 {
				out["unavailable"] = skipped
			}
		}
		apierr.WriteJSON(w, out)
	})
	s.handle("GET /api/v1/machines/{mid}/launchers/{name}/models", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(withLauncherPurpose(r.Context(), r.URL.Query().Get("purpose")), modelcatalog.ManagerReadTimeout)
		defer cancel()
		mid, name := r.PathValue("mid"), r.PathValue("name")
		_, ok := s.device(ctx, mid)
		if !ok {
			apierr.Write(w, http.StatusNotFound, errUnknownMachine)
			return
		}
		if host := r.URL.Query().Get("host"); launcherPurpose(ctx) == "" && host != "" && checkStartHostName(host) == nil {
			ctx = context.WithValue(ctx, launcherModelHostKey{}, host)
		}
		res, err := s.askLauncherModels(ctx, mid, name, r.URL.Query().Get("refresh") == "1")
		if err != nil {
			writeLauncherModelsErr(w, err)
			return
		}
		apierr.WriteJSON(w, s.withCustomModels(ctx, mid, name, res))
	})
	s.customModelRoutes()
	s.handle("GET /api/v1/launchers/presets", func(w http.ResponseWriter, r *http.Request) {
		apierr.WriteJSON(w, map[string]any{"presets": s.launcherPresets(r.Context())})
	})
}

// pickMachine is the machine to ask about a launcher the machines in has have: want when it has it, else the
// assistant's, the hub's own, then the others; the first of them online. false when none is.
func (s *Service) pickMachine(ctx context.Context, has []string, want string) (string, bool) {
	devices := s.devices(ctx)
	local := ""
	for _, d := range devices {
		if d.Kind == "local" {
			local = d.ID
			break
		}
	}
	order := append([]string{want, s.settings(ctx).MachineID, local}, has...)
	for _, id := range order {
		if id == "" || !slices.Contains(has, id) {
			continue
		}
		if slices.ContainsFunc(devices, func(d Device) bool { return d.ID == id && d.Online }) {
			return id, true
		}
	}
	return "", false
}

// providerModels is GET /api/v1/model-config/providers/{id}/models: a launcher provider's /model list for Model configuration.
// Model configuration is not one machine's, so the list comes from a machine that has the
// launcher (pickMachine), and the answer says which. Other providers have no list to ask for: a plugin's comes with
// it, an API connection has none.
func (s *Service) providerModels(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 70*time.Second)
	defer cancel()
	name, ok := strings.CutPrefix(r.PathValue("id"), "launcher.")
	if !ok || name == "" {
		apierr.Write(w, http.StatusNotFound, i18n.Err("assistant-models_launchers.err_no_models"))
		return
	}
	found, everywhere := name == "claude", name == "claude"
	var has []string
	for _, v := range s.launcherViews(ctx) {
		if v.Name != name {
			continue
		}
		if v.Kind == "api" {
			apierr.Write(w, http.StatusNotFound, i18n.Err("assistant-models_launchers.err_api_no_models"))
			return
		}
		found = true
		if compat.Source(v.Source) == "persona" { // personad launch runs on every computer in the provider's scope
			if l, ok := s.managedNamed(ctx, name); ok {
				for _, d := range s.devices(ctx) {
					if s.scopeReason(l, d.ID) == "" {
						has = append(has, d.ID)
					}
				}
				continue
			}
		}
		everywhere = everywhere || len(v.Machines) == 0
		has = append(has, v.Machines...)
	}
	if !found {
		apierr.Write(w, http.StatusNotFound, i18n.Err("assistant-models_launchers.err_no_provider"))
		return
	}
	if everywhere {
		has = has[:0]
		for _, d := range s.devices(ctx) {
			has = append(has, d.ID)
		}
	}
	machine, ok := s.pickMachine(ctx, has, r.URL.Query().Get("machine"))
	if !ok {
		apierr.Write(w, http.StatusServiceUnavailable, i18n.Err("assistant-models_launchers.err_all_offline"))
		return
	}
	res, err := s.askLauncherModels(ctx, machine, name, r.URL.Query().Get("refresh") == "1")
	if err != nil {
		writeLauncherModelsErr(w, err)
		return
	}
	apierr.WriteJSON(w, struct {
		proto.LauncherModels
		Machine string `json:"machine"`
	}{s.withCustomModels(ctx, machine, name, res), machine})
}

// writeLauncherModelsErr answers a failed /model list: a node too old to list them is 404 like an older hub (the apps
// leave the picker out instead of offering a retry that cannot work).
func writeLauncherModelsErr(w http.ResponseWriter, err error) {
	if kind := launcherdiag.Of(err); launcherdiag.Message(kind) != nil {
		apierr.WriteCode(w, http.StatusBadGateway, kind, launcherdiag.Message(kind))
		return
	}
	if strings.HasPrefix(err.Error(), "unknown method") {
		apierr.WriteCode(w, http.StatusNotFound, proto.CodeNodeOutdated, i18n.Err("assistant-models_launchers.err_node_outdated"))
		return
	}
	apierr.Call(w, err)
}
