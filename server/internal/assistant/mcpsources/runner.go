package mcpsources

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/extension/egress"
	"github.com/shannon0321/jarvis/server/internal/extension/sandbox"
	"github.com/shannon0321/jarvis/server/internal/osproc"
)

// SandboxRunner keeps no environment or control connection from the manager.
type SandboxRunner struct{}

func (SandboxRunner) Start(ctx context.Context, launch Launch) (io.ReadWriteCloser, error) {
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
	conn, err := startSandbox(ctx, support, root, proxy, launch, cleanup)
	if err != nil {
		cleanup()
	}
	return conn, err
}

func startSandbox(ctx context.Context, support sandbox.Support, root string, proxy *egress.Proxy, launch Launch, cleanup func()) (io.ReadWriteCloser, error) {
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
	cmd.Stderr = io.Discard
	cmd.SysProcAttr = osproc.GroupAttr()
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
	process := &sandboxConnection{ReadCloser: stdout, WriteCloser: stdin, cmd: cmd, done: make(chan struct{}), cleanup: cleanup}
	go func() {
		_ = cmd.Wait()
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
	cmd     *exec.Cmd
	done    chan struct{}
	cleanup func()
	once    sync.Once
}

func (c *sandboxConnection) Close() error {
	c.once.Do(func() {
		select {
		case <-c.done:
		default:
			_ = osproc.StopGroup(c.cmd.Process.Pid, true)
		}
		_ = c.WriteCloser.Close()
		_ = c.ReadCloser.Close()
		<-c.done
		c.cleanup()
	})
	return nil
}
