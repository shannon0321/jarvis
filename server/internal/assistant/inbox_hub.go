package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/ai"
	"github.com/shannon0321/jarvis/server/internal/assistant/inbox"
	"github.com/shannon0321/jarvis/server/internal/assistant/inboxconsumers"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// What the inbox asks of the hub: its settings and the sources' (a connector's group tools…).

// modelPaused: the model's connection is held; quota: its quota is used up (rather than busy).
func modelPaused(err error) (paused, quota bool) {
	var p *ai.PausedError
	if !errors.As(err, &p) {
		return false, false
	}
	return true, p.Reason == ai.ReasonQuota
}

// The hub's inbox methods (the sources'), by their wire names.
const (
	inboxSettle        = assistantwire.InboxSettle
	inboxGroupTool     = assistantwire.InboxGroupTool
	inboxGroupFallback = assistantwire.InboxGroupFallback
	inboxGroupAppend   = assistantwire.InboxGroupAppend
)

type inboxDomainHost struct{ s *Service }

type inboxClock struct{}

func (inboxClock) Now() time.Time                            { return time.Now() }
func (inboxClock) After(wait time.Duration) <-chan time.Time { return time.After(wait) }

func (s *Service) newInboxDomain(clock inbox.Clock) *inbox.Domain {
	host := inboxDomainHost{s}
	return inbox.New(inbox.Dependencies{
		TaskLinks: host, GroupSource: host, Clock: clock, Logf: s.logf,
		Store: storeOf[inbox.Store](s), Settings: storeOf[inbox.RuleSettings](s),
		Sources: host, Publisher: inboxPublisher{s.hub, s.consumers.Signal}, Consumers: s.consumers,
		Language:      func() i18n.Lang { return s.lang(context.Background()) },
		ObserveSource: s.tellChatWriters,
	})
}

func (a inboxDomainHost) Fallback(ctx context.Context, source string, in connector.GroupFallback) (connector.GroupFallbackResult, error) {
	var result connector.GroupFallbackResult
	err := a.s.appCall(ctx, AppInbox, inboxGroupFallback, map[string]any{"source": source, "fallback": in}, &result)
	return result, err
}

func (a inboxDomainHost) Append(ctx context.Context, source string, appendTo connector.GroupAppend) (connector.InboxThing, error) {
	raw, _ := json.Marshal(appendTo)
	id := inbox.ClientID("append\n" + source + "\n" + string(raw))
	var result struct {
		Thing connector.InboxThing `json:"thing"`
	}
	err := a.s.appCall(ctx, AppInbox, inboxGroupAppend, map[string]any{"source": source, "append": appendTo, "append_id": id}, &result)
	return result.Thing, err
}

func (a inboxDomainHost) GroupHistory(ctx context.Context, source string, call connector.GroupToolCall) (string, error) {
	var result struct {
		Result string `json:"result"`
	}
	err := a.s.appCall(ctx, AppInbox, inboxGroupTool, map[string]any{"source": source, "call": call}, &result)
	if inbox.Unsupported(err) {
		return "", nil
	}
	return result.Result, err
}

func (a inboxDomainHost) Config(ctx context.Context) (assistantwire.InboxConfig, error) {
	var cfg assistantwire.InboxConfig
	err := a.s.appCall(ctx, AppInbox, assistantwire.InboxConfigMethod, map[string]any{}, &cfg)
	return cfg, err
}

func (a inboxDomainHost) SettledThreads(ctx context.Context, source string, threads []string) (map[string]string, error) {
	var result struct {
		Over map[string]string `json:"over"`
	}
	err := a.s.appCall(ctx, AppInbox, inboxSettle, map[string]any{"source": source, "threads": threads}, &result)
	return result.Over, err
}

type inboxPublisher struct {
	hub  Hub
	wake func()
}

func (p inboxPublisher) InboxChanged(ctx context.Context, event assistantwire.InboxChanged) {
	p.wake()
	p.hub.InboxChanged(ctx, event)
}

func (p inboxPublisher) InboxNeedsYou(count int) {
	_ = p.hub.Tell(assistantwire.EventInboxNeedsYou, assistantwire.InboxNeedsYou{Count: count})
}

// The Inbox's links to the to-dos, and what bound_todo (assistant/inboxconsumers) reads of them and their agents.

// continuesHops bounds how far a closed task's link follows the tasks that continue it.
const continuesHops = 8

// currentTaskOf is the task todo id stands for now: itself while it is open; once it is closed (done or cancelled),
// the one open task that continues it, down any line of tasks that continued each other (task_brief_todos.continues).
// "" when there is no such task, or more than one.
func (s *Service) currentTaskOf(id string) (string, bool) {
	if t, ok := s.todoNow(id); !ok {
		return "", false
	} else if taskOpen(t) {
		return id, true
	}
	next := map[string][]string{}
	b := &s.tbriefs
	b.mu.Lock()
	for todo, l := range b.links {
		if l.Continues != "" {
			next[l.Continues] = append(next[l.Continues], todo)
		}
	}
	b.mu.Unlock()
	seen := map[string]bool{id: true}
	var open []string
	for hop, line := 0, next[id]; hop < continuesHops && len(line) > 0; hop++ {
		var deeper []string
		for _, c := range line {
			if seen[c] {
				continue
			}
			seen[c] = true
			if t, ok := s.todoNow(c); ok && taskOpen(t) {
				open = append(open, c) // the one doing the work: what continues it is not looked at
			} else if ok {
				deeper = append(deeper, next[c]...)
			}
		}
		line = deeper
	}
	if len(open) != 1 {
		return "", false
	}
	return open[0], true
}

