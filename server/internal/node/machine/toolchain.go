package machine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

const toolchainCacheTTL = 60 * time.Second

type toolchainDeps struct {
	goos           string
	goarch         string
	home           string
	overallTimeout time.Duration
	getenv         func(string) string
	now            func() time.Time
	stat           func(string) (os.FileInfo, error)
	readDir        func(string) ([]os.DirEntry, error)
	readFile       func(string) ([]byte, error)
	evalSymlinks   func(string) (string, error)
	lookPathIn     func(name string, dirs []string) string
	run            func(ctx context.Context, env []string, name string, args ...string) ([]byte, error)
	dialUnix       func(ctx context.Context, sock string) error
}

// toolchainState holds the node's on-demand toolchain cache and single-flight
// state. Zero-value safe so Node instances constructed without New still work.
type toolchainState struct {
	mu       sync.Mutex
	cached   *proto.MachineToolchainReport
	cachedAt time.Time
	inFlight *toolchainFlight
	deps     *toolchainDeps // test hook; nil uses real host dependencies
}

type toolchainFlight struct {
	done     chan struct{}
	report   proto.MachineToolchainReport
	complete bool
}

func (s *Service) ToolchainRPC(ctx context.Context, params json.RawMessage) (proto.MachineToolchainReport, error) {
	var p proto.MachineToolchainParams
	if len(params) > 0 {
		if err := json.Unmarshal(params, &p); err != nil {
			return proto.MachineToolchainReport{}, errors.New("bad machine.toolchain params")
		}
	}
	return s.Toolchain(ctx, p)
}

func (s *Service) Toolchain(ctx context.Context, p proto.MachineToolchainParams) (proto.MachineToolchainReport, error) {
	deps := s.toolchainDeps()
	return s.toolchain.get(ctx, deps, p.Refresh)
}

func (s *Service) toolchainDeps() toolchainDeps {
	s.toolchain.mu.Lock()
	custom := s.toolchain.deps
	s.toolchain.mu.Unlock()
	if custom != nil {
		d := *custom
		if d.goos == "" {
			d.goos = runtime.GOOS
		}
		if d.goarch == "" {
			d.goarch = runtime.GOARCH
		}
		if d.now == nil {
			d.now = time.Now
		}
		if d.getenv == nil {
			d.getenv = func(string) string { return "" }
		}
		if d.stat == nil {
			d.stat = os.Stat
		}
		if d.readDir == nil {
			d.readDir = os.ReadDir
		}
		if d.readFile == nil {
			d.readFile = os.ReadFile
		}
		if d.evalSymlinks == nil {
			d.evalSymlinks = func(p string) (string, error) { return p, nil }
		}
		if d.lookPathIn == nil {
			d.lookPathIn = lookupInDirs
		}
		if d.run == nil {
			d.run = runToolchainCmd
		}
		if d.dialUnix == nil {
			d.dialUnix = dialToolchainUnix
		}
		return d
	}
	home := s.home
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	return toolchainDeps{
		goos:         runtime.GOOS,
		goarch:       runtime.GOARCH,
		home:         home,
		getenv:       os.Getenv,
		now:          s.now,
		stat:         os.Stat,
		readDir:      os.ReadDir,
		readFile:     os.ReadFile,
		evalSymlinks: filepath.EvalSymlinks,
		lookPathIn:   lookupInDirs,
		run:          runToolchainCmd,
		dialUnix:     dialToolchainUnix,
	}
}

func (s *toolchainState) get(ctx context.Context, deps toolchainDeps, refresh bool) (proto.MachineToolchainReport, error) {
	if !refresh {
		s.mu.Lock()
		now := deps.now()
		if s.cached != nil && now.Sub(s.cachedAt) < toolchainCacheTTL {
			rep := cloneToolchainReport(*s.cached)
			rep.Cached = true
			s.mu.Unlock()
			return rep, nil
		}
		if s.inFlight != nil {
			flight := s.inFlight
			s.mu.Unlock()
			select {
			case <-flight.done:
				rep := cloneToolchainReport(flight.report)
				rep.Cached = flight.complete
				return rep, nil
			case <-ctx.Done():
				return proto.MachineToolchainReport{}, ctx.Err()
			}
		}
		flight := &toolchainFlight{done: make(chan struct{})}
		s.inFlight = flight
		s.mu.Unlock()

		// Run the shared probe detached from the first caller's cancellation so
		// one caller disconnecting cannot poison waiters or cache a partial result.
		probeCtx := context.WithoutCancel(ctx)
		go func() {
			rep, complete := probeMachineToolchain(probeCtx, deps)
			s.mu.Lock()
			cachedCopy := cloneToolchainReport(rep)
			if complete {
				s.cached = &cachedCopy
				s.cachedAt = deps.now()
			}
			flight.report = cachedCopy
			flight.complete = complete
			if s.inFlight == flight {
				s.inFlight = nil
			}
			close(flight.done)
			s.mu.Unlock()
		}()

		select {
		case <-flight.done:
			return cloneToolchainReport(flight.report), nil
		case <-ctx.Done():
			return proto.MachineToolchainReport{}, ctx.Err()
		}
	}

	// Manual refresh runs on the caller's context and only replaces the cache if
	// it completes without cancellation or overall timeout.
	rep, complete := probeMachineToolchain(ctx, deps)
	if ctx.Err() != nil {
		return proto.MachineToolchainReport{}, ctx.Err()
	}
	if complete {
		s.mu.Lock()
		cachedCopy := cloneToolchainReport(rep)
		s.cached = &cachedCopy
		s.cachedAt = deps.now()
		s.mu.Unlock()
	}
	return rep, nil
}

func cloneToolchainReport(r proto.MachineToolchainReport) proto.MachineToolchainReport {
	out := r
	out.Tools = slices.Clone(r.Tools)
	for i := range out.Tools {
		out.Tools[i].Capabilities = slices.Clone(out.Tools[i].Capabilities)
	}
	out.AgentCLIs = slices.Clone(r.AgentCLIs)
	for i := range out.AgentCLIs {
		out.AgentCLIs[i].Capabilities = slices.Clone(out.AgentCLIs[i].Capabilities)
	}
	if r.Docker != nil {
		d := *r.Docker
		out.Docker = &d
	}
	if r.GitHubCLI != nil {
		g := *r.GitHubCLI
		g.Hosts = slices.Clone(g.Hosts)
		out.GitHubCLI = &g
	}
	if r.Hardware != nil {
		h := *r.Hardware
		h.GPUs = slices.Clone(h.GPUs)
		if h.Power != nil {
			p := *h.Power
			if p.BatteryPercent != nil {
				v := *p.BatteryPercent
				p.BatteryPercent = &v
			}
			if p.Charging != nil {
				v := *p.Charging
				p.Charging = &v
			}
			h.Power = &p
		}
		out.Hardware = &h
	}
	out.Environment.PathEntries = slices.Clone(r.Environment.PathEntries)
	out.Environment.VersionManagers = slices.Clone(r.Environment.VersionManagers)
	return out
}
