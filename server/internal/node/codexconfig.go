package node

import (
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	codexprofile "github.com/shannon0321/jarvis/server/internal/node/harness/codex/profile"
)

func (n *Node) codexConfigPath() string { return codexprofile.ConfigPath(n.codexHome()) }

func (n *Node) getCodexSettings() ([]harness.Setting, error) {
	return codexprofile.Settings(n.codexConfigPath())
}

func (n *Node) setCodexSetting(key string, value any) error {
	return codexprofile.SetSetting(n.codexConfigPath(), key, value)
}
