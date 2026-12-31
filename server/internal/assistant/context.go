package assistant

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/continuity"
	"github.com/shannon0321/jarvis/server/internal/assistant/decisions"
	"github.com/shannon0321/jarvis/server/internal/assistant/replylang"
	"github.com/shannon0321/jarvis/server/internal/assistant/rulefiles"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo/projection"
	"github.com/shannon0321/jarvis/server/internal/assistant/turnctx"
	"github.com/shannon0321/jarvis/server/internal/assistant/workerror"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Context returns any recovery, rule notices and view errors for the next message, along with compaction instructions.
// With p.Ack it confirms receipts carried in a delivered message.
func (s *Service) Context(ctx context.Context, p ContextParams) ContextResult {
	if s.conversationAvailable(ctx, p.MachineID, p.SessionID) != nil {
		return ContextResult{}
	}
	if len(p.Ack) > 0 {
		p.Ack = s.turnCtx.BoardDelivered(p.SessionID, s.ruleFiles.Delivered(ctx, p.MachineID, p.SessionID, p.Ack))
		if len(p.Ack) > 0 {
			s.ackViewErrors(ctx, p)
		}
		return ContextResult{}
	}
	if p.RecoveryID != "" { // compacted since its last message
		s.told.Lost(ctx, continuity.Reader{Machine: p.MachineID, Session: p.SessionID})
	}
	space := s.contextTrack(ctx, p)
	if p.RecoveryOnly {
		// A hook takes no receipt, so it carries no notice. The next message has it, unless the hold on the rule files
		// ends here and they say it themselves.
		s.withRuleNotice(ctx, p, space, ContextResult{})
		return s.hookRecovery(ctx, p)
	}
	return s.withRuleNotice(ctx, p, space, s.contextResult(ctx, p))
}

// hookRecovery is what a compaction hook puts before the conversation's next step: its records and, for the main one,
// the whole board, within one budget.
func (s *Service) hookRecovery(ctx context.Context, p ContextParams) ContextResult {
	board := ""
	if s.takesBoard(ctx, p.MachineID, p.SessionID) {
		board = "\n" + s.turnCtx.BoardRecovery(p.SessionID, s.mainBoardRows(ctx))
	}
	out := s.recovered(ctx, p, len(board))
	if out.Recovery != "" {
		out.Recovery += board
	}
	return out
}

// supervisorCompactRecovery returns the current ledger standings for a task supervisor Agent after natural CLI
// compaction, reusing RenderTaskSupervisorAttached, and the owner's recorded decisions on those to-dos and on the one
// it sits on. Non-supervisor sessions receive an empty settled answer.
func (s *Service) supervisorCompactRecovery(ctx context.Context, machine, session, recoveryID string) ContextResult {
	if recoveryID != "" {
		s.told.Lost(ctx, continuity.Reader{Machine: machine, Session: session})
	}
	seat, lead, ok := s.leaderTask(ctx, machine, session)
	if !ok {
		return ContextResult{RecoveryID: recoveryID}
	}
	ref := leaderRef(s.canonical(lead.MachineID), lead.SessionID)
	list := s.openTodos(ctx, func(t *Todo) bool {
		return t.Supervision != nil && t.Supervision.Supervisor == ref
	})
	canPlan, hasMachineExec := s.supervisorSessionInstructionTools(ctx, machine, session)
	recovery := prompts.RenderTaskSupervisorAttached(prompts.TaskSupervisorAttached{
		Todos: s.standings(ctx, list, true), CanPlan: canPlan, HasMachineExec: hasMachineExec,
	})
	// All that was decided on them, as for a worker, the newest first within a worker's recovery budget. The goal it sits
	// on counts, though Main may supervise that one.
	decided := list
	if !slices.ContainsFunc(list, func(t Todo) bool { return t.ID == seat.ID }) {
		decided = append(slices.Clone(list), seat)
	}
	decisions, _ := s.recoveryDecisions(ctx, decided, true)
	var rules []prompts.RecoveryEntry
	if !s.isWorkMachine(machine) {
		rules = s.recoveryRules(ctx, continuity.Reader{Machine: machine, Session: session}, true)
	}
	if len(decisions)+len(rules) > 0 {
		recovery += "\n" + prompts.RenderBoundedCompactRecovery(prompts.CompactRecovery{ID: recoveryID, Rules: rules, Decisions: decisions}, continuity.WorkerBytes)
	}
	return ContextResult{RecoveryID: recoveryID, Recovery: recovery}
}

