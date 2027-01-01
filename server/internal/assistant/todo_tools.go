package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/criteria"
	"github.com/shannon0321/jarvis/server/internal/assistant/repository"
	"github.com/shannon0321/jarvis/server/internal/assistant/responsible"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/taskleader"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo/pieces"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo/projection"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo/related"
	"github.com/shannon0321/jarvis/server/internal/assistant/todoread"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The assistant's tools on Persona's todos (#1683): list, read,
// create personal items and concerns, edit metadata or supervised scope, and manage state. A task starts through
// task_plan and closes through task_review while supervised. A health conversation confirms outbound changes.

// The tools' descriptions and arguments are in prompts/mcp/todo (todo_list … todo_update; tools.go lists them).

func (s *Service) toolTodo(ctx context.Context, machine, self, name string, args json.RawMessage) (string, error) {
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return "", fmt.Errorf("the todos can't be read now (%v): try again later", err)
	}
	switch name {
	case "todo_list":
		return s.listToolTodos(ctx, args, self)
	case "todo_get":
		return s.toolTodoGet(ctx, machine, self, args)
	case "todo_create":
		return s.toolTodoCreate(ctx, machine, self, args)
	case "todo_update":
		return s.toolTodoUpdate(ctx, machine, self, args)
	}
	return "", fmt.Errorf("unknown tool %s", name)
}

// ---- reading ----

func (s *Service) roomTasks(ctx context.Context, self string) todo.RoomTasks {
	room, ok := s.roomAgent.RoomOf(self)
	if !ok && (self == "" || !s.isRoomConversation(ctx, self)) {
		return nil
	}
	read := s.todos.Read()
	defer read.Close()
	return read.RoomTasks(room, self)
}

func (s *Service) listToolTodos(ctx context.Context, args json.RawMessage, self string) (string, error) {
	loc := s.location(ctx)
	a, err := todoread.DecodeList(args, time.Now(), loc)
	if err != nil {
		return "", err
	}
	project := ""
	if p := strings.TrimSpace(a.Project); p != "" {
		slug, err := s.todoProject(ctx, p)
		if err != nil {
			return "", err
		}
		project = slug
	}
	for i, p := range a.Exclude {
		if a.Exclude[i], err = s.todoProject(ctx, p); err != nil {
			return "", err
		}
	}

	var list []Todo
	visibleTasks := s.roomTasks(ctx, self)
	todoRead := s.todos.Read()
	for _, t := range todoRead.Entries() {
		if !visibleTasks.Hidden(t.ID) && a.MatchesMetadata(t.Project, project, t.DoneAt != nil, t.PinnedAt != nil, t.IsConcern()) {
			item := copyTodoLocked(t)
			visibleTasks.Restrict(&item)
			list = append(list, item)
		}
	}
	todoRead.Close()
	if a.Query != "" {
		list = slices.DeleteFunc(list, func(t Todo) bool { return !strings.Contains(strings.ToLower(t.Title+"\n"+t.Notes), a.Query) })
	}
	// Only the returned page needs formatting unless visible agents determine membership.
	visible := func(t Todo) Todo { return s.visibleTodoReferences(formatTodo(t)) }
	if a.WithAgents != nil {
		for i := range list {
			list[i] = visible(list[i])
		}
		list = slices.DeleteFunc(list, func(t Todo) bool { return *a.WithAgents != todoHasAgents(t) })
	}
	views := s.openTodoViews(ctx, list)
	facts := s.todoListFactsWithViews(ctx, list, views)
	children := map[string][]Todo{}
	if a.Sort == todoread.SortDefault && a.Query == "" && a.HasRepos == nil && a.NeedsOwner == nil && a.From.IsZero() && a.To.IsZero() {
		list, children = pieces.Fold(list, func(t Todo) string { return t.ID }, func(t Todo) string { return t.PartOf },
			func(t Todo) bool { return views[t.ID].Phase != assistantwire.TodoPhaseDone },
			func(t Todo) bool {
				next := views[t.ID].NextActor
				return next == assistantwire.TodoNextActorMain || next == assistantwire.TodoNextActorOwner
			})
	}
	page, total := todoread.Select(a, list, func(t Todo) todoread.Facts { return facts[t.ID] })
	return todoread.RenderPage(a, page, total, loc, func(t Todo) string {
		if a.WithAgents == nil {
			t = visible(t)
		}
		line := todoread.ListLine(s.todoLineData(t), facts[t.ID], loc, toolTimeLayout) + s.taskLinksText(t, views[t.ID], visibleTasks)
		for _, sub := range orderedSubtasks(children[t.ID]) {
			line += "\n  - " + s.todoLine(sub, loc) + s.taskLinksText(sub, views[sub.ID], visibleTasks)
			for _, leaf := range orderedSubtasks(children[sub.ID]) {
				line += "\n    - " + s.todoLine(leaf, loc) + s.taskLinksText(leaf, views[leaf.ID], visibleTasks)
			}
		}
		return line
	}, func(t Todo) string { return t.Notes })
}

func orderedSubtasks(rows []Todo) []Todo {
	slices.SortFunc(rows, func(a, b Todo) int { return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID)) })
	return rows
}

type todoRepositoryBatchStore interface {
	ListTodoRepositories(ctx context.Context, ids []string) (map[string][]repository.TaskRepository, error)
}

// loadOpenTodoRepositories are the linked repositories of the to-dos ids, in one read where the store can.
func (s *Service) loadOpenTodoRepositories(ctx context.Context, ids []string) map[string][]repository.TaskRepository {
	out := map[string][]repository.TaskRepository{}
	if len(ids) == 0 {
		return out
	}
	if batch, ok := s.store().(todoRepositoryBatchStore); ok {
		if loaded, err := batch.ListTodoRepositories(ctx, ids); err == nil {
			return loaded
		}
	}
	if st, ok := s.store().(todoRepositoryStore); ok {
		for _, id := range ids {
			if set, err := st.TodoRepositories(ctx, id); err == nil && len(set.Repositories) > 0 {
				out[id] = set.Repositories
			}
		}
	}
	return out
}

