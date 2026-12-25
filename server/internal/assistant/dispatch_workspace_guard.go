package assistant

import "github.com/shannon0321/jarvis/server/internal/assistant/tasks"

func assistantWorkspace(m Device, cwd string) bool {
	return tasks.AssistantWorkspace(m.DataDir, cwd)
}
