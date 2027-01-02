//go:build windows

package agyhost

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/osproc"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
)

func createLink(name, target string) error {
	if info, err := os.Lstat(name); err == nil {
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			if current, rerr := os.Readlink(name); rerr == nil && current == target {
				return nil
			}
		case info.Mode()&os.ModeIrregular != 0:
			if dstInfo, serr := os.Stat(name); serr == nil {
				if targetInfo, terr := os.Stat(target); terr == nil && os.SameFile(dstInfo, targetInfo) {
					return nil
				}
			}
		case info.IsDir():
			return fmt.Errorf("Antigravity private data has its own %s", filepath.Base(name))
		default:
			if targetInfo, terr := os.Stat(target); terr == nil && os.SameFile(info, targetInfo) {
				return nil
			}
		}
		if rerr := os.Remove(name); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
			return rerr
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		return err
	}
	if err := os.Symlink(target, name); err == nil {
		return nil
	}
	info, err := os.Stat(target)
	if err != nil {
		return err
	}
	if info.IsDir() {
		// Directory junctions work without SeCreateSymbolicLinkPrivilege on Windows.
		cmd := exec.Command("cmd.exe", "/c", "mklink", "/J", name, target)
		if out, jerr := cmd.CombinedOutput(); jerr != nil {
			return fmt.Errorf("create Windows junction %s -> %s: %w (%s)", name, target, jerr, strings.TrimSpace(string(out)))
		}
		return nil
	}
	if err := os.Link(target, name); err == nil {
		return nil
	}
	data, err := os.ReadFile(target)
	if err != nil {
		return err
	}
	return os.WriteFile(name, data, 0o600)
}

func windowsProfileEnvironment(dir string) []string {
	home := filepath.Join(dir, "home")
	return []string{
		"USERPROFILE=" + home,
		"HOME=" + home,
		"ANTIGRAVITY_CLI_CONFIG_DIR=" + nativeData(home),
	}
}

// Run starts agy.exe from the host process with the protocol pipes it was given.
func Run(dir string) error {
	var spec launchSpec
	if err := readJSON(filepath.Join(dir, "launch.json"), &spec); err != nil {
		return err
	}
	argv, profile := spec.command(dir, windowsProfileEnvironment(dir))
	hostEnv := os.Environ()
	if spec.Invocation == "" && len(spec.Args) == 0 {
		hostEnv = shellcmd.WithoutEnv(hostEnv, agyNonManagedClearEnv())
	}
	env := append(spec.Env, profile...)
	env = identity.Environment(hostEnv, append(env,
		"AGY_ENABLE_HUB=",
		"PERSONA_HOME="+spec.NodeHome,
		HostDirEnv+"="+dir,
	)...)
	var binding Binding
	if err := readJSON(filepath.Join(dir, "binding.json"), &binding); err == nil {
		pathVal := ""
		for _, entry := range env {
			if k, v, ok := strings.Cut(entry, "="); ok && strings.EqualFold(k, "PATH") {
				pathVal = v
				break
			}
		}
		env = identity.Environment(env,
			"PATH="+filepath.Join(spec.NodeHome, "bin")+string(os.PathListSeparator)+pathVal,
			"PERSONA_INTERACTIVE_TTY=1",
			"PERSONA_SESSION_ID="+binding.SessionID,
			"PERSONA_SESSION_TOOL_TICKET="+binding.Ticket,
		)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	if spec.Invocation != "" {
		osproc.SetMSYSCommandLine(cmd)
	}
	cmd.Dir = spec.Workspace
	cmd.Env = env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

func spawn(dir, program string) (*Process, error) {
	cmd := exec.Command(program, "node-agy-host", dir)
	cmd.SysProcAttr = osproc.GroupAttr()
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
		// whatever is left of the group after the grace is killed.
		_ = in.Close()
		grace := time.NewTimer(stopGrace)
		select {
		case <-p.done:
		case <-grace.C:
		}
		grace.Stop()
		_ = osproc.StopGroup(p.pid, true)
		<-p.done
		return nil
	})
	return p, nil
}

func identify(pid int) string { return osproc.Identify(pid).Start }

func ownedBy(int, record) bool { return false }