// todoListFacts are what todo_list filters on and adds to each line: dates, stage, PR and delivery, the linked
// repositories, and why the owner is needed (pending queue decisions, cards waiting on them, a decision asked on the
// to-do, an open supervisor question, finished work held for them, or a to-do of their own).
func (s *Service) todoListFacts(ctx context.Context, list []Todo) map[string]todoread.Facts {
	return s.todoListFactsWithViews(ctx, list, s.openTodoViews(ctx, list))
}

func (s *Service) todoListFactsWithViews(ctx context.Context, list []Todo, views map[string]assistantwire.TodoSummary) map[string]todoread.Facts {
	ids := make([]string, len(list))
	for i, t := range list {
		ids[i] = t.ID
	}
	repos, queued, cards := s.loadOpenTodoRepositories(ctx, ids), s.decisions.PendingTodos(ctx), s.ownerCards()
	out := make(map[string]todoread.Facts, len(list))
	for _, t := range list {
		f := todoread.Facts{Created: t.CreatedAt, Updated: t.UpdatedAt, Done: t.DoneAt, Pinned: t.PinnedAt, Repos: len(repos[t.ID]),
			Stage: t.Stage, PR: todoread.PR{URL: t.PRURL}, MorePRs: len(t.OtherPRs)}
		if p := t.PRStatus; p != nil {
			f.PR = todoread.PR{URL: cmp.Or(t.PRURL, p.URL), State: p.State, Review: p.Review, Checks: p.Checks, Draft: p.Draft, Conflicts: p.Conflicts}
		}
		d := currentDelivery(t)
		if d != nil {
			f.Delivery, f.Gate = d.State, d.Gate
		}
		ask, asked := s.askCopy(t.ID)
		esc, _ := openTodoEscalation(t)
		v := views[t.ID]
		personal := !todoHasWork(t) && !t.IsConcern()
		actor := v.NextActor
		if personal && (v.Section == assistantwire.TodoListSectionSomeday ||
			v.Section == assistantwire.TodoListSectionTodo && v.Reason == assistantwire.TodoReasonRest) {
			// A memo still belongs to the owner, but only its due reminder asks for attention.
			actor = ""
		}
		f.Needs = todoread.NeedsOwner(todoread.NeedsFacts{Done: t.DoneAt != nil, Actor: actor, Why: v.Reason, Decisions: queued[t.ID], Cards: cards[t.ID],
			Ask: asked && outsideDecisionOpen(&ask, t), Question: esc != nil, Held: d.Held() && d.Unblock == unblockUser,
			Personal: personal && v.Reason == assistantwire.TodoReasonRest && v.Section == assistantwire.TodoListSectionNeedsYou && v.Steps == nil})
		out[t.ID] = f
	}
	return out
}

// openTodoViews are the views of list's open to-dos (with the steps and parents they read), by id: whose move each is,
// as the owner's Needs you reads it. None when they cannot be read.
func (s *Service) openTodoViews(ctx context.Context, list []Todo, each ...func(projection.Facts)) map[string]assistantwire.TodoSummary {
	heads, out := map[string]bool{}, map[string]assistantwire.TodoSummary{}
	for _, t := range list {
		heads[t.ID] = true
	}
	todoRead := s.todos.Read()
	ids := todosAround(todoRead, heads)
	todoRead.Close()
	if len(ids) == 0 {
		return out // nil ids would read every to-do
	}
	if p, err := s.todoViewsOf(ctx, ids, s.todoViewNow()); err == nil {
		for i, f := range p.facts {
			out[f.ID] = p.views[i]
			for _, fn := range each {
				fn(f)
			}
		}
	}
	return out
}

// ownerCards counts, by to-do, the cards waiting on the owner: those rung to them after routing, and those of a
// to-do's agent that no supervisor holds.
func (s *Service) ownerCards() map[string]int {
	out, bySession := map[string]int{}, map[[2]string]int{}
	s.fleet.mu.Lock()
	for _, p := range s.fleet.interactions {
		switch {
		case p.claimed:
		case p.route != nil && p.told:
			out[p.route.todo]++
		case p.route == nil:
			bySession[[2]string{p.ix.MachineID, p.ix.SessionID}]++
		}
	}
	s.fleet.mu.Unlock()
	todoRead := s.todos.Read()
	for k, n := range bySession {
		if id := todoRead.ActiveOwner(k); id != "" {
			out[id] += n
		}
	}
	todoRead.Close()
	return out
}

func (s *Service) toolTodoGet(ctx context.Context, machine, self string, args json.RawMessage) (string, error) {
	result, err := s.toolTodoGetResult(ctx, machine, self, args, true)
	return result.Content[0].Text, err
}

