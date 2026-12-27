package machine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/sysmon"
)

type storageDeps struct {
	goos           string
	home           string
	dataDir        string
	getenv         func(string) string
	now            func() time.Time
	mounts         func() ([]proto.MountStat, bool)
	available      func(string) (int64, bool)
	runCmd         func(ctx context.Context, name string, args ...string) ([]byte, error)
	lookPath       func(string) (string, error)
	runningProcs   func(ctx context.Context) (storageProcList, error)
	worktreeDirs   []string
	activeLogFiles func(ctx context.Context, dirs []string) map[string]bool
	cleanupTimeout time.Duration
}

func (s *Service) defaultStorageDeps() storageDeps {
	home := s.home
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	dir := s.dir
	if dir == "" && home != "" {
		dir = filepath.Join(home, ".persona")
	}
	runCmd := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, name, args...).CombinedOutput()
	}
	cwd, _ := os.Getwd()
	dirs := []string{cwd}
	if s.worktrees.Agents != nil {
		for _, space := range s.worktrees.Agents.Spaces() {
			dirs = append(dirs, space.Cwd, space.ProjectPath)
		}
		dirs = append(dirs, s.worktrees.Agents.LiveDirectories()...)
	}
	goos := runtime.GOOS
	return storageDeps{
		goos:      goos,
		home:      home,
		dataDir:   dir,
		getenv:    os.Getenv,
		now:       s.now,
		mounts:    sysmon.StorageMounts,
		available: sysmon.AvailableBytes,
		runCmd:    runCmd,
		lookPath:  exec.LookPath,
		runningProcs: func(ctx context.Context) (storageProcList, error) {
			return readRunningProcsForOS(ctx, goos, runCmd)
		},
		activeLogFiles: func(ctx context.Context, dirs []string) map[string]bool {
			return s.collectActiveStorageLogFiles(ctx, goos, dirs)
		},
		worktreeDirs:   dirs,
		cleanupTimeout: storageCleanupDefaultTimeout,
	}
}

// Storage handles machine.storage: fast read-only per-mount capacity and inode stats (statfs only, no du).
func (s *Service) Storage(ctx context.Context) (proto.MachineStorageReport, error) {
	return collectMachineStorage(s.defaultStorageDeps()), nil
}

func collectMachineStorage(deps storageDeps) proto.MachineStorageReport {
	start := deps.now()
	mounts, supported := deps.mounts()
	if mounts == nil {
		mounts = []proto.MountStat{}
	}
	return proto.MachineStorageReport{
		At:          start.Unix(),
		OS:          deps.goos,
		Supported:   supported,
		Mounts:      mounts,
		CollectedMS: max(deps.now().Sub(start).Milliseconds(), 0),
	}
}
