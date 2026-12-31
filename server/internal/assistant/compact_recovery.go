package assistant

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/continuity"
	"github.com/shannon0321/jarvis/server/internal/assistant/knowledge"
	"github.com/shannon0321/jarvis/server/internal/assistant/todoread"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

func recoveryTodoInScope(t Todo, session string, main bool) bool {
	return main || t.Origin == session || t.Supervision != nil && t.Supervision.Supervisor == session
}

// recoveryTasks samples the current authority and spec before any cache lookup.
func (s *Service) recoveryTasks(ctx context.Context, p ContextParams) ([]Todo, bool, string) {
	cfg := s.settings(ctx)
	main := cfg.Main == p.SessionID && cfg.mainRouteMachine() == p.MachineID
	_, guest, err := s.guestOf(ctx, p.MachineID, p.SessionID)
	if guest || err != nil || s.ensureTodosLoaded(ctx) != nil || s.isWorkMachine(p.MachineID) || s.sessionDeleted(ctx, p.MachineID, p.SessionID) {
		return nil, false, ""
	}
	worker, isWorker := s.openTodoOfAgent(p.MachineID, p.SessionID)
	if !main && !isWorker {
		return nil, false, ""
	}
	access, _ := s.mcpChanges.snapshotFor(main)
	var todos []Todo
	todoRead := s.todos.Read()
	for _, t := range todoRead.Entries() {
		if isAskTodo(t.ID) {
			continue
		}
		if isWorker && t.ID == worker.ID || !isWorker && recoveryTodoInScope(*t, p.SessionID, main) {
			todos = append(todos, copyTodoLocked(t))
		}
	}
	todoRead.Close()
	held := make([]*Todo, len(todos))
	for i := range todos {
		held[i] = &todos[i]
	}
	s.fillHolds(held...)
	pending := func(t Todo) bool {
		v := t.Supervision
		return t.DoneAt == nil && v != nil && (v.Escalation != nil || v.State == reviewPending || !isWorker && len(t.WorkerQuestions()) > 0)
	}
	slices.SortFunc(todos, func(a, b Todo) int {
		return todoread.RecoveryOrder(pending(a), pending(b), a.UpdatedAt, b.UpdatedAt, a.ID, b.ID)
	})
	generation := []any{main, worker.ID, access}
	for i, t := range todos {
		var rev int
		var changed time.Time
		var epoch uint64
		if v := t.Supervision; v != nil {
			rev, epoch, changed = v.Revision, v.Epoch(t), v.UpdatedAt
		}
		if t.DoneAt == nil {
			todos[i] = s.visibleTodoReferences(t)
		}
		var reports any
		if v := t.Supervision; v != nil {
			reports = []any{v.Control.Inputs, v.Control.Reported, v.Progress, v.Escalation}
		}
		generation = append(generation, []any{reports, t.ID, t.DoneAt, t.UpdatedAt, changed, t.Supervision.SpecRevision(), rev, epoch, supervisorOf(t), todos[i].Agents, t.Holds})
	}
	raw, err := json.Marshal(generation)
	if err != nil {
		return nil, false, ""
	}
	return todos, isWorker, fmt.Sprintf("%x", sha256.Sum256(raw))
}