func (s *Service) toolTodoGetResult(ctx context.Context, machine, self string, args json.RawMessage, recordRead bool) (proto.ToolResult, error) {
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return proto.TextResult("", false), err
	}
	t, err := s.toolTodoArg(args)
	if err != nil {
		return proto.TextResult("", false), err
	}
	visibleTasks := s.roomTasks(ctx, self)
	if visibleTasks.Hidden(t.ID) {
		return proto.TextResult("", false), errors.New("this task is private to another conversation")
	}
	visibleTasks.Restrict(&t)
	var cursor related.Cursor
	if err := json.Unmarshal(args, &cursor); err != nil {
		return proto.TextResult("", false), err
	}
	loc := s.location(ctx)
	view, err := s.todoGetSnapshot(ctx, machine, self, t, loc, visibleTasks)
	if err != nil {
		return proto.TextResult("", false), err
	}
	reviewer, sessionKey := supervision.SpecReader(supervisorOf(t), leaderRef(s.canonical(machine), self), self), ""
	if self != "" {
		sessionKey = s.canonical(machine) + "\x00" + self
	}
	forceFull := t.Supervision != nil && t.Supervision.Supervisor == reviewer && t.Supervision.Control.SpecNews(t.Supervision.SpecRev, t.Supervision.SeenSpecRev)
	marks, _ := s.store().(todoread.ReadStore)
	view.NotesMode = s.todoReads.Mode(ctx, marks, todoread.NotesRead{Session: sessionKey, TodoID: t.ID, SpecRev: view.SpecRevision, Notes: t.Notes, Include: cursor.IncludeNotes, ForceFull: forceFull})
	view.FullEvidence, view.AllDecisions = cursor.IncludeEvidence, cursor.IncludeNotes
	if forceFull {
		cursor.Brief = false
		cursor.Criterion = nil
		cursor.ReportCursor = ""
	}
	if n := cursor.Criterion; n != nil && (*n < 1 || *n > len(view.Criteria)) {
		return proto.TextResult("", false), fmt.Errorf("criterion must be 1..%d", len(view.Criteria))
	}
	view.Brief, view.Criterion = cursor.Brief, cursor.Criterion
	scope := s.readViews.Bind(ctx, sessionKey, "todo", t.ID, supervisorOf(t), recordRead, view.SpecRevision, s.isMain(ctx, self), s.isLeaderSession(machine, self))
	opts := related.ResultOptions{Scope: scope, Force: forceFull, FullEvidence: cursor.IncludeEvidence}
	latest, err := s.feedByRef(ctx, t.ID, []string{feedReport}, 1)
	if err != nil {
		return proto.TextResult("", false), err
	}
	opts.ReportHead = scope.Sign("latest", latest)
	if cursor.IncludeReports || cursor.ReportCursor != "" {
		view.Reports, opts.NextReport, err = todoread.ReportsPage(ctx, s.store(), func(n int) ([]managerstore.FeedRow, error) { return s.feedByRef(ctx, t.ID, []string{feedReport}, n) }, t.ID, feedReport, cursor.ReportCursor, scope)
		if err != nil {
			return proto.TextResult("", false), err
		}
	}
	ids, total := s.relatedTodoReadIDs(t, cursor.History, visibleTasks)
	var evidence []assistantwire.CriterionEvidenceView
	opts.TotalReachable = total
	if cursor.Brief && !cursor.History {
		ids = nil
	}
	if cursor.Brief {
		view.Subtasks = nil
	}
	if cursor.Brief && !cursor.IncludeNotes {
		view.Agents = nil
		view.Decisions = nil
		view.CanonicalRepository = false
	}
	if parents := slices.DeleteFunc(s.ancestorsOf(t), visibleTasks.Hidden); len(parents) > 0 {
		var shown []managerstore.TodoDecisionRow
		for _, d := range view.ShownDecisions() {
			shown = append(shown, d.Row)
		}
		view.OwnerDecisions = s.parentDecisions(ctx, parents, shown)
	}
	closed := t.ClosedForGood()
	if t.Supervision != nil && len(t.Supervision.CriterionEvidence) > 0 && (!closed || cursor.IncludeNotes || cursor.IncludeEvidence || !s.isMain(ctx, self)) {
		evidence = criteria.ReadEvidence(t.Supervision.CriterionEvidence, time.Now(), s.independentVerifier(t))
		opts.CriterionIDs = t.Supervision.DoneWhen
		if n := cursor.Criterion; n != nil {
			evidence = slices.DeleteFunc(evidence, func(e assistantwire.CriterionEvidenceView) bool {
				return e.CriterionID != view.Criteria[*n-1].Criterion
			})
		}
		opts.InlineProofs = todoread.InlineCriterionProofs(view.Criteria)
	}
	result, unchanged := cursor.ResultWithOptions(view, s.relatedTodoSummaries(ctx, ids, cursor.History), evidence, opts, func() string { return view.Render(loc) })
	if !unchanged && view.NotesMode == todoread.NotesFull {
		s.todoReads.Record(ctx, marks, sessionKey, t.ID, view.SpecRevision, t.Notes, time.Now())
	}
	if self == "" || !recordRead {
		return result, nil
	}
	return result, s.rememberSpecRead(ctx, t, reviewer)
}

func (s *Service) relatedTodoReadIDs(t Todo, history bool, visible todo.RoomTasks) ([]string, int) {
	ids := slices.DeleteFunc(s.relatedTodoIDs(t.ID), visible.Hidden)
	if history {
		return ids, len(ids)
	}
	todoRead := s.todos.Read()
	defer todoRead.Close()
	return related.Compact(t.RelatedIDs, ids, func(id string) bool {
		peer := todoRead.Item(id)
		return peer != nil && peer.DoneAt == nil
	}), len(ids)
}

func (s *Service) relatedTodoSummaries(ctx context.Context, ids []string, history bool) []related.Summary {
	titleCap := 80
	if history {
		titleCap = 160
	}
	var out []related.Summary
	for _, peer := range ids {
		t, ok := s.todoNow(peer)
		if !ok {
			continue
		}
		r := related.Summary{TodoID: t.ID, Title: clip(oneLine(t.Title), titleCap), Status: "open"}
		if history {
			r.Stage = t.Stage
		}
		switch {
		case t.Cancelled():
			r.Status = "cancelled"
		case t.FailedStart():
			r.Status = "start_failed"
		case t.DoneAt != nil:
			r.Status = "done"
		case t.Supervision != nil && t.Supervision.State != "":
			r.Status = t.Supervision.State
		}
		for _, a := range s.visibleTodoReferences(t).Agents {
			if a.SessionID == "" || a.DismissedAt != nil || s.isWorkMachine(a.MachineID) || !history && !a.Active() {
				continue
			}
			ref := related.Session{MachineID: a.MachineID, SessionID: a.SessionID}
			if a.Source == sourceLeader && (r.Supervisor == nil || a.Active()) {
				r.Supervisor = &ref
			} else if a.Source != sourceLeader {
				r.Workers = append(r.Workers, ref)
				if c, ok := s.session(ctx, a.MachineID, a.SessionID); ok && c.Status == proto.StatusWorking && r.Status == "open" {
					r.Status = "working"
				}
			}
		}
		out = append(out, r)
	}
	return out
}

