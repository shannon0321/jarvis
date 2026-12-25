package node

import (
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"

	"github.com/shannon0321/jarvis/server/internal/claudeplugin"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The Persona plugin for Claude Code (internal/claudeplugin): the
// resident node keeps it installed by itself (on macOS and Windows unless turned off on the computer), says how it
// stands in node.info's claude_plugin and, when that changes, in a "claude.plugin" notification. `personad
// claude-plugin` (and `persona-link plugin`, which runs it) checks and changes it by hand.

// claudePluginKeeper is the resident node's keeper (nil in a node that is not resident).
var claudePluginKeeper atomic.Pointer[claudeplugin.Keeper]

// claudePluginAuto: where the plugin is installed without being asked: macOS and Windows.
var claudePluginAuto = runtime.GOOS == "darwin" || runtime.GOOS == "windows"

// ClaudePluginManager is the plugin's manager for this computer: the user's Claude Code config directories, the CLI
// found the way the node finds it, the plugin this build carries.
func ClaudePluginManager(logf func(string, ...any)) *claudeplugin.Manager {
	home := userHome()
	data := identity.DataDir(home)
	bundle, err := claudeplugin.Embedded()
	if err != nil && logf != nil {
		logf("claude plugin: the plugin this build carries is unreadable: %v", err)
	}
	return &claudeplugin.Manager{
		DataDir:     data,
		Bundle:      bundle,
		Dirs:        claudePluginDirs(home, data, os.Getenv("CLAUDE_CONFIG_DIR")),
		FindClaude:  findClaudeCLI,
		Logf:        logf,
		DefaultAuto: claudePluginAuto,
	}
}

// claudePluginDirs are the config directories the plugin goes into: the user's default (~/.claude) and the one this
// node's environment names. Never a profile
// of Persona's own under its data directory, nor the directories other claudes were seen with (automation runs claude
// with throwaway ones).
func claudePluginDirs(home, data, env string) []string {
	dirs := []string{filepath.Join(home, ".claude")}
	if env = strings.TrimSpace(env); env != "" {
		env = proto.ExpandHome(env, home)
		if rel, err := filepath.Rel(data, env); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			dirs = append(dirs, env)
		}
	}
	return dirs
}

// findClaudeCLI is the Claude Code CLI on this computer: the one on PATH, or where the node finds it
// (agentExecutable).
func findClaudeCLI(ctx context.Context) (claudeplugin.Claude, bool) {
	exe, err := claudeExecutable()
	if err != nil {
		return claudeplugin.Claude{}, false
	}
	v := claudeplugin.Version(ctx, claudeplugin.ExecRunner(os.TempDir()), exe, filepath.Join(userHome(), ".claude"))
	if v == "" {
		return claudeplugin.Claude{}, false
	}
	return claudeplugin.Claude{Exe: exe, Version: v}, true
}

// StartClaudePlugin starts the resident node's keeper (runResident).
func StartClaudePlugin(ctx context.Context, logger *log.Logger) {
	k := claudeplugin.NewKeeper(ClaudePluginManager(logger.Printf))
	claudePluginKeeper.Store(k)
	go k.Run(ctx)
}

// claudePluginStatus is node.info's claude_plugin: the keeper's latest, else what the last check left (a node that
// is not resident reads the file the resident one or a command wrote). nil when nothing has been checked.
func (n *Node) claudePluginStatus() *proto.ClaudePlugin {
	if k := claudePluginKeeper.Load(); k != nil {
		return k.Status()
	}
	st, err := claudeplugin.ReadStatus(n.dir)
	if err != nil {
		return nil
	}
	return st
}

// watchClaudePlugin tells the hub each new status while this connection lasts.
func (n *Node) watchClaudePlugin(ctx context.Context) {
	k := claudePluginKeeper.Load()
	if k == nil {
		return
	}
	stop := k.Subscribe(func(st proto.ClaudePlugin) { _ = n.peer.Notify("claude.plugin", st) })
	<-ctx.Done()
	stop()
}

// ClaudePluginCommand is `claude-plugin <op>` (nodecmd): the status after op, as JSON.
func ClaudePluginCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	logger := log.New(stderr, "", 0)
	return claudeplugin.Command(ctx, ClaudePluginManager(logger.Printf), args, stdout, stderr)
}
