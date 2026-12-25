package osproc

import (
	"os"
	"strconv"

	"github.com/shannon0321/jarvis/server/internal/procinfo"
)

// sessionMembers are the live processes in the process group or the session led by pid (zombies, which a kill cannot
// end, left out).
func sessionMembers(pid int) []int {
	// A /proc of another pid namespace (unshare without --mount-proc) names other processes by these numbers: none.
	if self, err := os.Readlink("/proc/self"); err != nil || self != strconv.Itoa(os.Getpid()) {
		return nil
	}
	dir, err := os.Open("/proc")
	if err != nil {
		return nil
	}
	defer dir.Close()
	names, _ := dir.Readdirnames(-1)
	leader := strconv.Itoa(pid)
	var out []int
	for _, name := range names {
		member, err := strconv.Atoi(name)
		if err != nil {
			continue
		}
		// after the program's name: state, parent, process group, session
		if f, err := procinfo.Stat(member); err == nil && len(f) >= 4 && f[0] != "Z" && f[0] != "X" && (f[2] == leader || f[3] == leader) {
			out = append(out, member)
		}
	}
	return out
}
