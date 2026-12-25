package processtable

import (
	"context"
	"fmt"
	"strconv"

	"golang.org/x/sys/unix"
)

// List reads the process table from the kernel (kern.proc.all). ps would tell the same from a process of its own, and
// macOS refuses to start that one, a setuid program, inside a sandbox. Command is the program's name as the kernel
// keeps it, at most 16 bytes; TTY is the terminal's device number, the same for every process on it.
func List(context.Context) (map[int]Process, error) {
	list, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, fmt.Errorf("process table: %w", err)
	}
	procs := make(map[int]Process, len(list))
	for i := range list {
		p := &list[i]
		tty := ""
		if dev := p.Eproc.Tdev; dev != 0 && dev != -1 { // -1: NODEV, no controlling terminal
			tty = strconv.Itoa(int(dev))
		}
		procs[int(p.Proc.P_pid)] = Process{PPID: int(p.Eproc.Ppid), TTY: tty, Command: unix.ByteSliceToString(p.Proc.P_comm[:])}
	}
	return procs, nil
}
