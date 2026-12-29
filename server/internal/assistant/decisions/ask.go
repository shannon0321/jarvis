package decisions

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

// Internal questions belong to Main. A linked task records the answer but
// does not consume the wake. A shared chat keeps its own private decisions.

// mainRequestKeyPrefix namespaces questions queued by the main conversation via decision_request.
const mainRequestKeyPrefix = "main/"

// maxAskOptions is how many answers a queued question offers.
const maxAskOptions = 4

// AskRequest is a question for the owner's queue.
type AskRequest struct {
	// Key names the question within InternalSource: asking again under it refreshes the same card.
	Key string
	// Question is what the owner decides, Context what they need to know; Options 1 to 4 answers in their language.
	Question, Context string
	Options           []string
	// Recommend names the recommended option, by its text or its number from 1 ("" none).
	Recommend string
	TodoID    string
	// ResumePolicy chooses who receives the owner's answer; empty defaults to ResumeAuto.
	ResumePolicy string
	// Room is the shared chat whose conversation asked: the answer goes back there.
	Room string
}

type roomKey struct{}

// ForRoom is ctx for a call from the conversation of the shared chat room.
func ForRoom(ctx context.Context, room string) context.Context {
	return context.WithValue(ctx, roomKey{}, room)
}

// RequestArgs are decision_request's arguments.
type RequestArgs struct {
	Question  string   `json:"question"`
	Options   []string `json:"options"`
	Recommend string   `json:"recommend,omitempty"`
	Context   string   `json:"context,omitempty"`
	TodoID    string   `json:"todo_id,omitempty"`
	Key       string   `json:"key,omitempty"`
}

// OpenQuestion identifies Main's decision about one rework budget.
func OpenQuestion(todo string, at time.Time, body, reason, recommend string, options []string) AskRequest {
	if len(options) == 0 && strings.TrimSpace(recommend) != "" {
		options = []string{recommend}
	}
	return AskRequest{Key: todorecord.QuestionKey(todo, at), Question: reason, Context: body,
		Options: options, Recommend: recommend, TodoID: todo}
}

// Ask queues in for the owner, or refreshes the card its key already has. A card that did not change writes nothing.
func (d *Domain) Ask(ctx context.Context, in AskRequest) (UpsertResult, error) {
	card, bad := askCard(in)
	if bad != nil {
		return UpsertResult{}, bad
	}
	policy := cmp.Or(in.ResumePolicy, ResumeAuto)
	raw, _ := json.Marshal(card)
	sum := sha256.Sum256(append(raw, in.TodoID+"\x00"+policy...))
	return d.Upsert(ctx, InternalSource, in.Key, UpsertRequest{StateHash: hex.EncodeToString(sum[:16]), Card: card,
		TodoID: in.TodoID, ResumePolicy: policy, ExternalRef: in.Room})
}

// Request is decision_request: the main conversation's question for the owner, optionally linked to an open to-do.
// The owner's answer always returns to the main conversation, while also being recorded on the linked open to-do. A
// shared chat's conversation asks the same way (ForRoom), and its answer returns to it.
func (d *Domain) Request(ctx context.Context, in RequestArgs) (UpsertResult, error) {
	in.TodoID, in.Key = strings.TrimSpace(in.TodoID), strings.TrimSpace(in.Key)
	room, _ := ctx.Value(roomKey{}).(string)
	if room != "" && in.TodoID != "" {
		return UpsertResult{}, invalid("only Main can request a decision about a task")
	}
	if in.TodoID != "" {
		if d.d.Host == nil {
			return UpsertResult{}, newError(http.StatusServiceUnavailable, CodeUnavailable, "the to-dos are unavailable")
		}
		r, err := d.d.Host.TodoRoute(ctx, in.TodoID)
		if err != nil {
			return UpsertResult{}, err
		}
		if !r.Found || !r.Open {
			return UpsertResult{}, invalid("todo_id names no open to-do; leave it out to ask without linking a to-do")
		}
	}
	key := in.Key
	if key == "" {
		sum := sha256.Sum256([]byte(in.TodoID + "\x00" + in.Question + "\x00" + strings.Join(in.Options, "\x00")))
		key = hex.EncodeToString(sum[:12])
	}
	if room != "" { // two chats may ask the same
		key = room + "/" + key
	}
	return d.Ask(ctx, AskRequest{Key: mainRequestKeyPrefix + key, Question: in.Question, Context: in.Context, Options: in.Options,
		Recommend: in.Recommend, TodoID: in.TodoID, ResumePolicy: ResumeWakeMain, Room: room})
}

// askCard is in as a card: the question as its title (clipped, never refused for its length), the context as its
// summary and one PickAnswer action per distinct option (o1…o4), the recommended one primary.
func askCard(in AskRequest) (Card, *Error) {
	var opts []string
	for _, o := range in.Options {
		if o = strings.Join(strings.Fields(o), " "); o != "" && !slices.Contains(opts, o) {
			opts = append(opts, o)
		}
	}
	if len(opts) == 0 || len(opts) > maxAskOptions {
		return Card{}, invalid("options must hold 1 to 4 answers in the owner's language")
	}
	c := Card{Title: clipRunes(in.Question, maxTitle), Summary: clipRunes(in.Context, maxSummary)}
	rec := strings.Join(strings.Fields(in.Recommend), " ")
	for i, o := range opts {
		a := Action{ID: "o" + strconv.Itoa(i+1), Label: o, Style: "secondary", OnPick: PickAnswer}
		if rec != "" && (rec == o || rec == strconv.Itoa(i+1)) && c.Recommend == "" {
			a.Style, c.Recommend = "primary", a.ID
		}
		c.Actions = append(c.Actions, a)
	}
	return c, nil
}

