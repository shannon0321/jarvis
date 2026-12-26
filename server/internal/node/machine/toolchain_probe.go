package machine

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	toolchainOverallTimeout = 8 * time.Second
	toolchainCmdTimeout     = 2 * time.Second
	toolchainMaxConcurrency = 6
	toolchainMaxPathEntries = 32
)

func probeMachineToolchain(parent context.Context, deps toolchainDeps) (proto.MachineToolchainReport, bool) {
	started := deps.now()
	overall := deps.overallTimeout
	if overall <= 0 {
		overall = toolchainOverallTimeout
	}
	ctx, cancel := context.WithTimeout(parent, overall)
	defer cancel()

	searchDirs, versionManagers := buildToolchainSearchDirs(deps)
	probeEnv := buildProbeEnv(deps, searchDirs)

	var report proto.MachineToolchainReport
	probeToolchainInventory(ctx, deps, probeEnv, searchDirs, &report)
	if ctx.Err() == nil {
		probeToolchainCapabilities(ctx, deps, probeEnv, &report)
	}

	report.Environment = summarizeToolchainEnv(deps, searchDirs, versionManagers)
	report.DurationMS = max(deps.now().Sub(started).Milliseconds(), 0)
	complete := ctx.Err() == nil
	report.CollectedAt = deps.now().UTC()
	report.CacheTTLSec = int(toolchainCacheTTL / time.Second)
	report.OS = deps.goos
	report.Arch = deps.goarch
	return report, complete
}

func probeToolchainInventory(ctx context.Context, deps toolchainDeps, probeEnv, searchDirs []string, report *proto.MachineToolchainReport) {
	hasMacDevDir := sync.OnceValue(func() bool {
		return toolchainHasMacDevDir(ctx, deps, probeEnv)
	})
	report.Tools = timedOutToolchainEntries(coreToolchainSpecs)
	report.AgentCLIs = timedOutToolchainEntries(agentToolchainSpecs)

	limiter := make(chan struct{}, toolchainMaxConcurrency)
	var wg sync.WaitGroup
	runLimited := func(fn func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case limiter <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-limiter }()
			if ctx.Err() != nil {
				return
			}
			fn()
		}()
	}
	probeEntries := func(specs []toolchainSpec, entries []proto.ToolchainEntry) {
		for i, spec := range specs {
			runLimited(func() {
				entries[i] = probeToolchainEntry(ctx, deps, probeEnv, searchDirs, spec, hasMacDevDir)
			})
		}
	}

	probeEntries(coreToolchainSpecs, report.Tools)
	probeEntries(agentToolchainSpecs, report.AgentCLIs)
	runLimited(func() {
		report.Hardware = probeToolchainHardware(ctx, deps, probeEnv, searchDirs)
	})
	wg.Wait()
}

func probeToolchainCapabilities(ctx context.Context, deps toolchainDeps, probeEnv []string, report *proto.MachineToolchainReport) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		report.GitHubCLI = probeGitHubCLI(ctx, deps, probeEnv, findEntryByID(report.Tools, "gh"))
	}()
	go func() {
		defer wg.Done()
		report.Docker = probeDockerRuntime(ctx, deps, probeEnv, findEntryByID(report.Tools, "docker"))
	}()
	wg.Wait()

	for i := range report.Tools {
		entry := &report.Tools[i]
		switch entry.ID {
		case "gh":
			if info := report.GitHubCLI; info != nil && info.Installed {
				if info.Authenticated {
					entry.Status = "ready"
					entry.Capabilities = appendUnique(entry.Capabilities, "authenticated")
				} else {
					entry.Status = "unauthenticated"
				}
				if info.Note != "" && entry.Note == "" {
					entry.Note = info.Note
				}
			}
		case "docker":
			if info := report.Docker; info != nil && info.Installed {
				entry.Status = info.Status
				if info.SocketAccessible {
					entry.Capabilities = appendUnique(entry.Capabilities, "daemon_accessible")
				}
				if info.Note != "" && entry.Note == "" {
					entry.Note = info.Note
				}
			}
		}
	}
}

func summarizeToolchainEnv(deps toolchainDeps, searchDirs, versionManagers []string) proto.ToolchainEnvSummary {
	pathSummary := slices.Clone(searchDirs)
	if len(pathSummary) > toolchainMaxPathEntries {
		pathSummary = pathSummary[:toolchainMaxPathEntries]
	}
	shellName := ""
	if sh := strings.TrimSpace(deps.getenv("SHELL")); sh != "" {
		shellName = filepath.Base(sh)
	}
	proxyConfigured := firstNonEmptyEnv(deps.getenv, "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy") != ""
	customGoPath := firstNonEmptyEnv(deps.getenv, "GOPATH", "GOROOT", "GOBIN") != ""
	return proto.ToolchainEnvSummary{
		Shell:           shellName,
		PathEntries:     pathSummary,
		VersionManagers: versionManagers,
		HasCustomGoPath: customGoPath,
		ProxyConfigured: proxyConfigured,
	}
}

func findEntryByID(list []proto.ToolchainEntry, id string) *proto.ToolchainEntry {
	for i := range list {
		if list[i].ID == id {
			return &list[i]
		}
	}
	return nil
}

func appendUnique(list []string, items ...string) []string {
	for _, it := range items {
		if it != "" && !slices.Contains(list, it) {
			list = append(list, it)
		}
	}
	return list
}
