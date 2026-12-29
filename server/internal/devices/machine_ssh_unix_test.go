//go:build unix

package devices

import "time"

func (g *fakeSSHGroup) processes() sshProcesses {
	return sshProcesses{
		stopGroup: func(pid int, force bool) error {
			if pid == sshPID && force {
				g.parent, g.proxy = false, false
			}
			return nil
		},
		sweepGroup: func(pid int, within time.Duration) bool {
			if pid == sshPID && within == shutdownStepTimeout && g.reaped {
				g.proxy = false
			}
			return !g.parent && !g.proxy
		},
	}
}
