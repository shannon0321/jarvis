package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo/projection"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The list and item use the same projection. Each view depends on the full list for rank, steps and superseded starts.
// Views use absolute times so unchanged state produces the same bytes and ETag.

// todosList is GET /api/v1/todos's answer: the rows, each with its view, and the list's counts.
type todosList struct {
	Todos  []listedTodo             `json:"todos"`
	Counts assistantwire.TodoCounts `json:"counts"`
}

// listedTodos are the to-dos as GET /api/v1/todos lists them, newest created first: each formatted, with its decision
// review, its ask while one waits (todo_ask.go) and, while open and nobody works on it, why (tasks_orphan.go); with
// briefs also what was asked and who carried it (task_brief.go), which the view does not read. Without views: viewed
// adds them. An error when the to-dos or their decision reviews cannot be read.
func (s *Service) listedTodos(ctx context.Context, briefs bool) ([]listedTodo, error) {
	return s.listedTodosOf(ctx, briefs, nil)
}

// listedTodosOf is listedTodos of the to-dos whose ids are in ids alone; nil is every to-do.
func (s *Service) listedTodosOf(ctx context.Context, briefs bool, ids map[string]bool) ([]listedTodo, error) {
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return nil, err
	}
	todoRead := s.todos.Read()
	n := todoRead.Count()
	if ids != nil {
		n = len(ids)
	}
	list := make([]listedTodo, 0, n)
	for _, t := range todoRead.Entries() {
		if ids == nil || ids[t.ID] {
			list = append(list, listedTodo{Todo: copyTodoLocked(t)})
		}
	}
	todoRead.Close()
	held := make([]*Todo, len(list))
	for i := range list {
		held[i] = &list[i].Todo
	}
	s.fillHolds(held...)
	asks := s.todoAsks(ctx) // once the todos are let go: it reads them itself
	var links briefLinks
	if briefs {
		links = s.briefLinksNow() // every lineage below is read from these, not from all the links each time
	}
	history := s.planHistoryOnce()
	settings := s.settings(ctx)
	var conditions map[string]*assistantwire.TaskConditions
	if s.conditions != nil {
		var open []string
		for i := range list {
			if list[i].DoneAt == nil {
				open = append(open, list[i].ID)
			}
		}
		conditions = s.conditions.TaskIndex(ctx, open)
	}
	for i := range list {
		piece := &list[i]
		piece.SupervisorPending = settings.Main != "" && piece.Supervision != nil &&
			piece.Supervision.Supervisor == settings.Main && s.awaitsSupervisor(ctx, piece.Todo)
		unstarted := pendingTodoStart(piece.Todo)
		if unstarted || piece.DoneAt == nil && len(piece.After) != 0 { // a closed one waits for nothing
			task, assigned, err := s.prerequisiteTask(ctx, piece.Todo, history)
			if err != nil {
				return nil, err
			}
			if task.Queue != nil || task.waitsToStart() || len(piece.After) != 0 {
				piece.PrerequisiteBlockers = append([]string{}, s.waitingOn(ctx, task)...)
				if unstarted && task.Error == "" {
					piece.LaunchState = s.tasks.launches.State(piece.ID, piece.PrerequisiteBlockers, assigned, task.Queue)
				}
				if piece.Supervision != nil && len(piece.PrerequisiteBlockers) != 0 &&
					piece.Supervision.ControlPhase != supervision.WaitingHuman {
					piece.Supervision.ControlPhase = supervision.WaitingExternal
				}
			}
		}
		piece.Todo = s.visibleTodoReferences(formatTodo(piece.Todo))
		if s.conditions != nil && piece.DoneAt == nil {
			piece.Conditions = conditions[piece.ID]
		}
		if briefs {
			list[i].Todo = s.withBriefFrom(list[i].Todo, links)
		}
		if a, ok := asks[list[i].ID]; ok {
			list[i].Ask = &a
		}
		if o, ok := s.orphanOf(list[i].ID); ok && list[i].DoneAt == nil {
			list[i].Orphaned = &o
		}
		if st, ok := s.supervise.stalls.Of(list[i].ID); ok && list[i].DoneAt == nil {
			list[i].Stalled = &st
		}
	}
	// Newest first; equal times by id, so unchanged state is the same bytes whatever order the map gave (the ETag).
	slices.SortFunc(list, func(a, b listedTodo) int {
		return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), strings.Compare(a.ID, b.ID))
	})
	return list, nil
}

