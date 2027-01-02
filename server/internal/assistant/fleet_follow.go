package assistant

import (
	"context"
	"encoding/json"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/execution"
	"github.com/shannon0321/jarvis/server/internal/assistant/follow"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/prompts"

	"github.com/shannon0321/jarvis/sdk/go/wire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// What a conversation writes, for the channels that follow its turn: the manager follows it
// itself (the node sends it the items and the text as they are made, devices.Follow) and hands them to the channels in
// the order the node's events came, with the turns' starts and ends among them — what the hub did when the nodes'
// events were its (assistant_channels.go there). The assistant's conversations' answers that carry a view
// (```persona-view) are handed over too, followed or not.

func (s *Service) inOrder(fn func()) { s.fleet.q.Put(fn) }

// DrainFleet joins the last node observations and the archive writes they
// started. The Manager stops event producers first and closes its store last.
func (s *Service) DrainFleet() {
	s.fleet.q.Wait()
	s.taskStarting.Join()
	s.agentNative.workers.Wait()
}

func (s *Service) follow(ctx context.Context, machine, session string, on bool) error {
	return s.follows.Set(ctx, follow.Key{Machine: machine, Session: session}, follow.Channel, on)
}

func (s *Service) followed(machine, session string) bool {
	return s.follows.Wanted(follow.Key{Machine: machine, Session: session}, follow.Channel)
}

// followedItems: new items of a session; to the channels when it is followed (or an assistant conversation's answers
// with a view).
func (s *Service) followedItems(machine string, params json.RawMessage) {
	var p struct {
		SessionID string       `json:"session_id"`
		History   string       `json:"history"`
		Items     []proto.Item `json:"items"`
	}
	if json.Unmarshal(params, &p) != nil || p.SessionID == "" || len(p.Items) == 0 {
		return
	}
	if s.execution.Watching(execution.Key{Machine: machine, Session: p.SessionID}) {
		s.inOrder(func() { s.observeExecution(machine, p.SessionID, p.History, p.Items) })
	}
	items := p.Items
	if !s.followed(machine, p.SessionID) {
		m, ok := s.fleetMachine(machine)
		if !ok {
			return
		}
		conversation, known := s.nodeSession(machine, p.SessionID)
		if !known || !m.isAssistant(conversation) {
			return
		}
		var cards []proto.Item
		for _, it := range items {
			if it.Role == "assistant" && it.Kind == proto.KindText && (it.FullSize > 0 || wire.HasAssistantView(it.Text)) {
				it.Image = nil
				cards = append(cards, it)
			}
		}
		items = cards
		if len(items) == 0 {
			return
		}
	}
	s.inOrder(func() {
		s.SessionItems(context.Background(), SessionItems{MachineID: machine, SessionID: p.SessionID, Items: items})
	})
}

// followedDelta: the text a followed conversation is writing now.
func (s *Service) followedDelta(machine string, params json.RawMessage) {
	var p struct {
		SessionID string `json:"session_id"`
		Text      string `json:"text"`
		Phase     string `json:"phase"`
	}
	if json.Unmarshal(params, &p) != nil || (p.Phase != "" && p.Phase != "answer") || !s.followed(machine, p.SessionID) {
		return
	}
	s.inOrder(func() {
		s.SessionDelta(context.Background(), SessionDelta{MachineID: machine, SessionID: p.SessionID, Text: p.Text})
	})
}

func (s *Service) watchExecution(ctx context.Context, d DeviceSessions) {
	if s.devs != nil {
		s.execution.SyncWatches(d.MachineID, d.Sessions, func(id string) bool {
			return s.activeTodoOf(d.MachineID, id) != ""
		}, func(key execution.Key, on bool) {
			if err := s.follows.Set(ctx, follow.Key{Machine: key.Machine, Session: key.Session}, follow.Execution, on); err != nil {
				s.logf("execution: watch %s: %v", short(key.Session), err)
			}
		})
	}
}

func (s *Service) observeExecution(machine, session, history string, items []proto.Item) {
	t, found := s.openTodoOfAgent(machine, session)
	if !found || t.Supervision == nil {
		return
	}
	prior := t.Supervision.Control.ExecutionFor(machine, session)
	limit := max(prior.Limit, execution.HardLimit)
	action, count := s.execution.Observe(execution.Key{Machine: machine, Session: session}, history, items, limit)
	if !prior.At.IsZero() {
		return
	}
	ctx := context.Background()
	switch action {
	case execution.Warn:
		go s.executionNotice(ctx, machine, session, false)
	case execution.Pause:
		_, _, err := s.updateSupervisionGuarded(ctx, t.ID, func(current Todo) bool {
			return current.DoneAt == nil && current.Supervision != nil &&
				current.Supervision.Epoch(current) == t.Supervision.Epoch(t) && s.activeTodoOf(machine, session) == t.ID
		}, func(v *Supervision) bool {
			return v.Control.SetExecution(assistantwire.ExecutionPause{Machine: machine, Session: session,
				At: time.Now().UTC(), Count: count, Limit: limit})
		})
		if err != nil {
			s.logf("execution: pause task %s: %v", t.ID, err)
		}
	}
}

func (s *Service) executionNotice(ctx context.Context, machine, session string, resumed bool) {
	id := "execution_" + randomHex(12)
	params := sendParamsWithInputID(session, prompts.RenderExecutionNotice(id, resumed), id)
	if row, ok := s.nodeSession(machine, session); ok && working(row) {
		if !row.CanSteer() {
			return
		}
		params["delivery_mode"] = proto.DeliveryModeSteer
	}
	if err := s.sendOnce(ctx, machine, params); err != nil {
		s.logf("execution: send notice to %s: %v", short(session), err)
	}
}

func (s *Service) executionPaused(machine, id string) bool {
	if id == "" {
		return false
	}
	t, ok := s.openTodoOfAgent(s.canonical(machine), id)
	return ok && t.Supervision != nil && !t.Supervision.Control.ExecutionFor(s.canonical(machine), id).At.IsZero()
}

func (s *Service) resumeExecution(ctx context.Context, todo string, input assistantwire.ResumeExecution) (bool, error) {
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return false, err
	}
	t, ok := s.todoNow(todo)
	if !ok || t.Supervision == nil || t.DoneAt != nil {
		return false, nil
	}
	p := t.Supervision.Control.ExecutionFor(input.Machine, input.Session)
	if !p.At.Equal(input.At) || s.activeTodoOf(input.Machine, input.Session) != todo {
		return false, nil
	}
	v, changed, err := s.updateSupervisionGuarded(ctx, todo, func(current Todo) bool {
		return current.DoneAt == nil && current.Supervision != nil &&
			current.Supervision.Control.ExecutionFor(input.Machine, input.Session).At.Equal(input.At)
	}, func(v *Supervision) bool {
		p.At, p.Count = time.Time{}, 0
		if input.Raise {
			p.Limit = min(execution.MaxLimit, max(execution.HardLimit, 2*p.Limit))
		}
		s.execution.Reset(execution.Key{Machine: input.Machine, Session: input.Session})
		return v.Control.SetExecution(p)
	})
	if changed && v.ControlPhaseFor(t) == supervision.Running {
		go s.executionNotice(context.WithoutCancel(ctx), input.Machine, input.Session, true)
	}
	return changed, err
}
