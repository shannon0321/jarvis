package assistant

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/mdtext"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// What a finished task came to (#2820): when a task the main conversation opened (its todo has an origin) is done, its
// agents' last replies are summarized deterministically into a one-line outcome and PR/issue links in the todo's
// decisions (source "outcome", once per completion) with zero model calls.

const (
	outcomeReadTimeout  = time.Minute      // reading the agents' last replies
	outcomeWriteTimeout = 45 * time.Second // the decisions, on a context of their own
	outcomeKeep         = 6 * time.Hour    // how long a completion is remembered as recorded (the store has it after)
	outcomeTextMax      = 120              // runes of the outcome line
	outcomeItemsMost    = 5                // decisions, and pitfalls, kept of one completion
	outcomeLinksMost    = 3
)

// taskOutcome is the structured outcome recorded for a finished task.
type taskOutcome struct {
	Outcome   string   `json:"outcome"`
	Links     []string `json:"links"`
	Decisions []struct {
		Question string `json:"question"`
		Choice   string `json:"choice"`
		Reason   string `json:"reason"`
	} `json:"decisions"`
	Pitfalls []string `json:"pitfalls"`
}

// outcomeAgent is one of the task's agents as its outcome is written: where it worked and what it said last.
type outcomeAgent struct {
	MachineID, Machine, SessionID, Cwd, Text string
}

// outcomeKey names one completion of a todo: the decisions it writes carry it (their source_message), so a
// completion is recorded once, and a later one (reopened, done again) gets its own.
func outcomeKey(todoID string, doneAt time.Time) string {
	return "outcome:" + todoID + ":" + doneAt.UTC().Format(time.RFC3339Nano)
}