// viewed gives every row of list its view at now and answers the list's projection.
func (s *Service) viewed(ctx context.Context, list []listedTodo, now time.Time) todoProjection {
	p := s.todoProjectionOf(ctx, list, now)
	for i := range list {
		list[i].View = &p.views[i]
	}
	return p
}

// todosViewed is every to-do as GET /api/v1/todos lists it, each with its view now (the views' clock,
// todo_view_push.go), and the list's projection. What each row is filed under is held against what the apps were
// told, and any that reads differently tells them again (todoViewsSeen, todoViewDiffers).
func (s *Service) todosViewed(ctx context.Context, briefs bool) ([]listedTodo, todoProjection, error) {
	gen := s.todoViewGen() // before the to-dos are read: a push from then on makes these views old
	list, err := s.listedTodos(ctx, briefs)
	if err != nil {
		return nil, todoProjection{}, err
	}
	p := s.viewed(ctx, list, s.todoViewNow())
	if s.todoViewsSeen(gen, p, nil) {
		s.todoViewDiffers()
	}
	return list, p, nil
}

// todoItem is GET /api/v1/todos/{id}'s answer: the to-do's row and its supervision log.
type todoItem struct {
	Todo json.RawMessage `json:"todo"`
	assistantwire.TodoItemDetail
}

// expandParkLinkedLocked adds any to-do sharing an active or linked worker with a parked-interaction to-do in ids,
// plus its goal closure, so routeLinkedInteractions matches the full list.
func expandParkLinkedLocked(todoRead todo.Inventory, ids map[string]bool) map[string]bool {
	if len(ids) == 0 {
		return ids
	}
	var shared map[[2]string]bool
	for id := range ids {
		t := todoRead.Item(id)
		if t == nil || !hasParkInteractionLink(t.Supervision) {
			continue
		}
		for _, a := range t.Agents {
			if a.DismissedAt != nil || a.StartError != "" {
				continue
			}
			if shared == nil {
				shared = map[[2]string]bool{}
			}
			shared[[2]string{a.MachineID, a.SessionID}] = true
		}
	}
	if len(shared) == 0 {
		return ids
	}
	var extra map[string]bool
	for id, t := range todoRead.Entries() {
		if ids[id] {
			continue
		}
		linked := hasParkInteractionLink(t.Supervision)
		for _, a := range t.Agents {
			if a.DismissedAt != nil || a.StartError != "" || a.ReleasedAt != nil && !linked {
				continue
			}
			if shared[[2]string{a.MachineID, a.SessionID}] {
				if extra == nil {
					extra = map[string]bool{}
				}
				extra[id] = true
				break
			}
		}
	}
	if len(extra) == 0 {
		return ids
	}
	for id := range todosAround(todoRead, extra) {
		ids[id] = true
	}
	return ids
}

// todosViewedOf works out the listed rows and views for the subset ids alone (nil: every to-do), matching the full
// list's views including superseded failed starts.
func (s *Service) todosViewedOf(ctx context.Context, briefs bool, ids map[string]bool) ([]listedTodo, todoProjection, error) {
	list, err := s.listedTodosOf(ctx, briefs, ids)
	if err != nil {
		return nil, todoProjection{}, err
	}
	facts := s.todoFactsOf(ctx, list)
	if ids != nil {
		for i := range list {
			if list[i].StartError != "" {
				superseded := s.todoSuperseded()
				for j := range facts {
					facts[j].Superseded = superseded[facts[j].ID]
				}
				break
			}
		}
	}
	p := todoProjection{facts: facts, views: projection.Views(facts, s.todoViewNow())}
	for i := range list {
		list[i].View = &p.views[i]
	}
	return list, p, nil
}

// viewedTodoRuns returns the to-do's row and the sessions read by its view for the action projection, projecting only
// id and what its view depends on (its goal tree and any shared-worker park peers).
func (s *Service) viewedTodoRuns(ctx context.Context, id string) (listedTodo, []proto.Session, bool, error) {
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return listedTodo{}, nil, false, err
	}
	todoRead := s.todos.Read()
	if todoRead.Item(id) == nil {
		todoRead.Close()
		return listedTodo{}, nil, false, nil
	}
	ids := expandParkLinkedLocked(todoRead, todosAround(todoRead, map[string]bool{id: true}))
	todoRead.Close()
	list, p, err := s.todosViewedOf(ctx, false, ids)
	if err != nil {
		return listedTodo{}, nil, false, err
	}
	for i, t := range list {
		if t.ID == id {
			t.Todo = s.withBrief(t.Todo) // as withBriefFrom gives it in the list
			return t, p.facts[i].Sessions, true, nil
		}
	}
	return listedTodo{}, nil, false, nil
}

