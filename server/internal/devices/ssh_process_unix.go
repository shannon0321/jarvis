//go:build unix

package devices

import (
	"time"

	"github.com/shannon0321/jarvis/server/internal/osproc"
)

type sshProcesses struct {
	stopGroup  func(int, bool) error
	sweepGroup func(int, time.Duration) bool
}

func systemSSHProcesses() sshProcesses {
	return sshProcesses{stopGroup: osproc.StopGroup, sweepGroup: osproc.SweepGroup}
}

func (p sshProcesses) stop(pid int) error {
	return p.stopGroup(pid, true)
}

// sweep catches a child forked while the group was being signalled. It runs after Wait reaped ssh;
// otherwise ssh's own zombie would keep the group present until the sweep timed out.
func (p sshProcesses) sweep(pid int) {
	p.sweepGroup(pid, shutdownStepTimeout)
}
