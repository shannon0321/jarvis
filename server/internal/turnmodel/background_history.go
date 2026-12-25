package turnmodel

import (
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// BackgroundHistoryLimit bounds the retained shell and Monitor outcomes.
const BackgroundHistoryLimit = 8

// FinishBackground records the end of an active task and merges later confirmations.
func FinishBackground(active, ended []proto.BackgroundTask, id, status string, exit *int, output string, at time.Time) ([]proto.BackgroundTask, []proto.BackgroundTask) {
	for i, task := range active {
		if task.ID != id {
			continue
		}
		active = append(active[:i:i], active[i+1:]...)
		ended = forgetTask(ended, id)
		if task.Kind == proto.TaskKindShell || task.Kind == "monitor" {
			task.Status, task.EndedAt, task.ExitCode = strings.Clone(status), &at, exit
			if output != "" {
				task.OutputFile = output
			}
			ended = append(ended, task)
			if n := len(ended) - BackgroundHistoryLimit; n > 0 {
				ended = append([]proto.BackgroundTask(nil), ended[n:]...)
			}
		}
		return active, ended
	}
	for i := range ended {
		task := &ended[i]
		if task.ID != id {
			continue
		}
		if output != "" {
			task.OutputFile = output
		}
		if exit != nil {
			task.ExitCode = exit
		}
		break
	}
	return active, ended
}

// ForgetBackground removes the active task and retained outcome before reusing a native ID.
func ForgetBackground(active, ended []proto.BackgroundTask, id string) ([]proto.BackgroundTask, []proto.BackgroundTask) {
	if id == "" {
		return active, ended
	}
	return forgetTask(active, id), forgetTask(ended, id)
}

func forgetTask(tasks []proto.BackgroundTask, id string) []proto.BackgroundTask {
	for i, task := range tasks {
		if task.ID == id {
			return append(tasks[:i:i], tasks[i+1:]...)
		}
	}
	return tasks
}

// CommandExitStatus maps a terminal exit code to the shared task outcome.
func CommandExitStatus(exit *int) string {
	if exit != nil && *exit != 0 {
		return proto.TaskStatusFailed
	}
	return proto.TaskStatusCompleted
}
