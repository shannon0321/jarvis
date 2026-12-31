package assistant

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/artifactwatch"
	"github.com/shannon0321/jarvis/server/internal/assistant/conditions"
	"github.com/shannon0321/jarvis/server/internal/assistant/repository"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/deeplink"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// Delivery gates check the closure of linked issues before accepting a task.

// acceptedDeliveryError refuses accepting task t while its delivery gate (off / merged / live) is not satisfied;
// nil when nothing holds it. note, when set, is what the reply adds about a delivery that could not be checked.
func (s *Service) acceptedDeliveryError(ctx context.Context, t Todo, outcome string) (note string, err error) {
	if outcome == outcomeCannot || t.DoneAt != nil {
		return "", nil
	}
	return s.supervisionFlow.VerifyIssueDelivery(ctx, t.ID, s.deliveryGate(ctx), func() supervision.DeliveryScope {
		return supervision.DeliveryScope{Readonly: s.taskIsReadonly(ctx, t)}
	})
}

type supervisionIssues struct{ s *Service }

func (h supervisionIssues) Links(ctx context.Context, id string) ([]string, error) {
	repos, err := h.s.todoRepositoryRows(ctx, id)
	return artifactwatch.IssueLinks(repos), err
}

func (supervisionIssues) GitHubTarget(link string) (string, int, bool) {
	return artifactwatch.GitHubIssue(link)
}

func (h supervisionIssues) GitHubState(ctx context.Context, repo string, number int) (string, bool, error) {
	state, err := h.s.issueReader().IssueState(ctx, repo, number)
	return state, errors.Is(err, errGitHubUnconfigured), err
}

func (h supervisionIssues) ProviderState(ctx context.Context, link string) (string, string, error) {
	s := h.s
	host, ok := repository.RemoteHost(link)
	if !ok || s.repoExt == nil || slices.Contains(repository.BuiltinHosts, host) {
		return "", "", nil
	}
	wait, cancel := providerCall(withProviderBudget(ctx))
	s.awaitProviders(wait)
	cancel()
	info, ok := s.repoExt.RepositoryProviderForHost(host)
	if !ok {
		return "", "", nil
	}
	if info.State != repository.ProviderAvailable {
		return host, "", &repository.ProviderError{Code: "provider_off", Provider: info.Name}
	}
	call, cancel := providerCall(withProviderBudget(ctx))
	defer cancel()
	d, err := s.repoExt.RepositoryDescribe(call, info.ID, link)
	return host, d.State, err
}

func (supervisionIssues) OpenError(task, link, state string) error {
	return artifactwatch.IssueStillOpen(task, link, state)
}

// taskIsReadonly reports whether task t was planned as a read-only task.
func (s *Service) taskIsReadonly(ctx context.Context, t Todo) bool {
	if t.Supervision != nil && t.Supervision.Control.Readonly {
		return true
	}
	if t.PlanID == "" {
		return false
	}
	p, err := s.loadPlan(ctx, t.PlanID)
	if err != nil || p == nil {
		return false
	}
	for _, pt := range p.Tasks {
		if pt.TodoID == t.ID || pt.ReuseTodo == t.ID {
			return pt.legacyReadonly
		}
	}
	return false
}

// todoRepositoryRows are to-do id's saved repositories; none where the store keeps none.
func (s *Service) todoRepositoryRows(ctx context.Context, id string) ([]repository.TaskRepository, error) {
	if _, ok := s.store().(todoRepositoryStore); !ok {
		return nil, nil
	}
	set, err := s.savedTodoRepositories(ctx, id)
	return set.Repositories, err
}

// watchDelivery gives each delivery pull or merge request link accepted to-do t left open an observer whose lifetime
// is the link's (artifactwatch), probed on the assistant's computer only when its node announces both per-watch
// arguments and a configured delivery_link probe command.
func (s *Service) watchDelivery(ctx context.Context, t Todo) {
	cfg := s.settings(ctx)
	machine := s.canonical(cfg.mainRouteMachine())
	host := conditionHost{s}
	if s.conditions == nil || !host.Announced(machine, nodeproto.ConditionArgs) || !host.Announced(machine, nodeproto.ConditionDeliveryLink) {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	repos, err := s.todoRepositoryRows(ctx, t.ID)
	if err != nil {
		s.logf("task %s: delivery links not read: %v", t.ID, err)
	}
	for _, l := range artifactwatch.Links(repos) {
		p := conditions.Probe{ConditionProbe: artifactwatch.Probe(l), Machine: machine}
		if _, err := s.conditions.Stream(ctx, conditions.Ref{Machine: machine, Todo: t.ID}, p, artifactwatch.Lifetime, l.URL, artifactwatch.Open); err != nil {
			s.logf("task %s: delivery link %s not watched: %v", t.ID, l.URL, err)
		}
	}
}

// deliveryUpdateEntry tells the conversation that dispatched to-do g.Todo of a change to a link it delivered.
func (s *Service) deliveryUpdateEntry(g superviseSignal) (prompts.SuperviseEntry, bool) {
	t, ok := s.todoNow(g.Todo)
	return prompts.SuperviseEntry{ID: t.ID, Title: t.Title, Kind: g.Kind, Detail: g.Detail, Link: deeplink.Todo(t.ID), Quiet: t.Quiet}, ok && g.Detail != ""
}