// answerOf also reads stored questions whose clipped labels had numbered facts.
// OwnerAnswer is what the owner picked or wrote on d, with their note; false unless they decided it: a card they put
// off or ignored, or one withdrawn, carries no decision.
func OwnerAnswer(d Decision) (string, bool) {
	if !picked(d.State, d.ResolvedAt, d.ActionID) || d.WithdrawResolution != "" {
		return "", false
	}
	answer := d.CustomText
	if d.ActionID != ActionCustom {
		answer = answerOf(d.Card, d.ActionID)
	}
	if d.Note != "" {
		answer += " (" + d.Note + ")"
	}
	return answer, true
}

func answerOf(c Card, action string) string {
	for i, a := range c.Actions {
		if a.ID != action {
			continue
		}
		if prefix, clipped := strings.CutSuffix(a.Label, "…"); clipped && a.OnPick == PickAnswer {
			for _, f := range c.Facts {
				if f.K == strconv.Itoa(i+1) && strings.HasPrefix(f.V, prefix) {
					return f.V
				}
			}
		}
		return a.Label
	}
	return action
}

// PendingTodos counts, by to-do, the decisions waiting on the owner now (a snooze that ran out waits again).
func (d *Domain) PendingTodos(ctx context.Context) map[string]int {
	out := map[string]int{}
	if d == nil {
		return out
	}
	st, err := d.store()
	if err != nil {
		return out
	}
	now := d.now()
	rows, err := st.ExternalDecisions(ctx, []string{StatePending, StateSnoozed}, time.Time{}, 0)
	if err != nil {
		d.d.Logf("decisions: read the pending ones: %v", err)
		return out
	}
	for _, r := range rows {
		if r.TodoID != "" && effective(r, now) == StatePending {
			out[r.TodoID]++
		}
	}
	return out
}

// OpenFor: a decision about to-do todo waits for the owner, was put off, or is being acted on. A hub with no store has none.
func (d *Domain) OpenFor(ctx context.Context, todo string) (bool, error) {
	return d.openFor(ctx, todo, nil)
}

// OpenQuestionFor includes Main's task decisions and legacy escalations.
func (d *Domain) OpenQuestionFor(ctx context.Context, todo string) (bool, error) {
	return d.openFor(ctx, todo, func(r managerstore.ExternalDecision) bool {
		return r.Source == InternalSource && (strings.HasPrefix(r.DedupeKey, todorecord.TaskQuestionPrefix) || strings.HasPrefix(r.DedupeKey, mainRequestKeyPrefix))
	})
}

func (d *Domain) openFor(ctx context.Context, todo string, filter func(managerstore.ExternalDecision) bool) (bool, error) {
	if d == nil {
		return false, nil
	}
	st, err := d.store()
	if err != nil {
		return false, nil
	}
	rows, err := st.ExternalDecisions(ctx, []string{StatePending, StateSnoozed, StateExecuting}, time.Time{}, 0)
	return slices.ContainsFunc(rows, func(r managerstore.ExternalDecision) bool {
		return r.TodoID == todo && (filter == nil || filter(r))
	}), err
}

// AskedSince reports whether Persona put a question about to-do todo to the owner after since, on a new card or on an
// open one it changed, which was still unanswered at at.
func (d *Domain) AskedSince(ctx context.Context, todo string, since, at time.Time) bool {
	return slices.ContainsFunc(d.askedAt(ctx, at), func(r managerstore.ExternalDecision) bool {
		return r.TodoID == todo && (r.CreatedAt.After(since) || r.ClosedAt == nil && r.UpdatedAt.After(since))
	})
}

// AskedAt are the to-dos about which Persona had a question with the owner at at, or has one now.
func (d *Domain) AskedAt(ctx context.Context, at time.Time) map[string]bool {
	out := map[string]bool{}
	for _, r := range d.askedAt(ctx, at) {
		out[r.TodoID] = true
	}
	return out
}

// askedAt are Persona's own questions that the owner had at at or has now. An outside program's card is none: its answer
// need not move the to-do it names.
func (d *Domain) askedAt(ctx context.Context, at time.Time) []managerstore.ExternalDecision {
	if d == nil {
		return nil
	}
	st, err := d.store()
	if err != nil {
		return nil
	}
	rows, err := st.ExternalDecisions(ctx, []string{StatePending}, at, 200) // the latest closed, as List reads them
	if err != nil {
		d.d.Logf("decisions: read the questions: %v", err)
	}
	return slices.DeleteFunc(rows, func(r managerstore.ExternalDecision) bool { return r.Source != InternalSource })
}

// clipRunes is s on one line, at most n runes ("…" marks a cut).
func clipRunes(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}

// RoomsWaiting lists the shared chats with questions for the owner.
func (d *Domain) RoomsWaiting(ctx context.Context) (map[string]bool, error) {
	st, err := d.store()
	if err != nil {
		return nil, err
	}
	rows, err := st.ExternalDecisions(ctx, []string{StatePending, StateSnoozed}, time.Time{}, 0)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, r := range rows {
		if roomRef(r.Source, r.ExternalRef) && effective(r, d.now()) != StateWithdrawn {
			out[r.ExternalRef] = true
		}
	}
	return out, nil
}

// roomRef reports that ref names a shared chat, as the decisions of a chat's conversation do.
func roomRef(source, ref string) bool {
	return source == InternalSource && strings.HasPrefix(ref, "room_")
}
