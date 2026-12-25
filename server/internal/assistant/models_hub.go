package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/bus"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/quota"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// What the hub's plugins ask of the model configuration (assistantwire.MethodModels*): whether "Sorting" can be called
// (a plugin whose inbox needs it is switched on only then), which launchers have a gateway, and requests to a launcher's gateway sent with its key
// (the quota plugins, the plugins' launcher sections). The hub never gets a key or a model call.

// modelsRequest answers the hub's models.* calls (bus.go's request); false for any other method.
func (s *Service) modelsRequest(ctx context.Context, method string, params json.RawMessage) (any, bool, error) {
	var p struct {
		Purpose string         `json:"purpose"`
		Name    string         `json:"name"`
		Machine string         `json:"machine"`
		HTTP    *quota.Request `json:"http"`
	}
	switch method {
	case assistantwire.MethodExtensionIdentity:
		return map[string]bool{"supported": true}, true, nil
	case assistantwire.MethodModelsUsable, assistantwire.MethodModelsLauncherHTTP:
	case assistantwire.MethodModelsLaunchers:
		return map[string]any{"launchers": s.gatewayLaunchers(ctx)}, true, nil
	case assistantwire.MethodModelsExtensionComplete: // an extension's model.complete (model_rpc.go)
		out, err := s.extensionComplete(ctx, params)
		return out, true, err
	default:
		return nil, false, nil
	}
	if len(params) > 0 {
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, true, &rpc.Error{Code: bus.CodeInvalidParams, Message: method + ": " + err.Error()}
		}
	}
	if method == assistantwire.MethodModelsUsable {
		b, err := s.resolveModel(ctx, p.Purpose)
		if err != nil || !s.modelUsable(ctx, b) {
			return map[string]any{"usable": false}, true, nil
		}
		name := b.Provider
		for _, v := range s.modelProviders(ctx) {
			if v.ID == b.Provider {
				name = cmpOr(v.Name, v.ID)
				break
			}
		}
		return map[string]any{"usable": true, "provider": name, "model": b.Model}, true, nil
	}
	out, err := s.launcherHTTP(ctx, p.Name, p.Machine, p.HTTP)
	return out, true, err
}

// gatewayLaunchers is models.launchers: every launcher with a gateway address, names and addresses only (no key).
func (s *Service) gatewayLaunchers(ctx context.Context) []assistantwire.GatewayLauncher {
	out := []assistantwire.GatewayLauncher{}
	for _, v := range s.launcherViews(ctx) {
		if v.BaseURL != "" {
			out = append(out, assistantwire.GatewayLauncher{Name: v.Name, BaseURL: v.BaseURL})
		}
	}
	return out
}

// launcherHTTP answers models.launcher_http. Gateway requests through a node leave its key on that machine.
func (s *Service) launcherHTTP(ctx context.Context, name, machine string, r *quota.Request) (any, error) {
	if r == nil {
		gateway, err := s.launcherGateway(ctx, name, machine)
		if err != nil {
			return nil, err
		}
		return map[string]any{"base_url": gateway.BaseURL, "machine": gateway.Machine}, nil
	}
	local, id, err := s.launcherGatewayTarget(ctx, name, machine)
	if err != nil {
		return nil, err
	}
	if local != nil {
		key, err := s.openLauncherKey(ctx, local.KeySealed, local.Name, "")
		if err != nil {
			return nil, errors.New(i18n.Localize(err, s.lang(ctx)))
		}
		return quota.Do(ctx, &http.Client{Timeout: 25 * time.Second}, local.BaseURL, key, *r)
	}
	params := s.launcherParams(ctx, id, name, map[string]any{})
	params["http"] = r
	var resp quota.Response
	err = s.call(ctx, id, assistantwire.DeviceLaunchersHTTP, params, &resp)
	return resp, err
}

func (s *Service) launcherGateway(ctx context.Context, name, machine string) (models.Gateway, error) {
	local, id, err := s.launcherGatewayTarget(ctx, name, machine)
	if err != nil {
		return models.Gateway{}, err
	}
	if local != nil {
		for _, d := range s.devices(ctx) {
			if d.Kind == "local" {
				id = d.ID
				break
			}
		}
		return models.Gateway{BaseURL: local.BaseURL, Machine: id}, nil
	}
	var gw struct {
		BaseURL string `json:"base_url"`
	}
	params := s.launcherParams(ctx, id, name, map[string]any{})
	if err := s.call(ctx, id, assistantwire.DeviceLaunchersHTTP, params, &gw); err != nil {
		if strings.Contains(err.Error(), "unknown method") {
			d, _ := s.device(ctx, id)
			return models.Gateway{}, errors.New(i18n.T(s.lang(ctx), "assistant-models_launchers.quota_node_outdated", i18n.Args{"name": d.Name}))
		}
		return models.Gateway{}, err
	}
	return models.Gateway{BaseURL: gw.BaseURL, Machine: id}, nil
}

// launcherGatewayTarget selects a managed provider or a node that has the launcher.
func (s *Service) launcherGatewayTarget(ctx context.Context, name, machine string) (*storedLauncher, string, error) {
	for _, view := range s.launcherViews(ctx) {
		if view.Name != name {
			continue
		}
		if compat.Source(view.Source) != "persona" {
			id, ok := s.pickMachine(ctx, view.Machines, machine)
			if !ok {
				return nil, "", &rpc.Error{Code: assistantwire.CodeMachineOffline, Message: apierr.ErrOffline.Error()}
			}
			return nil, id, nil
		}
		for _, l := range s.storedLaunchers(ctx) {
			if l.Name != name {
				continue
			}
			if l.BaseURL == "" {
				return nil, "", &rpc.Error{Code: assistantwire.CodeNoGateway, Message: i18n.T(s.lang(ctx), "assistant-models_launchers.no_gateway")}
			}
			return &l, "", nil
		}
		break
	}
	return nil, "", &rpc.Error{Code: assistantwire.CodeNoLauncher, Message: "no such launcher"}
}
