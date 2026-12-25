package runtime

import (
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// SessionBusy reports work that would be interrupted if the runtime controller stopped.
func SessionBusy(s proto.Session) bool {
	if s.Starting || len(s.Queued) != 0 || s.Status == proto.StatusWorking || s.Status == proto.StatusBlocked ||
		s.Compaction != nil && s.Compaction.State == proto.CompactionRunning {
		return true
	}
	return slices.ContainsFunc(s.Background, func(task proto.BackgroundTask) bool {
		return task.EndedAt == nil && task.ExitCode == nil && (task.ExpiresAt == nil || time.Now().Before(*task.ExpiresAt))
	}) || slices.ContainsFunc(s.Subagents, func(a proto.Subagent) bool { return a.Running })
}
