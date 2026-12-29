package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Deadlines are supported by external requests and saved assistant questions.

// decisionSweepEvery is how often deadlines are looked at (acceptLoop). A variable for the tests.
var decisionSweepEvery = time.Minute

// askInlineSlack accounts for a question expiring slightly before its deadline.
const askInlineSlack = 5 * time.Second

func deadlineText(l i18n.Lang, loc *time.Location, deadline, now time.Time) string {
	if deadline.IsZero() {
		return ""
	}
	args := i18n.Args{"when": deadline.In(loc).Format("01-02 15:04")}
	if now.Before(deadline) {
		return i18n.T(l, "assistant-reports.deadline_reminder", args)
	}
	return i18n.T(l, "assistant-reports.deadline_overdue", args)
}

func (s *Service) remindOverdue(ctx context.Context, id, title string, deadline, now time.Time) {
	l := s.lang(ctx)
	s.push(ctx, Notification{Subtitle: "Persona", DeviceID: s.settings(ctx).MachineID, Attention: assistantwire.AttentionDecide,
		Title: i18n.T(l, "assistant-ask_todo.overdue_title"),
		Body:  clip(oneLine(title), 120) + "\n" + deadlineText(l, s.location(ctx), deadline, now),
		Level: assistantwire.LevelP0, RelatedKey: "ask-overdue:" + id + "@" + deadline.UTC().Format(time.RFC3339)})
}

// sweepDecisionDeadlines handles unanswered external decisions and saved questions that became to-dos.
func (s *Service) sweepDecisionDeadlines(now time.Time) {
	s.sweepOutsideDeadlines(now)
	s.sweepAskDeadlines(now)
}

// Run at most one reminder sweep at a time.
func (s *Service) goSweepDecisionDeadlines(now time.Time) {
	if !s.deadlineSweeping.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer s.deadlineSweeping.Store(false)
		s.sweepDecisionDeadlines(now)
	}()
}

// A deadline is a reminder. Only an explicit reply can settle a decision.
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
		if a.OutsideID == "" || !a.AcceptedAt.IsZero() || !a.WithdrawnAt.IsZero() || !a.DueAt.IsZero() || a.Deadline.IsZero() || now.Before(a.Deadline) {
			continue
		}
		reminded := *a
		reminded.DueAt = now.UTC()
		if err := s.saveAcceptErrLocked(ctx, id, &reminded); err != nil {
			s.logf("outside decision %s: save reminder: %v", id, err)
			continue
		}
		due = append(due, id)
	}
	b.mu.Unlock()
	slices.Sort(due)
	for _, id := range due {
		if a, ok := s.askCopy(id); ok && a.AcceptedAt.IsZero() && a.WithdrawnAt.IsZero() {
			s.remindOverdue(ctx, id, a.Reason, a.Deadline, now)
		}
	}
}

// ---- assistant questions ----

type askDeadline struct {
	At         time.Time
	Reversible bool
}

func cannotUndo(why string, deadline time.Time, reversible bool) bool {
	return neverDefault(why) || !deadline.IsZero() && !reversible
}

func askDeadlineOf(ix proto.Interaction) (askDeadline, bool) {
	if ix.IsAssistantQuestion() && ix.Deadline != nil && ix.Reversible != nil {
		return askDeadline{At: ix.Deadline.UTC(), Reversible: *ix.Reversible}, true
	}
	// Older ask_user records stored the deadline in the tool input.
	var a struct {
		Deadline   string `json:"deadline"`
		Reversible *bool  `json:"reversible"`
	}
	if ix.ToolName != "ask_user" || json.Unmarshal(ix.ToolInput, &a) != nil || a.Deadline == "" || a.Reversible == nil {
		return askDeadline{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, a.Deadline)
	if err != nil {
		return askDeadline{}, false
	}
	return askDeadline{At: at.UTC(), Reversible: *a.Reversible}, true
}

func askTodoDeadlineDue(a askTodo, now time.Time) bool {
	if a.Deadline.IsZero() || !a.AnsweredAt.IsZero() || !a.DroppedAt.IsZero() || a.held(now) || now.Before(a.Deadline) {
		return false
	}
	return a.DueAt.IsZero()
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
		s.askTodoDue(ctx, id, now)
	}
}

// askTodoDue records a single reminder and leaves the question open for the owner.
func (s *Service) askTodoDue(ctx context.Context, id string, now time.Time) {
	b := &s.askTodos
	b.mu.Lock()
	if !s.loadAskTodosLocked(ctx) {
		b.mu.Unlock()
		return
	}
	i := slices.IndexFunc(b.list, func(a askTodo) bool { return a.TodoID == id })
	if i < 0 || !askTodoDeadlineDue(b.list[i], now) {
		b.mu.Unlock()
		return
	}
	b.list[i].DueAt = now.UTC()
	if err := s.saveAskTodosLocked(ctx); err != nil {
		b.list[i].DueAt = time.Time{}
		b.mu.Unlock()
		s.logf("question to-do %s: save reminder: %v", id, err)
		return
	}
	deadline := b.list[i].Deadline
	b.mu.Unlock()
	if t, ok := s.todoNow(id); ok && t.DoneAt == nil {
		s.remindOverdue(ctx, id, t.Title, deadline, now)
	}
}

func (s *Service) askExpiredResult(ctx context.Context, t Todo, d askDeadline) string {
	now := time.Now()
	overdue := !d.At.IsZero() && !now.Add(askInlineSlack).Before(d.At)
	if overdue {
		s.askTodoDue(ctx, t.ID, maxTime(now, d.At))
	}
	return prompts.RenderQuestionMovedToTodo(prompts.QuestionMovedToTodo{TodoID: t.ID, Title: t.Title, Overdue: overdue})
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
