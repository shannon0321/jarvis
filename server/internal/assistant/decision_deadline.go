package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Deadlines are supported by external requests and saved assistant questions.

// decisionSweepEvery is how often deadlines are looked at (acceptLoop). A variable for the tests.
var decisionSweepEvery = time.Minute

// askInlineSlack accounts for a question expiring slightly before its deadline.
const askInlineSlack = 5 * time.Second

// deadlineText is the line a decision with a deadline adds to its card and push ("" without one): until when it waits,
// and what happens then. Past the deadline, one that cannot be undone says it still waits.
func deadlineText(l i18n.Lang, loc *time.Location, deadline time.Time, reversible bool, now time.Time) string {
	if deadline.IsZero() {
		return ""
	}
	args := i18n.Args{"when": deadline.In(loc).Format("01-02 15:04")}
	switch {
	case reversible:
		return i18n.T(l, "assistant-reports.deadline_default", args)
	case now.Before(deadline):
		return i18n.T(l, "assistant-reports.deadline_irreversible", args)
	}
	return i18n.T(l, "assistant-reports.deadline_overdue", args)
}

// defaultReason is the reason a decision taken by default at deadline records, in the owner's language.
func defaultReason(l i18n.Lang, loc *time.Location, deadline time.Time) string {
	return i18n.T(l, "assistant-reports.deadline_taken_reason", i18n.Args{"when": deadline.In(loc).Format("01-02 15:04")})
}

// sweepDecisionDeadlines handles unanswered external decisions and saved questions that became to-dos.
func (s *Service) sweepDecisionDeadlines(now time.Time) {
	s.sweepOutsideDeadlines(now)
	s.sweepAskDeadlines(now)
}

// goSweepDecisionDeadlines runs sweepDecisionDeadlines off acceptLoop (a send to an agent being resumed can take
// minutes), one sweep at a time: a tick that finds one still running is skipped.
func (s *Service) goSweepDecisionDeadlines(now time.Time) {
	if !s.deadlineSweeping.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer s.deadlineSweeping.Store(false)
		s.sweepDecisionDeadlines(now)
	}()
}

// sweepOutsideDeadlines settles the reversible defaults requested by external callers.
func (s *Service) sweepOutsideDeadlines(now time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	b := &s.accept
	b.mu.Lock()
	active, err := s.activeAcceptLocked(ctx)
	if err != nil {
		b.mu.Unlock()
		return
	}
	var due []string
	for id, a := range active {
		if a.OutsideID != "" && a.DefaultAllowed && a.AcceptedAt.IsZero() &&
			a.DueAt.IsZero() && !a.Deadline.IsZero() && !now.Before(a.Deadline) {
			due = append(due, id)
		}
	}
	b.mu.Unlock()
	slices.Sort(due)
	for _, id := range due {
		s.taskActions.acquire(id)
		a, ok := s.askCopy(id)
		if ok {
			_, err := s.answerOutside(ctx, id, a.AskedAt.UTC().Format(timeKeyLayout), outsideAnswer{Option: a.Recommend}, true)
			if err != nil {
				s.logf("outside decision %s: save default: %v", id, err)
			}
		}
		s.taskActions.release(id)
	}
}

// ---- assistant questions ----

// askDeadline holds saved deadline metadata and the recommendation for each question in order.
type askDeadline struct {
	At         time.Time
	Reversible bool
	Recommends []string
}

// The retired MCP tool stored some deadlines in its arguments instead of on the card.
type legacyAskDeadline struct {
	Deadline   string `json:"deadline"`
	Reversible *bool  `json:"reversible"`
	Questions  []struct {
		Recommend string `json:"recommend"`
	} `json:"questions"`
}

func cannotUndo(why string, deadline time.Time, reversible bool) bool {
	return neverDefault(why) || !deadline.IsZero() && !reversible
}