func (s *Service) todoGetSnapshot(ctx context.Context, machine, self string, t Todo, loc *time.Location, visible todo.RoomTasks) (todoread.Snapshot, error) {
	t = s.visibleTodoReferences(t)
	_, canonical := s.store().(todoRepositoryStore)
	view := todoread.Snapshot{Zone: loc.String(), Layout: toolTimeLayout, Overview: todoread.Overview{Line: todoread.Line(s.todoLineData(t), loc, toolTimeLayout) + s.taskLinksText(t, s.openTodoViews(ctx, []Todo{t})[t.ID], visible), Title: t.Title, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt, DoneAt: t.DoneAt,
		DoneBy: t.DoneBy, DoneReason: t.DoneReason, StartError: t.StartError, RemindAt: t.RemindAt, RemindedAt: t.RemindedAt,
		Concern: t.IsConcern(), StartFailedAt: t.StartFailedAt, Origin: t.Origin, PlanID: t.PlanID,
		CanonicalRepository: canonical, Stage: t.Stage, PRURL: t.PRURL, Notes: t.Notes, Managed: t.Supervision != nil}}
	if t.Supervision != nil {
		view.Criteria, view.SpecRevision, view.Phase = t.Supervision.Criteria, t.Supervision.SpecRev, t.Supervision.ControlPhaseFor(t)
		if t.AwaitingMain() {
			view.Phase = sigMainCloseout
		}
	}
	if t.Responsible != nil {
		view.Responsible = fmt.Sprintf("responsible: %s %q", t.Responsible.Kind, clip(oneLine(t.Responsible.Name), 120))
		if hints := responsible.Hints(t.Responsible); hints != "" {
			view.Responsible += " (" + hints + ")"
		}
	}
	for _, asked := range s.openQuestions(ctx, t) {
		if visible.Hidden(asked.ID) {
			continue
		}
		if e, from := openTodoEscalation(asked); (self != "" && from == self) || from == leaderRef(s.canonical(machine), self) || s.canAnswerEscalation(ctx, self, asked) {
			view.Escalation += e.ToolLine(asked.ID, from)
		}
	}
	if ask, open := s.askCopy(t.ID); open && outsideDecisionOpen(&ask, t) {
		view.DecisionID = projection.DecisionAskID(ask.AskedAt)
	}
	for _, ag := range t.Agents {
		does := "works on it"
		if ag.Source == sourceLeader {
			does = "supervises it"
		}
		state := "no longer " + does
		if ag.ReleasedAt == nil {
			state = does
			if c, ok := s.session(ctx, ag.MachineID, ag.SessionID); ok && c.Status != "" {
				state += ", " + string(c.Status)
			}
		}
		view.Agents = append(view.Agents, todoread.AgentReading{Machine: ag.MachineID, Session: ag.SessionID, Title: clip(oneLine(memberTitle(t, ag.SessionID)), 80), State: state})
	}
	view.Subtasks = s.openSubtaskReadings(ctx, t, visible)
	for _, d := range s.decisionsInForce(ctx, t.ID) {
		_, earlierOutcome := earlierOutcomeSummary(t, d)
		at, _ := completionOfDecision(d)
		_, prior := earlierPhase(t, d)
		view.Decisions = append(view.Decisions, todoread.DecisionReading{Row: d, EarlierOutcome: earlierOutcome, Prior: prior, At: at})
	}
	if canonical {
		var err error
		view.Repositories, err = s.readTodoRepositoriesForTool(ctx, machine, self, t.ID)
		if err != nil {
			return view, err
		}
	}
	return view, nil
}

// openSubtaskReadings builds the compact open-subtask roster attached to non-brief parent todo_get reads.
func (s *Service) openSubtaskReadings(ctx context.Context, parent Todo, visible todo.RoomTasks) []todoread.SubtaskReading {
	todoRead := s.todos.Read()
	var children []Todo
	for _, child := range todoRead.Entries() {
		if child.ID == parent.ID || child.DoneAt != nil || child.Cancelled() || visible.Hidden(child.ID) {
			continue
		}
		if workerParentOf(*child, parent.ID) == parent.ID {
			children = append(children, copyTodoLocked(child))
		}
	}
	todoRead.Close()
	if len(children) == 0 {
		return nil
	}
	slices.SortFunc(children, func(a, b Todo) int { return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID)) })
	workers := map[string]func(string) (string, bool){}
	out := make([]todoread.SubtaskReading, 0, len(children))
	for _, child := range children {
		var sessions []string
		workerStatus := ""
		for _, ag := range child.Agents {
			if ag.SessionID == "" || ag.Source == sourceLeader || !ag.Active() {
				continue
			}
			lookup, read := workers[ag.MachineID]
			if !read {
				lookup = s.subtaskWorkers(ctx, ag.MachineID)
				workers[ag.MachineID] = lookup
			}
			status, visible := lookup(ag.SessionID)
			if !visible {
				continue
			}
			sessions = append(sessions, ag.MachineID+"/"+ag.SessionID)
			if workerStatus == "" || status == proto.StatusWorking {
				workerStatus = status
			}
		}
		out = append(out, todoread.SubtaskReading{
			ID:       child.ID,
			Title:    child.Title,
			State:    subtaskReadingState(child, workerStatus),
			Sessions: sessions,
		})
	}
	return out
}

