package peera2a

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/shannon0321/jarvis/server/internal/a2awire"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

// The A2A tools (assistant/agents) address an external peer as peer:<id> beside the internal sessions: a2a_sessions
// lists the enabled peers or finds their skills (v1_tools.go), a2a_send to peer:<id> (or peer:<id>#skill:<sid>)
// delegates a task, to a task's xa2a_ id answers the agent that waits for input or, with cancel, withdraws it, and
// a2a_read reads a peer, a skill, a task or an artifact (v1_tools.go).

// sendArgs are a2a_send's arguments for a peer.
type sendArgs struct {
	SessionID      string          `json:"session_id"`
	MachineID      string          `json:"machine_id"`
	Text           string          `json:"text"`
	Intent         string          `json:"intent"`
	Input          json.RawMessage `json:"input"`
	CallbackRef    *CallbackRef    `json:"callback_ref"`
	IdempotencyKey string          `json:"idempotency_key"`
	Cancel         bool            `json:"cancel"`
}

// sent is what a2a_send answers for a peer.
type sent struct {
	TaskID string `json:"task_id"`
	Peer   string `json:"session_id"`
	State  string `json:"state"`
	// Delivery and Title are as for an Agent of this hub: what became of the message (turnmodel.PeerDelivery) and whom
	// it went to.
	Delivery    string      `json:"delivery"`
	Title       string      `json:"title,omitempty"`
	CallbackRef CallbackRef `json:"callback_ref"`
	Summary     string      `json:"summary,omitempty"`
	Error       string      `json:"error,omitempty"`
	Note        string      `json:"note,omitempty"`
}

// PeerSend delegates the task a2a_send names to a peer for the conversation (machine, session). todoID is the
// calling Agent's open to-do, its callback ref when the call names none; assistant says the caller is one of the
// assistant's own conversations.
func (d *Domain) PeerSend(ctx context.Context, machine, session, todoID string, assistant bool, args json.RawMessage) (any, error) {
	var a sendArgs
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&a); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	addr, ok := a2awire.ParseAddress(a.SessionID)
	if !ok || addr.Artifact != "" {
		return nil, fmt.Errorf("session_id %s is not an external peer (peer:<id>) or a delegated task (xa2a_…)", a.SessionID)
	}
	if addr.Task != "" {
		return d.taskSend(ctx, machine, session, assistant, addr.Task, a)
	}
	if a.Cancel {
		return nil, fmt.Errorf("cancel withdraws a delegated task: give its xa2a_ task_id as session_id")
	}
	id := addr.Peer
	o := Origin{Kind: OriginAgent, MachineID: machine, SessionID: session, TodoID: todoID}
	if assistant {
		o.Kind = OriginAssistant
	}
	res, err := d.Delegate(ctx, o, DelegateRequest{PeerID: id, Intent: a.Intent, Instruction: a.Text, Input: a.Input,
		CallbackRef: a.CallbackRef, IdempotencyKey: a.IdempotencyKey, SkillHint: addr.Skill})
	if err != nil {
		return nil, err
	}
	t := res.Task
	out := d.sentOf(ctx, t, a.SessionID, false)
	switch {
	case res.Duplicate:
		out.Note = "This request was delegated before; it was not sent again."
	case t.State == StateBlockedDLP && t.PolicyRule == RulePath:
		out.Note = "Blocked: remove the private local path and send again."
	case t.State == StateBlockedDLP:
		out.Note = "Blocked: remove the credential or key and send again."
	case leased(t.Binding) && t.State == StatePending:
		out.Note = "Queued: the peer's agent pulls it and reports back on its own; you will be told."
	case t.State == StatePending:
		out.Note = "Persona keeps trying to reach the peer."
	case !Final(t.State):
		out.Note = "The peer reports back on its own; you will be told. Do not send it again."
	}
	return out, nil
}

// taskSend is a2a_send to a delegated task: with cancel it withdraws the task, otherwise it answers the agent that
// waits for input. Only the conversation that delegated the task, or one of the assistant's, may do either.
func (d *Domain) taskSend(ctx context.Context, machine, session string, assistant bool, id string, a sendArgs) (any, error) {
	st, err := d.store()
	if err != nil {
		return nil, err
	}
	r, found, err := st.PeerTask(ctx, id)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, errNotFound
	}
	if !assistant && (r.MachineID != machine || r.SessionID != session) {
		return nil, newError(http.StatusForbidden, CodeForbidden, "only the conversation that delegated "+id+" may answer or cancel it")
	}
	var t Task
	note := ""
	if a.Cancel {
		t, err = d.Cancel(ctx, id)
		note = "Withdrawn. " + t.Error
	} else {
		t, err = d.Reply(ctx, id, a.Text, a.Input)
		note = "Sent to the waiting agent; its next report comes back to you on its own."
		if leased(t.Binding) {
			note = "Queued for the agent's next pull; its next report comes back to you on its own."
		}
	}
	if err != nil {
		return nil, err
	}
	out := d.sentOf(ctx, t, a2awire.PeerPrefix+t.PeerID, a.Cancel)
	out.Note = note
	return out, nil
}

// sentOf is a2a_send's answer for task t, addressed as to; withdrew: the send asked for the withdrawal.
func (d *Domain) sentOf(ctx context.Context, t Task, to string, withdrew bool) sent {
	out := sent{TaskID: t.ID, Peer: to, State: t.State, Delivery: turnmodel.PeerDelivery(t.State, withdrew),
		CallbackRef: t.CallbackRef, Summary: clip(t.Summary, 600), Error: t.Error}
	if st, err := d.store(); err == nil {
		if p, found, err := st.A2APeer(ctx, t.PeerID); err == nil && found {
			out.Title = p.Name
		}
	}
	return out
}
