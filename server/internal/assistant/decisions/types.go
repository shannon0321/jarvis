package decisions

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The states of a decision. Pending, snoozed and executing are open; the rest are closed.
const (
	StatePending   = "pending"   // waits for the owner ("Needs you")
	StateSnoozed   = "snoozed"   // put off by the owner until snooze_until, then pending again
	StateExecuting = "executing" // the owner decided; Persona is acting on it ("In progress")
	StateCompleted = "completed" // acted on: done
	StateRejected  = "rejected"  // acted on: the request was turned down
	StateCancelled = "cancelled" // acted on: the request was withdrawn
	StateFailed    = "failed"    // acting on it failed for good
	StateDismissed = "dismissed" // the owner ignored it
	StateWithdrawn = "withdrawn" // the source took it back (handled elsewhere, or obsolete)
)

// What the owner's pick of an action does.
const (
	PickRelayMain = "relay_main" // executing; a short pointer goes to the main conversation, which acts on it
	PickSnooze    = "snooze"     // snoozed for the action's snooze_seconds
	PickDismiss   = "dismiss"    // dismissed; nothing is woken
	// PickAnswer is the owner's answer to a question Persona queued (Ask, InternalSource only): completed at once,
	// kept as a decision of its to-do, and the work that asked is woken with it; the main conversation relays nothing.
	PickAnswer = "answer"
	// PickRelease sends the words a shared chat's conversation held for the owner (release.go, InternalSource only):
	// completed at once, delivered to the chat, and nothing is woken.
	PickRelease = "release"
)

// ActionCustom is the reserved action_id for a free-form owner decision ("Other / custom instruction").
// Its leading underscore guarantees it can never collide with any card action validated by actionPattern.
const ActionCustom = "__custom__"

// InternalSource is the source of the questions Persona itself queues for the owner (Ask). No credential may raise,
// refresh or withdraw a decision under it.
const InternalSource = "persona.internal"

// QuestionAnswer is the owner's answer to one queued question.
type QuestionAnswer struct {
	ID, Key, Question, Text string
	Recommended             bool
}

// Recorder keeps the answer on its to-do and can match it to the exact question.
type Recorder interface {
	RecordDecision(ctx context.Context, todo string, answer QuestionAnswer) error
}

// Keeper is a Host that keeps what the owner answered in one go where they talk to Persona, as the answers are taken: whoever
// they go to, and however long the main conversation takes to hear of its own.
type Keeper interface {
	KeepAnswers(ctx context.Context, answers []proto.ResumedDecision)
}

// How the work of a linked to-do is resumed once its decision closes.
const (
	ResumeAuto           = "auto" // the to-do's live supervisor, else its live worker, else the main conversation
	ResumeWakeSupervisor = "wake_supervisor"
	ResumeWakeWorker     = "wake_worker"
	ResumeWakeMain       = "wake_main"
	ResumeNone           = "none"
)

// Why a source withdraws a decision. Only the first two resume a linked to-do.
const (
	WithdrawResolvedExternally  = "resolved_externally"
	WithdrawCancelledExternally = "cancelled_externally"
	WithdrawObsolete            = "obsolete"
)

// The outcomes decision_complete reports; needs_owner_retry puts the decision back to pending.
const (
	OutcomeCompleted       = "completed"
	OutcomeRejected        = "rejected"
	OutcomeCancelled       = "cancelled"
	OutcomeFailed          = "failed"
	OutcomeNeedsOwnerRetry = "needs_owner_retry"
)

// Delivery states of a decision's main-conversation pointer (dispatch) and of its to-do resume.
const (
	deliveryPending   = "pending"
	deliveryDelivered = "delivered"
	deliverySkipped   = "skipped"
)

// Fact is one key fact a card shows.
type Fact struct {
	K string `json:"k"`
	V string `json:"v"`
}

// Action is one of a card's buttons.
type Action struct {
	ID            string `json:"id"`
	Label         string `json:"label"`
	Style         string `json:"style,omitempty"`
	OnPick        string `json:"on_pick"`
	Confirm       bool   `json:"confirm,omitempty"`
	SnoozeSeconds int64  `json:"snooze_seconds,omitempty"`
}

// Card is what the owner sees. Every field comes from the source and is untrusted text.
type Card struct {
	SourceLabel string   `json:"source_label,omitempty"`
	Category    string   `json:"category,omitempty"`
	RiskLevel   string   `json:"risk_level,omitempty"`
	Title       string   `json:"title"`
	Summary     string   `json:"summary,omitempty"`
	Facts       []Fact   `json:"facts,omitempty"`
	DeepLink    string   `json:"deep_link,omitempty"`
	Recommend   string   `json:"recommend,omitempty"`
	Actions     []Action `json:"actions"`
}

// Evidence is one piece of proof decision_complete attaches: a short note and, optionally, where to see it.
type Evidence struct {
	Kind string `json:"kind,omitempty"`
	Note string `json:"note"`
	URL  string `json:"url,omitempty"`
}

// UpsertRequest is PUT /api/v1/decisions/{source}/{dedupe_key}.
type UpsertRequest struct {
	StateHash      string          `json:"state_hash"`
	Card           Card            `json:"card"`
	Payload        json.RawMessage `json:"payload,omitempty"`
	TodoID         string          `json:"todo_id,omitempty"`
	ExternalRef    string          `json:"external_ref,omitempty"`
	ResumePolicy   string          `json:"resume_policy,omitempty"`
	InboxItemID    string          `json:"inbox_item_id,omitempty"`
	ReopenOnChange bool            `json:"reopen_on_change,omitempty"`
}

