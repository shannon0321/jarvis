package machine

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/pathutil"
)

// WorktreeHosts binds checkout planning to the active terminal host.
type WorktreeHosts interface {
	Host(kind string) (host.Host, error)
	WorkspacePath(ctx context.Context, workspace, kind string) (string, error)
	GitPath(cwd string) (string, error)
	Directories(ctx context.Context, h host.Host) ([]WorkspaceDirectory, bool, error)
	SupportsCheckoutOnly(h host.Host) bool
	WorkspaceOpened(context.Context, host.Host, *host.Created)
}

type CheckoutAgents interface {
	Refresh(context.Context) error
	Snapshot() map[string]host.Agent
}

type WorktreeDependencies struct {
	Hosts       WorktreeHosts
	Agents      CheckoutAgents
	GitTimed    func(context.Context, string, time.Duration, ...string) (string, error)
	GitCommand  func(context.Context, string, ...string) *exec.Cmd
	VisiblePath func(string) string
	WriteFile   func(string, []byte) error
	Logf        func(string, ...any)
}

func (n *Service) git(ctx context.Context, dir string, args ...string) (string, error) {
	return n.gitTimed(ctx, dir, 15*time.Second, args...)
}

func (n *Service) gitTimed(ctx context.Context, dir string, timeout time.Duration, args ...string) (string, error) {
	return n.worktrees.GitTimed(ctx, dir, timeout, args...)
}

type WorktreeTarget struct {
	Kind           string
	WorkspaceID    string
	Cwd            string
	Branch         string
	AllowUntracked bool
}

type WorkspaceDirectory struct {
	Workspace string
	Cwd       string
	Fallback  bool
}

var ErrNoHoldingSpace = errors.New("no workspace holds this directory")

// HoldingDirectory finds the deepest stable workspace that contains dir.
// Foreground process directories participate only when no stable directory matches.
func HoldingDirectory(ctx context.Context, h host.Host, dir string, dirs []WorkspaceDirectory, native bool) (WorkspaceDirectory, error) {
	if !native {
		var spaces []host.Space
		layout, snapshotErr := h.Snapshot(ctx)
		if snapshotErr == nil && layout != nil && len(layout.Spaces) > 0 {
			spaces = layout.Spaces
		} else if l, ok := h.(host.Launcher); ok {
			var err error
			spaces, err = l.Spaces(ctx)
			if err != nil {
				return WorkspaceDirectory{}, err
			}
		} else {
			return WorkspaceDirectory{}, fmt.Errorf("%w: %s cannot do this", host.ErrUnsupported, h.Kind())
		}
		for _, space := range spaces {
			dirs = append(dirs, WorkspaceDirectory{Workspace: space.ID, Cwd: space.Cwd})
		}
	}
	d := pathutil.Real(filepath.Clean(dir))
	best, depth := WorkspaceDirectory{}, -1
	for _, fallback := range []bool{false, true} {
		for _, candidate := range dirs {
			if candidate.Fallback != fallback || candidate.Cwd == "" {
				continue
			}
			if cwd := pathutil.Real(filepath.Clean(candidate.Cwd)); within(d, cwd) && len(cwd) > depth {
				best, depth = candidate, len(cwd)
				best.Cwd = cwd
			}
		}
		if best.Workspace != "" {
			break
		}
	}
	if best.Workspace == "" {
		return WorkspaceDirectory{}, fmt.Errorf("%s 不在这台电脑的任何工作区里: %w", dir, ErrNoHoldingSpace)
	}
	return best, nil
}

func (n *Service) holdingDirectory(ctx context.Context, h host.Host, dir string) (WorkspaceDirectory, error) {
	dirs, native, err := n.worktrees.Hosts.Directories(ctx, h)
	if err != nil {
		return WorkspaceDirectory{}, err
	}
	return HoldingDirectory(ctx, h, dir, dirs, native)
}

func clipGitError(s string) string {
	const maxGitOutput = 2 << 10
	if len(s) <= maxGitOutput {
		return s
	}
	s = s[len(s)-maxGitOutput:]
	for !utf8.ValidString(s) && len(s) > 0 {
		s = s[1:]
	}
	return "…" + s
}
