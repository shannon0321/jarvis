package assistant

import (
	"context"
	"fmt"
	"time"
)

// ---- the brief of a task_plan task (#3822) ----

// briefRequired names the checkable results every task plan needs.
func briefRequired() error {
	return fmt.Errorf("a task needs done_when (one to six results that can be checked); nothing was planned. " +
		"Add it and call task_plan again")
}

// planBriefs gives each task of a plan from conversation (on machine) its brief as it will be kept, for the card to
// show before "Start": who asked is read off the turn of the call once (briefOrigin), so a plan made in a turn the
// owner's own message started records the owner's request.
func (s *Service) planBriefs(ctx context.Context, machine, conversation string, tasks []PlanTask) error {
	var origin *briefRecord
	for i := range tasks {
		t := &tasks[i]
		if origin == nil {
			o := s.briefOrigin(ctx, conversation)
			origin = &o
		}
		rec := *origin
		rec.ID, rec.CreatedAt = "brief_"+randomHex(8), time.Now().UTC()
		rec.EstimateEvidence = t.EstimateEvidence
		rec.Goal, rec.DoneWhen, rec.ExpectMinutes, rec.EstimateSource = t.Title, t.DoneWhen, t.ExpectMinutes, t.EstimateSource
		v := (&taskBrief{rec: rec}).view()
		t.Brief = &v
	}
	return nil
}

// briefStarted keeps the brief of plan p's task t and appends one dispatch round: the card's brief, dated from the
// start. Every task_plan dispatch, including reuse of a manual/legacy to-do,
// gets an explicit round id and estimate source. A plan saved before briefs gets a reconstructed brief.
func (s *Service) briefStarted(ctx context.Context, p *TaskPlan, t *PlanTask, todo Todo) {
	startedAt := time.Now().UTC()
	briefID := ""
	if current, ok := s.briefOfTodo(todo.ID); ok {
		briefID = current.ID // a reused to-do keeps its brief and gains a new dispatch round below
	}
	if briefID == "" {
		rec := briefRecord{StartedBy: briefByUnknown, Conversation: p.Conversation, Goal: t.Title,
			DoneWhen: t.DoneWhen, ExpectMinutes: t.ExpectMinutes, EstimateSource: t.EstimateSource,
			EstimateEvidence: t.EstimateEvidence}
		if t.Brief != nil && !t.Brief.Reconstructed {
			rec = t.Brief.BriefRecord
		}
		rec.CreatedAt = startedAt // the clock starts when the work is handed out, not when it was proposed
		v, err := s.putTaskBrief(ctx, rec, todo.ID)
		if err != nil {
			s.logf("task %s: brief: %v", todo.ID, err)
			return
		}
		briefID = v.ID
	}
	roundID := p.ID + "/" + todo.ID + "@" + startedAt.Format(time.RFC3339Nano)
	_, _, err := s.changeBrief(ctx, briefID, func(tb *taskBrief) bool {
		for _, e := range tb.st.Log {
			if e.Kind == briefEventDispatch && e.RoundID == roundID {
				return false
			}
		}
		tb.st.Log = append(tb.st.Log, BriefEvent{At: startedAt, Kind: briefEventDispatch, Todo: todo.ID,
			Source: "task_plan", PlanID: p.ID, RoundID: roundID, ExpectMinutes: t.ExpectMinutes,
			EstimateSource: t.EstimateSource, EstimateEvidence: t.EstimateEvidence})
		return true
	})
	if err != nil {
		s.logf("task %s: dispatch record: %v", todo.ID, err)
		return
	}
}