func askDeadlineOf(ix proto.Interaction) (askDeadline, bool) {
	if ix.IsAssistantQuestion() && ix.Deadline != nil && ix.Reversible != nil {
		d := askDeadline{At: ix.Deadline.UTC(), Reversible: *ix.Reversible}
		for _, q := range ix.Questions {
			d.Recommends = append(d.Recommends, q.Recommend)
		}
		return d, true
	}
	// Older ask_user records stored the decision only in the tool input.
	var a legacyAskDeadline
	if ix.ToolName != "ask_user" || json.Unmarshal(ix.ToolInput, &a) != nil || a.Deadline == "" || a.Reversible == nil {
		return askDeadline{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, a.Deadline)
	if err != nil {
		return askDeadline{}, false
	}
	d := askDeadline{At: at.UTC(), Reversible: *a.Reversible}
	for _, q := range a.Questions {
		d.Recommends = append(d.Recommends, strings.TrimSpace(q.Recommend))
	}
	return d, true
}

// askTodoDeadlineDue: question a's to-do is past its deadline, unanswered and not handled yet, or its default was
// being sent when the assistant stopped (ByDefault, not answered, no claim held any more).
func askTodoDeadlineDue(a askTodo, now time.Time) bool {
	if a.Deadline.IsZero() || !a.AnsweredAt.IsZero() || !a.DroppedAt.IsZero() || a.held(now) || now.Before(a.Deadline) {
		return false
	}
	return a.DueAt.IsZero() || a.ByDefault
}

// sweepAskDeadlines handles the questions' to-dos past their deadline (askTodoDue): a question whose deadline came
// after its card's wait, or one the hub restarted over.
func (s *Service) sweepAskDeadlines(now time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	b := &s.askTodos
	b.mu.Lock()
	if !s.loadAskTodosLocked(ctx) {
		b.mu.Unlock()
		return
	}
	var due []string
	for _, a := range b.list {
		// A sweep's period after the deadline: until then the pending question may settle its own deadline (askExpiredResult).
		if askTodoDeadlineDue(a, now) && !now.Before(a.Deadline.Add(decisionSweepEvery)) {
			due = append(due, a.TodoID)
		}
	}
	b.mu.Unlock()
	for _, id := range due {
		if t, ok := s.todoNow(id); !ok || t.DoneAt != nil {
			continue // closed by the owner meanwhile: askTodoClosed told the conversation
		}
		s.askTodoDue(ctx, id, false, now)
	}
}

// askTodoDue handles question to-do id past its deadline. Reversible: each question's recommended option is recorded
// on the to-do as taken by default, the to-do closes, and the choices go to the conversation that asked (inline: the
// caller returns the outcome to the waiting conversation). Not reversible: the owner is reminded once
// and it keeps waiting. The choices taken (nil: none were).
func (s *Service) askTodoDue(ctx context.Context, id string, inline bool, now time.Time) []askChoice {
	b := &s.askTodos
	b.mu.Lock()
	if !s.loadAskTodosLocked(ctx) {
		b.mu.Unlock()
		return nil
	}
	i := slices.IndexFunc(b.list, func(a askTodo) bool { return a.TodoID == id })
	if i < 0 || !askTodoDeadlineDue(b.list[i], now) {
		b.mu.Unlock()
		return nil
	}
	prev := b.list[i]
	if prev.DueAt.IsZero() {
		b.list[i].DueAt = now.UTC()
	}
	if prev.Reversible {
		b.list[i].ClaimedAt, b.list[i].ByDefault = now.UTC(), true // claimed: an answer of the owner's now is not sent too
	}
	if err := s.saveAskTodosLocked(ctx); err != nil {
		b.list[i] = prev
		b.mu.Unlock()
		s.logf("question to-do %s: deadline: save: %v", id, err)
		return nil
	}
	a := b.list[i]
	b.mu.Unlock()
	t, _ := s.todoNow(id)
	l, loc := s.lang(ctx), s.location(ctx)
	if !a.Reversible {
		s.logf("question to-do %s: deadline passed on a question that cannot be undone: reminded, not taken", id)
		// The owner's own decision, past its deadline: P0 even in the hub's low-distraction mode.
		s.push(ctx, Notification{Subtitle: "Persona", DeviceID: s.settings(ctx).MachineID, Attention: assistantwire.AttentionDecide,
			Title: i18n.T(l, "assistant-ask_todo.overdue_title"),
			Body:  clip(oneLine(t.Title), 120) + "\n" + deadlineText(l, loc, a.Deadline, false, now),
			Level: assistantwire.LevelP0, RelatedKey: "ask-overdue:" + id + "@" + a.Deadline.UTC().Format(time.RFC3339)})
		return nil
	}
	reason := defaultReason(l, loc, a.Deadline)
	var choices []askChoice
	for j, q := range a.Questions {
		if j < len(a.Recommends) {
			choices = append(choices, askChoice{Question: q, Choice: a.Recommends[j], Reason: reason})
		}
	}
	// The decisions are written once the default went (inline: it goes as the tool's answer), so a send that fails or
	// is cut off leaves none behind.
	record := func(ctx context.Context) {
		if st := s.todoDB(); st != nil {
			for _, c := range choices {
				at := decisionNow()
				// The hub's call at the deadline, not the owner's (an agent's source): not handed to askTodoDecided again.
				if ok, err := s.insertDecision(ctx, st, db.TodoDecisionRow{ID: "dec_" + randomHex(8), TodoID: id, Question: decisionText(c.Question),
					Choice: decisionText(c.Choice), Reason: reason, Source: db.DecisionAgent, CreatedAt: at}); err != nil {
					s.logf("question to-do %s: default decision: %v", id, err)
				} else if ok {
					s.decisionsChanged(ctx, id, at)
				}
			}
		}
		s.recordLateAnswer(a, choices, proto.AnsweredByDefault, reason)
		s.settleAskClaim(ctx, id, true)
		s.closeAskTodo(ctx, id)
		s.logf("question to-do %s: deadline passed unanswered: recommended options taken by default", id)
	}
	if inline {
		record(ctx)
		return choices
	}
	go func() { // the send may wait on the node
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		if err := s.tellAsker(ctx, a, cmp.Or(t.Title, id), renderAskDefault(a, s.location(ctx), choices)); err != nil {
			// Not taken after all, and not tried again: the owner decides instead.
			s.logf("question to-do %s: the default goes nowhere: %v; the owner is reminded", id, err)
			s.askDefaultFailed(ctx, id)
			s.push(ctx, Notification{Subtitle: "Persona", DeviceID: s.settings(ctx).MachineID, Attention: assistantwire.AttentionDecide,
				Title: i18n.T(l, "assistant-ask_todo.overdue_title"), Body: clip(oneLine(t.Title), 120),
				Level: assistantwire.LevelP0, RelatedKey: "ask-overdue:" + id + "@" + a.Deadline.UTC().Format(time.RFC3339)})
			return
		}
		record(ctx)
	}()
	return choices
}

// askDefaultFailed: question to-do id's default could not be sent: it is no default any more (its deadline stays
// handled) and the claim is given back, so the owner's own decision still goes.
func (s *Service) askDefaultFailed(ctx context.Context, id string) {
	b := &s.askTodos
	b.mu.Lock()
	if i := slices.IndexFunc(b.list, func(a askTodo) bool { return a.TodoID == id }); i >= 0 {
		b.list[i].ByDefault = false
	}
	b.mu.Unlock()
	s.settleAskClaim(ctx, id, false)
}

// askExpiredResult describes a question that expired and became to-do t. Past a reversible
// deadline: its recommended options, taken by default. Otherwise that it waits as a to-do, saying when its options are
// taken by default (a deadline after the card's wait), or that its deadline passed and, as it cannot be undone, nothing
// was taken.
func (s *Service) askExpiredResult(ctx context.Context, ix proto.Interaction, t Todo, d askDeadline) string {
	moved := prompts.QuestionMovedToTodo{TodoID: t.ID, Title: t.Title}
	if d.At.IsZero() {
		return prompts.RenderQuestionMovedToTodo(moved)
	}
	now, loc := time.Now(), s.location(ctx)
	if now.Add(askInlineSlack).Before(d.At) { // the card's wait ended first: the sweep takes it at the deadline
		if d.Reversible {
			moved.DefaultAt = d.At.In(loc).Format("01-02 15:04")
		}
		return prompts.RenderQuestionMovedToTodo(moved)
	}
	// The card waited until the deadline (it may end a moment before it).
	choices := s.askTodoDue(ctx, t.ID, true, maxTime(now, d.At))
	if choices == nil {
		moved.Overdue = !d.Reversible
		return prompts.RenderQuestionMovedToTodo(moved)
	}
	q := prompts.QuestionDefaulted{Deadline: d.At.In(loc).Format("01-02 15:04"), TodoID: t.ID}
	for _, c := range choices {
		q.Choices = append(q.Choices, prompts.AskTodoChoice{Question: c.Question, Choice: c.Choice})
	}
	s.logf("question %s: deadline passed unanswered: answered with its recommended options", ix.ID)
	return prompts.RenderQuestionDefaulted(q)
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
