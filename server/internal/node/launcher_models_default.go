package node

import (
	"context"
	"maps"
	"os"
	"path/filepath"

	claudeprofile "github.com/shannon0321/jarvis/server/internal/node/harness/claude/profile"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Claude's initialize catalog marks its account recommendation as "default",
// even when the launcher's own --settings selects another model. Keep that
// native alias and its resolution, but identify the model a launch with no
// override uses, using the CLI's catalog when no override identifies a model.
func (n *Node) launcherSettingsModelDefault(ctx context.Context, launcher, cwd string, models []proto.AgentModel) []proto.AgentModel {
	// A wrapper we cannot inspect may add a model/effort flag or inherit a different environment. Its native
	// catalog stays authoritative; a settings file alone cannot establish what a new conversation will run.
	p, err := n.launcherProbe(ctx, launcher)
	if err != nil || p.Agent != "claude" || p.Shell == nil {
		return models
	}
	env, settings, known := n.launcherModelEnvironment(p, cwd)
	if !known {
		return models
	}
	if own := n.launcherOwnSettings(ctx, launcher); own != "" {
		explicit, err := claudeprofile.ReadLauncherSettings(own, cwd, n.home)
		if err != nil {
			return models
		}
		maps.Copy(settings, explicit)
	}
	return claudeprofile.ConfiguredModelDefault(settings, env, p.Args, models)
}

// launcherModelEnvironment includes the shell's inherited variables, the launcher's changes and its profile's
// settings env. The explicit --settings env is applied last by configuredClaudeModelDefault.
func (n *Node) launcherModelEnvironment(p Probe, cwd string) (map[string]string, map[string]any, bool) {
	if p.Shell == nil {
		return nil, nil, false
	}
	env := maps.Clone(p.Shell)
	for _, key := range p.Unset {
		delete(env, key)
	}
	maps.Copy(env, p.Env)
	dir := filepath.Join(n.home, ".claude")
	if value := env["CLAUDE_CONFIG_DIR"]; value != "" {
		var known bool
		dir, known = claudeprofile.AbsoluteDirectory(n.home, value)
		if !known {
			return nil, nil, false
		}
	}
	user, err := claudeprofile.ReadLauncherSettings(filepath.Join(dir, "settings.json"), cwd, n.home)
	if err != nil && !os.IsNotExist(err) {
		return nil, nil, false
	}
	if user == nil {
		user = make(map[string]any)
	}
	maps.Copy(env, claudeprofile.StringSettingsEnv(user))
	return env, user, true
}
