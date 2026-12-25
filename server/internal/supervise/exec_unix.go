//go:build unix

package supervise

import (
	"os/exec"
	"syscall"

	"github.com/shannon0321/jarvis/server/internal/osproc"
)

// execHub replaces this process with `bin args…` (`personad hub run`, `persona-hub run`): the hub runs as it did
// before the supervisor (its own pid, the container's signals straight to it).
func execHub(bin string, args, env []string) error {
	return syscall.Exec(bin, append([]string{bin}, args...), env)
}

// ownGroup has cmd start a session of its own, which is a process group of its own too. What it starts stays in that
// session even in a process group of its own (an extension's program), unless it makes a session of its own.
func ownGroup(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

// killGroup kills what is left of cmd's session once it stopped (osproc.SweepSession).
func killGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		osproc.SweepSession(cmd.Process.Pid)
	}
}