// subtaskWorkers reads one machine once for the roster. Only the node's status
// is needed, not the cards and unified state that session.get builds per call.
// An unlisted worker still belongs to the task unless its session was deleted.
func (s *Service) subtaskWorkers(ctx context.Context, machine string) func(string) (string, bool) {
	if s.isWorkMachine(machine) {
		return func(string) (string, bool) { return "", false }
	}
	var rows []proto.Session
	if s.fleetOn() {
		rows, _ = s.devs.Sessions(s.canonical(machine))
	} else {
		rows, _ = s.sessions(ctx, machine)
	}
	hidden := s.hiddenSessions(ctx, machine)
	byID := make(map[string]*proto.Session, len(rows))
	for i := range rows {
		byID[rows[i].SessionID] = &rows[i]
	}
	return func(id string) (string, bool) {
		if row := byID[id]; row != nil {
			return row.Status, !hidden(*row)
		}
		return "", !hidden(proto.Session{SessionID: id})
	}
}

func subtaskReadingState(child Todo, workerStatus string) string {
	state := "open"
	switch {
	case child.FailedStart():
		state = "start_failed"
	case child.AwaitingMain():
		state = "verified"
	case child.Supervision != nil && child.Supervision.ParkedState() != nil:
		state = "parked"
	case child.Supervision != nil && child.Supervision.State == reviewPending:
		state = "pending"
	case child.Supervision != nil && child.Supervision.State == reviewRework:
		state = "rework"
	case workerStatus != "":
		state = workerStatus
	case len(child.After) > 0 && !hasWorker(child):
		state = "queued"
	}
	if q, _ := openTodoEscalation(child); q != nil {
		state += ", escalated"
	} else if child.Supervision != nil && child.Supervision.Progress != nil &&
		(child.Supervision.Progress.Kind == upReportQuestion || child.Supervision.Progress.Kind == upReportBlocked) &&
		state != "pending" && state != "verified" {
		state += ", " + child.Supervision.Progress.Kind
	}
	return state
}

// ---- writing ----

var errRelatedMain = errors.New("only the main conversation can change related_to")

func (s *Service) toolRelated(ctx context.Context, self, id string, raw json.RawMessage) (*[]string, error) {
	ids, err := related.Decode(raw)
	if ids == nil || err != nil {
		return ids, err
	}
	if !s.isMain(ctx, self) {
		return nil, errRelatedMain
	}
	resolved, err := s.resolveRelated(id, *ids, nil)
	return &resolved, err
}

