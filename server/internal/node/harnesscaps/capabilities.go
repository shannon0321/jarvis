// Package harnesscaps projects node-observed harness behavior onto the session wire. It names no CLI: what an engine
// declares whatever a row observes is its declaration's (harnesspolicy.Engine.Harness), looked up by engine id.
package harnesscaps

import (
	"slices"

	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Decorate gives a row its own capabilities value. Some rows share a legacy
// capabilities pointer, so adding a harness descriptor must not mutate it.
func Decorate(s *proto.Session) {
	if s.Capabilities == nil {
		return
	}
	caps := *s.Capabilities
	caps.Harness = Describe(*s)
	s.Capabilities = &caps
}

// rowEngine is the engine of row s: the one its source kind belongs to, else the one it names, else, outside a
// runtime, the engine of a row that names none. ok is false for an engine Persona does not ship.
func rowEngine(s proto.Session) (harnesspolicy.Engine, bool) {
	if e, ok := harnesspolicy.EngineOfSource(s.SourceKind); ok {
		return e, true
	}
	if s.Agent == "" && s.SourceKind != proto.SourceRuntime {
		return harnesspolicy.UnnamedEngine()
	}
	return harnesspolicy.EngineOf(s.Agent)
}

// Describe computes the descriptor from the row's engine, source and observed capabilities.
func Describe(s proto.Session) *proto.HarnessCapabilities {
	c := s.Capabilities
	if c == nil {
		return nil
	}
	e, declared := rowEngine(s)
	d := e.Harness
	runtime := s.SourceKind == proto.SourceRuntime
	var permModes []string
	if c.PermissionModes != 0 {
		permModes = c.PermissionModes.List()
	}
	h := &proto.HarnessCapabilities{
		SendWhileBusy:            proto.SendWhileBusyReject,
		ModelSwitchPolicy:        proto.ModelSwitchPolicyUnsupported,
		SupportedPermissionModes: permModes,
		SupportedEfforts:         slices.Clone(s.Efforts),
		SupportsTerminalView:     c.Terminal,
		SupportsFork:             c.Fork || s.CanFork,
		SupportsRewindCode:       enabled(c.RewindCode),
		AssistantBackend:         s.Assistant,
	}

	if c.Send {
		switch {
		case c.NativeSteer:
			h.SendWhileBusy = proto.SendWhileBusyNativeSteer
		case c.QueueNextTurn || runtime || s.CodexRoute == "app_server" || slices.Contains(d.QueueSources, s.SourceKind):
			h.SendWhileBusy = proto.SendWhileBusyNativeQueue
		case s.PaneID != "":
			h.SendWhileBusy = proto.SendWhileBusyPersonaFifo
		}
	}

	if runtime {
		if c.Send && enabled(c.Model) {
			h.ModelSwitchPolicy = harnesspolicy.ModelSwitchOf(e.ID)
		}
		h.EffortDisplayOnly = d.EffortDisplayOnly
		h.InlineFirstPrompt = true
		return h
	}
	if !declared {
		return h
	}

	h.AssistantBackend = h.AssistantBackend || d.AssistantBackend
	h.PromptOptional, h.InlineFirstPrompt, h.EffortDisplayOnly = d.PromptOptional, d.InlineFirstPrompt, d.EffortDisplayOnly
	h.ResumableWhenStarted = slices.Contains(d.ResumableSources, s.SourceKind)
	h.SupportsNativeArchive = d.NativeArchive && !s.IsSubagent && (s.SourceThreadID != "" || s.SourceKind == "" && !s.Starting)
	h.PersonaMcp = d.PersonaMCP && s.StartedByPersona && !s.OffLauncher && s.AgentSurface != "desktop"
	if d.TerminalModes && enabled(c.Modes) {
		h.SupportedPermissionModes = e.Permissions.Supported()
		if !s.BypassAvailable && !s.Assistant {
			h.SupportedPermissionModes = slices.DeleteFunc(h.SupportedPermissionModes, func(mode string) bool { return mode == proto.ModeBypass })
		}
		if len(h.SupportedEfforts) == 0 {
			h.SupportedEfforts = e.EffortLevels()
		}
	}
	if c.Send && (enabled(c.Model) || d.UnreportedModel && c.Model == nil && s.SourceKind == "") {
		h.ModelSwitchPolicy = e.ModelSwitch
	}
	return h
}

func enabled(value *bool) bool { return value != nil && *value }

// AssistantMidTurn reports whether an assistant conversation on agent takes a message into its running turn natively,
// where the turn reads it at its next step (harnesspolicy.Harness.MidTurnInput). Another agent's message waits for the
// turn to end.
func AssistantMidTurn(agent string) bool {
	e, ok := harnesspolicy.EngineOf(agent)
	return ok && e.Harness.MidTurnInput
}