// recoveryState is where each open to-do stands. A worker, which has no todo_get, also gets a preview of what its own asks
// for; so does anyone of a to-do without criteria, whose notes alone say why it is open.
func (s *Service) recoveryState(ctx context.Context, todos []Todo, isWorker bool) []prompts.RecoveryEntry {
	var state []prompts.RecoveryEntry
	for _, t := range todos {
		if t.DoneAt != nil || t.Cancelled() {
			continue
		}
		r := prompts.RecoveryTodo{ID: t.ID, Title: t.Title, Stage: t.Stage}
		if v := t.Supervision; v != nil {
			r.State, r.NextCheck, r.CheckNote, r.Escalated = v.State, v.NextCheckAt, v.CheckNote, v.Escalation != nil || t.Holds.Card && !t.Holds.Owner
			if isWorker {
				r.DoneWhen = v.DoneWhen
			} else {
				if v.Escalation != nil {
					r.Questions = append(r.Questions, v.Escalation.Text)
				}
				for _, q := range t.WorkerQuestions() {
					r.Questions = append(r.Questions, q.Text)
				}
			}
			r.OwnerWait = t.Holds.Owner || len(v.Control.Pauses()) > 0
			for _, c := range managerstore.AlignTodoCriteria(v.DoneWhen, v.Criteria) {
				r.CriterionStates = append(r.CriterionStates, c.State)
			}
		}
		if isWorker || len(r.CriterionStates) == 0 {
			r.Notes = t.Notes
		}
		var latest todorecord.DoneReport
		for _, a := range t.Agents {
			if a.DismissedAt == nil { // with how it runs, so nobody has to look each one up
				row, listed := s.agentSession(ctx, a.MachineID, a.SessionID)
				if done, ok := t.FinishedBy(a.MachineID, a.SessionID, row); ok && done.At.After(latest.At) {
					latest = done
				}
				r.Agents = append(r.Agents, continuity.Standing(a.MachineID, a.SessionID, isTodoSupervisorRow(t, a), row, listed))
			}
		}
		if v := t.Supervision; !isWorker && v != nil {
			r.Report = latest.Text
			if p := v.Progress; p != nil && p.Kind == upReportProgress && p.At.After(latest.At) && !v.ReworkedAfter(p.At) {
				r.Report = cmp.Or(p.Detail, p.Text)
			}
		}
		state = append(state, prompts.RecoveryTodoEntry(r))
	}
	return state
}

// recoveryRules returns the owner's standing knowledge rules, so that a compacted conversation keeps its
// non-negotiable constraints, those for handing out work to Main and supervisors, and for Main its launch policy too.
func (s *Service) recoveryRules(ctx context.Context, r continuity.Reader, isWorker bool) (out []prompts.RecoveryEntry) {
	_, _, supervisor := s.leaderTask(ctx, r.Machine, r.Session)
	for _, rule := range s.knowledge.RulesOnly(ctx, !isWorker || supervisor).Rules {
		out = append(out, prompts.RecoveryStandingRule(rule.Page, prompts.StandingRule{Rule: rule.Text, Name: rule.Name, Scope: rule.Scope}))
	}
	if isWorker {
		return out
	}
	homes := map[string]string{}
	for _, d := range s.devices(ctx) {
		homes[d.ID] = d.Home
	}
	return append(out, todoread.RecoveryRules(time.Now(), s.settings(ctx).LaunchPolicy, homes)...)
}

// recoveryKnowledge returns the knowledge pages to carry across context loss: for Main, its top 5 most-opened pages
// in the last 30 days; for a worker, the pages it read so far.
func (s *Service) recoveryKnowledge(ctx context.Context, r continuity.Reader, isWorker bool) []prompts.RecoveryEntry {
	if s.knowledge == nil || !s.knowledge.Mounted() {
		return nil
	}
	var pages []prompts.CatalogPage
	if isWorker {
		pages = s.knowledge.SessionReadPages(ctx, s.canonical(r.Machine), r.Session)
	} else {
		cfg := s.settings(ctx)
		sessions := make([]string, 0, 2+len(cfg.Former))
		for _, sid := range append([]string{r.Session, cfg.Main}, formerSessionIDs(cfg.Former)...) {
			if sid != "" && !slices.Contains(sessions, sid) {
				sessions = append(sessions, sid)
			}
		}
		pages = s.knowledge.TopMainPages(ctx, sessions, knowledge.MainRolloverPages)
	}
	if len(pages) == 0 {
		return nil
	}
	out := make([]prompts.RecoveryEntry, 0, len(pages))
	for _, p := range pages {
		text := p.Title
		switch {
		case p.MissingNames == 1:
			text += " · 1 name gone"
		case p.MissingNames > 1:
			text += fmt.Sprintf(" · %d names gone", p.MissingNames)
		}
		out = append(out, prompts.RecoveryEntry{Source: p.ID, Text: text})
	}
	return out
}

func formerSessionIDs(former []FormerMain) []string {
	out := make([]string, 0, len(former))
	for _, f := range former {
		if f.SessionID != "" {
			out = append(out, f.SessionID)
		}
	}
	return out
}