// UpsertResult answers an upsert: the decision as it is now, whether it was made now, and whether anything changed.
type UpsertResult struct {
	Decision Decision `json:"decision"`
	Created  bool     `json:"created"`
	Changed  bool     `json:"changed"`
}

// WithdrawRequest is POST /api/v1/decisions/{source}/{dedupe_key}/withdraw.
type WithdrawRequest struct {
	Resolution      string `json:"resolution,omitempty"`
	EvidenceSummary string `json:"evidence_summary,omitempty"`
}

// ResolveRequest is the owner's pick on one card (POST /api/v1/decisions/{id}/resolve).
// Either ActionID names a preset action on the card, or ActionID is ActionCustom (or omitted) with a non-empty
// CustomText supplying the owner's custom decision. Note is optional in both cases.
type ResolveRequest struct {
	ID                string `json:"id,omitempty"`
	ActionID          string `json:"action_id,omitempty"`
	CustomText        string `json:"custom_text,omitempty"`
	Note              string `json:"note,omitempty"`
	ExpectedStateHash string `json:"expected_state_hash"`
}

// ClarifyRequest asks the main conversation to explain a pending decision without resolving it
// (POST /api/v1/decisions/{id}/clarify).
type ClarifyRequest struct {
	ID                string `json:"id,omitempty"`
	Question          string `json:"question,omitempty"`
	ExpectedStateHash string `json:"expected_state_hash"`
}

// BatchRequest is POST /api/v1/decisions/batch-resolve.
type BatchRequest struct {
	Items []ResolveRequest `json:"items"`
}

// BatchItem is what became of one pick of a batch.
type BatchItem struct {
	ID       string    `json:"id"`
	OK       bool      `json:"ok"`
	Code     string    `json:"code,omitempty"`
	Error    string    `json:"error,omitempty"`
	Decision *Decision `json:"decision,omitempty"`
	err      error
}

// BatchResult answers a batch: each pick, in order.
type BatchResult struct {
	Results []BatchItem `json:"results"`
}

// CompleteRequest is decision_complete's arguments.
type CompleteRequest struct {
	ID       string     `json:"id"`
	Outcome  string     `json:"outcome"`
	Summary  string     `json:"summary,omitempty"`
	Evidence []Evidence `json:"evidence,omitempty"`
}

// Message is the exact words a release card sends.
type Message struct {
	Text string `json:"text"`
}

// Decision is one decision as the apps and the tools read it.
type Decision struct {
	ID                 string          `json:"id"`
	Source             string          `json:"source"`
	DedupeKey          string          `json:"dedupe_key"`
	StateHash          string          `json:"state_hash"`
	State              string          `json:"state"`
	Card               Card            `json:"card"`
	TodoID             string          `json:"todo_id,omitempty"`
	ExternalRef        string          `json:"external_ref,omitempty"`
	ResumePolicy       string          `json:"resume_policy"`
	InboxItemID        string          `json:"inbox_item_id,omitempty"`
	ActionID           string          `json:"action_id,omitempty"`
	CustomText         string          `json:"custom_text,omitempty"`
	Note               string          `json:"note,omitempty"`
	SnoozeUntil        *time.Time      `json:"snooze_until,omitempty"`
	ResolvedAt         *time.Time      `json:"resolved_at,omitempty"`
	OutcomeSummary     string          `json:"outcome_summary,omitempty"`
	Evidence           []Evidence      `json:"evidence,omitempty"`
	ClosedAt           *time.Time      `json:"closed_at,omitempty"`
	WithdrawResolution string          `json:"withdraw_resolution,omitempty"`
	ResumeStatus       string          `json:"resume_status,omitempty"`
	ResumeTarget       string          `json:"resume_target,omitempty"`
	ResumedAt          *time.Time      `json:"resumed_at,omitempty"`
	Payload            json.RawMessage `json:"payload,omitempty"`
	CreatedAt          time.Time       `json:"created_at"`
	UpdatedAt          time.Time       `json:"updated_at"`
	// RoomID is the chat shared with a colleague the decision is about; Message the words it would send there.
	RoomID  string   `json:"room_id,omitempty"`
	Message *Message `json:"message,omitempty"`
}

// Error is a refusal with the HTTP status and the stable code its route answers.
type Error struct {
	Status   int
	Code     string
	Err      error
	Decision *Decision // the decision as it is now, for a conflict
}

func (e *Error) Error() string { return e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }

func newError(status int, code, msg string) *Error {
	return &Error{Status: status, Code: code, Err: errors.New(msg)}
}

// Stable error codes.
const (
	CodeInvalid      = "decision_invalid"
	CodeNotFound     = "decision_not_found"
	CodeNotPending   = "decision_not_pending"
	CodeStateChanged = "decision_state_changed"
	CodeNotExecuting = "decision_not_executing"
	CodeForbidden    = "decision_forbidden"
	CodeUnavailable  = "decision_unavailable"
)

func invalid(msg string) *Error { return newError(http.StatusBadRequest, CodeInvalid, msg) }

var errNotFound = newError(http.StatusNotFound, CodeNotFound, "no such decision")
