package node

import (
	"path/filepath"

	"github.com/shannon0321/jarvis/server/internal/shellcmd"

	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"

	"github.com/shannon0321/jarvis/server/internal/node/assistantrt"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// assistantFallbackFit is the fit for conversation id on launcher: its last request from its transcript, the asked-for
// model's window (configured, else the launcher default it stands for, else the model that failed; else the window
// the transcript recorded), and the launcher's declared windows.
func (n *Node) assistantFallbackFit(id, launcher string, list proto.LauncherModels, configured, current string) assistantrt.ModelFit {
	windows := assistantRecoveryWindows(n, id, launcher, list)
	tokens, recorded := assistantRecoveryContext(n, id)
	return assistantrt.FitModel(list, configured, current, tokens, recorded, windows)
}

// assistantRecoveryContext is conversation id's last request in input tokens (the transcript's ContextTokens: a Codex
// rollout's token_count, Claude Code's last reply) and the window its transcript recorded (Codex's), 0 when not known;
// a variable for tests.
var assistantRecoveryContext = func(n *Node, id string) (tokens, window int) {
	m := n.metaOf(id)
	return m.contextTokens, m.contextWindow
}

// assistantRecoveryWindows reads windows already available locally for the current launcher.
var assistantRecoveryWindows = func(n *Node, id, launcher string, list proto.LauncherModels) map[string]int {
	var windows map[string]int
	if home := n.recoveryCodexHome(id, launcher, list.Agent); home != "" {
		windows = codex.ReadHomeModelWindows(home)
	}
	if managed, ok := n.managedLauncher(launcher); ok {
		if windows == nil {
			windows = map[string]int{}
		}
		for _, model := range list.Models {
			if limit := providerCapacity(managed, model.ID); limit > 0 {
				windows[model.ID] = harness.SmallerCapacity(windows[model.ID], limit)
			}
		}
	}
	return windows
}

func (n *Node) recoveryCodexHome(id, launcher, agent string) string {
	if harness.BuiltinStartRoute(agent) != harness.StartCodex {
		return ""
	}
	if source, ok := n.codexSource(id); ok {
		return source.home
	}
	if managed, ok := n.managedLauncher(launcher); ok {
		for _, kv := range shellcmd.EnvAssignments(managed.Env) {
			if dir := proto.ExpandHome(kv[1], n.home); kv[0] == "CODEX_HOME" && filepath.IsAbs(dir) {
				return dir
			}
		}
	} else if harness.BuiltinStartRoute(launcher) == harness.StartCodex {
		return n.codexHome()
	}
	return ""
}
