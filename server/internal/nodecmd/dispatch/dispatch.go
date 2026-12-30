// Package dispatch routes compatibility commands without linking the node runtime.
package dispatch

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/shannon0321/jarvis/server/internal/link"
	"github.com/shannon0321/jarvis/server/internal/node/residentrelay"
	"github.com/shannon0321/jarvis/server/internal/osproc"
	"github.com/shannon0321/jarvis/server/internal/update"
)

// NodeCommand identifies the device commands accepted by both compatibility entries.
func NodeCommand(command string) bool {
	switch command {
	case "node", "hook", "mcp", "launch", "model-source", "codex-start", "tab-start",
		"node-launch-env", "node-agy-host", "node-agy-mcp", "tool", "tty-exec", "tty-runner",
		"ask", "notify", "decision", "office", "ops", "claude-plugin", "sysmon",
		"node-update-check", "node-update-watch":
		return true
	}
	return false
}

// Node replaces a standalone manager before it installs signal handlers. The node
// owns elevation, hooks, inherited descriptors and the command's exit status.
func Node(args []string) error {
	// The publisher keeps the resident on its own build until rollout.
	// Its existing socket must remain usable before any sibling is eligible.
	if args[0] == "node" && (len(args) == 1 || len(args) == 2 && args[1] == "--stdio") {
		if restarted, code, err := osproc.EnsureNodeElevation(args, args[1:]); err != nil {
			return err
		} else if restarted {
			os.Exit(code)
		}
		osproc.SealInherited()
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		ok, err := residentrelay.Relay(ctx, link.AttachSocket(), os.Stdin, os.Stdout)
		stop()
		if ok {
			return err
		}
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	file, note := update.NodeBeside(context.Background(), self, nil)
	if file == nil {
		return fmt.Errorf("no verified node beside %s: %s", self, note)
	}
	return Exec(file, append([]string{file.Name()}, args...))
}

// Exec consumes the handle used for the build and identity checks.
func Exec(file *os.File, argv []string) error {
	defer file.Close()
	path, err := update.ExecPath(file)
	if err != nil {
		return err
	}
	return osproc.Exec(path, argv, os.Environ())
}