func (s *Service) toolTodoCreate(ctx context.Context, machine, self string, args json.RawMessage) (string, error) {
	fields, err := toolFields("todo_create", args)
	if err != nil {
		return "", err
	}
	if fields["part_of"] != nil || fields["after"] != nil {
		return "", errors.New("todo_create records personal items or concerns. Plan pieces and dependencies with task_plan and part_of or after")
	}
	var a struct {
		Title   string `json:"title"`
		Notes   string `json:"notes"`
		Remind  string `json:"remind"`
		Project string `json:"project"`
		Kind    string `json:"kind"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("arguments: %w", err)
	}
	title := strings.TrimSpace(a.Title)
	if title == "" {
		return "", errors.New("title is required")
	}
	kind, err := todoKind(a.Kind)
	if err != nil {
		return "", err
	}
	if kind == managerstore.KindConcern && !s.isMain(ctx, self) {
		return "", errConcernMain
	}
	now, loc := time.Now(), s.location(ctx)
	var plan managerstore.TodoEdit
	if plan.RelatedTo, err = s.toolRelated(ctx, self, "", fields["related_to"]); err != nil {
		return "", err
	}
	if err := todoread.SetRemind(&plan, a.Remind, now, loc, toolTimeLayout, parseWhen); err != nil {
		return "", err
	}
	if err := s.setTodoProject(ctx, &a.Project, &plan); err != nil {
		return "", err
	}
	if t, ok := s.openTodoLike(title, kind, plan); ok {
		return "Already there, not created again: " + s.todoLine(t, loc), nil
	}
	if kind == managerstore.KindConcern {
		t, err := s.createConcern(ctx, title, strings.TrimSpace(a.Notes), plan)
		if err != nil {
			return "", fmt.Errorf("the concern could not be saved, nothing changed: %w", err)
		}
		return "Concern recorded (it stays open until you report its outcome with todo_update state done and a report): " + s.todoLine(t, loc), nil
	}
	if ok, err := s.confirmOutbound(ctx, machine, self, "todo_create", "", title, args); err != nil || !ok {
		return todoNotAllowed(err)
	}
	t, err := s.createPlainTodo(ctx, title, strings.TrimSpace(a.Notes), plan)
	if err != nil {
		return "", fmt.Errorf("the to-do could not be saved, nothing changed: %w", err)
	}
	return "Created: " + s.todoLine(t, loc), nil
}

// toolTodoUpdate is todo_update: with state it changes the to-do's state alone (done, open or deleted; done with a report
// closes a concern), else it edits metadata and supervised scope.
func (s *Service) toolTodoUpdate(ctx context.Context, machine, self string, args json.RawMessage) (string, error) {
	fields, err := toolFields("todo_update", args)
	if err != nil {
		return "", err
	}
	// Ignore declarations sent by sessions that still hold the previous schema.
	delete(fields, "effects")
	if fieldString(fields, "phase") == "effect" {
		delete(fields, "phase")
	}
	_, report := fields["report"]
	if _, given := fields["state"]; given {
		return s.toolTodoState(ctx, machine, self, fields, args, report)
	}
	if report {
		return "", errors.New("todo_update: report goes with state done, for a concern")
	}
	t, err := s.toolTodoArg(args)
	if err != nil {
		return "", err
	}
	choice, chosen, err := s.supervisorArg(ctx, self, t, fields["supervisor"])
	if err != nil {
		return "", err
	}
	if choice == taskleader.ByAgent {
		parts := s.seatCandidates(ctx, t, s.prospectiveParts(ctx, t), nil)
		if err := s.preflightSupervisor(ctx, t, parts, nil); err != nil {
			return "", err
		}
	}
	if !chosen {
		return s.editToolTodo(ctx, machine, self, t, fields, args)
	}
	edited := ""
	if delete(fields, "supervisor"); len(fields) > 1 { // more than its id: first, so that a new part_of counts
		if edited, err = s.editToolTodo(ctx, machine, self, t, fields, args); err != nil {
			return "", err
		}
		edited += "\n"
	} else if ok, err := s.confirmOutbound(ctx, machine, self, "todo_update", "", t.Title, args); err != nil || !ok {
		return todoNotAllowed(err)
	}
	said, err := s.supervisorChosen(ctx, self, t.ID, choice)
	return edited + said, err
}

func (s *Service) editToolTodo(ctx context.Context, machine, self string, t Todo, fields map[string]json.RawMessage, args json.RawMessage) (_ string, err error) {
	now, loc := time.Now(), s.location(ctx)
	defer func() { // its own edit is no news to the reader that made it: its next todo_get folds the notes it has
		if out, ok := s.todoNow(t.ID); ok && err == nil && self != "" {
			marks, _ := s.store().(todoread.ReadStore)
			wrote := fields["notes"] != nil && strings.TrimSpace(fieldString(fields, "notes")) == strings.TrimSpace(out.Notes) // saved, not declined
			s.todoReads.Refresh(ctx, marks, s.canonical(machine)+"\x00"+self, t.ID, t.Notes, out.Supervision.SpecRevision(), out.Notes, wrote, now)
		}
	}()
	ctx = supervision.WithSpecEditor(ctx, supervision.SpecReader(supervisorOf(t), leaderRef(s.canonical(machine), self), self)) // no news to itself
	var e managerstore.TodoEdit
	for _, f := range []struct {
		name string
		raw  json.RawMessage
		set  func(string) error
	}{
		{"title", fields["title"], func(v string) error {
			v = strings.TrimSpace(v)
			if v == "" {
				return errors.New("title can't be empty")
			}
			e.Title = &v
			return nil
		}},
		{"notes", fields["notes"], func(v string) error { v = strings.TrimSpace(v); e.Notes = &v; return nil }},
		{"remind", fields["remind"], func(v string) error {
			e.SetRemind = true
			return todoread.SetRemind(&e, v, now, loc, toolTimeLayout, parseWhen)
		}},
		{"project", fields["project"], func(v string) error { return s.setTodoProject(ctx, &v, &e) }},
	} {
		v, set, err := todoread.OptionalText(f.raw, f.name)
		if err == nil && set {
			err = f.set(v)
		}
		if err != nil {
			return "", err
		}
	}
	pieces, err := pieceArgs(fields["part_of"], fields["after"])
	if err != nil {
		return "", err
	}
	if pieces.set() && t.IsConcern() {
		return "", errors.New("a concern is no piece of a request: leave part_of and after out")
	}
	links, err := s.checkPieces(ctx, t.ID, pieces)
	if err != nil {
		return "", err
	}
	e.PartOf, e.After = links.PartOf, links.After
	if e.RelatedTo, err = s.toolRelated(ctx, self, t.ID, fields["related_to"]); err != nil {
		return "", err
	}
	otherEdit := e.RelatedTo != nil || e.SetRemind || e.Project != nil || !pieces.empty()
	changed := otherEdit || e.Title != nil || e.Notes != nil
	scope, err := s.todoScopeChange(ctx, self, t, fields)
	if err != nil {
		return "", err
	}
	if !changed && scope == nil {
		return "", errors.New("nothing to change: give metadata, supervisor, related_to, done_when or checks")
	}
	if changed {
		if ok, err := s.confirmOutbound(ctx, machine, self, "todo_update", "", t.Title, args); err != nil || !ok {
			return todoNotAllowed(err)
		}
	}
	var result string
	if scope != nil {
		scope.Title, scope.Notes = e.Title, e.Notes
		var savedSpec bool
		result, savedSpec, err = s.scopeTask(ctx, t, *scope)
		if err != nil {
			return "", err
		}
		if savedSpec {
			if !otherEdit {
				out, ok := s.todoNow(t.ID)
				if !ok {
					return result, nil // it was deleted after its specification was saved
				}
				return result + "\nUpdated: " + s.todoLine(out, loc), nil
			}
			e.Title, e.Notes = nil, nil
		}
	}
	if !changed {
		return result, nil
	}
	if result != "" {
		result += "\n"
	}
	out, err := s.editTodo(ctx, t.ID, e)
	if err != nil {
		return "", fmt.Errorf("%sthe metadata could not be saved: %w", result, err)
	}
	if e.Notes != nil && out.Notes != t.Notes {
		s.mainAdvancedTask(ctx, self, t, now)
	}
	return result + "Updated: " + s.todoLine(out, loc), nil
}

// supervisorArg is todo_update's supervisor for to-do t: whom the main conversation chooses to supervise it and its parts.
func (s *Service) supervisorArg(ctx context.Context, self string, t Todo, raw json.RawMessage) (choice taskleader.Choice, given bool, err error) {
	if raw == nil {
		return "", false, nil
	}
	var v string
	if err := json.Unmarshal(raw, &v); err != nil {
		return "", false, errors.New("supervisor is agent, main or parent")
	}
	choice, err = taskleader.ReadChoice(v)
	switch {
	case err != nil:
		return "", false, err
	case !s.isMain(ctx, self):
		return "", false, errors.New("only the main conversation chooses who supervises a to-do")
	case t.DoneAt != nil:
		return "", false, fmt.Errorf("to-do %s is closed: nobody supervises it", t.ID)
	}
	return choice, true, nil
}

// supervisorChosen has choice of conversation self take effect for to-do id and its parts, and says who supervises what
// now: where what self takes over stands, and which parts stay with it.
func (s *Service) supervisorChosen(ctx context.Context, self, id string, choice taskleader.Choice) (string, error) {
	before := s.openSupervisedParts(ctx, id)
	if err := s.chooseSupervisor(ctx, id, choice, self); err != nil {
		return "", fmt.Errorf("its supervisor could not be changed: %w", err)
	}
	said, mine := prompts.SupervisorChoice{ID: id}, []Todo{}
	for _, was := range before {
		if t, ok := s.todoNow(was.ID); ok && supervisorOf(was) != self && supervisorOf(t) == self {
			mine = append(mine, t)
		}
	}
	said.Mine = s.standings(ctx, mine, false)
	cur, _ := s.todoNow(id)
	seat, chosen := s.todoNow(s.seatOf(cur))
	if !chosen {
		return prompts.RenderSupervisorChoice(said), nil
	}
	said.Agent = "waiting"
	if _, seated := todoSupervisorAgent(seat); seated {
		said.Agent = "seated"
	} else if s.autoGate().Flying(seat.ID) {
		said.Agent = "starting"
	}
	assigned := map[string]bool{}
	for _, t := range s.underSeat(ctx, seat) {
		assigned[t.ID] = true
	}
	for _, t := range s.openSupervisedParts(ctx, id) {
		if assigned[t.ID] {
			said.Count++
		} else if supervisorOf(t) == self {
			said.Kept = append(said.Kept, t.ID)
		}
	}
	return prompts.RenderSupervisorChoice(said), nil
}

// todoScopeChange decodes the scope fields and preserves the scope authority of each caller.
func (s *Service) todoScopeChange(ctx context.Context, self string, t Todo, fields map[string]json.RawMessage) (*scopeChange, error) {
	done, checks, why := fields["done_when"], fields["checks"], fieldString(fields, "why")
	if done == nil && checks == nil {
		if _, given := fields["why"]; given {
			return nil, errors.New("todo_update: why goes with done_when or checks")
		}
		return nil, nil
	}
	if why = strings.TrimSpace(why); why == "" || strings.ContainsAny(why, "\r\n") {
		return nil, errors.New("todo_update: changing done_when or checks requires why in one sentence")
	}
	if t.Supervision == nil || t.Origin == "" {
		return nil, fmt.Errorf("%s has no supervised task to update", t.ID)
	}
	c := &scopeChange{By: self, Why: why, SpecEdit: true}
	if cmp.Or(t.Supervision.Supervisor, t.Origin) != self && t.Supervision.Above != self && !s.isMain(ctx, self) {
		return nil, fmt.Errorf("task %s is supervised by another conversation: only its supervisor changes its scope", t.ID)
	}
	if done != nil {
		if err := json.Unmarshal(done, &c.DoneWhen); err != nil || len(c.DoneWhen) < 1 || len(c.DoneWhen) > criteria.MostCount {
			return nil, fmt.Errorf("done_when: give the whole list of 1 to %d criteria", criteria.MostCount)
		}
	}
	if checks != nil {
		if err := json.Unmarshal(checks, &c.Checks); err != nil || c.Checks == nil {
			return nil, errors.New("checks must be an array of check objects")
		}
	}
	return c, nil
}

// toolTodoState is todo_update with state: done, open or deleted, alone in its call; done with a report is a
// concern's report, which closes it (concerns.go).
func (s *Service) toolTodoState(ctx context.Context, machine, self string, fields map[string]json.RawMessage, args json.RawMessage, report bool) (string, error) {
	state := fieldString(fields, "state")
	if state != "done" && state != "open" && state != "deleted" {
		return "", errors.New("todo_update: state must be done, open or deleted")
	}
	for k := range fields {
		if k != "id" && k != "state" && k != "report" {
			return "", fmt.Errorf("todo_update: a state change goes alone; change %s in another call", k)
		}
	}
	if report && state != "done" {
		return "", errors.New("todo_update: report goes with state done, for a concern")
	}
	switch {
	case report:
		return s.toolConcernReport(ctx, machine, self, args) // concerns.go
	case state == "deleted":
		return s.toolTodoDelete(ctx, machine, self, args)
	}
	return s.toolTodoDone(ctx, machine, self, state == "done", args)
}

func (s *Service) toolTodoDone(ctx context.Context, machine, self string, complete bool, args json.RawMessage) (string, error) {
	t, err := s.toolTodoArg(args)
	if err != nil {
		return "", err
	}
	loc := s.location(ctx)
	if complete == (t.DoneAt != nil) {
		return "Nothing to do, it already is: " + s.todoLine(t, loc), nil
	}
	if complete && t.IsConcern() {
		return "", concernOpen(t.ID)
	}
	var guard func(Todo) error
	if complete {
		guard = func(t Todo) error {
			if t.NeedsAcceptance() {
				return fmt.Errorf("task %s is under supervision: use task_review to accept with proof per criterion, or close with outcome \"cannot\" or \"unwanted\"", t.ID)
			}
			if !s.isMain(ctx, self) && s.isRootGoal(t) {
				return fmt.Errorf("only Main can complete root goal %s", t.ID)
			}
			return nil
		}
		if err := guard(t); err != nil {
			return "", err
		}
	}
	if ok, err := s.confirmOutbound(ctx, machine, self, "todo_update", "", t.Title, args); err != nil || !ok {
		return todoNotAllowed(err)
	}
	out, err := s.editTodoGuarded(ctx, t.ID, managerstore.TodoEdit{Done: &complete}, guard)
	if err != nil {
		return "", fmt.Errorf("the change could not be saved, nothing changed: %w", err)
	}
	if complete {
		return "Completed: " + s.todoLine(out, loc), nil
	}
	return "Reopened: " + s.todoLine(out, loc), nil
}

func (s *Service) toolTodoDelete(ctx context.Context, machine, self string, args json.RawMessage) (string, error) {
	t, err := s.toolTodoArg(args)
	if err != nil {
		return "", err
	}
	if ok, err := s.confirmOutbound(ctx, machine, self, "todo_update", "", t.Title, args); err != nil || !ok {
		return todoNotAllowed(err)
	}
	if err := s.deleteTodo(ctx, t.ID); err != nil {
		if errors.Is(err, managerstore.ErrTodoNotFound) {
			return "It was already gone.", nil
		}
		return "", fmt.Errorf("the to-do could not be deleted, nothing changed: %w", err)
	}
	return fmt.Sprintf("Deleted %s %q.", t.ID, t.Title), nil
}

// todoNotAllowed is what a health conversation is told when the user did not let a change out of the space.
func todoNotAllowed(err error) (string, error) {
	if err != nil {
		return "", err
	}
	return "The user did not allow it on the phone: nothing changed.", nil
}

// ---- helpers ----

// toolTodoArg is the todo the arguments' id names, or their todo_id, as task_review and ask_escalate call it.
func (s *Service) toolTodoArg(args json.RawMessage) (Todo, error) {
	var a struct {
		ID     string `json:"id"`
		TodoID string `json:"todo_id"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return Todo{}, fmt.Errorf("arguments: %w", err)
	}
	a.ID = cmp.Or(a.ID, a.TodoID)
	t, ok := s.todoNow(strings.TrimSpace(a.ID))
	if !ok {
		return Todo{}, fmt.Errorf("no to-do %q: todo_list has their ids", a.ID)
	}
	return formatTodo(t), nil
}

