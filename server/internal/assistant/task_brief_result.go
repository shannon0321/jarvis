package assistant

import (
	"context"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/criteria"
	"github.com/shannon0321/jarvis/server/internal/db"
)

// ---- the result against the brief (#3822) ----

// briefResultOf holds a review's checks against brief's criteria as they stand: each criterion met, not met or not
// checked (matched by its text; a check that names no criterion of the brief is ignored here), then the criteria scope
// changes dropped, each with the change that dropped it, then what was done beyond the brief.
func briefResultOf(brief TaskBrief, checks []ReviewCheck, alsoDone []string, todo, by, verdict string, at time.Time) BriefResult {
	r := BriefResult{At: at.UTC(), Todo: todo, By: by, Verdict: verdict, Criteria: []BriefCriterion{}}
	for _, c := range brief.Criteria {
		row := BriefCriterion{Criterion: c, State: criterionUnchecked}
		for _, k := range checks {
			if !criteria.Same(k.Criterion, c) {
				continue
			}
			row.Evidence = k.Evidence
			if row.State = criterionNotMet; k.Met {
				row.State = criterionMet
			}
		}
		r.Criteria = append(r.Criteria, row)
	}
	for _, x := range alsoDone {
		if x = clip(oneLine(x), 200); x != "" && len(r.AlsoDone) < 6 {
			r.AlsoDone = append(r.AlsoDone, x)
		}
	}
	return r
}

// recordBriefResult keeps how to-do t's work ended against its brief (a review's accepted or cancelled, the judge's
// own acceptance), and answers it; nil when the to-do has no brief and none can be made, or when a later to-do
// carries the brief's work (closing a superseded task ends nothing).
func (s *Service) recordBriefResult(ctx context.Context, t Todo, checks []ReviewCheck, alsoDone []string, by, verdict string) *BriefResult {
	brief, err := s.ensureTaskBrief(ctx, t)
	if err != nil || brief.ID == "" {
		if err != nil {
			s.logf("task %s: brief result: %v", t.ID, err)
		}
		return nil
	}
	if tip := s.briefTip(brief.ID); tip != "" && tip != t.ID {
		return nil // a later to-do carries the work on (this one was superseded): the brief has not ended
	}
	r := briefResultOf(brief, checks, alsoDone, t.ID, by, verdict, time.Now())
	if _, _, err := s.changeBrief(ctx, brief.ID, func(tb *taskBrief) bool {
		tb.st.Result = &r
		return true
	}); err != nil {
		s.logf("task %s: brief result: %v", t.ID, err)
		return nil
	}
	if verdict == reviewAccepted {
		source := briefCompletionReview
		if by == reviewerJudge {
			source = briefCompletionJudge
		}
		s.recordBriefCompletion(ctx, t, source, time.Now().UTC())
	}
	return &r
}

// words is the result as a tool's answer says it (criteria.Tally): counts and numbers, never the criteria's text.
func briefResultWords(r *BriefResult) string {
	if r == nil || len(r.Criteria) == 0 {
		return ""
	}
	states := make([]string, 0, len(r.Criteria))
	for _, c := range r.Criteria {
		states = append(states, c.State)
	}
	return criteria.Tally(states, len(r.AlsoDone))
}

// unsettled: an accepted result has a criterion that is not met or was not checked.
func unsettledBriefCriteria(r *BriefResult) []string {
	var out []string
	if r == nil {
		return nil
	}
	for _, c := range r.Criteria {
		if c.State == criterionNotMet || c.State == criterionUnchecked {
			out = append(out, c.Criterion)
		}
	}
	return out
}

// briefCriteriaMost is the most criteria a receipt lists; the rest are counted.
const briefCriteriaMost = 8

// briefCriteriaNow is each criterion of to-do t's brief as it stands while the work goes on, read from the one place
// that tracks it: the supervision ledger's per-criterion state (#3635, criteria.go: what the agent reported and what
// a review or the judge checked, with its evidence). met and not_met as the ledger has them, pending as unchecked;
// then the criteria scope changes dropped, which the ledger no longer lists (from the brief's log). Nil when the to-do
// has no brief (none is made here) or its brief names no criterion.
func (s *Service) briefCriteriaNow(t Todo) []BriefCriterion {
	brief, ok := s.briefOfTodo(t.ID)
	if !ok {
		return nil
	}
	var ledger []db.TodoCriterion
	if v := t.Supervision; v != nil {
		ledger = db.AlignTodoCriteria(v.DoneWhen, v.Criteria)
	}
	var list []BriefCriterion
	for _, c := range brief.Criteria {
		row := BriefCriterion{Criterion: c, State: criterionUnchecked}
		for _, k := range ledger {
			if !criteria.Same(k.Criterion, c) {
				continue
			}
			switch k.State {
			case "met":
				row.State, row.Evidence = criterionMet, k.Evidence
			case "not_met":
				row.State, row.Evidence = criterionNotMet, k.Evidence
			}
		}
		list = append(list, row)
	}
	return list
}

var inlineMarkdownEscaper = strings.NewReplacer(
	`\`, `\\`, "`", "\\`", `*`, `\*`, `_`, `\_`, `~`, `\~`, `[`, `\[`, `]`, `\]`, `(`, `\(`, `)`, `\)`, `<`, `&lt;`, `>`, `&gt;`,
)
