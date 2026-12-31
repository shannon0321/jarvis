package assistant

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/artifactwatch"
	"github.com/shannon0321/jarvis/server/internal/assistant/conditions"
	"github.com/shannon0321/jarvis/server/internal/assistant/repository"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/deeplink"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/rpc"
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

const legacyProbeNotConfiguredMessage = "probe is not configured on this node"

type deliveryProbeKey struct {
	machine     string
	connectedAt int64
}

// deliveryProbeBook remembers legacy nodes (announcing ConditionArgs without ConditionProbeCaps) whose current
// connection reported delivery_link unconfigured, keyed by ConnectedAt so reconnections and upgrades re-evaluate.
// Concurrent initial probes for the same (machine, ConnectedAt) coalesce behind the first probe so an unconfigured
// legacy node receives at most one probe RPC per connection.
type deliveryProbeBook struct {
	mu           sync.Mutex
	unconfigured map[string]time.Time
	inFlight     map[deliveryProbeKey]chan struct{}
}

func (b *deliveryProbeBook) isUnconfigured(machine string, connectedAt time.Time) bool {
	if machine == "" || connectedAt.IsZero() {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	at, ok := b.unconfigured[machine]
	return ok && at.Equal(connectedAt)
}

// beginLegacyProbe checks whether (machine, connectedAt) is already known unconfigured and otherwise claims the
// single initial-probe slot for that connection so concurrent accepts wait for the first probe's verdict.
func (b *deliveryProbeBook) beginLegacyProbe(ctx context.Context, machine string, connectedAt time.Time) (skip bool, release func()) {
	if machine == "" || connectedAt.IsZero() {
		return false, nil
	}
	key := deliveryProbeKey{machine: machine, connectedAt: connectedAt.UnixNano()}
	for {
		b.mu.Lock()
		if at, ok := b.unconfigured[machine]; ok && at.Equal(connectedAt) {
			b.mu.Unlock()
			return true, nil
		}
		if wait, busy := b.inFlight[key]; busy {
			b.mu.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return true, nil
			}
		}
		if b.inFlight == nil {
			b.inFlight = map[deliveryProbeKey]chan struct{}{}
		}
		done := make(chan struct{})
		b.inFlight[key] = done
		b.mu.Unlock()
		var once sync.Once
		return false, func() {
			once.Do(func() {
				b.mu.Lock()
				if b.inFlight[key] == done {
					delete(b.inFlight, key)
				}
				b.mu.Unlock()
				close(done)
			})
		}
	}
}

func (b *deliveryProbeBook) markUnconfigured(machine string, connectedAt time.Time) {
	if machine == "" || connectedAt.IsZero() {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.unconfigured == nil {
		b.unconfigured = map[string]time.Time{}
	}
	if prev, ok := b.unconfigured[machine]; ok && prev.After(connectedAt) {
		return
	}
	b.unconfigured[machine] = connectedAt
}

func (b *deliveryProbeBook) forget(machine string) {
	if machine == "" {
		return
	}
	b.mu.Lock()
	delete(b.unconfigured, machine)
	b.mu.Unlock()
}

// forgetUnlessActive clears machine's cached unconfigured state unless it belongs to the currently active
// (non-zero) connection, so an asynchronous late NodeDetached cannot erase a newer connection's entry.
func (b *deliveryProbeBook) forgetUnlessActive(machine string, currentConnectedAt time.Time) {
	if machine == "" {
		return
	}
	b.mu.Lock()
	if at, ok := b.unconfigured[machine]; ok {
		if currentConnectedAt.IsZero() || !at.Equal(currentConnectedAt) {
			delete(b.unconfigured, machine)
		}
	}
	b.mu.Unlock()
}

func isProbeNotConfigured(err error) bool {
	if err == nil {
		return false
	}
	if coded := rpc.ErrorFrom(err); coded != nil {
		return coded.Code == nodeproto.CodeProbeNotConfigured ||
			(coded.Code == "" && coded.Message == legacyProbeNotConfiguredMessage)
	}
	return err.Error() == legacyProbeNotConfiguredMessage
}

// watchDelivery gives each delivery pull or merge request link accepted to-do t left open an observer whose lifetime
// is the link's (artifactwatch), probed on the assistant's computer. Upgraded nodes announce ConditionProbeCaps, making
// ConditionDeliveryLink authoritative (zero probes when unconfigured). Legacy ConditionArgs-only nodes remain probed
// when configured and suppress repeated unconfigured probes for the lifetime of the current connection.
func (s *Service) watchDelivery(ctx context.Context, t Todo) {
	cfg := s.settings(ctx)
	machine := s.canonical(cfg.mainRouteMachine())
	host := conditionHost{s}
	if s.conditions == nil || !host.Announced(machine, nodeproto.ConditionArgs) {
		return
	}
	probeCaps := host.Announced(machine, nodeproto.ConditionProbeCaps)
	var connectedAt time.Time
	if probeCaps {
		s.deliveryProbes.forget(machine)
		if !host.Announced(machine, nodeproto.ConditionDeliveryLink) {
			return
		}
	} else {
		if devs := s.physicalDevices(); devs != nil {
			connectedAt = devs.ConnectedAt(machine)
		}
		if s.deliveryProbes.isUnconfigured(machine, connectedAt) {
			return
		}
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	repos, err := s.todoRepositoryRows(ctx, t.ID)
	if err != nil {
		s.logf("task %s: delivery links not read: %v", t.ID, err)
	}
	links := artifactwatch.Links(repos)
	if len(links) == 0 {
		return
	}
	var release func()
	if !probeCaps {
		var skip bool
		skip, release = s.deliveryProbes.beginLegacyProbe(ctx, machine, connectedAt)
		if skip {
			return
		}
		if release != nil {
			defer release()
		}
	}
	for _, l := range links {
		p := conditions.Probe{ConditionProbe: artifactwatch.Probe(l), Machine: machine}
		if _, err := s.conditions.Stream(ctx, conditions.Ref{Machine: machine, Todo: t.ID}, p, artifactwatch.Lifetime, l.URL, artifactwatch.Open); err != nil {
			if !probeCaps && isProbeNotConfigured(err) {
				s.deliveryProbes.markUnconfigured(machine, connectedAt)
				return
			}
			s.logf("task %s: delivery link %s not watched: %v", t.ID, l.URL, err)
		}
		if release != nil {
			release()
			release = nil
		}
	}
}

// deliveryUpdateEntry tells the conversation that dispatched to-do g.Todo of a change to a link it delivered.
func (s *Service) deliveryUpdateEntry(g superviseSignal) (prompts.SuperviseEntry, bool) {
	t, ok := s.todoNow(g.Todo)
	return prompts.SuperviseEntry{ID: t.ID, Title: t.Title, Kind: g.Kind, Detail: g.Detail, Link: deeplink.Todo(t.ID), Quiet: t.Quiet}, ok && g.Detail != ""
}
