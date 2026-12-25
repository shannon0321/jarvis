// Package procinfo reads what the system says about a process: its parent and when it started. It is shared by the
// node and its thin socket clients (internal/nodeclient), so it imports nothing of Persona.
package procinfo

import (
	"errors"
	"slices"
)

// ErrUnknown: this system does not tell.
var ErrUnknown = errors.New("not known on this system")

// Lineage returns pid and up to 63 ancestors, nearest first, excluding init.
func Lineage(pid int, parent func(int) (int, error)) []int {
	var out []int
	for range 64 {
		out = append(out, pid)
		next, err := parent(pid)
		if err != nil || next <= 1 || next == pid {
			break
		}
		pid = next
	}
	return out
}

func StrictDescendant(pid, ancestor int, parent func(int) (int, error)) bool {
	return pid > 1 && ancestor > 1 && pid != ancestor && slices.Contains(Lineage(pid, parent)[1:], ancestor)
}

// OwnerInLineage finds the closest ancestor that belongs to a known owner.
func OwnerInLineage(pids []int, roots map[int]string) (string, bool) {
	for _, pid := range pids {
		if id, ok := roots[pid]; ok {
			return id, true
		}
	}
	return "", false
}
