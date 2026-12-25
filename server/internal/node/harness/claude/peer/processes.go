package peer

import "github.com/shannon0321/jarvis/server/internal/osproc"

// CountProcesses counts the pid -> argv entries whose command line runs Claude Code. Split out so tests do not need a
// real /proc.
func CountProcesses(procs map[int][]string) int {
	n := 0
	for _, argv := range procs {
		if osproc.IsClaudeCommand(argv) {
			n++
		}
	}
	return n
}
