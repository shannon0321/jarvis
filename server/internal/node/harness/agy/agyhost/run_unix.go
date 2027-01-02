//go:build linux || darwin

package agyhost

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
	"github.com/shannon0321/jarvis/server/internal/osproc"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
	"golang.org/x/sys/unix"
)

// unixCommand keeps the login domain separate from the conversation store.
// Linux mounts the profile at the normal paths. On macOS --gemini-dir selects
// the private settings, MCP and history while HOME still locates the account.
// An explicit project skill mask also needs to hide the user's ~/.agents.
func (spec launchSpec) unixCommand(platform, dir string) ([]string, []string) {
	if platform == "linux" {
		return spec.command(dir, []string{"HOME=" + spec.Home, "ANTIGRAVITY_CLI_CONFIG_DIR=" + nativeData(spec.Home)})
	}
	private := filepath.Join(dir, "home")
	profile := []string{
		"HOME=" + spec.Home,
		"XDG_RUNTIME_DIR=" + filepath.Join(dir, "run"),
		"XDG_STATE_HOME=" + filepath.Join(dir, "state"),
		"XDG_CACHE_HOME=" + filepath.Join(dir, "xdg-cache"),
		"XDG_DATA_HOME=" + filepath.Join(dir, "xdg-data"),
		"ANTIGRAVITY_CLI_CONFIG_DIR=" + nativeData(private),
	}
	if len(spec.Mask) != 0 {
		profile[0] = "HOME=" + private
		profile = append(profile, "XDG_CONFIG_HOME="+filepath.Join(dir, "xdg"))
	}
	argv, env := spec.command(dir, profile)
	return append(argv, "--gemini-dir", accountDir(private)), env
}

// Run enters the server from its host process: it applies the private
// profile and replaces itself with the launcher, keeping the protocol pipes.
func Run(dir string) error {
	var spec launchSpec
	if err := readJSON(filepath.Join(dir, "launch.json"), &spec); err != nil {
		return err
	}
	if err := os.Chdir(spec.Workspace); err != nil {
		return err
	}
	argv, profile := spec.unixCommand(runtime.GOOS, dir)
	args, err := execArgs(dir, spec, argv)
	if err != nil {
		return err
	}
	env, err := serverEnvironment(dir, spec, append(spec.Env, profile...))
	if err != nil {
		return err
	}
	return syscall.Exec(args[0], args, env)
}

func serverEnvironment(dir string, spec launchSpec, base []string) ([]string, error) {
	hostEnv := os.Environ()
	if spec.Invocation == "" && len(spec.Args) == 0 {
		// Non-managed native Google-OAuth sessions must not inherit stray daemon gateway or direct-BYOK env vars.
		hostEnv = shellcmd.WithoutEnv(hostEnv, agyNonManagedClearEnv())
	}
	env := identity.Environment(hostEnv, append(base,
		"AGY_ENABLE_HUB=",
		"PERSONA_HOME="+spec.NodeHome,
		"PERSONA_REAL_HOME="+spec.Home,
		HostDirEnv+"="+dir,
	)...)
	if spec.Invocation == "" && len(spec.Args) == 0 {
		var err error
		env, err = launchpolicy.Apply(spec.NodeHome, "agy", env)
		if err != nil {
			return nil, err
		}
	}
	var binding Binding
	if err := readJSON(filepath.Join(dir, "binding.json"), &binding); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return env, nil
		}
		return nil, err
	}
	path := ""
	for _, entry := range env {
		if value, ok := strings.CutPrefix(entry, "PATH="); ok {
			path = value
			break
		}
	}
	return identity.Environment(env,
		"PATH="+filepath.Join(spec.NodeHome, "bin")+string(os.PathListSeparator)+path,
		"PERSONA_INTERACTIVE_TTY=1", "PERSONA_SESSION_ID="+binding.SessionID,
		"PERSONA_SESSION_TOOL_TICKET="+binding.Ticket), nil
}

// spawn starts the host process in its own session. Its children share that
// session, which identifies them as this server's for presence checks.
func spawn(dir, program string) (*Process, error) {
	argv := startArgs(dir, program)
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.SysProcAttr = osproc.SessionGroupAttr()
	output, err := os.OpenFile(filepath.Join(dir, "host.stderr"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	defer output.Close()
	cmd.Stderr = output
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		_ = in.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = in.Close()
		_ = out.Close()
		return nil, err
	}
	p := &Process{in: in, out: out, pid: cmd.Process.Pid, done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(p.done)
	}()
	p.stop = sync.OnceValue(func() error {
		// The end of its input lets the CLI close its conversation cleanly;
		// a group still there after the grace is asked to end (SIGTERM),
		// and whatever is left of it after another is killed.
		_ = in.Close()
		if !exitedWithin(p.done, stopGrace) {
			_ = osproc.StopGroup(p.pid, false)
			exitedWithin(p.done, termGrace)
		}
		_ = osproc.StopGroup(p.pid, true)
		<-p.done
		return nil
	})
	return p, nil
}

// termGrace is how long a server asked to end (SIGTERM) has before it is killed.
const termGrace = 2 * time.Second

// exitedWithin waits up to d for done to close and reports whether it did.
func exitedWithin(done <-chan struct{}, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-done:
		return true
	case <-t.C:
		return false
	}
}

func identify(pid int) string { return osproc.Identify(pid).Start }

// ownedBy reports a process in the session a host process leads.
func ownedBy(pid int, rec record) bool {
	sid, err := unix.Getsid(pid)
	return err == nil && sid == rec.PID && (osproc.ProcIdentity{Start: rec.Fingerprint}).StillIs(rec.PID)
}
