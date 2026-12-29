package supervision

import (
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

// Signal is one thing about one task the supervisor should know. Key names the stretch of state it is about:
// the same signal with the same key is told once.
type Signal struct {
	QuietKey        string `json:"-"` // computed only for an actionable worker turn at leader delivery
	EventID         string `json:"event_id,omitempty"`
	Epoch           uint64 `json:"epoch,omitempty"`
	WorkerSet       string `json:"worker_set,omitempty"` // accepted child generation of an orphaned leader
	Todo, Kind, Key string
	ReviewedTodo    string `json:"reviewed_todo,omitempty"` // the piece Main decided on, carried by its open parent
	FaultKind       string `json:"fault_kind,omitempty"`
	EarlyReport     bool   `json:"early_report,omitempty"`
	// Members: the to-do had several working members when this was raised, so a kind that is about one Agent's session
	// (membership.SessionBound) carries that session in its id. A to-do with one member keeps the ids it always had,
	// and a signal queued by an older build has no such mark.
	Members bool `json:"members,omitempty"`
	// Handoff is an idle-shaped report that an owner's decision or review rework did not reach the agent.
	// It is not a turn-end stop, so a native wakeup must not defer it.
	Handoff bool
	// PendingPredecessors: keys of earlier stretches of this id replaced before their delivery or queue acknowledgment.
	// An ACK removes exactly its own Key; a still-present predecessor's dedup reservation is not delivery proof.
	PendingPredecessors []string
	// Unreachable: this decision exists because the task leader's agent could not be reached, not because the worker
	// waits for the user. It stays a decision even though the worker's ledger is not needs_user (task_leader.go).
	Unreachable      bool
	At               time.Time
	Machine, Session string
	// Launcher and Model are the model channel a turn_error fault's run used, and Channel its channel-wide failure code
	// (StampChannel). Recipient is the final conversation or task-leader destination, and NotBefore holds a repeated
	// failure until its persistent deduplication window expires, or a channel fault until its burst gathered.
	Launcher  string
	Model     string `json:"model,omitempty"`
	Channel   string `json:"channel,omitempty"`
	Recipient string
	NotBefore time.Time
	Remedying bool
	// Delivery is the message to its supervisor Agent this signal was last put in, until that one is confirmed.
	Delivery *Delivery `json:"delivery,omitempty"`
	// Generation identifies a failed-start event independently of its queue position. failedClaim is the local
	// manager's delivery claim; Claims in the durable batch document carries it between managers.
	Generation  time.Time `json:"generation,omitzero"`
	FailedClaim string    `json:"-"`
	Detail, Ask string
	// Whole: Detail is all its worker said last (Queue.ReadReplies), or an extension's words in its place: it is not read
	// again. Hint is what an extension adds to a stop beside that reply.
	Whole bool   `json:"whole,omitempty"`
	Hint  string `json:"hint,omitempty"`
	// ReplyLink is the page of its worker's last reply (Reply.Link).
	ReplyLink string `json:"reply_link,omitempty"`
	Minutes   int
	// SupervisorUp stamps a supervisor report with its explicit originating conversation.
	SupervisorUp bool `json:"supervisor_up,omitempty"`
	// HandedOver: the to-dos a lost supervisor Agent gives back; the message says where each stands when it is written.
	HandedOver []string `json:"handed_over,omitempty"`
	// The worker input's report kind and evidence.
	SourcePermission proto.SourcePermission
	Report           string
	Evidence         []string
	// no_progress: the tool calls the hub saw in the stretch, and how many were waits or repeats (supervise_progress.go).
	Calls, Waits int
	// Orphan: why nobody works on it: orphanError, orphanClosed or orphanOffline.
	Orphan string
	// To is the conversation it goes to when that is not digestTo's to say: the card's supervisor, or the main
	// conversation for a leader's escalated cards.
	To string
	// Cards: the exact rendered cards in an ask delivery, or the cards handed to the owner by ask_escalate.
	Cards []prompts.SuperviseAsk
	// Optional routine batching keeps these in memory only, after routing and before delivery. They are never part of
	// a persisted relay payload: once admitted, the existing queue owns delivery.
	BatchTo    string    `json:"-"`
	BatchUntil time.Time `json:"-"`
	// ReportSaid: the done report of this review's to-do that rides on the review (foldDoneReports): its words, which
	// Evidence then describes; the review is the one entry of the completion. ReportAt is when the worker made it.
	ReportSaid string    `json:"report_said,omitempty"`
	ReportAt   time.Time `json:"report_at,omitzero"`
	// WorkerTurn is the causal coordinate (CausalTurn) of the worker turn a worker-origin signal belongs to; "" on
	// signals that no worker turn raised and on signals queued by an older build.
	WorkerTurn string `json:"worker_turn,omitempty"`
}

// MatchesControl keeps a parked task quiet until its current external check is due.
func (g Signal) MatchesControl(epoch uint64, phase string, next *time.Time, parked time.Time) bool {
	if (g.Epoch != 0 || g.EarlyReport) && g.Epoch != epoch {
		return false
	}
	if (g.Kind != "check_due" && !g.EarlyReport) || !Quiescent(phase) {
		return true
	}
	return phase == WaitingExternal && g.Kind == "check_due" && !parked.IsZero() && next != nil &&
		CheckKey(parked) == CheckKey(*next)
}

// TaskQuestion is a ledger question whose delivery identity can be restored.
func (g Signal) TaskQuestion() bool {
	return g.Kind == "worker_input" && g.SupervisorUp && g.Report == "question" && strings.HasPrefix(g.Key, todorecord.TaskQuestionPrefix)
}

// NativeWorkerQuestion identifies a decision tied to a live native interaction.
func (g Signal) NativeWorkerQuestion() bool {
	return g.Kind == "worker_input" && g.Report == "" && g.To != "" && !g.Unreachable
}

// ActiveSignal lists the wire kinds eligible for delivery.
func ActiveSignal(kind string) bool {
	switch kind {
	case "worker_stopped", "worker_fault", "worker_input", "check_due", "todo_ready", "parent_closeout", "accepted", MainCloseout, "main_reviewed", "delivery_update":
		return true
	}
	return false
}

func WorkerOccurrenceAt(row proto.Session) time.Time {
	if row.CompletedAt != nil {
		return *row.CompletedAt
	}
	if row.UpdatedAt.IsZero() && row.Facets != nil && row.Facets.Turn != nil {
		return row.Facets.Turn.StartedAt
	}
	return row.UpdatedAt
}

// RetiredPRSignal reports whether kind/key is a retired pull-request outbox signal.
func RetiredPRSignal(kind, key string) bool {
	switch kind {
	case "pr_merged", "pr_conflict", "pr_event", "draft_pr":
		return true
	case "review":
		return strings.HasPrefix(key, "external-pr@")
	default:
		return false
	}
}

// JoinReports merges two waiting worker reports of the same kind so neither detail nor evidence is lost.
func JoinReports(cur, g Signal) Signal {
	g.At = cur.At
	g.SourcePermission = proto.SourcePermission{}
	if cur.Detail != "" && cur.Detail != g.Detail {
		g.Detail = clipMiddle(cur.Detail+"\n—\n"+g.Detail, 3000)
	}
	ev := slices.Clone(cur.Evidence)
	for _, e := range g.Evidence {
		if !slices.Contains(ev, e) && len(ev) < 12 {
			ev = append(ev, e)
		}
	}
	g.Evidence = ev
	return g
}

func clipMiddle(s string, n int) string {
	if utf8.RuneCountInString(s) <= 2*n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "\n…\n" + string(r[len(r)-n:])
}

// AckPending removes exact delivered keys from pending or prunes them from PendingPredecessors.
func AckPending[S any](pending map[string]S, list []S, idOf func(S) string, keyOf func(S) string, preds func(S) []string, setPreds func(S, []string) S) {
	for _, g := range list {
		id, gk := idOf(g), keyOf(g)
		if cur, ok := pending[id]; ok {
			if keyOf(cur) == gk {
				delete(pending, id)
				continue
			}
			curPreds := preds(cur)
			keys := slices.DeleteFunc(slices.Clone(curPreds), func(key string) bool { return key == gk })
			if len(keys) != len(curPreds) {
				if len(keys) == 0 {
					keys = nil
				}
				pending[id] = setPreds(cur, keys)
			}
		}
	}
}

// HasPendingUrgent reports whether pending contains a worker_fault, worker_input, or worker_stopped signal for todoID.
func HasPendingUrgent[S any](pending map[string]S, match func(S) (todo, kind string), todoID string) bool {
	for _, g := range pending {
		if todo, kind := match(g); todo == todoID && isUrgentWorkerSignal(kind) {
			return true
		}
	}
	return false
}

// HasPendingReview reports whether a signal already calls for attention to the task's own work.
// A review of its pieces cannot account for a missing worker on the parent.
func HasPendingReview[S any](pending map[string]S, match func(S) (todo, kind string), todoID string) bool {
	for _, g := range pending {
		if todo, kind := match(g); todo == todoID && kind != "parent_closeout" && kind != "main_reviewed" {
			return true
		}
	}
	return false
}

// UrgentTodoSet returns the set of todo IDs carrying a worker_fault, worker_input, or worker_stopped signal in list.
func UrgentTodoSet[S any](list []S, match func(S) (todo, kind string)) map[string]bool {
	var out map[string]bool
	for _, g := range list {
		if todo, kind := match(g); isUrgentWorkerSignal(kind) {
			if out == nil {
				out = map[string]bool{}
			}
			out[todo] = true
		}
	}
	return out
}

func isUrgentWorkerSignal(kind string) bool {
	return kind == "worker_fault" || kind == "worker_input" || kind == "worker_stopped"
}

// CountActive counts items matching active.
func CountActive[A any](items []A, active func(A) bool) int {
	n := 0
	for _, item := range items {
		if active(item) {
			n++
		}
	}
	return n
}