// openTodoLike is an open todo with this title, kind and plan's project: a create retried (or a list of to-dos handed
// in twice) is not made twice.
func (s *Service) openTodoLike(title, kind string, plan managerstore.TodoEdit) (Todo, bool) {
	project := ""
	if plan.Project != nil {
		project = *plan.Project
	}
	todoRead := s.todos.Read()
	defer todoRead.Close()
	for _, t := range todoRead.Entries() {
		if t.DoneAt != nil || t.Kind != kind || strings.TrimSpace(t.Title) != title || t.Project != project {
			continue
		}
		if kind != managerstore.KindConcern && (t.PartOf != "" || todoHasWork(*t)) {
			continue
		}
		return formatTodo(copyTodoLocked(t)), true
	}
	return Todo{}, false
}

// todoHasAgents: agents work or worked on t (the ones the user dismissed do not count).
func todoHasAgents(t Todo) bool {
	return slices.ContainsFunc(t.Agents, func(a TodoAgent) bool { return a.DismissedAt == nil })
}

// todoHasWork: t is a task or agents work on it, so completing it closes them (tasks_close.go).
func todoHasWork(t Todo) bool {
	return t.Origin != "" || t.Supervision != nil || todoHasAgents(t)
}

// toolTimeLayout is how the tools write a moment for the model: the year and the weekday, so neither is guessed.
const toolTimeLayout = "2006-01-02 Mon 15:04"

