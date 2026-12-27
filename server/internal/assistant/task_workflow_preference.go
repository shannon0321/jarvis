package assistant

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/assistant/repository"
)

// anySharedBranchRepository reports whether this assistant has at least one saved repository configured for
// shared_branch workflow. When false (fresh installs and untouched settings), there is no implicit container selection.
func (s *Service) anySharedBranchRepository(ctx context.Context) (repositoryDocument, bool) {
	doc, err := s.repositoryDocument(ctx)
	if err != nil {
		return repositoryDocument{}, false
	}
	for _, b := range doc.Repositories {
		if b.TaskWorkflow == repository.TaskWorkflowSharedBranch {
			return doc, true
		}
	}
	return repositoryDocument{}, false
}

func (s *Service) bindingForTaskRepo(doc repositoryDocument, row repository.TaskRepository) (RepositoryBinding, bool) {
	for _, b := range doc.Repositories {
		if b.ID == row.RepoID {
			return b, true
		}
	}
	for _, b := range doc.Repositories {
		if s.sameRepository(b.Identity, row.SourceSnapshot.Identity) {
			return b, true
		}
	}
	return RepositoryBinding{}, false
}

// inferredSharedBranchContainerRepos returns the bound repository IDs when a task omits workspace policy,
// targets a multi-repository to-do (2+ bound repos), and the bound repositories opt into shared_branch without an
// explicit isolated override. Cooperates with #13143 container workspace dispatch.
func (s *Service) inferredSharedBranchContainerRepos(ctx context.Context, t PlanTask) []string {
	doc, ok := s.anySharedBranchRepository(ctx)
	if !ok {
		return nil
	}
	st := s.store()
	if _, ok := st.(todoRepositoryStore); !ok {
		return nil
	}
	if _, ok := st.(workspaceNamingStore); !ok {
		return nil
	}
	if _, ok := st.(taskWorkspaceStore); !ok {
		return nil
	}
	todoID := firstNonEmpty(t.TodoID, t.ReuseTodo)
	if todoID == "" && t.Cwd == "" && t.PartOf != "" {
		todoID = t.PartOf
	}
	if todoID == "" {
		return nil
	}
	set, err := s.savedTodoRepositories(ctx, todoID)
	if err != nil || len(set.Repositories) < 2 {
		return nil
	}
	hasShared := false
	ids := make([]string, 0, len(set.Repositories))
	for _, row := range set.Repositories {
		ids = append(ids, row.RepoID)
		if b, found := s.bindingForTaskRepo(doc, row); found {
			switch b.TaskWorkflow {
			case repository.TaskWorkflowSharedBranch:
				hasShared = true
			case repository.TaskWorkflowIsolated:
				return nil
			}
		}
	}
	if !hasShared {
		return nil
	}
	return ids
}

func (s *Service) canInferContainerWorkspace(ctx context.Context, t PlanTask) bool {
	return t.Workspace == nil && len(s.inferredSharedBranchContainerRepos(ctx, t)) >= 2
}
