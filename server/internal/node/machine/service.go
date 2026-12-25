// Package machine owns local host diagnostics, worktrees and update coordination.
package machine

import (
	"runtime"
	"time"
)

type Dependencies struct {
	Home      string
	DataDir   string
	Now       func() time.Time
	LogFile   func() string
	Worktrees WorktreeDependencies
}

type Service struct {
	home, dir     string
	now           func() time.Time
	logFile       func() string
	network       machineNetworkOptions
	processes     *machineProcsOps
	serviceRunner *machineServiceRunner
	toolchain     toolchainState
	worktrees     WorktreeDependencies
	goos          string
}

func New(deps Dependencies) *Service {
	if deps.Now == nil {
		deps.Now = time.Now
	}
	return &Service{
		home: deps.Home, dir: deps.DataDir, now: deps.Now, logFile: deps.LogFile,
		network: machineNetworkOptions{now: deps.Now}, worktrees: deps.Worktrees, goos: runtime.GOOS,
	}
}
