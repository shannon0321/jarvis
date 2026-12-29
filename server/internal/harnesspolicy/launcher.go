package harnesspolicy

import (
	"cmp"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// LauncherCLI is the CLI launcher l starts: what its computer says (proto.Launcher.AgentType), what an older one says of
// a launcher that does not run Claude Code (Agent), else what its name alone stands for.
func LauncherCLI(l proto.Launcher) string { return cmp.Or(l.AgentType, l.Agent, NamedCLI(l.Name)) }

// IsCodexCompanion identifies a launcher advertised by the native Codex runtime. A hosted Codex CLI has its host as the source.
func IsCodexCompanion(source, agent string) bool { return source == "codex" && agent == "codex" }

// NamedCLI is the CLI a launcher's name alone stands for: the engine of that name, else Claude Code, which every other
// launcher runs unless something says otherwise.
func NamedCLI(name string) string {
	e, ok := EngineOf(name)
	if !ok {
		e, _ = UnnamedEngine()
	}
	return e.ID
}

// CanStartPending reports whether the node can reserve this launcher's session ID
// before startup. A terminal can do this for Claude even before runtime_async_start_v1.
// Older launcher lists identify desktop imports only by their reserved names.
func CanStartPending(l proto.Launcher, runtimeAsync bool) bool {
	if AppLauncherSource(l.Source) || l.Source == proto.SourceClaudeDesktop ||
		l.Name == "claude-desktop" || l.Name == "codex-app" {
		return false
	}
	engine, builtin := EngineOf(LauncherCLI(l))
	return builtin && (runtimeAsync || engine.ID == "claude" && l.Source != engine.ID)
}

// DescribeLauncher is what the sessions launcher l starts can do: its engine's declaration (Harness) with what the row
// itself says of a runtime's launcher. personaMCP: they have Persona's MCP tools of their own.
func DescribeLauncher(l proto.Launcher, personaMCP bool) *proto.HarnessCapabilities {
	e, declared := EngineOf(LauncherCLI(l))
	d, app := e.Harness, AppLauncherSource(l.Source)
	var permModes []string
	if l.PermissionModes != 0 {
		permModes = l.PermissionModes.List()
	}
	// A CLI that takes its first message with the start (Codex) can start without one where its computer says so: an older
	// one cannot.
	h := &proto.HarnessCapabilities{
		SendWhileBusy:            cmp.Or(d.LauncherSendWhileBusy, proto.SendWhileBusyPersonaFifo),
		SupportedPermissionModes: permModes,
		ModelSwitchPolicy:        ModelSwitchOf(e.ID),
		SupportsTerminalView:     l.External == nil && !app,
		PromptOptional:           l.PromptOptional || d.PromptOptional && !d.InlineFirstPrompt && !app,
		AssistantBackend:         l.Assistant || d.AssistantBackend && !app,
		PersonaMcp:               personaMCP,
		InlineFirstPrompt:        d.InlineFirstPrompt,
		EffortDisplayOnly:        d.EffortDisplayOnly,
	}
	if !declared {
		return h
	}
	h.SlashCommands = !app
	h.DefaultPermissionMode = e.Permissions.DefaultMode()
	if len(permModes) == 0 {
		h.SupportedPermissionModes = e.Permissions.Supported()
	}
	if d.TerminalModes {
		h.SupportedEfforts = e.EffortLevels()
	}
	return h
}
