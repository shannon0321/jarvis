package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistant/repository"
	"github.com/shannon0321/jarvis/server/internal/assistant/repositorystore"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo/repolinks"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

type todoRepositoryStore interface {
	repolinks.Store
	SetTodoRepositoryLinks(context.Context, string, string, repository.LinksInput) (repository.TaskSet, error)
	CreateTodoWithRepositories(context.Context, managerstore.TodoRow, repository.CreateBindings) error
}

var _ todoRepositoryStore = (*repositorystore.Store)(nil)

func parseCreateBindings(raw json.RawMessage) (*repository.CreateBindings, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var in repository.CreateBindings
	if err := repository.DecodeInput(raw, &in); err != nil {
		return nil, err
	}
	if !repository.ValidRevision(in.CatalogRevision) || in.Repositories == nil {
		return nil, repository.Problem("invalid")
	}
	return &in, nil
}

func taskRepositoriesError(w http.ResponseWriter, err error) {
	status, code := http.StatusServiceUnavailable, "store_unavailable"
	var problem repository.Problem
	var provider *repository.ProviderError
	if errors.Is(err, managerstore.ErrTodoNotFound) {
		status, code = 404, "not_found"
	} else if errors.As(err, &provider) {
		code = providerCode(provider)
		apierr.WriteCode(w, http.StatusConflict, "task_repositories_"+code, i18n.Err("task-repositories."+code, providerArgs(provider)))
		return
	} else if errors.As(err, &problem) {
		code = string(problem)
		switch code {
		case "invalid":
			status = 400
		case "readonly":
			status = 403
		case "not_found":
			status = 404
		case "store_unavailable":
			status = 503
		default:
			status = 409
		}
	}
	apierr.WriteCode(w, status, "task_repositories_"+code, i18n.Err("task-repositories."+code))
}

const providersStartingCode = "providers_starting"

var providersStarting = &repository.ProviderError{Code: providersStartingCode}

func (s *Service) newTodoRepositories() *repolinks.Domain {
	return repolinks.New(repolinks.Dependencies{
		Store:  func() repolinks.Store { st, _ := s.store().(todoRepositoryStore); return st },
		Legacy: storeOf[repolinks.LegacyStore](s), Details: storeOf[repolinks.DetailsStore](s),
		Catalog: func(ctx context.Context) (repository.Catalog, error) {
			doc, err := s.repositoryDocument(ctx)
			if err != nil {
				return repository.Catalog{}, err
			}
			return doc.taskCatalog(), nil
		},
		LegacyAddresses: s.legacyTodoRepositoryAddresses,
		Providers:       todoRepositoryProviders{s},
		Manager:         s.managerIdentity,
		Changed:         s.todosChanged,
		Now:             time.Now,
		Log:             s.logf,
	})
}

func (s *Service) legacyTodoRepositoryAddresses(ctx context.Context, id string) ([]string, error) {
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return nil, err
	}
	todo, ok := s.todoNow(id)
	if !ok {
		return nil, managerstore.ErrTodoNotFound
	}
	return append(slices.Clone(todo.PRs), todo.PRURL), nil
}

func (s *Service) todoRepositoryRoutes() {
	s.todoRepositories.RegisterRoutes(s.handle, todoWriter, func(raw []byte) (repository.SetInput, error) {
		var in repository.SetInput
		err := repository.DecodeInput(raw, &in)
		return in, err
	}, taskRepositoriesError)
}

func (s *Service) readTodoRepositories(ctx context.Context, id string) (repository.TaskSet, error) {
	return s.todoRepositories.Read(ctx, id)
}

func (s *Service) readTodoRepositoriesForTool(ctx context.Context, machine, session, id string) (repository.TaskSet, error) {
	return s.todoRepositories.Read(ctx, id)
}

func (s *Service) savedTodoRepositories(ctx context.Context, id string) (repository.TaskSet, error) {
	return s.todoRepositories.Saved(ctx, id)
}

func (s *Service) setTodoRepositories(ctx context.Context, id string, in repository.SetInput) (repository.TaskSet, error) {
	return s.todoRepositories.Set(ctx, id, in)
}

func (s *Service) importReportedLinks(ctx context.Context, id string, urls []string, kind string, roles map[string]string) error {
	return s.todoRepositories.ImportReportedLinks(ctx, id, urls, kind, roles)
}

func (s *Service) awaitProviders(ctx context.Context) { s.todoRepositories.AwaitProviders(ctx) }

func (s *Service) sameRepository(a, b repository.Identity) bool {
	return s.todoRepositories.SameRepository(a, b)
}
