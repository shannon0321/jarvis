package assistant

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/repository"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo/pieces"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// Deterministic todo.after dependency auto-advance (#12606).
//
// When a to-do closes or is deleted, the hub checks the open, unstarted to-dos whose after list names it. When every
// prerequisite of one is satisfied, or one of them ended without its result, the hub emits one durable, idempotent
// todo_ready supervision signal to its owning supervisor conversation (Main chat or Leader), which decides. The hub
// never starts unapproved work silently, and never guesses what a cancelled prerequisite means for the rest.

// todoHasActiveAgent reports whether any Agent is currently active on to-do t.
func todoHasActiveAgent(t Todo) bool {
	return slices.ContainsFunc(t.Agents, func(a TodoAgent) bool { return a.Active() })
}

var githubPRURL = lazyre.New(`https://github\.com/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+/pull/[1-9][0-9]*\b`)

// normalizePRKey returns a canonical comparison key for a PR URL across stage records and repository bindings.
func normalizePRKey(u string) string {
	u = strings.TrimSpace(u)
	if u == "" {
		return ""
	}
	if githubPRURL.MatchString(u) {
		return normalizePRURL(u)
	}
	return strings.ToLower(strings.TrimRight(u, "/"))
}

// todoDeliveryPRs returns the deduplicated set of bound delivery PR URLs for to-do t using local state only (no
// network calls). Saved repository links with role "reference" are excluded even if they also appeared in t.PRURL or
// t.PRs. Any repository read error other than genuine not-found (including store_unavailable) is returned so callers
// fail closed rather than falsely satisfying a merge prerequisite.
func (s *Service) todoDeliveryPRs(ctx context.Context, t Todo) ([]string, error) {
	refPRs := map[string]bool{}
	seen := map[string]bool{}
	var out []string
	add := func(u string) {
		u = strings.TrimSpace(u)
		key := normalizePRKey(u)
		if key == "" || refPRs[key] || seen[key] {
			return
		}
		seen[key] = true
		out = append(out, u)
	}

	if _, hasRepoStore := s.store().(todoRepositoryStore); hasRepoStore {
		set, err := s.savedTodoRepositories(ctx, t.ID)
		if err != nil {
			var problem repository.Problem
			if !errors.Is(err, db.ErrTodoNotFound) && (!errors.As(err, &problem) || problem != "not_found") {
				s.logf("todo_ready: read repositories for prerequisite %s: %v", t.ID, err)
				return nil, err
			}
		} else {
			for _, row := range set.Repositories {
				for _, l := range row.Links {
					if l.Kind != "pull_request" {
						continue
					}
					u := strings.TrimSpace(l.CanonicalURL)
					if u == "" {
						continue
					}
					role := l.Role
					if role == "" {
						role = repository.LinkRoleDelivery
					}
					if role == repository.LinkRoleReference {
						refPRs[normalizePRKey(u)] = true
						continue
					}
					add(u)
				}
			}
		}
	}

	for _, u := range append([]string{t.PRURL}, t.PRs...) {
		u = strings.TrimSpace(u)
		if u == "" || !githubPRURL.MatchString(u) && prLink.FindString(u) != u {
			continue
		}
		add(u)
	}
	return out, nil
}

// afterState is where an open, unstarted to-do's after prerequisites stand.
type afterState struct {
	ready     bool // every one is satisfied and nothing else starts it
	satisfied []prompts.SupervisePrerequisite
	ended     []prompts.SupervisePrerequisite // cancelled or deleted: they never let it start
}

// key names the wake the state calls for, "" for none.
func (a afterState) key(candidate Todo) string {
	switch key := todoReadyKey(candidate); {
	case len(a.ended) > 0:
		ids := make([]string, len(a.ended))
		for i, p := range a.ended {
			ids[i] = p.ID
		}
		return key + "@ended:" + strings.Join(ids, ",")
	case a.ready:
		return key
	}
	return ""
}

// afterOf reads candidate's prerequisites. A superseded one stands for the to-do that took its work over.
func (s *Service) afterOf(ctx context.Context, candidate Todo) (out afterState) {
	if candidate.DoneAt != nil || candidate.Cancelled() || candidate.StartError != "" ||
		candidate.IsConcern() || isAskTodo(candidate.ID) || todoHasActiveAgent(candidate) {
		return out
	}
	task, _, err := s.prerequisiteTask(ctx, candidate, s.planExecutionHistory)
	if err != nil {
		s.logf("task %s: check prerequisites: %v", candidate.ID, err)
		return out
	}
	after := s.standIns(candidate.ID, task.prerequisites(candidate.After, s.hasRequestGate(candidate.PartOf)))
	if len(after) == 0 {
		return out
	}
	blockers := s.requestBlockers(ctx, task)
	todoRead := s.todos.Read()
	for _, id := range cleanIDs(slices.Concat(after, blockers)) {
		dep, ok := todoRead.Find(id)
		switch {
		case !ok:
			out.ended = append(out.ended, prompts.SupervisePrerequisite{ID: id, Title: id, State: "deleted"})
		case dep.Cancelled() || dep.DoneBy == db.DoneBySuperseded:
			out.ended = append(out.ended, prompts.SupervisePrerequisite{ID: id, Title: dep.Title, State: "cancelled"})
		case !slices.Contains(blockers, id):
			out.satisfied = append(out.satisfied, prompts.SupervisePrerequisite{ID: id, Title: dep.Title})
		}
	}
	todoRead.Close()
	out.ready = len(after) > 0 && len(blockers) == 0 && s.requestStartQueue(ctx, candidate) == nil && !s.workspaceQueuePending(ctx, candidate)
	if out.ready {
		// A start links its Agent before it leaves the queue: looked at in this order, it is seen in one place or the other.
		cur, ok := s.todoNow(candidate.ID)
		out.ready = ok && pendingTodoStart(cur)
	}
	return out
}

