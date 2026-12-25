package assistant

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/assistant/inbox"
	"github.com/shannon0321/jarvis/server/internal/taskrefs"
)

// linkInboxTaskURLs runs after deterministic forwarding: exact task links need neither triage nor a model. Keep
// existing links, skip ambiguous matches, and persist new links before forwarding comments to a worker. An
// existing link of a GitHub item to an open task that does not name its repository (inbox_task_scope.go, #6424) is
// cleared instead: persisted like any item write, and nothing is told about it.
func (s *Service) linkInboxTaskURLs(ctx context.Context) {
	if s.ensureTodosLoaded(ctx) != nil {
		return
	}
	idx := taskrefs.IndexTasks(s.openTodoRepositoryReferences())
	pass := s.inbox.LinkTaskURLs(ctx, idx)
	s.deliverTaskInbox(ctx, pass)
	s.fileTaskDone(ctx, pass)
	s.inbox.FollowFiledTasks(ctx, pass, s.currentTaskOf)
}

// fileTaskDone files the open items still linked, after deliverTaskInbox followed any continuation, to a to-do that is
// done (not cancelled). A failed save undoes the filing.
func (s *Service) fileTaskDone(ctx context.Context, pass inbox.TaskLinkPass) {
	pending := map[string]bool{}
	todoRead := s.todos.Read()
	for _, task := range todoRead.Entries() {
		if task.InboxItem != "" && (task.DoneAt == nil || task.Cancelled()) {
			pending[task.InboxItem] = true
		}
	}
	todoRead.Close()
	s.inbox.FileFinishedTasks(ctx, pass, pending, func(id string) (string, bool) {
		t, ok := s.todoNow(id)
		return t.Title, ok && t.DoneAt != nil && !t.Cancelled()
	})
}

func (a inboxDomainHost) LinkTasks(ctx context.Context) { a.s.linkInboxTaskURLs(ctx) }
