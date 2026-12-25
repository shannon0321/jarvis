//go:build unix && !linux && !darwin

package osproc

// sessionMembers: no process listing here; the group's one signal is all there is.
func sessionMembers(int) []int { return nil }
