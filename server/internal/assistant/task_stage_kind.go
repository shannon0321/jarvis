package assistant

import (
	"context"
)

// The kind of work a task's stage strip follows (#3380, #11590): code is a change
// on its way to production, drawn as the six steps (plan → develop → review → merge → deploy → verified); general is
// anything else (research, a verification, an errand), whose status already says how it goes, so no strip is drawn.
// Only evidence makes it code: a linked PR or MR, or a delivery its Agent reported held at a PR or a merge. No word of
// its goal or criteria is read, and a doubt reads general: a code task only goes without a strip until its change shows
// up.

// restage works task id's stage kind out again from what its record keeps: whether a change was seen. mark changes the
// record first (a report that a change was seen); the record and the to-do change only when something did.
func (s *Service) restage(ctx context.Context, id string, mark func(*todoStage)) {
	if _, ok := s.todoNow(id); !ok {
		return
	}
	b := &s.reports
	b.stageWriting.Lock()
	defer b.stageWriting.Unlock()
	b.mu.Lock()
	if !s.loadStagesLocked(ctx) {
		b.mu.Unlock()
		s.logf("task %s: stage kind not kept: the stages could not be read", id)
		return
	}
	was := b.stages[id]
	cur := was
	if mark != nil {
		mark(&cur)
	}
	cur.Kind = "general"
	if cur.PR != "" || cur.Change {
		cur.Kind = "code"
	}
	if cur.Kind == was.Kind && cur.Change == was.Change {
		b.mu.Unlock()
		return
	}
	b.stages[id] = cur
	if st := s.store(); st != nil {
		if err := st.PutSetting(ctx, reportStagesKey, b.stages); err != nil {
			s.logf("task %s: stage kind: %v", id, err)
		}
	}
	b.mu.Unlock()
	if cur.Kind == was.Kind {
		return
	}
	todoEdit := s.todos.Edit()
	if t := todoEdit.Item(id); t != nil {
		t.StageKind = cur.Kind
	}
	todoEdit.Close()
	s.todosChanged(ctx)
}

// stageDone: task t's work ended where its strip stands, with nothing left to deploy (#11590): it was closed as done
// (not cancelled, not a failed start), its strip is drawn (not general) and short of deploy, and nothing waits to ship:
// no delivery held at a PR, a merge or a switch, and with a PR only a delivery that says nothing ships. The apps end
// the strip with Done after the steps it went through. Work that went out keeps Deploy, or Verified once checked
// (#3240): acceptance alone is no check of a deployment.
func stageDone(t Todo) bool {
	at := stageIndex(t.Stage)
	if t.DoneAt == nil || t.Cancelled() || t.StartError != "" || t.StageKind == "general" || at < 0 || at >= stageIndex("deploy") {
		return false
	}
	if t.Delivery.Held() {
		return false
	}
	return t.PRURL == "" || t.Delivery != nil && t.Delivery.State == deliveryNone
}
