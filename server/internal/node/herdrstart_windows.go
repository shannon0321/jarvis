package node

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/shannon0321/jarvis/server/internal/herdr"
	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/osproc"
)

// launchHerdrServer starts herdr's headless server detached on Windows so it outlives the node.
func launchHerdrServer(ctx context.Context, bin, sock string) (<-chan error, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	home, _ := os.UserHomeDir()
	env := withHerdrSession(os.Environ(), herdr.Session())
	logPath := filepath.Join(filepath.Dir(sock), "herdr-server.log")
	out, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, fmt.Errorf("herdr server log: %w", err)
	}
	cmd := exec.Command(bin, "server", "--allow-unelevated-clients")
	cmd.Env = env
	if home != "" {
		cmd.Dir = home
	}
	cmd.Stdout, cmd.Stderr = out, out
	cmd.SysProcAttr = osproc.DetachedAttr()
	if err := cmd.Start(); err != nil {
		out.Close()
		return nil, fmt.Errorf("start herdr server: %w", err)
	}
	exited := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		out.Close()
		exited <- err
	}()
	return exited, nil
}

func lockHerdrDir(string) (func(), error) { return func() {}, nil }

// herdrPaneShell: herdr on Windows does not read HERDR_AGENT, so nothing types it (hostherdr.go). A var for tests.
var herdrPaneShell = func() string { return "" }

// adoptedPaneShells: an adopted pane whose innermost program is PowerShell or pwsh takes a new PowerShell pane's
// handoff; any other stack is used as it is (windowsAdoptedPaneShells). A var for tests.
var adoptedPaneShells = windowsAdoptedPaneShells

// freshPaneShells resolves a new pane. Only classic herdr gets foreground/config detection and a PowerShell default.
// Every unnamed nonclassic pane returns main's empty fallback; a host-named non-PowerShell shell stays as reported.
func (n *Node) freshPaneShells(ctx context.Context, launch host.Launcher, created *host.Created) []string {
	classic := created.Pane.Kind == host.Herdr
	if created.Shell != "" || !classic {
		return windowsPaneShellDecision(classic, created.Shell, nil, "")
	}
	var foreground []string
	if f, ok := launch.(host.ForegroundNamer); ok {
		if names, err := f.PaneForeground(ctx, created.Pane); err == nil {
			foreground = names
		}
	}
	if windowsForegroundUsable(foreground) {
		return windowsPaneShellDecision(true, "", foreground, "")
	}
	return windowsPaneShellDecision(true, "", foreground, herdr.TerminalDefaultShell(n.home))
}