// taskOpen: t is neither done nor cancelled.
func taskOpen(t Todo) bool { return t.DoneAt == nil && !t.Cancelled() }

// routeTaskInbox keeps the items linked to the tasks doing their work, whatever the switches say, and has bound_todo
// plan the sends they allow.
func (s *Service) routeTaskInbox(ctx context.Context, pass inbox.TaskLinkPass) {
	s.inbox.FollowOpenTasks(ctx, pass, s.currentTaskOf)
	s.consumers.PlanBound(ctx)
}

// bound_todo's two switches, off until the owner turns them on.
const inboxTodoForwardSettingKey = "inbox.todo_forward.enabled"

// inboxTodoForwardOn: an item naming an open to-do's pull request or issue goes to it.
func (s *Service) inboxTodoForwardOn(ctx context.Context) bool {
	v := s.settings(ctx).InboxTodoForward
	return v != nil && *v
}

// inboxWorkerDeliveryOn: a linked GitHub discussion's new messages go to its to-do's worker.
func (s *Service) inboxWorkerDeliveryOn(ctx context.Context) bool {
	v := s.settings(ctx).InboxSignals
	return v != nil && *v
}

// inboxTodos is the to-dos as bound_todo reads them.
type inboxTodos struct{ s *Service }

func (a inboxTodos) Switches(ctx context.Context) (bool, bool) {
	return a.s.inboxTodoForwardOn(ctx), a.s.inboxWorkerDeliveryOn(ctx)
}

func (a inboxTodos) Open(ctx context.Context) ([]inboxconsumers.Todo, error) {
	s := a.s
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return nil, err
	}
	var tasks []Todo
	var ids []string
	read := s.todos.Read()
	for _, t := range read.Entries() {
		if taskOpen(*t) && !isAskTodo(t.ID) {
			tasks, ids = append(tasks, copyTodoLocked(t)), append(ids, t.ID)
		}
	}
	read.Close()
	repos := s.loadOpenTodoRepositories(ctx, ids)
	out := make([]inboxconsumers.Todo, 0, len(tasks))
	for _, t := range tasks {
		todo := inboxconsumers.Todo{ID: t.ID, Title: t.Title, URLs: append([]string{t.PRURL}, t.PRs...),
			Comments: t.Supervision != nil && !s.agentSupervised(t) && slices.ContainsFunc(t.Agents, TodoAgent.Active)}
		for _, row := range repos[t.ID] {
			for _, link := range row.Links {
				todo.URLs = append(todo.URLs, link.CanonicalURL)
			}
		}
		for _, agent := range t.Agents {
			if agent.Active() && agent.StartError == "" && agent.MachineID != "" && agent.SessionID != "" {
				todo.Agents = append(todo.Agents, inboxconsumers.BoundAgent{Machine: agent.MachineID, Session: agent.SessionID,
					LinkedAt: agent.LinkedAt})
			}
		}
		out = append(out, todo)
	}
	return out, nil
}

func (a inboxTodos) Current(id string) (string, bool) { return a.s.currentTaskOf(id) }

func (a inboxTodos) Owner(ctx context.Context) string { return strings.TrimSpace(a.s.hello(ctx).Owner) }

func (a inboxTodos) Sessions(ctx context.Context, machine string) ([]proto.Session, string) {
	if m, ok := a.s.device(ctx, machine); !ok || !m.Reachable {
		return nil, fmt.Sprintf("machine %s is offline", machine)
	}
	list, err := a.s.sessions(ctx, machine)
	if err != nil {
		return nil, fmt.Sprintf("machine %s unreachable: %v", machine, err)
	}
	return list, ""
}

// Noted puts what became of an item's version in the feed of the conversation that supervises the to-do.
func (a inboxTodos) Noted(ctx context.Context, item assistantwire.InboxBoundItem, sent assistantwire.InboxTodoForward) {
	s := a.s
	t, ok := s.todoNow(sent.TodoID)
	if !ok {
		return
	}
	conv := supervisorOf(t)
	if conv == "" {
		conv = t.Origin
	}
	summary := fmt.Sprintf("Inbox auto-forward (%s): %s from %s (%s)", sent.Status, sent.CanonicalURL, oneLine(item.Sender),
		item.Event.ItemID)
	body := map[string]string{"from": routedFromAssistant, "inbox_item": item.Event.ItemID, "canonical_url": sent.CanonicalURL,
		"todo_forward_status": sent.Status}
	if sent.Reason != "" {
		summary += " — " + sent.Reason
		body["reason"] = sent.Reason
	}
	if sent.MachineID != "" {
		body["machine_id"], body["session_id"] = sent.MachineID, sent.SessionID
	}
	body["text"] = summary
	if _, err := s.appendFeed(ctx, conv, feedRouted, t.ID, body); err != nil {
		s.logf("task %s: todo forward audit feed: %v", t.ID, err)
	}
}
