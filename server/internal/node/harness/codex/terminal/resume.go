package terminal

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

type Tab struct {
	Session, Directory, Workspace, Title string
}

type ResumeRequest struct {
	Tab               Tab
	StateDir          string
	StartFile         []byte
	InPane, HasPrompt bool
	Timeout           time.Duration
}

// ResumeHost allocates and binds panes in the node's existing host registry.
type ResumeHost interface {
	Open(context.Context, Tab) (ResumePane, error)
	Bind(pane, session string)
	Observed(ctx context.Context, session, pane string) bool
}

type ResumePane interface {
	ID() string
	SettleShell(context.Context) error
	Run(context.Context, string) (func(), error)
	SettleStartup(context.Context)
	RecentOutput(context.Context) string
	ReconcileStart(context.Context, string, error) error
}

func ResumeArgs(argv []string, cwd, thread string, remote bool) []string {
	if remote {
		argv = append(argv, "-C", cwd)
	}
	return append(argv, "resume", thread)
}

// ResumeAliasArgs locates arguments added after the alias, allowing the start's
// explicit model selection to have replaced the alias's model.
func ResumeAliasArgs(argv, alias []string, withoutModel func([]string) []string) int {
	if len(argv) >= len(alias) && slices.Equal(argv[:len(alias)], alias) {
		return len(alias)
	}
	alias = withoutModel(alias)
	if len(argv) >= len(alias) && slices.Equal(argv[:len(alias)], alias) {
		return len(alias)
	}
	return -1
}

// Resume hands a private start file to the terminal helper and binds the pane
// once the host accepts the command. Native session observation confirms startup.
func Resume(ctx context.Context, req ResumeRequest, host ResumeHost, clock Clock) error {
	dir, err := os.MkdirTemp(req.StateDir, "codex-start-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "start.json")
	if err := os.WriteFile(file, req.StartFile, 0o600); err != nil {
		return err
	}
	pane, err := host.Open(ctx, req.Tab)
	if err != nil {
		return err
	}
	if req.InPane {
		if err := pane.SettleShell(ctx); err != nil {
			return err
		}
	} else {
		clock.Sleep(300 * time.Millisecond) // The new shell begins loading its startup files.
	}
	done, err := pane.Run(ctx, file)
	if err != nil {
		if req.InPane && req.HasPrompt {
			return pane.ReconcileStart(ctx, file, err)
		}
		return err
	}
	defer done()
	host.Bind(pane.ID(), req.Tab.Session)
	wait, cancel := clock.WithTimeout(ctx, req.Timeout)
	defer cancel()
	for {
		if host.Observed(wait, req.Tab.Session, pane.ID()) {
			// A startup dialog can still own the keyboard even after the host sees Codex.
			pane.SettleStartup(wait)
			return nil
		}
		select {
		case <-wait.Done():
			output := pane.RecentOutput(context.WithoutCancel(ctx))
			err := fmt.Errorf("Codex 没有在新标签页里接上会话 %s\n%s", req.Tab.Session, textfmt.LastLines(output, 12))
			if req.InPane && req.HasPrompt {
				return pane.ReconcileStart(ctx, file, err)
			}
			return err
		case <-clock.After(500 * time.Millisecond):
		}
	}
}
