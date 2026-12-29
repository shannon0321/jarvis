package decisions

import (
	"context"
	"encoding/json"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// The decisions' delivery, offered to the domains whose news goes back to where it was asked for (assistant/peera2a):
// the work of a to-do, a decision's evidence and its to-do, or a conversation. It is the delivery resume uses.

// WakeTodo types text into the live supervisor of to-do id, else its live worker, else the main conversation (also
// for a to-do that is done or gone: the news is not lost), once under onceID; it says which.
func (d *Domain) WakeTodo(ctx context.Context, id, text, onceID string) (string, error) {
	route, err := d.d.Host.TodoRoute(ctx, id)
	if err != nil {
		return "", err
	}
	if route.Found && route.Open {
		for _, s := range []struct {
			name string
			s    *Session
		}{{"supervisor", route.Supervisor}, {"worker", route.Worker}} {
			if s.s != nil {
				return s.name, d.d.Host.SendAgent(ctx, *s.s, text, onceID)
			}
		}
	}
	return "main", d.d.Host.SendMain(ctx, text, onceID, false)
}

// NoteTodo adds line to to-do id's notes.
func (d *Domain) NoteTodo(ctx context.Context, id, line string) error {
	return d.d.Host.NoteTodo(ctx, id, line)
}

// SendConversation types text into the conversation (machine, session) once under onceID; the main conversation
// for an empty session.
func (d *Domain) SendConversation(ctx context.Context, machine, session, text, onceID string) error {
	if session == "" {
		return d.d.Host.SendMain(ctx, text, onceID, false)
	}
	return d.d.Host.SendAgent(ctx, Session{Machine: machine, ID: session}, text, onceID)
}

// DecisionEvidence adds note to decision id's evidence (kind a2a) and names the to-do it is bound to.
func (d *Domain) DecisionEvidence(ctx context.Context, id, note string) (string, error) {
	st, err := d.store()
	if err != nil {
		return "", err
	}
	var todo string
	err = st.DecisionTransaction(ctx, func(tx *managerstore.DecisionTx) error {
		cur, ok, err := tx.Decision(id)
		if err != nil {
			return err
		}
		if !ok {
			return errNotFound
		}
		var evidence []Evidence
		_ = json.Unmarshal(cur.Evidence, &evidence)
		evidence = append(evidence, Evidence{Kind: "a2a", Note: note})
		cur.Evidence, cur.UpdatedAt, todo = mustEvidence(evidence), d.now(), cur.TodoID
		return tx.UpdateDecision(cur)
	})
	if err != nil {
		return "", err
	}
	if todo == "" {
		todo = d.matchTodoOf(ctx, id)
	}
	d.d.Changed(context.WithoutCancel(ctx))
	return todo, nil
}

func mustEvidence(e []Evidence) json.RawMessage {
	raw, _ := json.Marshal(e)
	return raw
}

// matchTodoOf is the to-do decision id's external reference names, when the decision is bound to none.
func (d *Domain) matchTodoOf(ctx context.Context, id string) string {
	st, err := d.store()
	if err != nil {
		return ""
	}
	r, ok, err := st.ExternalDecision(ctx, id)
	if err != nil || !ok {
		return ""
	}
	return d.matchTodo(ctx, r.ExternalRef)
}
