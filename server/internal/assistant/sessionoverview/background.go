package sessionoverview

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

type Dependencies struct {
	Session   func(context.Context, string, string) (proto.Session, bool)
	Read      func(context.Context, string, string, any, any) error
	Available func(context.Context, string, string) error
	Now       func() time.Time
}

// New serves recent background receipts through the conversation's visibility
// fence and its existing durable or native item reader.
func New(deps Dependencies) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		machine, id := r.PathValue("mid"), r.PathValue("sid")
		if err := deps.Available(ctx, machine, id); err != nil {
			apierr.Write(w, http.StatusNotFound, err)
			return
		}
		row, ok := deps.Session(ctx, machine, id)
		if !ok {
			apierr.WriteCode(w, http.StatusNotFound, "no_session", i18n.Err("assistant-session_review.no_session"))
			return
		}
		var page struct {
			Items []proto.Item `json:"items"`
		}
		err := deps.Read(ctx, machine, assistantwire.DeviceSessionItems,
			map[string]any{"session_id": id, "limit": 120, "lazy_images": true}, &page)
		if err != nil {
			apierr.Write(w, http.StatusServiceUnavailable, err)
			return
		}
		apierr.WriteJSON(w, legacyBackground(row, page.Items, deps.Now()))
	}
}

func legacyBackground(row proto.Session, items []proto.Item, now time.Time) proto.BackgroundTaskSnapshot {
	out := proto.BackgroundTaskSnapshot{Items: []proto.BackgroundTaskItem{}}
	finished := make(map[string]bool)
	for _, task := range row.BackgroundEnded() {
		finished[task.ID] = true
	}
	calls := make(map[string]proto.Item)
	for _, item := range items {
		if item.Kind == proto.KindToolUse && item.ToolUseID != "" {
			calls[item.ToolUseID] = item
		}
	}
	tasks := make(map[string]proto.BackgroundTaskItem)
	order := make([]string, 0)
	for _, item := range items {
		callID := item.ToolUseID
		if item.Task != nil {
			callID = cmp.Or(item.Task.ToolUseID, callID)
		}
		task := legacyShellTask(item, calls[callID])
		if task.ID == "" || finished[task.ID] {
			continue
		}
		if prior, ok := tasks[task.ID]; ok {
			if prior.Status != proto.BackgroundTaskStatusRunning {
				continue
			}
			task.StartedAt = prior.StartedAt
			if prior.Title != task.ID {
				task.Title = cmp.Or(prior.Title, task.Title)
			}
			task.DetailCommand = cmp.Or(prior.DetailCommand, task.DetailCommand)
		} else {
			order = append(order, task.ID)
		}
		if task.Status != proto.BackgroundTaskStatusRunning && !task.StartedAt.IsZero() && item.TS.After(task.StartedAt) {
			task.DurationMs = proto.Int64(item.TS.Sub(task.StartedAt).Milliseconds())
		}
		tasks[task.ID] = task
	}
	for _, id := range slices.Backward(order) {
		task := tasks[id]
		if task.Status == proto.BackgroundTaskStatusRunning && (row.Status == proto.StatusOffline ||
			task.StartedAt.IsZero() || now.Sub(task.StartedAt) >= 24*time.Hour) {
			continue
		}
		out.Items = append(out.Items, task)
	}
	return out
}

func legacyShellTask(item, call proto.Item) proto.BackgroundTaskItem {
	var id, title, command, status string
	if item.Facets != nil && item.Facets.Task != nil {
		task := item.Facets.Task
		if task.Kind == proto.TaskKindShell {
			id, title, command, status = task.ID, task.Title, task.Command, task.Status
		}
	}
	if item.Task != nil && item.Task.TaskID != "" && item.Task.Kind == proto.TaskKindShell {
		id, status, title = item.Task.TaskID, item.Task.Status, cmp.Or(title, item.Task.Title)
	}
	if id == "" && item.Kind == proto.KindToolResult && !item.IsError &&
		(call.ToolName == "" || call.ToolName == "Bash") {
		id, status = transcript.ClaudeShellBackgroundID(item.Text), proto.TaskStatusRunning
	}
	if id == "" {
		return proto.BackgroundTaskItem{}
	}
	switch status {
	case proto.TaskStatusRunning, proto.TaskStatusCompleted, proto.TaskStatusFailed:
	case "ended":
		status = proto.BackgroundTaskStatusCompleted
	case proto.TaskStatusCancelled, "stopped", "killed":
		status = proto.BackgroundTaskStatusStopped
	default:
		return proto.BackgroundTaskItem{}
	}
	var input struct {
		Command, Description string
	}
	_ = json.Unmarshal(call.ToolInput, &input)
	command = cmp.Or(command, input.Command)
	title = turnmodel.BackgroundCommandTitle(cmp.Or(input.Description, title), command, id)
	startedAt := cmp.Or(call.TS, item.TS)
	return proto.BackgroundTaskItem{
		ID: id, Kind: proto.BackgroundTaskKindAsyncCommand, Title: title, DetailCommand: command,
		Status: status, StartedAt: startedAt,
	}
}
