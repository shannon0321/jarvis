package assistant

import (
	"context"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/assistant/inbox"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// inboxWorkerDeliveryOn reads the existing opt-in for Inbox delivery.
func (s *Service) inboxWorkerDeliveryOn(ctx context.Context) bool {
	v := s.settings(ctx).InboxSignals
	return v != nil && *v
}

// deliverTaskInbox follows existing links and sends new GitHub thread comments to the linked worker.
func (s *Service) deliverTaskInbox(ctx context.Context, pass inbox.TaskLinkPass) {
	s.inbox.FollowOpenTasks(ctx, pass, s.currentTaskOf)
	if !s.inboxWorkerDeliveryOn(ctx) {
		return
	}
	events := s.inbox.ReserveWorkerMessages(pass, func(id string) bool {
		task, ok := s.todoNow(id)
		return ok && s.inboxWorkerEligible(task)
	})
	for _, event := range events {
		go s.inboxToAgent(context.WithoutCancel(ctx), taskInboxEvent{
			Todo: event.Todo, Key: event.Key,
			Inbox: taskInboxSource{Item: event.Item, Sender: event.Sender, Preview: event.Preview, Count: event.Count, URL: event.URL},
		})
	}
}

func (s *Service) inboxWorkerEligible(t Todo) bool {
	return taskOpen(t) && t.Supervision != nil && !s.agentSupervised(t) &&
		slices.ContainsFunc(t.Agents, TodoAgent.Active)
}

func (s *Service) inboxToAgent(ctx context.Context, event taskInboxEvent) {
	t, ok := s.todoNow(event.Todo)
	if !ok || !taskOpen(t) {
		return
	}
	in := event.Inbox
	event.ID = inbox.ClientID("task inbox\n" + t.ID + "\n" + event.Key)
	event.Prompt = prompts.RenderInboxToAgent(prompts.InboxToAgent{Sender: in.Sender,
		Preview: in.Preview, URL: in.URL, Count: in.Count, Event: event.ID})
	if _, err := s.sendTaskInput(ctx, t, event.Prompt, true, &event, false, ""); err != nil {
		s.logf("task %s: inbox %s not sent to its agent: %v", t.ID, in.Item, err)
		return
	}
	s.logf("task %s: inbox %s sent to its agent", t.ID, in.Item)
}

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
