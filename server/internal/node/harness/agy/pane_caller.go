package agy

import (
	"context"
	"slices"
)

// PaneCaller matches the local socket peer or one of its ancestors to exactly
// one live Antigravity foreground job.
func PaneCaller(ctx context.Context, lineage []int, sessions map[string]string, processes func(context.Context, string) ([]int, error)) string {
	caller := ""
	for session, pane := range sessions {
		pids, err := processes(ctx, pane)
		if err != nil || !slices.ContainsFunc(pids, func(pid int) bool { return pid > 1 && slices.Contains(lineage, pid) }) {
			continue
		}
		if caller != "" {
			return ""
		}
		caller = session
	}
	return caller
}
