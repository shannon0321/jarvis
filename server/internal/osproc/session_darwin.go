package osproc

import "golang.org/x/sys/unix"

// sessionMembers are the live processes in the process group or the session led by pid (zombies, which a kill cannot
// end, left out).
func sessionMembers(pid int) []int {
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil
	}
	const zombie = 5 // SZOMB, sys/proc.h
	var out []int
	for i := range procs {
		p := &procs[i]
		member := int(p.Proc.P_pid)
		if member <= 1 || p.Proc.P_stat == zombie {
			continue
		}
		if int(p.Eproc.Pgid) == pid {
			out = append(out, member)
		} else if sid, err := unix.Getsid(member); err == nil && sid == pid {
			out = append(out, member)
		}
	}
	return out
}