func (s *Service) recoveryDecisions(ctx context.Context, todos []Todo, isWorker bool) ([]prompts.RecoveryEntry, int) {
	ids, scope := make([]string, 0, len(todos)), map[string]*time.Time{} // in scope, and when it closed (nil: open)
	for _, t := range todos {
		ids, scope[t.ID] = append(ids, t.ID), t.DoneAt
	}
	return todoread.RecoveryDecisions(ctx, s.todoDB(), ids, scope, isWorker, time.Now(), s.logf, func(choice string) bool {
		switch canonicalAnswer(choice) {
		case answerSkip, answerRetry, answerHandled, answerAuthed, answerWait, answerStop, answerGo, answerHold, answerNotNow, answerOK:
			return true
		}
		return false
	})
}

// newContinuity is what gives a conversation that lost its context its records back, and the memory that then forgets
// all it was told. A store that leaves out what a conversation knows already belongs in this list.
func (s *Service) newContinuity() (*continuity.Domain, *continuity.Memory) {
	key := func(r continuity.Reader) string { return s.canonical(r.Machine) + "\x00" + r.Session }
	return continuity.New(continuityHost{s}, time.Now), continuity.NewMemory(
		func(_ context.Context, r continuity.Reader) { s.turnCtx.ForgetBoard(r.Session) },
		func(_ context.Context, r continuity.Reader) { // told as a conversation, or as a to-do's supervisor
			s.supervise.seenRules.Reset(r.Session)
			s.supervise.seenRules.Reset(leaderRef(s.canonical(r.Machine), r.Session))
		},
		func(_ context.Context, r continuity.Reader) { s.readViews.Reset(key(r)) },
		func(ctx context.Context, r continuity.Reader) {
			marks, _ := s.store().(todoread.ReadStore)
			s.todoReads.Compacted(ctx, marks, key(r))
		},
		func(ctx context.Context, r continuity.Reader) { s.ruleFiles.ContextLost(ctx, r.Session) },
		func(ctx context.Context, r continuity.Reader) {
			s.knowledge.Forget(ctx, s.sessionKey(r.Machine, r.Session))
		},
	)
}

// compactionsSeen counts the compactions the rows of machine show as losses of context: an Agent's too, whose node asks
// for no recovery.
func (s *Service) compactionsSeen(ctx context.Context, machine string, rows []proto.Session) {
	for _, row := range rows {
		if c := row.Compaction; c != nil && c.State == proto.CompactionRunning {
			s.told.Compacting(ctx, continuity.Reader{Machine: cmp.Or(row.MachineID, machine), Session: row.SessionID}, c.StartedAt)
		}
	}
}

type continuityHost struct{ s *Service }

func (h continuityHost) Role(ctx context.Context, r continuity.Reader) (continuity.Role, bool) {
	s := h.s
	if s.isWorkMachine(r.Machine) || s.isGuest(ctx, r.Machine, r.Session) {
		return continuity.NoRole, true
	}
	if _, ok := s.settingsLastGood(ctx); !ok {
		return continuity.NoRole, false
	}
	if cfg := s.settings(ctx); cfg.Main == r.Session && cfg.mainRouteMachine() == r.Machine {
		return continuity.Main, true
	}
	if s.ensureTodosLoaded(ctx) != nil {
		return continuity.NoRole, false
	}
	if _, ok := s.openTodoOfAgent(r.Machine, r.Session); ok {
		return continuity.Worker, true
	}
	return continuity.NoRole, true
}

type openWork struct {
	s          *Service
	reader     continuity.Reader
	todos      []Todo
	worker     bool
	generation string
}

func (h continuityHost) Work(ctx context.Context, r continuity.Reader) continuity.Work {
	todos, worker, generation := h.s.recoveryTasks(ctx, ContextParams{MachineID: r.Machine, SessionID: r.Session})
	return openWork{h.s, r, todos, worker, generation}
}

func (w openWork) Generation() string { return w.generation }
func (w openWork) State(ctx context.Context) (state, finished []prompts.RecoveryEntry) {
	state = w.s.recoveryState(ctx, w.todos, w.worker)
	if !w.worker {
		finished = w.s.recoveryFinished(ctx, w.todos)
	}
	return state, finished
}
func (w openWork) Rules(ctx context.Context) []prompts.RecoveryEntry {
	return w.s.recoveryRules(ctx, w.reader, w.worker)
}
func (w openWork) Decisions(ctx context.Context) ([]prompts.RecoveryEntry, int) {
	return w.s.recoveryDecisions(ctx, w.todos, w.worker)
}
func (w openWork) Knowledge(ctx context.Context) []prompts.RecoveryEntry {
	return w.s.recoveryKnowledge(ctx, w.reader, w.worker)
}

