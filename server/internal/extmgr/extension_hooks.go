package extmgr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/extension"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
)

func (h *Manager) RoleProfiles(_ context.Context) []json.RawMessage {
	var out []json.RawMessage
	if h.extensions != nil {
		for _, p := range h.extensions.reg.Snapshots() {
			if p.Record.Enabled && p.Manifest != nil && p.Problem == "" {
				var roles []json.RawMessage
				if json.Unmarshal(p.Manifest.Contributes["roles"], &roles) == nil {
					out = append(out, roles...)
				}
			}
		}
	}
	return out
}

func (h *Manager) HookRules(_ context.Context, in hookwire.Invocation) []hookwire.RuleConfig {
	var out []hookwire.RuleConfig
	if h.extensions == nil || !servesHook(in) {
		return out
	}
	for _, p := range h.extensions.reg.Snapshots() {
		for _, hook := range extensionHooks(p, in) {
			out = append(out, hookwire.RuleConfig{ID: p.Record.ID + "/" + hook.ID, Event: hook.Event, Priority: hook.Priority,
				Match: hook.Match, Handler: hookwire.HandlerConfig{Type: hookwire.Extension, ExtensionID: p.Record.ID, ContributionID: hook.ID,
					TimeoutMS: hook.TimeoutMS, FailurePolicy: hook.FailurePolicy}})
		}
	}
	return out
}

func extensionHooks(p *extension.Extension, in hookwire.Invocation) []hookwire.Contribution {
	if p == nil || !p.Record.Enabled || p.Manifest == nil || p.Problem != "" {
		return nil
	}
	var hooks []hookwire.Contribution
	if json.Unmarshal(p.Manifest.Contributes["hooks"], &hooks) != nil {
		return nil
	}
	return slices.DeleteFunc(hooks, func(h hookwire.Contribution) bool {
		return h.Event != in.Event || h.Plane != "" && h.Plane != in.Event.Plane()
	})
}

// servesHook: a hook runs on its event's plane, and PreToolCall and PostToolCall also on the manager, which judges the
// calls of Persona's tools (hookwire.ManagerMCPHooksV1).
func servesHook(in hookwire.Invocation) bool {
	return in.Event.Plane() == in.Plane ||
		in.Plane == hookwire.Manager && (in.Event == hookwire.PreToolCall || in.Event == hookwire.PostToolCall)
}

func (h *Manager) CallExtension(ctx context.Context, rule hookwire.HandlerConfig, in hookwire.Invocation) ([]byte, error) {
	method := "hook." + string(in.Event)
	if h.extensions == nil || !servesHook(in) || rule.Method != "" && rule.Method != method {
		return nil, errors.New("extension hook is unavailable")
	}
	hooks := extensionHooks(h.extensions.reg.Snapshot(rule.ExtensionID), in)
	i := slices.IndexFunc(hooks, func(h hookwire.Contribution) bool { return rule.ContributionID == "" || rule.ContributionID == h.ID })
	if i < 0 {
		return nil, errors.New("extension has no enabled contribution for this hook")
	}
	proc := h.extensions.get(rule.ExtensionID)
	if proc == nil || proc.proc == nil {
		return nil, fmt.Errorf("extension %s is not running", rule.ExtensionID)
	}
	params, err := extension.Targeted(in, hooks[i].ID)
	if err != nil {
		return nil, err
	}
	var out json.RawMessage
	err = proc.proc.Call(ctx, method, params, &out)
	return out, err
}
