package node

import (
	"context"
	"os"

	claudeprofile "github.com/shannon0321/jarvis/server/internal/node/harness/claude/profile"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A launcher alias can bring its own settings (`alias work="claude --settings ~/.claude/settings.work.json …"`, with
// the gateway, its token and the model in that file's env). Every claude start Persona makes adds its own --settings
// after the launcher's words (the hooks that bring questions, permission requests and turn ends to the phone), and
// Claude Code keeps only the last --settings it is given: the launcher's file was dropped, and the claude it started
// answered every prompt with "Not logged in". So the start passes one file that is both: the launcher's settings
// with Persona's hooks added to its own, as the last --settings. That is for a claude that does not load plugins: one
// that does gets the hooks as a plugin (hooksplugin.go), and nothing of the launcher's is replaced, a function's
// --settings too, which no merge can see.

// claudeSettings is the --settings a claude start of launcher passes: ours (a file in n.dir), or, when the launcher
// defines an alias with its own --settings, the two merged into launcher-settings/<launcher>-<ours>. cwd is where claude
// runs (a relative path in the alias is from there). Anything wrong with the launcher's file: ours, as before.
func (n *Node) claudeSettings(ctx context.Context, launcher, ours, cwd string, configDir ...string) string {
	if m, ok := n.managedLauncher(launcher); ok {
		// A managed launcher has no settings file of its own, but its gateway and key must beat the user's global
		// settings env (another gateway): put them in ours.
		if path, err := n.mergeManagedSettings(launcher, m, ours, configDir...); err != nil {
			n.logf("launcher %s: its gateway not merged with Persona's settings: %v", launcher, err)
			return ours
		} else {
			return path
		}
	}
	own := n.launcherOwnSettings(ctx, launcher)
	if own == "" {
		return ours
	}
	path, err := n.mergeLauncherSettings(launcher, own, ours, cwd)
	if err != nil {
		// Not the value: an inline --settings '{…}' can hold a token.
		n.logf("launcher %s: its own --settings not merged with Persona's, it will be ignored: %v", launcher, err)
		return ours
	}
	return path
}

// launcherOwnSettings is the --settings the launcher's alias gives claude, "" for none (plain claude, a managed
// launcher, a function, an alias without one). The list is read first when it has not been since the node started.
func (n *Node) launcherOwnSettings(ctx context.Context, launcher string) string {
	if launcher == "" {
		return ""
	}
	if _, ok := n.managedLauncher(launcher); ok {
		return "" // personad launch sets its environment and execs claude: no settings of its own
	}
	launcherCache.Lock()
	loaded := !launcherCache.at.IsZero()
	launcherCache.Unlock()
	if recovery, _ := assistantRecoveryOf(ctx); !loaded && recovery == nil {
		_, _ = n.launchers(ctx)
	}
	launcherCache.Lock()
	defer launcherCache.Unlock()
	return launcherCache.settings[launcher]
}

func (n *Node) mergeLauncherSettings(launcher, own, ours, cwd string) (string, error) {
	return claudeprofile.MergeLauncherSettings(n.dir, n.home, launcher, own, ours, cwd)
}

func (n *Node) mergeManagedSettings(launcher string, l proto.ManagedLauncher, ours string, configDir ...string) (string, error) {
	return claudeprofile.MergeManagedSettings(claudeprofile.ManagedSettings{
		StateDir: n.dir, Launcher: launcher, BaseFile: ours,
		Env: managedSettingsEnv(l), UserNoProxy: n.userNoProxy(l, configDir...),
		MergeNoProxy: claudeprofile.MergesNoProxy(l), ProfileSelected: len(configDir) > 0, HostEnv: os.Environ(),
	})
}

func (n *Node) userSettingsEnv(env map[string]any, configDir ...string) map[string]any {
	dir := n.defaultClaudeDir()
	if len(configDir) > 0 {
		dir = configDir[0]
	}
	return claudeprofile.UserSettingsEnv(n.home, dir, env)
}

// userNoProxy is the bypass lists the user's settings env sets for l's claude, by spelling (userSettingsEnv): what
// Claude Code applies over the environment it starts with, so they come before the shell's or the node's (#6238).
func (n *Node) userNoProxy(l proto.ManagedLauncher, configDir ...string) map[string]string {
	env := map[string]any{}
	if len(configDir) == 0 {
		env["CLAUDE_CONFIG_DIR"] = claudeProvider.Environment(l, "", "", false)["CLAUDE_CONFIG_DIR"]
	}
	user := n.userSettingsEnv(env, configDir...)
	out := map[string]string{}
	for _, k := range []string{"NO_PROXY", "no_proxy"} {
		if v, _ := user[k].(string); v != "" {
			out[k] = v
		}
	}
	return out
}