// todoActionView applies request-specific permission after the shared lifecycle projection.
func todoActionView(t *listedTodo, canWrite bool, sessions []proto.Session) {
	if t.View == nil {
		return
	}
	facts := projection.ActionFacts{
		CanWrite: canWrite, Plain: plainTodoCompletion(t.Todo), Unassigned: !slices.ContainsFunc(t.Agents, func(a TodoAgent) bool { return a.DismissedAt == nil }) && t.Responsible == nil && !isAskTodo(t.ID) && !strings.HasPrefix(t.ID, "todo_od_"),
		Orphaned: t.Orphaned != nil, ExpiredQuestion: t.Ask != nil && len(t.Ask.Questions) > 0,
		RequiresConfirm: t.Ask != nil && t.Ask.Default == defaultNever,
		Revision:        t.UpdatedAt.UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano),
	}
	if o := t.Orphaned; o != nil {
		facts.Unavailable = "original_session_unavailable"
		if o.Reason == orphanOffline {
			facts.Unavailable = "original_machine_offline"
		}
		for _, row := range sessions {
			if o.Reason != orphanOffline && !row.Archived && row.MachineID == o.machine && row.SessionID == o.session && row.Capabilities != nil &&
				row.Capabilities.DelegatedResume && row.Capabilities.StopCause != proto.StopUnknown && row.Capabilities.StopCause.AllowsDelegatedResume() {
				facts.Resume = &assistantwire.TodoAction{ID: "resume", Kind: "resume_bound_agent", MachineID: row.MachineID, SessionID: row.SessionID}
				facts.Unavailable = ""
				break
			}
		}
	}
	view := *t.View
	if !canWrite {
		view.SupervisingConversation = nil
	}
	view.ActionPolicyVersion = 1
	projection.AddActions(&view, facts)
	t.View = &view
}

func plainTodoCompletion(t Todo) bool {
	return t.DoneAt == nil && t.PlanID == "" && !t.NeedsAcceptance() && !t.IsConcern() &&
		!isAskTodo(t.ID) && !strings.HasPrefix(t.ID, "todo_od_")
}

func (s *Service) todoViewRoutes() {
	// GET /api/v1/todos/{id}: one to-do as GET /api/v1/todos lists it, with its supervision log.
	// An unknown or hidden id answers 404 todo_not_found (todoScoped).
	s.handle("GET /api/v1/todos/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if err := s.ensureTodosLoaded(r.Context()); err != nil {
			apierr.Write(w, http.StatusServiceUnavailable, errTodosUnavailable)
			return
		}
		todoRead := s.todos.Read()
		_, known := todoRead.Find(id)
		todoRead.Close()
		if !known { // before the whole list's pass, which only a known id needs
			apierr.WriteCode(w, http.StatusNotFound, "todo_not_found", i18n.Err("assistant-todos.not_found"))
			return
		}
		t, sessions, found, err := s.viewedTodoRuns(r.Context(), id)
		switch {
		case err != nil:
			apierr.Write(w, http.StatusServiceUnavailable, errTodosUnavailable)
		case !found: // deleted meanwhile
			apierr.WriteCode(w, http.StatusNotFound, "todo_not_found", i18n.Err("assistant-todos.not_found"))
		default:
			todoActionView(&t, fullRole(r), sessions)
			if fullRole(r) && isAskTodo(id) && t.DoneAt != nil {
				if a, ok := s.askTodoOf(r.Context(), id); ok {
					t.AnswerStatus = a.answerStatus()
				}
			}
			raw, err := json.Marshal(t)
			if err != nil {
				apierr.Write(w, http.StatusInternalServerError, err)
				return
			}
			var conversation func(string) *assistantwire.TodoConversationRef
			if fullRole(r) {
				conversation = s.supervisionConversations(r.Context(), s.settings(r.Context()).Main)
			}
			detail := assistantwire.TodoItemDetail{Supervision: s.supervisionLog(t.Todo, conversation)}
			apierr.WriteJSON(w, todoItem{Todo: raw, TodoItemDetail: detail})
		}
	})
}
