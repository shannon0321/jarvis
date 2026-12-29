// Package taskleader defines the signal routes and scoped tools of a to-do's supervisor Agent.
// The assistant applies these rules to the current to-do and its workers.
package taskleader

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

// Destination is where a signal goes.
type Destination string

const (
	// ToSupervisor: into the supervisor's own session, in its next supervision message. Delivering it resumes a
	// supervisor that was closed, and when it cannot be reached at all the hub escalates (an alignment).
	ToSupervisor Destination = "supervisor"
	// ToMain: to the dispatching conversation for a launch, repair or decision.
	ToMain Destination = "main"
	// AsBefore: the route the hub takes without a supervisor (the owner's cards, Inbox news).
	AsBefore Destination = "as_before"
	// Absorbed: no model is woken. The to-do's page still shows what happened.
	Absorbed Destination = "absorbed"
)

// The kinds of supervision signals the assistant can dispatch.
const (
	KindWorkerStopped  = "worker_stopped"
	KindWorkerFault    = "worker_fault"
	KindWorkerInput    = "worker_input"
	KindCheckDue       = "check_due"
	KindTodoReady      = "todo_ready"
	KindParentCloseout = "parent_closeout"
	KindAccepted       = "accepted"
	KindMainCloseout   = "ready_for_main_closeout"
	KindMainReviewed   = "main_reviewed"
	KindDeliveryUpdate = "delivery_update"
	ReportProgress     = "progress"
	FaultStartFailed   = "start_failed"
	FaultStartUnknown  = "start_unknown"
)

var Kinds = []string{KindWorkerStopped, KindWorkerFault, KindWorkerInput, KindCheckDue, KindTodoReady, KindParentCloseout, KindAccepted, KindMainCloseout, KindMainReviewed, KindDeliveryUpdate}

// Route is where a signal of kind goes, with the report of a worker's input and the fault of a worker's failure: an Agent
// that did not start is Main's to start again.
func Route(kind, report, fault string) Destination {
	switch kind {
	case KindWorkerInput:
		if report == ReportProgress {
			return Absorbed
		}
	case KindWorkerFault:
		if fault == FaultStartFailed || fault == FaultStartUnknown {
			return ToMain
		}
	case KindWorkerStopped, KindCheckDue, KindParentCloseout, KindMainReviewed:
	case KindTodoReady, KindAccepted, KindMainCloseout, KindDeliveryUpdate:
		return ToMain
	default:
		return Absorbed
	}
	return ToSupervisor
}

// ReadArgs is the supervisor's agent_read: one of its workers and how many recent exchanges.
type ReadArgs struct {
	Brief             bool   `json:"brief"`
	ReplyVersion      string `json:"reply_version"`
	TodoID            string `json:"todo_id"`
	SessionID         string `json:"session_id"` // the member of a to-do with several
	Turns             int    `json:"turns"`
	Since             *int   `json:"since_seq"`
	History           string `json:"history"`
	Full              bool   `json:"full"`
	Mode              string `json:"mode"`
	IncludeToolOutput bool   `json:"include_tool_output"`
}

// SendArgs is the supervisor's agent_send: one of its workers and the message.
type SendArgs struct {
	ContextPolicy json.RawMessage `json:"context_policy"`
	NextCheckIn   string          `json:"next_check_in"`
	TodoID        string          `json:"todo_id"`
	SessionID     string          `json:"session_id"` // the member of a to-do with several
	Text          string          `json:"text"`
	Interrupt     bool            `json:"interrupt"`
	// Summary: for the owner's to-do page, what the supervisor checked and why it sends this; "" when it gave none.
	Summary string `json:"summary"`
}

// SendMax bounds a message the supervisor sends a worker; SummaryMax its summary, in characters.
const (
	SendMax    = 4000
	SummaryMax = 300
)

// DecodeRead reads the supervisor's agent_read arguments; only the fields it lists are taken.
func DecodeRead(raw json.RawMessage) (ReadArgs, error) {
	var a ReadArgs
	if err := strict(raw, &a); err != nil {
		return a, fmt.Errorf("agent_read takes todo_id, session_id, turns, since_seq, history, brief, reply_version, full, mode and include_tool_output for a worker you supervise (%v)", err)
	}
	a.TodoID = strings.TrimSpace(a.TodoID)
	if a.TodoID == "" {
		return a, errors.New("todo_id is required: the worker's to-do, as its supervision message names it")
	}
	if a.Turns < 0 {
		return a, errors.New("turns must be non-negative (0: the last 2)")
	}
	if a.Turns > 10 {
		a.Turns = 10
	}
	if a.Mode != "" && a.Mode != "default" && a.Mode != "final_reply" {
		return a, fmt.Errorf("mode must be default or final_reply, not %q", a.Mode)
	}
	return a, nil
}

// DecodeSend reads the supervisor's agent_send arguments; only the fields it lists are taken.
func DecodeSend(raw json.RawMessage) (SendArgs, error) {
	var a SendArgs
	if err := strict(raw, &a); err != nil {
		return a, fmt.Errorf("agent_send takes todo_id, session_id, text, interrupt, context_policy, next_check_in and summary (%v)", err)
	}
	a.TodoID, a.SessionID, a.Text = strings.TrimSpace(a.TodoID), strings.TrimSpace(a.SessionID), strings.TrimSpace(a.Text)
	a.Summary = strings.Join(strings.Fields(a.Summary), " ")
	switch {
	case a.TodoID == "":
		return a, errors.New("todo_id is required: the worker's to-do, as its supervision message names it")
	case a.Text == "" && !a.Interrupt && len(a.ContextPolicy) == 0:
		return a, errors.New("text is empty")
	case len(a.Text) > SendMax:
		return a, fmt.Errorf("text is longer than %d bytes: say it shorter, or put the detail in a file the worker can read", SendMax)
	case utf8.RuneCountInString(a.Summary) > SummaryMax:
		return a, fmt.Errorf("summary is longer than %d characters: one sentence for the owner, not the message", SummaryMax)
	}
	return a, nil
}

// strict decodes one JSON object into v, refusing unknown fields and anything after it.
func strict(raw json.RawMessage, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return errors.New("one JSON object only")
	}
	return nil
}

// BatchImmediate: a signal of this kind (and report) bypasses the optional per-recipient batch and the routine cooldown;
// the legacy gather still applies, and a recipient's whole digest goes together when any signal in it is immediate.
// Routine check_due timers and progress reports stay subject to batching and cooldown.
func BatchImmediate(kind, report string) bool {
	switch kind {
	case KindWorkerInput:
		return report != ReportProgress
	case KindWorkerFault, KindTodoReady, KindParentCloseout, KindAccepted, KindMainCloseout, KindMainReviewed:
		return true
	}
	return false
}
