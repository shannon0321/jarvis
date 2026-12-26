package machine

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

var toolchainHostRe = lazyre.New(`^[a-zA-Z0-9][a-zA-Z0-9.-]*\.[a-zA-Z]{2,}$`)

func probeGitHubCLI(
	ctx context.Context,
	deps toolchainDeps,
	probeEnv []string,
	entry *proto.ToolchainEntry,
) *proto.ToolchainGHAuth {
	info := &proto.ToolchainGHAuth{
		Installed: entry != nil && entry.Found,
		Status:    "missing",
	}
	if entry != nil {
		info.Version = entry.Version
	}
	if !info.Installed || entry.Path == "" {
		return info
	}

	cctx, cancel := context.WithTimeout(ctx, toolchainCmdTimeout)
	defer cancel()
	// Pass GitHub CLI auth environment variables only to the local `gh auth status`
	// child process so headless/CI token-authenticated machines are detected accurately.
	// Output is parsed only for status and hostnames; tokens are never returned.
	ghEnv := append(slices.Clone(probeEnv), "GH_PROMPT_DISABLED=1", "NO_COLOR=1")
	for _, k := range []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "GH_HOST"} {
		if v := deps.getenv(k); v != "" {
			ghEnv = append(ghEnv, k+"="+v)
		}
	}
	out, err := deps.run(cctx, ghEnv, entry.Path, "auth", "status")
	text := string(out)
	hosts := parseGHAuthHosts(text)
	if len(hosts) > 0 {
		info.Hosts = hosts
	}
	if err == nil {
		info.Authenticated = true
		info.Status = "authenticated"
		return info
	}
	if errors.Is(cctx.Err(), context.DeadlineExceeded) {
		info.Status = "error"
		info.Note = "auth check timed out"
		return info
	}
	lower := strings.ToLower(text)
	if strings.Contains(lower, "not logged into") || strings.Contains(lower, "not authenticated") || strings.Contains(lower, "no oauth token") {
		info.Authenticated = false
		info.Status = "unauthenticated"
		return info
	}
	if len(hosts) > 0 && strings.Contains(lower, "logged in to") {
		// Partial multi-host auth: at least one host is logged in.
		info.Authenticated = true
		info.Status = "authenticated"
		info.Note = "partially authenticated"
		return info
	}
	info.Authenticated = false
	info.Status = "unauthenticated"
	return info
}

func parseGHAuthHosts(out string) []string {
	var hosts []string
	for _, rawLine := range strings.Split(out, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		lower := strings.ToLower(line)
		// Never inspect lines that could hold tokens.
		if strings.Contains(lower, "token:") || strings.Contains(lower, "token=") {
			continue
		}
		// Match lines like "github.com" or "✓ Logged in to github.com account ..."
		if toolchainHostRe.MatchString(line) {
			hosts = appendUnique(hosts, strings.ToLower(line))
			continue
		}
		const prefix = "logged in to "
		if idx := strings.Index(lower, prefix); idx >= 0 {
			rest := strings.TrimSpace(line[idx+len(prefix):])
			fields := strings.Fields(rest)
			if len(fields) > 0 {
				candidate := strings.Trim(fields[0], ":.,;()[]")
				if toolchainHostRe.MatchString(candidate) {
					hosts = appendUnique(hosts, strings.ToLower(candidate))
				}
			}
		}
	}
	return hosts
}