// Ledger reads the Agents from the session rows the fleet holds: no node is asked.
func (h continuityHost) Ledger(ctx context.Context, r continuity.Reader) continuity.Ledger {
	s := h.s
	list, _, _, _ := s.localSessions(r.Machine)
	list = slices.Clone(list)
	todoRead := s.todos.Read()
	list = slices.DeleteFunc(list, func(c proto.Session) bool {
		return todoRead.ActiveOwner([2]string{cmp.Or(c.MachineID, s.canonical(r.Machine)), c.SessionID}) != ""
	})
	todoRead.Close()
	for i := range list {
		list[i].MachineID = cmp.Or(list[i].MachineID, r.Machine)
	}
	return continuity.Ledger{Decisions: s.pendingDecisions(ctx), Followups: s.activeFollowups(ctx), Agents: list}
}

func (h continuityHost) Transcript(ctx context.Context, r continuity.Reader, turns int) (continuity.Transcript, error) {
	page, err := h.s.recentItems(ctx, r.Machine, r.Session, turns)
	return continuity.Transcript{Items: page.Items, History: page.History, Partial: page.Partial}, err
}

// recentItems are the last turns of a conversation, its pictures by reference.
func (s *Service) recentItems(ctx context.Context, machine, session string, turns int) (historyPage, error) {
	var page historyPage
	err := s.call(ctx, machine, DeviceSessionItems, map[string]any{"session_id": session, "turns": turns, "lazy_images": true}, &page)
	return page, err
}

// pendingDecisions are the external decisions not settled, as a checkpoint and Main's board read them.
func (s *Service) pendingDecisions(ctx context.Context) (out []continuity.Decision) {
	if s.decisions != nil {
		if list, err := s.decisions.List(ctx); err == nil {
			for _, d := range list {
				out = append(out, continuity.Decision{ID: d.ID, State: d.State, Source: d.Source, Title: d.Card.Title, TodoID: d.TodoID})
			}
		}
	}
	return out
}

// activeFollowups are the follow-ups still to run.
func (s *Service) activeFollowups(ctx context.Context) (out []continuity.Followup) {
	if tasks, err := s.sched.Tasks(ctx); err == nil {
		loc, now := s.location(ctx), time.Now()
		for _, t := range tasks {
			if t.Enabled && !t.Done() {
				out = append(out, continuity.Followup{ID: t.ID, Label: t.Label(), Schedule: t.Repeat, Next: t.Next(now, loc)})
			}
		}
	}
	return out
}

// recoveryFinished keeps a bounded pointer to recently completed work and its
// original Agent. The task record contains the review and the full result.
func (s *Service) recoveryFinished(ctx context.Context, todos []Todo) []prompts.RecoveryEntry {
	candidates := slices.DeleteFunc(slices.Clone(todos), func(t Todo) bool {
		return t.DoneAt == nil || t.Cancelled() || t.FailedStart()
	})
	slices.SortFunc(candidates, func(a, b Todo) int {
		return cmp.Or(b.DoneAt.Compare(*a.DoneAt), cmp.Compare(a.ID, b.ID))
	})
	now := time.Now()
	tasks := s.agentTodos(ctx)
	var entries []prompts.RecoveryEntry
	for _, t := range candidates {
		t = s.visibleTodoReferences(t)
		agent, ok := workerAgent(t)
		if !ok {
			agent, ok = todoSupervisorAgent(t)
		}
		if !ok {
			continue
		}
		address := agent.MachineID + "/" + agent.SessionID
		if row, listed := s.agentSession(ctx, agent.MachineID, agent.SessionID); listed &&
			freeAgent(row, tasks[[2]string{agent.MachineID, agent.SessionID}], now, true) {
			address += " (free)"
		}
		entries = append(entries, prompts.RecoveryEntry{
			Source: "todo/" + t.ID,
			Text:   address + " · " + textfmt.ClipBytes(oneLine(t.Title), 64),
		})
		if len(entries) == 8 {
			break
		}
	}
	return entries
}
