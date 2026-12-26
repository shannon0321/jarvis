package machine

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

const toolchainSocketTimeout = 500 * time.Millisecond

func probeDockerRuntime(
	ctx context.Context,
	deps toolchainDeps,
	probeEnv []string,
	entry *proto.ToolchainEntry,
) *proto.ToolchainDockerInfo {
	info := &proto.ToolchainDockerInfo{
		Installed: entry != nil && entry.Found,
		Status:    "missing",
	}
	if entry != nil {
		info.ClientVersion = entry.Version
	}

	dockerHost := strings.TrimSpace(deps.getenv("DOCKER_HOST"))
	dockerContext := strings.TrimSpace(deps.getenv("DOCKER_CONTEXT"))
	hasNonUnixDockerHost := dockerHost != "" && !strings.HasPrefix(dockerHost, "unix://")
	hasCustomDockerContext := dockerContext != "" && dockerContext != "default"
	skipUnixSockets := deps.goos == "windows" || hasNonUnixDockerHost || hasCustomDockerContext

	var foundSock string
	var permDenied bool

	if !skipUnixSockets {
		sockCandidates := dockerSocketCandidates(deps)
		for _, sock := range sockCandidates {
			if _, err := deps.stat(sock); err != nil {
				if errors.Is(err, os.ErrPermission) {
					foundSock = sock
					permDenied = true
				}
				continue
			}
			foundSock = sock
			dctx, dcancel := context.WithTimeout(ctx, toolchainSocketTimeout)
			err := deps.dialUnix(dctx, sock)
			dcancel()
			if err == nil {
				info.SocketPath = sock
				info.SocketAccessible = true
				break
			}
			if errors.Is(err, os.ErrPermission) || strings.Contains(strings.ToLower(err.Error()), "permission denied") {
				permDenied = true
			}
		}
	}
	if info.SocketPath == "" && foundSock != "" {
		info.SocketPath = foundSock
	}

	if !info.Installed {
		if info.SocketAccessible {
			info.Note = "socket present without docker CLI"
		}
		return info
	}

	if info.SocketAccessible {
		info.Status = "ready"
		if entry.Path != "" {
			cctx, cancel := context.WithTimeout(ctx, toolchainCmdTimeout)
			defer cancel()
			if out, err := deps.run(cctx, probeEnv, entry.Path, "version", "--format", "{{.Server.Version}}"); err == nil {
				if v := extractToolchainVersion(nil, out); v != "" {
					info.ServerVersion = v
				}
			}
		}
		return info
	}

	if permDenied {
		info.Status = "permission_denied"
		info.Note = "docker socket permission denied"
		return info
	}

	// Fall back to a bounded CLI daemon check when no local Unix socket was accessible:
	// this covers Windows (named pipe / Docker Desktop), non-unix DOCKER_HOST schemes
	// (tcp://, ssh://, npipe://), and non-default Docker contexts.
	if entry.Path != "" && ctx.Err() == nil {
		cctx, cancel := context.WithTimeout(ctx, toolchainCmdTimeout)
		out, err := deps.run(cctx, probeEnv, entry.Path, "version", "--format", "{{.Server.Version}}")
		cancel()
		if err == nil {
			trimmed := strings.TrimSpace(string(out))
			lower := strings.ToLower(trimmed)
			if trimmed != "" && !strings.Contains(lower, "cannot connect") && !strings.Contains(lower, "error during connect") {
				info.SocketAccessible = true
				info.Status = "ready"
				if v := extractToolchainVersion(nil, out); v != "" {
					info.ServerVersion = v
				}
				return info
			}
		}
		if err != nil && strings.Contains(strings.ToLower(string(out)), "permission denied") {
			info.Status = "permission_denied"
			info.Note = "docker socket permission denied"
			return info
		}
		if errors.Is(cctx.Err(), context.DeadlineExceeded) {
			info.Status = "daemon_unreachable"
			info.Note = "docker daemon check timed out"
			return info
		}
	}

	info.Status = "daemon_unreachable"
	if deps.goos == "windows" || hasNonUnixDockerHost || hasCustomDockerContext || info.SocketPath != "" {
		info.Note = "docker daemon is not reachable"
	} else {
		info.Note = "docker daemon socket not found"
	}
	return info
}

func dockerSocketCandidates(deps toolchainDeps) []string {
	var out []string
	if dh := strings.TrimSpace(deps.getenv("DOCKER_HOST")); strings.HasPrefix(dh, "unix://") {
		sock := strings.TrimPrefix(dh, "unix://")
		if filepath.IsAbs(sock) {
			return []string{filepath.Clean(sock)}
		}
		return nil
	}
	if deps.goos != "windows" {
		out = appendUnique(out, "/var/run/docker.sock")
		if xdg := strings.TrimSpace(deps.getenv("XDG_RUNTIME_DIR")); xdg != "" && filepath.IsAbs(xdg) {
			out = appendUnique(out, filepath.Join(xdg, "docker.sock"))
		}
		if deps.home != "" {
			out = appendUnique(out,
				filepath.Join(deps.home, ".docker", "run", "docker.sock"),
				filepath.Join(deps.home, ".orbstack", "run", "docker.sock"),
				filepath.Join(deps.home, ".colima", "default", "docker.sock"),
			)
		}
	}
	return out
}

func dialToolchainUnix(ctx context.Context, sock string) error {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", sock)
	if err != nil {
		return err
	}
	_ = conn.Close()
	return nil
}