// recovered is what conversation p.SessionID is given back after compaction p.RecoveryID beside taken bytes. Its id
// without a text: nothing is owed. No id: it is owed still, for it could not be read.
func (s *Service) recovered(ctx context.Context, p ContextParams, taken int) (out ContextResult) {
	text, settled := s.continuity.Recover(ctx, continuity.Reader{Machine: p.MachineID, Session: p.SessionID}, p.RecoveryID, taken)
	if settled {
		out.RecoveryID, out.Recovery = p.RecoveryID, text
	}
	return out
}

// withRuleNotice adds to out the one-off About me block a conversation of space's directory is owed when its standing
// rule files say something else than the settings now, and ends the hold on those files once it was compacted (a
// recovery id comes with its message) so they are written again (rulefiles). Only for a node that returns the
// block's receipt; the others keep today's rewrite of the files.
func (s *Service) withRuleNotice(ctx context.Context, p ContextParams, space string, out ContextResult) ContextResult {
	nodes, ok := s.physicalDevices().(nodeAnnouncer)
	if !ok || !nodes.NodeAnnounced(p.MachineID, nodeproto.RuleNotice) || p.SessionID == "" || s.isWorkMachine(p.MachineID) || s.isGuest(ctx, p.MachineID, p.SessionID) {
		return out
	}
	settings := s.settings(ctx)
	dir, cur := s.assistantRel(), rulefiles.Values{Notes: s.notesFor(ctx, settings), NotesRevision: settings.NotesRevision, Language: s.replyLang(ctx, s.hello(ctx).Locale), Fixed: replylang.Set(settings.ReplyLanguage)}
	if space != "" {
		e, ok := s.spaceTrack(ctx, space)
		if !ok {
			return out
		}
		dir, cur = trackRel(e), rulefiles.Values{Notes: cur.Notes, NotesRevision: cur.NotesRevision} // a track's files carry no reply language
	}
	if text, receipt, owed := s.ruleFiles.Notice(ctx, p.MachineID, dir, p.SessionID, cur, p.RecoveryID != ""); owed {
		out.RuleNotice, out.Receipts = text, append(out.Receipts, receipt)
	}
	return out
}

// contextResult returns view errors, compaction instructions, recovery and the main conversation's board.
func (s *Service) contextResult(ctx context.Context, p ContextParams) ContextResult {
	errs, receipts := s.viewErrors(ctx, p)
	out := ContextResult{ViewErrors: errs, Receipts: receipts, CompactInstructions: prompts.RenderCompactInstructions(s.replyLang(ctx, s.hello(ctx).Locale))}
	recovery := s.recovered(ctx, p, 0)
	out.RecoveryID, out.Recovery = recovery.RecoveryID, recovery.Recovery
	if s.takesBoard(ctx, p.MachineID, p.SessionID) {
		if board, rev := s.turnCtx.BoardTurn(p.SessionID, s.mainBoardRows(ctx)); board != "" {
			out.Board, out.Receipts = board, append(out.Receipts, assistantwire.ViewErrorReceipt{ItemID: turnctx.BoardReceipt, Digest: rev})
		}
	}
	return out
}