// completionOfDecision recognizes only the rows written by outcomeDecisions, not manual or extension outcome notes.
func completionOfDecision(d managerstore.TodoDecisionRow) (time.Time, bool) {
	if d.Source != managerstore.DecisionOutcome {
		return time.Time{}, false
	}
	key, ok := strings.CutPrefix(d.SourceMessage, "outcome:"+d.TodoID+":")
	if !ok {
		return time.Time{}, false
	}
	stamp, _, ok := strings.Cut(key, "#")
	if !ok {
		return time.Time{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, stamp)
	return at, err == nil
}

func earlierPhase(t Todo, d managerstore.TodoDecisionRow) (time.Time, bool) {
	at, ok := completionOfDecision(d)
	return at, ok && (t.DoneAt == nil || !at.Truncate(time.Microsecond).Equal(t.DoneAt.Truncate(time.Microsecond)))
}

func earlierOutcomeSummary(t Todo, d managerstore.TodoDecisionRow) (time.Time, bool) {
	at, earlier := earlierPhase(t, d)
	return at, earlier && strings.HasSuffix(d.SourceMessage, "#o")
}

// recordTaskOutcome writes what task t came to; doneAt is when it was marked done. t is the todo as it was then, with
// its agents. Nothing for a todo that is not a task (no origin), or one already recorded for this completion.
func (s *Service) recordTaskOutcome(t Todo, doneAt time.Time) {
	if t.Origin == "" {
		return
	}
	key := outcomeKey(t.ID, doneAt)
	now := time.Now()
	s.tasks.mu.Lock()
	if s.tasks.outcomes == nil {
		s.tasks.outcomes = map[string]time.Time{}
	}
	for k, at := range s.tasks.outcomes {
		if now.Sub(at) > outcomeKeep {
			delete(s.tasks.outcomes, k)
		}
	}
	if _, ok := s.tasks.outcomes[key]; ok {
		s.tasks.mu.Unlock()
		return
	}
	s.tasks.outcomes[key] = now
	s.tasks.mu.Unlock()
	recorded := false
	defer func() {
		if !recorded {
			s.tasks.mu.Lock()
			delete(s.tasks.outcomes, key)
			s.tasks.mu.Unlock()
		}
	}()
	rctx, cancel := context.WithTimeout(context.Background(), outcomeReadTimeout)
	defer cancel()
	if recorded = s.outcomeRecorded(rctx, t.ID, key); recorded {
		return // another assistant on the same store got there first
	}
	agents := s.outcomeAgents(rctx, t)
	if len(agents) == 0 {
		if panes := s.agyUnlinkedPanes(rctx, t); len(panes) > 0 {
			s.logf("task %s: outcome: no agent reply to read: %s", t.ID, agyUnlinkedLog(panes))
		} else {
			s.logf("task %s: outcome: no agent reply to read", t.ID)
		}
		return
	}
	out := tidyOutcome(taskOutcome{Outcome: receiptOutcome(agents), Links: replyLinks(agents)})
	if out.Outcome == "" {
		return
	}
	// Retry the same extracted outcome on a fresh context, including when the first commit's reply was lost.
	for range 2 {
		ctx, cancel := context.WithTimeout(context.Background(), outcomeWriteTimeout)
		err := s.outcomeDecisions(ctx, t, key, agents[0], out)
		cancel()
		if err == nil || errors.Is(err, managerstore.ErrTodoNotFound) {
			recorded = true
			return
		}
		s.logf("task %s: outcome decisions: %v", t.ID, err)
	}
}

// goRecordTaskOutcome records task t's outcome in the background (recordTaskOutcome), counted in tasks.outcomeRuns.
func (s *Service) goRecordTaskOutcome(t Todo, doneAt time.Time) {
	s.tasks.outcomeRuns.Add(1)
	go func() {
		defer s.tasks.outcomeRuns.Done()
		s.recordTaskOutcome(t, doneAt)
	}()
}

// outcomeRecorded checks the committed marker. A legacy summary alone cannot prove a complete batch.
func (s *Service) outcomeRecorded(ctx context.Context, todoID, key string) bool {
	st := s.todoDB()
	if st == nil {
		return false
	}
	recorded, err := st.TodoOutcomeRecorded(ctx, todoID, key)
	return err == nil && recorded
}

// outcomeAgents are t's agents that said something last, the most recently linked first: their whole last reply
// from the transcript, else the session list's clipped last_text.
func (s *Service) outcomeAgents(ctx context.Context, t Todo) []outcomeAgent {
	var out []outcomeAgent
	for i := len(t.Agents) - 1; i >= 0; i-- {
		a := t.Agents[i]
		if a.ReleasedAt != nil || a.DismissedAt != nil {
			continue
		}
		name := a.MachineID
		if m, ok := s.device(ctx, a.MachineID); ok {
			name = m.Name
		}
		_, text := s.lastTurn(ctx, a.MachineID, a.SessionID)
		cwd := a.Cwd
		if c, ok := s.session(ctx, a.MachineID, a.SessionID); ok {
			if text == "" {
				text = strings.TrimSpace(c.LastText)
			}
			if cwd == "" {
				cwd = c.Cwd
			}
		}
		if text = strings.TrimSpace(text); text == "" || cutOff(text) {
			continue
		}
		out = append(out, outcomeAgent{MachineID: a.MachineID, Machine: name, SessionID: a.SessionID, Cwd: cwd, Text: text})
	}
	return out
}

// receiptOutcome is the outcome: the newest reply's text as the receipt shows it, on one line.
func receiptOutcome(agents []outcomeAgent) string {
	if len(agents) == 0 {
		return ""
	}
	return clip(oneLine(mdtext.Clip(agents[0].Text, 600)), outcomeTextMax)
}

// replyLinks are the pull requests the replies name, the newest last (as the receipt picks its PR).
func replyLinks(agents []outcomeAgent) []string {
	var out []string
	for i := len(agents) - 1; i >= 0; i-- {
		out = append(out, prLink.FindAllString(agents[i].Text, -1)...)
	}
	return out
}

// tidyOutcome trims the outcome fields: one-line texts within bounds, valid HTTP links, no empty items or repeats.
func tidyOutcome(o taskOutcome) taskOutcome {
	out := taskOutcome{Outcome: clip(oneLine(o.Outcome), outcomeTextMax)}
	for _, l := range o.Links {
		l = strings.TrimSpace(l)
		if (strings.HasPrefix(l, "https://") || strings.HasPrefix(l, "http://")) && !strings.ContainsAny(l, " \t\n") &&
			!slices.Contains(out.Links, l) && len(out.Links) < outcomeLinksMost {
			out.Links = append(out.Links, clip(l, 300))
		}
	}
	for _, d := range o.Decisions {
		q, c := decisionText(oneLine(d.Question)), decisionText(oneLine(d.Choice))
		if q == "" || c == "" || len(out.Decisions) >= outcomeItemsMost {
			continue
		}
		d.Question, d.Choice, d.Reason = clip(q, 200), clip(c, 300), clip(decisionText(oneLine(d.Reason)), 300)
		out.Decisions = append(out.Decisions, d)
	}
	for _, p := range o.Pitfalls {
		if p = clip(oneLine(p), 300); p != "" && !slices.Contains(out.Pitfalls, p) && len(out.Pitfalls) < outcomeItemsMost {
			out.Pitfalls = append(out.Pitfalls, p)
		}
	}
	return out
}

// outcomeDecisions publishes the outcome, decisions and pitfalls only after the whole completion commits.
func (s *Service) outcomeDecisions(ctx context.Context, t Todo, key string, by outcomeAgent, o taskOutcome) error {
	st := s.todoDB()
	if st == nil {
		return nil
	}
	l := s.lang(ctx)
	type row struct{ q, c, r, id string }
	rows := []row{{q: i18n.T(l, "assistant-tasks.outcome_question"), c: strings.Join(append([]string{o.Outcome}, o.Links...), "\n"), id: "o"}}
	for i, d := range o.Decisions {
		rows = append(rows, row{q: d.Question, c: d.Choice, r: d.Reason, id: "d" + string(rune('1'+i))})
	}
	for i, p := range o.Pitfalls {
		rows = append(rows, row{q: i18n.T(l, "assistant-tasks.outcome_pitfall"), c: p, id: "p" + string(rune('1'+i))})
	}
	at := decisionNow()
	batch := make([]managerstore.TodoDecisionRow, 0, len(rows))
	for i, r := range rows {
		batch = append(batch, managerstore.TodoDecisionRow{ID: "dec_" + randomHex(8), TodoID: t.ID, Question: decisionText(r.q),
			Choice: decisionText(r.c), Reason: decisionText(r.r), Source: managerstore.DecisionOutcome, SourceMachine: by.MachineID,
			SourceSession: by.SessionID, SourceMessage: key + "#" + r.id, CreatedAt: at.Add(time.Duration(i) * time.Microsecond)})
	}
	inserted, err := st.CommitTodoOutcome(ctx, t.ID, key, batch)
	if err != nil {
		return err
	}
	for _, row := range inserted {
		s.decisionInserted(ctx, row)
	}
	if len(inserted) > 0 {
		s.decisionsChanged(ctx, t.ID, inserted[len(inserted)-1].CreatedAt)
	}
	return nil
}
