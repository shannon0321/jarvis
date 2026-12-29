package assistant

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type taskTerminalTarget struct {
	Machine string `json:"machine"`
	devicewire.TaskTerminal
}

func (s *Service) taskTerminalPlan(ctx context.Context, t Todo) (PlanTask, int, error) {
	if t.PlanID == "" {
		return PlanTask{}, -1, nil
	}
	p, err := s.loadPlan(ctx, t.PlanID)
	if errors.Is(err, errPlanNotFound) {
		return PlanTask{}, -1, nil
	}
	if err != nil {
		return PlanTask{}, -1, err
	}
	i := slices.IndexFunc(p.Tasks, func(pt PlanTask) bool { return pt.TodoID == t.ID })
	if i < 0 || p.State != planStarted {
		return PlanTask{}, -1, nil
	}
	return p.Tasks[i], i, nil
}

// finishTaskTerminal claims one close attempt in the plan before it can reach
// the node. A lost reply leaves the outcome pending and cannot cause a resend.
func (s *Service) finishTaskTerminal(ctx context.Context, t Todo, accepted bool) string {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), agentArchiveCloseTimeout)
	defer cancel()
	task, i, err := s.taskTerminalPlan(ctx, t)
	if err != nil {
		s.logf("task %s: load terminal cleanup: %v", t.ID, err)
	}
	if !task.CloseTabOnAccept || task.TerminalCleanup != "" {
		return terminalCleanupStatus(task)
	}
	target := task.TerminalTarget
	cur, ok := s.todoNow(t.ID)
	eligible := accepted && ok && cur.DoneAt != nil && target.Machine != "" && s.taskTerminalIdle(ctx, target)
	claimed := false
	status := devicewire.TaskTerminalSkipped
	err = s.patchPlanTask(ctx, t.PlanID, i, func(pt *PlanTask) {
		if pt.TodoID != t.ID {
			return
		}
		if !pt.CloseTabOnAccept || pt.TerminalCleanup != "" {
			status = terminalCleanupStatus(*pt)
			return
		}
		if eligible && pt.TerminalTarget == target && s.taskTerminalOwned(t.ID, *cur.DoneAt, target) {
			claimed = true
			status = devicewire.TaskTerminalPending
		}
		pt.TerminalCleanup = status
	})
	if err != nil {
		s.logf("task %s: claim terminal cleanup: %v", t.ID, err)
		return devicewire.TaskTerminalSkipped
	}
	if !claimed {
		return status
	}
	var out struct {
		Status string `json:"status"`
	}
	params := devicewire.TaskTerminalCloseRequest{TodoID: t.ID, AcceptedAt: *cur.DoneAt, Terminal: target.TaskTerminal}
	err = s.call(ctx, target.Machine, devicewire.MethodCloseTaskTerminal, params, &out)
	switch {
	case err == nil && (out.Status == devicewire.TaskTerminalClosed || out.Status == devicewire.TaskTerminalPending):
		status = out.Status
	case sendUnknown(err):
		status = devicewire.TaskTerminalPending
	default:
		status = devicewire.TaskTerminalSkipped
	}
	if status != devicewire.TaskTerminalPending {
		saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), taskFailTimeout)
		defer cancel()
		if err := s.patchPlanTask(saveCtx, t.PlanID, i, func(pt *PlanTask) {
			if pt.TerminalTarget == target && pt.TerminalCleanup == devicewire.TaskTerminalPending {
				if status == devicewire.TaskTerminalClosed && !pt.TerminalAuthorized {
					status = devicewire.TaskTerminalSkipped
				}
				pt.TerminalCleanup = status
			}
		}); err != nil {
			s.logf("task %s: save terminal cleanup result: %v", t.ID, err)
		}
	}
	return status
}

// authorizeTaskTerminal is the node's final check after inspecting the tab.
// It consumes the authorization once, so withdrawal or reassignment that
// wins before this write keeps the pane open.
func (s *Service) authorizeTaskTerminal(ctx context.Context, machine string, req devicewire.TaskTerminalCloseRequest) bool {
	t, ok := s.todoNow(req.TodoID)
	if !ok || t.DoneAt == nil || !t.DoneAt.Equal(req.AcceptedAt) || t.DoneBy != managerstore.DoneByReview {
		return false
	}
	target := taskTerminalTarget{Machine: machine, TaskTerminal: req.Terminal}
	pt, i, err := s.taskTerminalPlan(ctx, t)
	if err != nil || i < 0 || !pt.CloseTabOnAccept || pt.TerminalTarget != target || pt.TerminalAuthorized ||
		pt.TerminalCleanup != devicewire.TaskTerminalPending || !s.taskTerminalIdle(ctx, target) {
		return false
	}
	authorized := false
	finishTodoWrite := s.todos.BeginWrite()
	defer finishTodoWrite()
	err = s.patchPlanTask(ctx, t.PlanID, i, func(pt *PlanTask) {
		if pt.TodoID == t.ID && pt.CloseTabOnAccept && pt.TerminalCleanup == devicewire.TaskTerminalPending &&
			pt.TerminalTarget == target && !pt.TerminalAuthorized && s.taskTerminalOwned(t.ID, req.AcceptedAt, target) {
			pt.TerminalAuthorized = true
			authorized = true
		}
	})
	return err == nil && authorized
}

func terminalCleanupStatus(t PlanTask) string {
	if t.TerminalCleanup != "" {
		return t.TerminalCleanup
	}
	return devicewire.TaskTerminalSkipped
}

func terminalCleanupWords(status string) string {
	result := " Terminal cleanup: " + status + "."
	if status == devicewire.TaskTerminalPending {
		result += " The close request may have reached the node. Check the terminal before trying again."
	}
	return result
}

func (s *Service) taskTerminalIdle(ctx context.Context, target taskTerminalTarget) bool {
	var row proto.Session
	var ok bool
	if s.fleetOn() {
		row, ok = s.listedSession(target.Machine, target.SessionID)
	} else {
		row, ok = s.session(ctx, target.Machine, target.SessionID)
	}
	if !ok || row.PaneID != target.PaneID || row.TabID != target.TabID || row.WorkspaceID != target.WorkspaceID ||
		!row.StartedByPersona || row.Assistant || row.Archived || row.SourceKind != "" || row.Attached || row.PendingSwitch != nil ||
		row.Undelivered != nil && len(*row.Undelivered) > 0 || time.Since(row.SeenAt) < time.Minute || agentCloseBusy(row) {
		return false
	}
	return row.Status == proto.StatusIdle || row.Status == proto.StatusDone
}

func (s *Service) taskTerminalOwned(id string, acceptedAt time.Time, target taskTerminalTarget) bool {
	todoRead := s.todos.Read()
	defer todoRead.Close()
	t := todoRead.Item(id)
	if t == nil || t.DoneAt == nil || !t.DoneAt.Equal(acceptedAt) || t.DoneBy != managerstore.DoneByReview ||
		todoRead.ActiveOwner([2]string{target.Machine, target.SessionID}) != "" {
		return false
	}
	// A task that acquired more workers no longer has a single exclusive run.
	var linked int
	for _, a := range t.Agents {
		if a.ReleasedAt != nil || a.DismissedAt != nil {
			continue
		}
		if a.MachineID != target.Machine || a.SessionID != target.SessionID {
			return false
		}
		linked++
	}
	return linked == 1
}
