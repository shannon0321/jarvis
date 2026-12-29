package devices

import (
	"os/exec"

	"github.com/shannon0321/jarvis/server/internal/osproc"
)

// stopOnCancel makes cancellation end ssh and its descendants, including ProxyCommand.
func (p sshProcesses) stopOnCancel(cmd *exec.Cmd) {
	cmd.SysProcAttr = osproc.GroupAttr()
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return p.stop(cmd.Process.Pid)
	}
}
