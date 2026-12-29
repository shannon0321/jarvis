package assistant

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// taskInboxSource is the GitHub thread message recorded with the delivery.
type taskInboxSource struct {
	Item, Sender, Preview, URL string
	Count                      int
}

// Record the event until its accepted turn either produces output or fails.
type taskInboxEvent struct {
	ID      string          `json:"id"`
	Key     string          `json:"key"`
	Todo    string          `json:"todo"`
	Machine string          `json:"machine"`
	Session string          `json:"session"`
	Prompt  string          `json:"prompt"`
	Inbox   taskInboxSource `json:"inbox"`
	Turn    string          `json:"turn,omitempty"`
	Failure string          `json:"failure,omitempty"`
}

func (s *Service) updateTaskInboxEvents(ctx context.Context, change func(map[string]taskInboxEvent) bool) error {
	b := &s.tasks.turns
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.turnsLocked(ctx) {
		return errors.New("external-event ledger could not be read")
	}
	before := b.doc.InboxEvents
	b.doc.InboxEvents = maps.Clone(before)
	if b.doc.InboxEvents == nil {
		b.doc.InboxEvents = map[string]taskInboxEvent{}
	}
	if !change(b.doc.InboxEvents) {
		b.doc.InboxEvents = before
		return nil
	}
	if err := s.saveTurnsLocked(ctx); err != nil {
		b.doc.InboxEvents = before
		return err
	}
	return nil
}

func (s *Service) recordTaskInboxEvent(ctx context.Context, e taskInboxEvent) (duplicate bool, err error) {
	err = s.updateTaskInboxEvents(ctx, func(events map[string]taskInboxEvent) bool {
		if _, ok := events[e.ID]; ok {
			duplicate = true
			return false
		}
		events[e.ID] = e
		return true
	})
	return duplicate, err
}

func (s *Service) forgetTaskInboxEvent(ctx context.Context, id string) {
	if err := s.updateTaskInboxEvents(ctx, func(events map[string]taskInboxEvent) bool {
		if _, ok := events[id]; !ok {
			return false
		}
		delete(events, id)
		return true
	}); err != nil {
		s.logf("inbox event %s: forget it: %v", id, err)
	}
}

func (s *Service) taskInboxRecipient(ctx context.Context, todo, machine, session string) bool {
	b := &s.tasks.turns
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.turnsLocked(ctx) {
		return false
	}
	for _, e := range b.doc.InboxEvents {
		if e.Todo == todo && e.Machine == machine && e.Session == session {
			return true
		}
	}
	return false
}

// taskInboxTurnEnded handles only server-recorded deliveries to this recipient,
// not a task's unrelated owner input, an old answer, or a user's explicit stop.
func (s *Service) taskInboxTurnEnded(ctx context.Context, t Todo, last proto.Session, items []proto.Item, silent bool) bool {
	if last.TurnInterrupted {
		return false
	}
	_, items = splitLastTurn(items)
	for _, it := range items {
		if it.Kind == proto.KindNotice && it.Text == userStoppedNotice {
			return false // an explicit stop leaves its event unresolved
		}
	}
	b := &s.tasks.turns
	b.mu.Lock()
	pending := s.turnsLocked(ctx) && len(b.doc.InboxEvents) > 0
	b.mu.Unlock()
	if !pending {
		return false
	}
	if silent {
		// Recovery also sees turns stopped by their conversation, before their
		// receipt or after its Stop was consumed and its verdict restored.
		_, stopped := s.stopFor(last.MachineID, last.SessionID, s.taskStretch(t))
		if quietTurnKind(items, stopped) == proto.TurnErrorStopped {
			return false
		}
		if m, ok := s.quietMarks(last.MachineID)[last.SessionID]; ok && m.kind == proto.TurnErrorStopped && m.holds(last) {
			return false
		}
	}
	ask, _ := turnExchange(items)
	if ask == "" {
		return false
	}
	end, _ := turnEndOf(items)
	turn := end.Key
	if turn == "" {
		turn = turnOpen(items)
	}
	if turn == "" {
		turn = fmt.Sprintf("rev:%d@%s", last.Rev, last.UpdatedAt.UTC().Format(time.RFC3339Nano))
	}
	var failed, sources []taskInboxEvent
	matched := false
	err := s.updateTaskInboxEvents(ctx, func(events map[string]taskInboxEvent) bool {
		changed := false
		for id, e := range events {
			if e.Todo != t.ID || e.Machine != last.MachineID || e.Session != last.SessionID ||
				ask != strings.TrimSpace(e.Prompt) {
				continue
			}
			matched = true
			sources = append(sources, e)
			if !silent {
				delete(events, id)
				changed = true
				continue
			}
			if e.Turn == turn {
				continue // a duplicate completion cannot spend another attempt
			}
			e.Turn = turn
			e.Failure = "External event unhandled: the accepted turn produced no output."
			failed = append(failed, e)
			events[id] = e
			changed = true
		}
		return changed
	})
	if err != nil {
		s.logf("task %s: external-event completion: %v", t.ID, err)
		if silent {
			for _, e := range sources {
				e.Failure = "External event unhandled: its failure could not be saved: " + clip(oneLine(err.Error()), 200)
				s.logf("task %s: inbox event %s: %s", t.ID, e.Key, e.Failure)
			}
		}
		return matched
	}
	for _, e := range failed {
		s.logf("task %s: inbox event %s: %s", t.ID, e.Key, e.Failure)
	}
	return matched
}
