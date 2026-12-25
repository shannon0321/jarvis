package assistant

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/repository"
)

// todoRepositoryProviders adapts the Manager's provider registry and shared
// request deadline to the association domain.
type todoRepositoryProviders struct{ s *Service }

func (p todoRepositoryProviders) Started() <-chan struct{} { return p.s.repoStarted }

func (p todoRepositoryProviders) Lookup(id string) (repository.ProviderInfo, bool) {
	return p.s.repositoryProvider(id)
}

func (p todoRepositoryProviders) ForHost(host string) (repository.ProviderInfo, bool) {
	if p.s.repoExt == nil {
		return repository.ProviderInfo{}, false
	}
	return p.s.repoExt.RepositoryProviderForHost(host)
}

func (todoRepositoryProviders) ExtensionHost(address string) (string, bool) {
	host, ok := repository.RemoteHost(address)
	return host, ok && !slices.Contains(repository.BuiltinHosts, host)
}

func (todoRepositoryProviders) CheckRemote(info repository.ProviderInfo, address string) error {
	return repository.CheckProviderRemote(info, address)
}

func (p todoRepositoryProviders) Parse(ctx context.Context, address string, info repository.ProviderInfo) (repository.Parsed, error) {
	parsed, err := p.s.repositoryRegistry().Parse(ctx, address, info.ID)
	if err != nil && !errors.Is(err, repository.ErrRemote) {
		err = providerProblem(err, info.ID, info.Name)
	}
	return parsed, err
}

func (p todoRepositoryProviders) Link(ctx context.Context, info repository.ProviderInfo, identity repository.Identity, in repository.LinkInput) (repository.TaskLink, error) {
	link, err := p.s.repoExt.RepositoryLink(ctx, identity, in)
	if err != nil {
		err = providerProblem(err, identity.Provider, info.Name)
	}
	return link, err
}

func (p todoRepositoryProviders) DescribeTitle(ctx context.Context, provider, address string) string {
	d, err := p.s.repoExt.RepositoryDescribe(ctx, provider, address)
	if err != nil {
		return ""
	}
	return d.Title
}

func (todoRepositoryProviders) WithBudget(ctx context.Context, renew bool) context.Context {
	if renew {
		return context.WithValue(ctx, providerBudgetKey{}, time.Now().Add(providerBudget))
	}
	return withProviderBudget(ctx)
}

func (todoRepositoryProviders) Call(ctx context.Context) (context.Context, context.CancelFunc) {
	return providerCall(ctx)
}

func (todoRepositoryProviders) Unavailable(code, provider, name string) error {
	return providerProblem(&repository.ProviderError{Code: code}, provider, name)
}

func (todoRepositoryProviders) FailureCode(err error) (string, bool) {
	var failure *repository.ProviderError
	if !errors.As(err, &failure) {
		return "", false
	}
	return failure.Code, true
}
