package node

import (
	"slices"

	claudeprofile "github.com/shannon0321/jarvis/server/internal/node/harness/claude/profile"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

var claudeProvider = claudeprofile.ProviderPolicy{Capacity: providerCapacity}

func envClearFor(l proto.ManagedLauncher) []string {
	clear := claudeProvider.ClearEnvironment(l)
	if l.AgentType() == "codex" && !slices.Contains(clear, openCodeSessionEnv) {
		clear = append(clear, openCodeSessionEnv)
	}
	return clear
}

// claudeModelArg is claudeProvider.ModelArg for launcher by name: the --model every claude start passes (an assistant
// conversation, a terminal Agent, a check, a typed /model). A launcher Persona does not manage (plain claude, a shell
// launcher) keeps model as it is: its own environment resolves the alias.
func (n *Node) claudeModelArg(launcher, model string) string {
	if l, ok := n.managedLauncher(launcher); ok {
		return claudeProvider.ModelArg(l, model)
	}
	return model
}