// todoLine is one todo for the model: id, title, state, project, pieces, reminder, live workers, a stall, and who is
// responsible.
func (s *Service) todoLine(t Todo, loc *time.Location) string {
	return todoread.Line(s.todoLineData(t), loc, toolTimeLayout)
}

func (s *Service) todoLineData(t Todo) todoread.LineData {
	var kind, name string
	if t.Responsible != nil {
		kind, name = t.Responsible.Kind, t.Responsible.Name
	}
	live, known := s.supervise.stalls.Live(t.ID) // as the supervision watch found its workers, not its bindings
	return todoread.LineData{ID: t.ID, Title: t.Title, Failed: t.StartError != "", Done: t.DoneAt != nil,
		Concern: t.IsConcern(), Task: t.Origin != "" || t.Supervision != nil, Project: t.Project, Piece: pieceLine(t), Pinned: t.PinnedAt != nil,
		RemindAt: t.RemindAt, Reminded: t.RemindedAt != nil, Live: live, LiveKnown: known, Stalled: s.supervise.stalls.Words(t.ID, time.Now()),
		Starting:        pendingTodoStart(t) && s.tasks.launches.Active(t.ID),
		ResponsibleKind: kind, ResponsibleName: name}
}

func (s *Service) taskLinksText(t Todo, view assistantwire.TodoSummary, visible todo.RoomTasks) string {
	if t.PartOf == "" && view.Steps == nil && len(view.WaitingOn) == 0 && len(view.Unblocks) == 0 && view.Reason != assistantwire.TodoReasonQueued {
		return ""
	}
	parent, _ := s.todoNow(t.PartOf)
	out := prompts.TaskLinks{ParentID: parent.ID, ParentTitle: parent.Title, NextActor: view.NextActor, Phase: view.Phase}
	if steps := view.Steps; steps != nil {
		out.Steps = prompts.TaskProgress{Done: steps.Done, Total: steps.Total, Running: steps.Running, Queued: steps.Queued}
	}
	links := func(deps []assistantwire.TodoDependency) []prompts.TaskLink {
		var shown []prompts.TaskLink
		for _, dep := range deps {
			if visible.Hidden(dep.ID) {
				continue
			}
			if visible.Hidden(visible[dep.ID]) {
				dep.Parent = ""
			}
			shown = append(shown, prompts.TaskLink(dep))
		}
		return shown
	}
	out.WaitingOn, out.Unblocks = links(view.WaitingOn), links(view.Unblocks)
	return prompts.RenderTaskLinks(out)
}
