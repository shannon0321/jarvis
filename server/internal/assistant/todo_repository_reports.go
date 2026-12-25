package assistant

import (
	"slices"

	"github.com/shannon0321/jarvis/server/internal/taskrefs"
)

func (s *Service) openTodoRepositoryReferences() []taskrefs.TaskReference {
	todoRead := s.todos.Read()
	defer todoRead.Close()
	var tasks []taskrefs.TaskReference
	for _, t := range todoRead.Entries() {
		if t.DoneAt != nil || t.Cancelled() || isAskTodo(t.ID) {
			continue
		}
		ref := taskrefs.TaskReference{
			ID: t.ID, Title: t.Title, Notes: t.Notes, PullRequest: t.PRURL,
			EarlierPullRequests: slices.Clone(t.PRs), InboxItem: t.InboxItem,
		}
		for _, a := range t.Agents {
			if a.DismissedAt == nil {
				ref.WorkDirectories = append(ref.WorkDirectories, a.Cwd)
			}
		}
		for _, space := range t.Spaces {
			ref.WorkDirectories = append(ref.WorkDirectories, space.Space)
		}
		tasks = append(tasks, ref)
	}
	return tasks
}