// todoReadyKey is the canonical idempotency key for candidate's current after prerequisite set and reopen generation.
// It is independent of prerequisite order and of whether a prerequisite was satisfied first via PR merge and later
// marked done. Truncating ReopenedAt to microsecond precision keeps keys stable across Postgres round-trips.
func todoReadyKey(candidate Todo) string {
	ids := cleanIDs(candidate.After)
	sort.Strings(ids)
	key := "after:" + strings.Join(ids, ",")
	if candidate.ReopenedAt != nil && !candidate.ReopenedAt.IsZero() {
		key += "@reopen:" + candidate.ReopenedAt.UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano)
	}
	return key
}

// todoReadySupervisor resolves the dispatching conversation for an unstarted dependent to-do.
func (s *Service) todoReadySupervisor(ctx context.Context, cfg Settings, candidate Todo) string {
	isLiveConversation := func(id string) bool { return id != cfg.Main && s.liveAssistantConversation(ctx, id) }

	if sup := supervisorOf(candidate); sup != "" {
		if s.isLeaderRef(sup) {
			return s.conversationAbove(ctx, candidate)
		}
		if isLiveConversation(sup) {
			return sup
		}
		if sup == cfg.Main {
			return cfg.Main
		}
	}
	if seat, ok := s.todoNow(s.seatOf(candidate)); ok {
		return s.conversationAbove(ctx, seat)
	}
	if orig := candidate.Origin; orig != "" {
		if isLiveConversation(orig) {
			return orig
		}
		if orig == cfg.Main {
			return cfg.Main
		}
	}
	return cfg.Main
}

// maybeEmitTodoReady evaluates candidate and queues a todo_ready supervision signal for its owning supervisor
// conversation, unless the same state of its prerequisites was told already. A start its prerequisites hold goes by
// itself when they are met.
func (s *Service) maybeEmitTodoReady(ctx context.Context, candidate Todo) {
	if plan, i, err := s.currentPlanAssignment(ctx, candidate); err == nil {
		if task := plan.Tasks[i]; task.Queue != nil && task.Queue.Key == requestGateKey && !task.Queue.Claimed {
			s.startPlanTaskAsync(plan.ID, plan.Conversation, i, task, task.Queue.Retry, nil)
		}
	}
	key := s.afterOf(ctx, candidate).key(candidate)
	if key == "" {
		return
	}
	told, err := s.wakeBooks()[sigTodoReady].Of(ctx, candidate.ID)
	if err != nil {
		s.logf("todo_ready: check wake marker for %s: %v", candidate.ID, err)
		return
	}
	if told == nil || told.Key != key {
		s.signal(superviseSignal{Todo: candidate.ID, Kind: sigTodoReady, Key: key, To: s.todoReadySupervisor(ctx, s.settings(ctx), candidate)})
	}
}

// evaluateTodoAfterDependents checks the tasks that still depend on prereqID
// in the dispatch graph, including edges retained for review.
func (s *Service) evaluateTodoAfterDependents(ctx context.Context, prereqID string) {
	if prereqID = strings.TrimSpace(prereqID); prereqID != "" {
		s.wakeDependentTodos(ctx, s.resolvePrerequisite(prereqID))
	}
}

// sweepTodoAfterReady reconciles missed prerequisite wakes after a restart.
func (s *Service) sweepTodoAfterReady(ctx context.Context) {
	if s.ensureTodosLoaded(ctx) == nil {
		s.wakeDependentTodos(ctx, "")
	}
}

func (s *Service) wakeDependentTodos(ctx context.Context, prereq string) {
	book, effectiveAfter, err := s.pieceGraph(ctx)
	if err != nil {
		s.logf("todo_ready: read dependency graph: %v", err)
		return
	}
	var candidates []*Todo
	targets := append([]string{prereq}, pieces.Ancestors(book, todoLinks, prereq)...)
	for _, t := range book {
		if !pendingTodoStart(*t) {
			continue
		}
		after := effectiveAfter(t.ID, todoLinks(t))
		if len(after) != 0 && (prereq == "" || slices.ContainsFunc(after, func(id string) bool { return slices.Contains(targets, id) })) {
			candidates = append(candidates, t)
		}
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].ID < candidates[j].ID })
	for _, t := range candidates {
		s.maybeEmitTodoReady(ctx, *t)
	}
}

// normalizePRURL is a PR URL as two of them compare: without fragment, query or trailing slash, in lower case.
func normalizePRURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if i := strings.IndexAny(raw, "#?"); i >= 0 {
		raw = raw[:i]
	}
	return strings.ToLower(strings.TrimRight(raw, "/"))
}
