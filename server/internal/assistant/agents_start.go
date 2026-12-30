package assistant

import (
	"cmp"
	"context"
	"fmt"

	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// What a new or resumed Agent runs on: the manager's. The hub asks before it starts one the app asked for
// (agents.start_params) and before a message resumes one nothing says the launcher of (agents.resume_params); the
// assistant's own starts (agents_start, a task's agents) come here directly.

// The Agents business's names on the bus (assistantwire/agents.go).
type (
	WorkReport        = assistantwire.WorkReport
	SessionWork       = assistantwire.SessionWork
	AgentStartParams  = assistantwire.AgentStartParams
	AgentResumeParams = assistantwire.AgentResumeParams
	SessionSeen       = assistantwire.SessionSeen
)

const (
	MethodAgentStartParams  = assistantwire.MethodAgentStartParams
	MethodAgentResumeParams = assistantwire.MethodAgentResumeParams
	EventSessionSeen        = assistantwire.EventSessionSeen
	CodeGone                = assistantwire.CodeGone
)

// AgentStartParams is agents.start_params: the start's params with what the Agent runs on (Model Settings › Agents, over it
// the launcher, model and effort the app picked for this start). A resumed session keeps what it runs on (the node knows).
// A model configuration that cannot run is the app's to hear (bad_request).
func (s *Service) AgentStartParams(ctx context.Context, p AgentStartParams) (map[string]any, error) {
	params := p.Params
	if params == nil {
		params = map[string]any{}
	}
	delete(params, "external")
	delete(params, "context_tier")
	delete(params, "context_binding")
	if launcher, _ := params["launcher"].(string); proto.IsExternalLauncher(launcher) {
		return nil, badRequest(i18n.Err("external-adapter.purpose_unsupported"), s.appLang(ctx, p.Lang))
	}
	if resume, _ := params["resume_session_id"].(string); resume != "" {
		if params["context_policy"] != nil {
			return nil, badRequest(contextpolicy.Refuse(contextpolicy.RequiresRebind), s.appLang(ctx, p.Lang))
		}
		if err := checkStartSpeed(params, startAgent{}, resume); err != nil {
			return nil, badRequest(err, s.appLang(ctx, p.Lang))
		}
		delete(params, "speed")
	} else {
		own, err := s.resolveStart(ctx, params)
		if err != nil {
			return nil, badRequest(err, s.appLang(ctx, p.Lang)) // a typed model that is no id among them
		}
		if params["launch"] != "engine" {
			return nil, badRequest(fmt.Errorf("purpose %q requires engine launch for session.start", "agent.new"), s.appLang(ctx, p.Lang))
		}
		// Held to what the computer has (#2640): a launcher picked that it lacks is refused, a default it lacks gives
		// way to one it has.
		var agent startAgent
		if m, ok := s.device(ctx, p.MachineID); ok {
			var note string
			note, agent, err = s.fitNewLauncher(ctx, m, own, params)
			if err != nil {
				return nil, badRequest(err, s.appLang(ctx, p.Lang))
			}
			if err := checkStartSpeed(params, agent, ""); err != nil {
				return nil, badRequest(err, s.appLang(ctx, p.Lang))
			}
			if mode, _ := params["permission_mode"].(string); mode != "" && own.permission == "" && !agent.supportsPermissionMode(mode) {
				delete(params, "permission_mode")
			}
			leaveLauncherNote(ctx, note) // the app says so (agents_bus.go launcher_note, #4661)
		}
		name, _ := params["launcher"].(string)
		launcher := proto.Launcher{Name: name, AgentType: agent.agent, Source: agent.source}
		if launcher.AgentType == "" {
			launcher.AgentType = s.namedCLI(ctx, p.MachineID, name)
		}
		// A plug-in's hosted CLI describes the session. Sending it as an
		// agent_type override would route the start to the built-in companion.
		_, builtin := harnesspolicy.EngineOf(launcher.AgentType)
		hosted := builtin && runtimeLauncher(launcher) && launcher.Source != launcher.AgentType
		if declared, _ := params["agent_type"].(string); declared != "" && name == own.launcher {
			launcher.AgentType = declared
		} else if !hosted && launcher.AgentType != "" {
			params["agent_type"] = launcher.AgentType
		}
		if asked, _ := params["async"].(bool); asked {
			nodes, _ := s.physicalDevices().(nodeAnnouncer)
			runtimeAsync := nodes != nil && nodes.NodeAnnounced(p.MachineID, nodeproto.RuntimeAsyncStart)
			params["async"] = !hosted && harnesspolicy.CanStartPending(launcher, runtimeAsync)
		}
		if name != "" {
			if err := s.resolveAgentSelection(ctx, p.MachineID, name, params, own); err != nil {
				if _, scoped := err.(*rpc.Error); scoped {
					return nil, err
				}
				return nil, badRequest(err, s.appLang(ctx, p.Lang))
			}
		}
		if err := s.wireStartSpeed(ctx, p.MachineID, params); err != nil {
			return nil, badRequest(err, s.appLang(ctx, p.Lang))
		}
	}
	delete(params, "launcher_default_effort")
	setPlanThen(params, false)
	return params, nil
}

// A new Agent and a launcher-less resume both follow the New Agent binding.
// Older nodes already admit named choices locally, but an unnamed default still needs a catalog check.
func (s *Service) resolveAgentSelection(ctx context.Context, machine, name string, params map[string]any, own startPick) error {
	model, _ := params["model"].(string)
	if model != "" && !s.startTakesContext(ctx, machine, name, params) {
		return s.launcherScopeErr(ctx, machine, name)
	}
	effort, _ := params["effort"].(string)
	return s.resolveLaunchSelection(ctx, machine, models.SelectionRequest{
		Launcher: name, Model: model, Effort: effort, ExplicitLauncher: own.launcher != "", ExplicitModel: own.model != "",
		NamesDefault: s.namesChatDefault(ctx, "agent.new"),
	}, params)
}

// AgentResumeParams is agents.resume_params: a message that resumes an Agent started outside Persona (nothing on its
// machine says its launcher) goes on Model Settings › Agents' launcher and model rather than plain claude, which may not be
// signed in there (node/sendsafe.go resumeLauncher). When that cannot run as a launcher the message goes as it was.
func (s *Service) AgentResumeParams(ctx context.Context, p AgentResumeParams) (map[string]any, error) {
	params := p.Params
	if params == nil {
		params = map[string]any{}
	}
	delete(params, "external")
	if launcher, _ := params["launcher"].(string); proto.IsExternalLauncher(launcher) {
		return nil, badRequest(i18n.Err("external-adapter.purpose_unsupported"), s.requestCtxLang(ctx))
	}
	if err := checkStartSpeed(params, startAgent{}, p.SessionID); err != nil {
		return nil, badRequest(err, s.requestCtxLang(ctx))
	}
	delete(params, "speed")
	q := map[string]any{}
	if err := s.applyModel(ctx, "agent.new", q); err != nil {
		s.logf("resume %s: 新建 Agent's launcher not applied: %v", p.SessionID, err)
		return params, nil
	}
	// One the computer lacks gives way to one it has (#2640; a default is never refused).
	if m, ok := s.device(ctx, p.MachineID); ok {
		if _, _, err := s.fitLauncher(ctx, m, startPick{}, q); err != nil {
			s.logf("resume %s: the New Agent launcher not applied: %v", p.SessionID, err)
			return params, nil
		}
	}
	if name, _ := q["launcher"].(string); s.resolveAgentSelection(ctx, p.MachineID, name, q, startPick{}) != nil {
		return params, nil // the configured launcher or model cannot be used here
	}
	for _, k := range []string{"launcher", "model", "effort", "model_fingerprint"} {
		if v, ok := q[k]; ok {
			params[k] = v
		}
	}
	return params, nil
}

// nameStartedAgent records the dispatched Agent's initial Persona title. Use the actual tab label when the host
// made the requested name unique. A later CLI or Persona rename can replace it.
func (s *Service) nameStartedAgent(ctx context.Context, machine string, c proto.Session, requested string) string {
	if requested == "" || c.SessionID == "" {
		return requested
	}
	title := cmp.Or(c.HerdrTabName(), requested)
	if err := s.putInitialAgentTitle(ctx, machine, c.SessionID, title, true); err != nil {
		s.logf("dispatch: save session title for %q/%q: %v", machine, c.SessionID, err)
	} else {
		s.publishSessions(machine)
	}
	return title
}

// defaultTabName: a name nobody chose — the old fixed "persona", herdr's numbers, the agent-<n> fallback.
var defaultTabName = lazyre.New(`^(persona(-\d+)?|\d+|agent-\d+)?$`)
