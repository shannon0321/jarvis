//go:build linux || darwin

package mcprun

import (
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/extension/egress"
	"github.com/shannon0321/jarvis/server/internal/extension/sandbox"
	"github.com/shannon0321/jarvis/server/internal/mcpscript"
	"github.com/shannon0321/jarvis/server/internal/osproc"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func (r Runner) Start(ctx context.Context, launch proto.MCPSourceLaunch) (io.ReadWriteCloser, error) {
	support := sandbox.Probe()
	if !support.Available() {
		return nil, errors.New(support.Why)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, err := os.MkdirTemp("", "persona-mcp-")
	if err != nil {
		return nil, err
	}
	proxy := &egress.Proxy{}
	cleanup := func() {
		proxy.Close()
		_ = os.RemoveAll(root)
	}
	conn, err := r.startSandbox(ctx, support, root, proxy, launch, cleanup)
	if err != nil {
		cleanup()
	}
	return conn, err
}

func (r Runner) startSandbox(ctx context.Context, support sandbox.Support, root string, proxy *egress.Proxy, launch proto.MCPSourceLaunch, cleanup func()) (io.ReadWriteCloser, error) {
	for name, value := range launch.Env {
		if !ValidEnv(name) || strings.ContainsRune(value, 0) {
			return nil, errors.New("invalid MCP launch environment")
		}
	}
	if launch.Script != "" {
		if err := mcpscript.Verify(launch.Script, launch.ScriptSHA256); err != nil {
			return nil, err
		}
		self, err := os.Executable()
		if err != nil {
			return nil, err
		}
		launch.Command = append([]string{self, mcpscript.Command, "--expect-sha256", launch.ScriptSHA256, "--", launch.Script}, launch.Args...)
	}
	if len(launch.Command) == 0 || !filepath.IsAbs(launch.Command[0]) {
		return nil, errors.New("MCP command path must be absolute")
	}
	command, err := filepath.EvalSymlinks(launch.Command[0])
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(command)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return nil, errors.New("the MCP command is not an executable file")
	}
	plan := sandbox.Plan{ID: launch.ID, Command: command, Args: launch.Command[1:], Pkg: root, Run: root, Data: root}
	plan.ReadOnly = sourceMounts(command)
	if r.MemoryOnly {
		plan.Data = ""
	}
	if launch.Script != "" {
		plan.ReadOnly = append(plan.ReadOnly, sandbox.Mount{Source: launch.Script, Target: launch.Script})
		if runtime.GOOS == "darwin" {
			plan.ReadOnly = append(plan.ReadOnly, sandbox.Mount{Source: "/dev/fd", Target: "/dev/fd"})
		}
	}
	rule := egress.Rule{Hosts: launch.AllowedHosts}
	var name string
	var args, env []string
	switch runtime.GOOS {
	case "linux":
		plan.Self, err = os.Executable()
		if err != nil {
			return nil, err
		}
		plan.ProxySocket = filepath.Join(root, "egress.sock")
		proxy.Register(launch.ID, rule)
		if err := proxy.ListenRuntimeUnix(launch.ID, plan.ProxySocket); err != nil {
			return nil, err
		}
		name, args, env = sandbox.Linux(support.Bwrap, plan)
	case "darwin":
		if err := proxy.Start(); err != nil {
			return nil, err
		}
		plan.ProxyURL = proxy.Register(launch.ID, rule)
		name, args, env = sandbox.Darwin(plan)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cmd := exec.Command(name, args...)
	cmd.Dir = root
	cmd.Env = append(env, "PATH=/usr/local/bin:/usr/bin:/bin")
	for k, v := range launch.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	if launch.Script != "" {
		keys := slices.Sorted(maps.Keys(launch.Env))
		keys = append(keys, "HOME", "TMPDIR", "HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy", "ALL_PROXY", "all_proxy", "NO_PROXY", "no_proxy")
		cmd.Env = append(cmd.Env, mcpscript.EnvNames+"="+strings.Join(keys, " "))
	}
	cmd.Stderr = io.Discard
	cmd.SysProcAttr = osproc.SessionGroupAttr()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, childOut, err := os.Pipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	defer childOut.Close()
	cmd.Stdout = childOut
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, err
	}
	cmd.Env = nil
	process := &sandboxConnection{ReadCloser: stdout, WriteCloser: stdin, pid: cmd.Process.Pid, done: make(chan struct{}), cleanup: cleanup}
	go func() {
		_ = cmd.Wait()
		osproc.SweepSession(process.pid)
		close(process.done)
	}()
	return process, nil
}

func sourceMounts(command string) []sandbox.Mount {
	// Read only the executable, system tools and libraries, and public CA files.
	paths := []string{"/usr/bin", "/usr/sbin", "/usr/lib", "/usr/lib64", "/usr/local/bin", "/usr/local/lib", "/bin", "/sbin",
		"/lib", "/lib64", "/etc/ld.so.cache", "/etc/ssl/certs", "/etc/pki/tls/certs"}
	if runtime.GOOS == "darwin" {
		paths = append(paths, "/System/Library", "/private/etc/ssl")
	}
	mounts := make([]sandbox.Mount, 0, len(paths)+1)
	for _, path := range paths {
		if _, err := os.Stat(path); err == nil {
			mounts = append(mounts, sandbox.Mount{Source: path, Target: path})
		}
		if command == path || filepath.Dir(command) == path {
			command = ""
		}
	}
	if command != "" {
		mounts = append(mounts, sandbox.Mount{Source: command, Target: command})
	}
	return mounts
}

type sandboxConnection struct {
	io.ReadCloser
	io.WriteCloser
	pid     int
	done    chan struct{}
	cleanup func()
	once    sync.Once
}

func (c *sandboxConnection) Close() error {
	c.once.Do(func() {
		select {
		case <-c.done:
		default:
			_ = osproc.StopGroup(c.pid, true)
		}
		_ = c.WriteCloser.Close()
		_ = c.ReadCloser.Close()
		<-c.done
		c.cleanup()
	})
	return nil
}
