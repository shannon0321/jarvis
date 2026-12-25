package nodeupdate

import (
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

const startNeedsPS = false

// processStart is pid's start time from the kernel, to the second and in the words `ps -o lstart=` has for it in the C
// locale and UTC: a marker one version wrote is checked by another, and the older ones ask ps. ps itself is a setuid
// program, which macOS does not start inside a sandbox.
func processStart(pid int) (string, error) {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return "", err
	}
	if int(kp.Proc.P_pid) != pid {
		return "", fmt.Errorf("no process %d", pid)
	}
	return time.Unix(kp.Proc.P_starttime.Sec, 0).UTC().Format(time.ANSIC), nil
}