// takesBoard: conversation session on machine is the main one, and its node puts the board into its messages
// (nodeproto.MainBoard); its messages then carry no [Tasks Watch] line (turnctx.MainWatch).
func (s *Service) takesBoard(ctx context.Context, machine, session string) bool {
	nodes, ok := s.physicalDevices().(nodeAnnouncer)
	cfg := s.settings(ctx)
	return ok && session != "" && cfg.Main == session && cfg.mainRouteMachine() == machine && nodes.NodeAnnounced(machine, nodeproto.MainBoard)
}

// mainBoardRows are the open to-dos as Main's board reads them (turnctx.BoardRow), from what the manager holds: the
// to-dos in memory, their views as the To-dos list works them out (openTodoViews: the fleet's session rows, the pending
// cards, the queue's decisions), the open decisions, the next checks and the stall watch. Someday's are left out.
func (s *Service) mainBoardRows(ctx context.Context) []turnctx.BoardRow {
	if s.ensureTodosLoaded(ctx) != nil {
		return nil
	}
	var list []Todo
	todoRead := s.todos.Read()
	for _, t := range todoRead.Entries() {
		if t.DoneAt == nil && !t.ClosedForGood() && !isAskTodo(t.ID) { // a terminal review closes it before its row
			list = append(list, copyTodoLocked(t))
		}
	}
	todoRead.Close()
	stalls, decided, failed := map[string]string{}, map[string]string{}, map[string]string{}
	now := s.todoViewNow()
	views := s.openTodoViews(ctx, list, func(f projection.Facts) { failed[f.ID] = workerror.BoardCode(projection.Accountable(f, now)) })
	for _, st := range s.supervise.stalls.All() {
		stalls[st.ID] = st.Words()
	}
	for _, d := range s.pendingDecisions(ctx) {
		if d.State == decisions.StatePending {
			decided[d.TodoID] = cmp.Or(decided[d.TodoID], d.ID)
		}
	}
	rows := make([]turnctx.BoardRow, 0, len(list))
	for _, t := range list {
		if v := views[t.ID]; v.Phase != assistantwire.TodoPhaseSomeday {
			r := turnctx.BoardRow{ID: t.ID, Title: t.Title, Phase: v.Phase, Actor: v.NextActor, Since: cmp.Or(v.Since, t.UpdatedAt), Decision: decided[t.ID],
				Stalled: stalls[t.ID], Err: failed[t.ID],
				Steps: v.Steps, WaitingOn: v.WaitingOn, Unblocks: v.Unblocks}
			if parent := views[t.PartOf]; parent.Phase != "" && parent.Phase != assistantwire.TodoPhaseDone && parent.Phase != assistantwire.TodoPhaseSomeday {
				r.Parent = t.PartOf
				r.Hidden = v.NextActor != assistantwire.TodoNextActorMain && v.NextActor != assistantwire.TodoNextActorOwner
			}
			if t.Supervision != nil && t.Supervision.NextCheckAt != nil {
				r.Check = *t.Supervision.NextCheckAt
			}
			rows = append(rows, r)
		}
	}
	return rows
}

// ProfileChanged invalidates cached settings and tool discovery when the owner's profile changes.
func (s *Service) ProfileChanged(context.Context) {
	s.mcpChanges.notify()
	s.settingsTool.InvalidatePreferences()
	// A manager.json pin may have changed the supervision interval even though the saved settings did not.
	s.rescheduleSupervision()
}

// runningWorkflows describes c's active background workflow runs for agents_list.
func runningWorkflows(c proto.Session, now time.Time) []prompts.SnapshotWorkflow {
	var out []prompts.SnapshotWorkflow
	for _, w := range c.Workflows {
		if !w.Running {
			continue
		}
		sw := prompts.SnapshotWorkflow{Name: cmp.Or(w.Name, w.Summary, w.TaskID), Phase: w.Phase, PhaseIndex: w.PhaseIndex,
			Phases: len(w.Phases), Done: w.AgentsDone, Started: w.AgentsStarted}
		if d := now.Sub(w.StartedAt); !w.StartedAt.IsZero() && d >= time.Minute {
			sw.For = humanDuration(d)
		}
		out = append(out, sw)
	}
	return out
}
