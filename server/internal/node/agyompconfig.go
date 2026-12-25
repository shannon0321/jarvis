package node

import (
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy"
	"github.com/shannon0321/jarvis/server/internal/noderunner"
)

func (n *Node) agyDataRoot() string { return agyDataRootFor(n.home) }

func agyDataRootFor(home string) string { return noderunner.AgyDataRoot(home) }

func (n *Node) agyConfigPath() string { return agy.ConfigPath(n.agyDataRoot()) }

func (n *Node) getAgySettings() ([]harness.Setting, error) {
	catalog, _ := launcherModelsOf(n.runtimes.launcherRuntime(agyAgent), agyAgent) // none while its driver is not connected
	return agy.Settings(n.agyConfigPath(), catalog.Models)
}

func (n *Node) setAgySetting(key string, value any) error {
	return agy.SetSetting(n.agyConfigPath(), key, value)
}
