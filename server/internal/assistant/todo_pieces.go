package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistant/planwire"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo/pieces"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Links are validated again under the todo write order. The graph includes
// explicit prerequisites and implicit waits from parents to their subtasks.
type pieceEdit struct {
	PartOf *string
	After  *[]string
}

func (p pieceEdit) empty() bool { return p.PartOf == nil && p.After == nil }

// set reports whether the edit names a request or prerequisites (an edit that only clears them is not "set").
func (p pieceEdit) set() bool {
	return p.PartOf != nil && strings.TrimSpace(*p.PartOf) != "" || p.After != nil && len(*p.After) > 0
}

// pieceError is a change to part_of or after the manager refuses (checkPieces): the caller's to fix, not the store's.
type pieceError struct{ error }

func (e *pieceError) Unwrap() error { return e.error }

// checkPieces checks edit p of to-do id (id "" for a to-do not made yet, which nothing can name yet) against the to-dos
// as they are, and returns the change to write: trimmed, without repeats, nil fields left as they are. The error, a
// *pieceError, says what is wrong in words a model and a person can act on.
func (s *Service) checkPieces(ctx context.Context, id string, p pieceEdit) (managerstore.TodoEdit, error) {
	if p.empty() {
		return managerstore.TodoEdit{}, nil
	}
	book, effectiveAfter, err := s.pieceGraph(ctx)
	if err != nil {
		return managerstore.TodoEdit{}, err
	}
	return checkPieceIn(book, id, p, effectiveAfter)
}

func todoLinks(t *Todo) pieces.Links { return pieces.Links{PartOf: t.PartOf, After: t.After} }

func checkPieceIn(book map[string]*Todo, id string, p pieceEdit, effectiveAfter func(string, pieces.Links) []string) (managerstore.TodoEdit, error) {
	links, err := pieces.Check(book, todoLinks, id, pieces.Edit(p), effectiveAfter)
	if errors.Is(err, pieces.ErrNotFound) {
		err = managerstore.ErrTodoNotFound
	} else if err != nil {
		err = &pieceError{err}
	}
	return managerstore.TodoEdit{PartOf: links.PartOf, After: links.After}, err
}

// pieceGraph snapshots the stored links and resolves the plans that can keep
// review prerequisites in force after those links are edited.
func (s *Service) pieceGraph(ctx context.Context) (map[string]*Todo, func(string, pieces.Links) []string, error) {
	todoRead := s.todos.Read()
	book := make(map[string]*Todo, todoRead.Count())
	deletedGates := map[string]bool{}
	for id, t := range todoRead.Entries() {
		todo := copyTodoLocked(t)
		book[id] = &todo
		if t.PartOf != "" && todoRead.Item(t.PartOf) == nil && todoRead.HasRequestGate(t.PartOf) {
			deletedGates[t.PartOf] = true
		}
	}
	todoRead.Close()

	reviewPlans := map[string]PlanTask{}
	history := s.planHistoryOnce()
	for id, t := range book {
		if t.DoneAt != nil {
			continue
		}
		task, _, err := s.prerequisiteTask(ctx, *t, history)
		if err != nil {
			return nil, nil, err
		}
		if len(task.After) > 0 {
			reviewPlans[id] = task
		}
	}
	resolved := map[string]string{}
	return book, func(id string, link pieces.Links) []string {
		path := append([]string{link.PartOf}, pieces.Ancestors(book, todoLinks, link.PartOf)...)
		gated := slices.ContainsFunc(path, func(at string) bool {
			return book[at] != nil && book[at].RequireAcceptedAfter || deletedGates[at]
		})
		after := reviewPlans[id].prerequisites(link.After, gated)
		effective := make([]string, len(after))
		for i, dep := range after {
			if resolved[dep] == "" {
				resolved[dep] = s.resolvePrerequisite(dep)
			}
			effective[i] = resolved[dep]
		}
		return cleanIDs(effective)
	}, nil
}

func cleanIDs(ids []string) []string { return pieces.CleanIDs(ids) }

// pieceArgs reads part_of and after from a tool's or a PATCH's JSON: absent leaves them, null or "" / [] clears them.
func pieceArgs(partOf, after json.RawMessage) (pieceEdit, error) {
	var p pieceEdit
	if len(partOf) > 0 {
		var v *string
		if err := json.Unmarshal(partOf, &v); err != nil {
			return p, errors.New("part_of: a to-do id, or \"\" to clear it")
		}
		s := ""
		if v != nil {
			s = *v
		}
		p.PartOf = &s
	}
	if len(after) > 0 {
		var v []string
		if err := json.Unmarshal(after, &v); err != nil {
			return p, errors.New("after: a list of to-do ids, or [] to clear it")
		}
		if v == nil {
			v = []string{}
		}
		p.After = &v
	}
	return p, nil
}

// pieceEdit is task t's links as an edit of its to-do: what it gives, nothing for what it leaves out.
func (t PlanTask) pieceEdit() pieceEdit {
	var p pieceEdit
	if strings.TrimSpace(t.PartOf) != "" {
		partOf := t.PartOf
		p.PartOf = &partOf
	}
	if len(cleanIDs(t.After)) > 0 {
		after := slices.Clone(t.After)
		p.After = &after
	}
	return p
}

// recheckPieces is checkPieces again for edit e of to-do id (id "" for a new to-do) as it is written, with
// the Todo write order held: every earlier link write is in the book by now, and no other can land before this one. It
// returns the links to write, which may differ from e's.
func (s *Service) recheckPieces(ctx context.Context, id string, e managerstore.TodoEdit) (managerstore.TodoEdit, error) {
	p := pieceEdit{PartOf: e.PartOf, After: e.After}
	if e.RequireAcceptedAfter == nil && p.empty() {
		return managerstore.TodoEdit{}, nil
	}
	book, effectiveAfter, err := s.pieceGraph(ctx)
	if err != nil {
		return managerstore.TodoEdit{}, err
	}
	return applyPieceIn(book, id, p, e.RequireAcceptedAfter, effectiveAfter)
}

// applyPieceIn validates and applies one edit to a private graph shared by a plan or a single write.
func applyPieceIn(book map[string]*Todo, id string, p pieceEdit, gate *bool, effectiveAfter func(string, pieces.Links) []string) (managerstore.TodoEdit, error) {
	links, err := checkPieceIn(book, id, p, effectiveAfter)
	cur := book[id]
	if err != nil || cur == nil {
		return links, err
	}
	previous, enforced := cur.PartOf, cur.RequireAcceptedAfter
	if links.PartOf != nil {
		cur.PartOf = *links.PartOf
	}
	if gate != nil {
		cur.RequireAcceptedAfter = *gate
	}
	if cur.RequireAcceptedAfter && (cur.PartOf != "" || cur.IsConcern()) {
		return links, &pieceError{errRequestGateRoot}
	}
	if links.After != nil {
		cur.After = *links.After
	}
	if cur.RequireAcceptedAfter && !enforced || cur.PartOf != previous {
		// A link move or a newly enabled gate can reactivate saved prerequisites.
		for child, t := range book {
			if t.DoneAt == nil && slices.Contains(pieces.Ancestors(book, todoLinks, child), id) {
				if _, err := checkPieceIn(book, child, pieceEdit{}, effectiveAfter); err != nil {
					return links, err
				}
			}
		}
	}
	return links, nil
}

// planPieces checks proposed links in creation order against a private view, so the same
// rules see earlier batch pieces and no changes are visible on a rejected plan.
func (s *Service) planPieces(ctx context.Context, tasks []PlanTask, slots []string, parent taskParent) ([]int, []error) {
	book, effectiveAfter, err := s.pieceGraph(ctx)
	if err != nil {
		return nil, []error{err}
	}
	if parent.rootTitle != "" {
		book[parent.grandparent] = &Todo{ID: parent.grandparent, Title: parent.rootTitle}
	}
	if parent.title != "" {
		book[parent.id] = &Todo{ID: parent.id, Title: parent.title, PartOf: parent.grandparent}
		if existing := book[parent.first]; existing != nil {
			existing.PartOf = firstNonEmpty(parent.grandparent, parent.id)
		}
	}
	after := make([][]string, len(tasks))
	var problems []error
	for i := range tasks {
		tasks[i].PartOf = strings.TrimSpace(tasks[i].PartOf)
		ids, err := pieces.ResolveSlots(tasks[i].After, slots)
		problems = appendTaskError(problems, i, err)
		tasks[i].After, after[i] = ids, ids
		if tasks[i].ReuseTodo == "" {
			book[slots[i]] = &Todo{ID: slots[i], PartOf: tasks[i].PartOf}
		} else if current := book[slots[i]]; current != nil && len(ids) == 0 {
			after[i] = current.After
		}
	}
	order, cycles := pieces.Order(slots, after)
	problems = append(problems, cycles...)
	for _, i := range order {
		if tasks[i].joins {
			continue // A joining Agent leaves the task's existing links intact.
		}
		_, err := applyPieceIn(book, slots[i], tasks[i].pieceEdit(), nil, effectiveAfter)
		problems = appendTaskError(problems, i, err)
	}
	return order, problems
}

// startPieces writes task t's links on its to-do as it starts. Checked again (and once more by editTodo as it writes):
// the request may have changed since the plan was made; a link that no longer holds is left out (and logged) rather
// than failing a start the owner approved.
func (s *Service) startPieces(ctx context.Context, t PlanTask, todo Todo) (Todo, error) {
	p := t.pieceEdit()
	if p.empty() {
		return todo, nil
	}
	links, err := s.checkPieces(ctx, todo.ID, p)
	if err != nil {
		if t.PartOf != "" || t.prerequisiteGated() {
			return todo, err
		}
		s.logf("task %s: part_of/after left out: %v", todo.ID, err)
		return todo, nil
	}
	out, err := s.editTodo(ctx, todo.ID, links)
	if err != nil {
		if t.PartOf != "" || t.prerequisiteGated() {
			return todo, err
		}
		s.logf("task %s: part_of/after: %v", todo.ID, err) // a *pieceError when a write since changed the request
		return todo, nil
	}
	return out, nil
}

// pieceLine is how todoLine shows a to-do's place in a request: " (piece of todo_x, after todo_a, todo_b)"; "" for
// none.
func pieceLine(t Todo) string {
	if t.PartOf == "" {
		if len(t.After) == 0 {
			return ""
		}
		return " (after " + strings.Join(t.After, ", ") + ")"
	}
	if len(t.After) == 0 {
		return " (piece of " + t.PartOf + ")"
	}
	return " (piece of " + t.PartOf + ", after " + strings.Join(t.After, ", ") + ")"
}

func (s *Service) isRootGoal(t Todo) bool {
	return requestIDOf(&t) == "" && s.todoHasChildren(t.ID)
}

func (s *Service) todoHasChildren(id string) bool {
	todoRead := s.todos.Read()
	defer todoRead.Close()
	return todoRead.HasChildren(id)
}

// taskParent is resolved before validation. A nonempty title means the
// parent still needs to be created. first is the existing task to move into it.
type taskParent struct {
	id, title, first   string
	requestedTitle     string // a plan names a title even while its first task stays standalone
	grandparent, group string
	rootTitle          string // the root to create above an explicit topic
}

func (p taskParent) needsResolution() bool {
	return p.title != "" || p.requestedTitle != "" || p.group != ""
}

// resolveTaskGroup accepts the exact root, without the follow-up redirection used for ordinary plans.
func (s *Service) resolveTaskGroup(ctx context.Context, self string, goal taskParent, group string) (taskParent, error) {
	rootID := goal.id
	if rootID == "" {
		return taskParent{}, errors.New("group requires part_of: an open root todo_ ID or, for Main, a goal title")
	}
	group = oneLine(group)
	parent := taskParent{grandparent: rootID, group: group, requestedTitle: goal.requestedTitle, rootTitle: goal.title, first: goal.first}
	if goal.title != "" {
		parent.id, parent.title = "todo_"+randomHex(8), group
		return parent, nil
	}
	root, _ := s.todoNow(rootID)
	if root.PartOf != "" {
		return taskParent{}, fmt.Errorf("group requires an open root part_of; use %s", s.rootOf(root))
	}
	if !s.leaderOpen(root) || root.DoneBy == managerstore.DoneBySuperseded || root.IsConcern() || isAskTodo(rootID) || isOutsideDecisionTodo(rootID) {
		return taskParent{}, fmt.Errorf("group requires an open root part_of; %q is unavailable", rootID)
	}
	lead, _ := todoSupervisorAgent(root)
	if root.Origin != self && !s.ownsTodo(ctx, self, root, false) && lead.SessionID != self && !(s.isMain(ctx, self) && s.canPlanUnder(ctx, self, root)) {
		return taskParent{}, fmt.Errorf("part_of: %s is not a task this conversation opened or supervises", rootID)
	}
	read := s.todos.Read()
	defer read.Close()
	parent.id = read.OpenGroup(rootID, group, pureTaskContainer)
	if parent.id == "" {
		parent.id, parent.title = "todo_"+randomHex(8), group
	}
	return parent, nil
}

func pureTaskContainer(t Todo) bool {
	return !hasOwnWork(t) && t.PlanID == "" && !t.IsConcern() && !isAskTodo(t.ID) && !isOutsideDecisionTodo(t.ID)
}

func (s *Service) canPlanUnder(ctx context.Context, self string, t Todo) bool {
	return t.Origin == self || s.isMain(ctx, self) && (t.Origin == "" || supervisesMembers(t) || s.agentSupervised(t)) ||
		t.Supervision != nil && (t.Supervision.Supervisor == self || t.Supervision.Supervisor == s.settings(ctx).Main)
}

func (s *Service) resolveTaskParent(ctx context.Context, self, ref string, groupFollowUp bool) (taskParent, error) {
	if ref == "" {
		return taskParent{}, nil
	}
	if !strings.HasPrefix(ref, "todo_") {
		ref = oneLine(ref) // kept whole, as a task's title is (taskTitle): the screen cuts it
		todoRead := s.todos.Read()
		var match string
		for id, t := range todoRead.Entries() {
			if t.Origin == self && t.PartOf == "" && t.DoneAt == nil && !t.Cancelled() &&
				strings.EqualFold(t.Title, ref) && todoRead.HasChildren(id) && (match == "" || id < match) {
				match = id
			}
		}
		todoRead.Close()
		if match != "" {
			return taskParent{id: match}, nil
		}
		return taskParent{id: "todo_" + randomHex(8), title: ref}, nil
	}
	t, ok := s.todoNow(ref)
	if !ok {
		return taskParent{}, fmt.Errorf("part_of: no task %q (todo_list has task IDs)", ref)
	}
	if t.PartOf != "" && (len(s.ancestorsOf(t)) == pieces.MaxDepth || groupFollowUp && !s.todoHasChildren(t.ID) && !pureTaskContainer(t)) {
		t, ok = s.todoNow(t.PartOf)
		if !ok {
			return taskParent{}, fmt.Errorf("part_of: the parent of %s is missing", ref)
		}
	}
	if t.Cancelled() || t.DoneBy == managerstore.DoneBySuperseded {
		return taskParent{}, proto.RefuseWork(proto.WorkErrorTodoClosed, fmt.Errorf("part_of: %s was closed without completion; use a new parent title", t.ID))
	}
	if !s.canPlanUnder(ctx, self, t) {
		return taskParent{}, fmt.Errorf("part_of: %s is not a task this conversation opened or supervises", t.ID)
	}
	if groupFollowUp && t.PartOf == "" && !s.todoHasChildren(t.ID) && !t.IsConcern() && !isAskTodo(t.ID) && !isOutsideDecisionTodo(t.ID) && (t.PlanID != "" || t.Supervision != nil || todoHasAgents(t)) {
		if t.RequireAcceptedAfter {
			return taskParent{id: t.ID}, nil
		}
		return taskParent{id: "todo_" + randomHex(8), title: t.Title, first: t.ID}, nil
	}
	return taskParent{id: t.ID}, nil
}

// deferredParentChild looks only at plans from this conversation and follows
// their current to-do IDs. A task moved elsewhere has already been grouped.
func (s *Service) deferredParentChild(ctx context.Context, self, title string) (string, error) {
	plans, err := s.conversationPlans(ctx, self)
	if err != nil {
		return "", err
	}
	read := s.todos.Read()
	defer read.Close()
	var chosen *TaskPlan
	for _, p := range plans {
		if p.Conversation != self || p.State != planStarted || len(p.Tasks) != 1 {
			continue
		}
		task := p.Tasks[0]
		if !strings.EqualFold(task.DeferredParentTitle, title) {
			continue
		}
		t := read.Item(task.TodoID)
		if t == nil || t.Origin != self || t.PartOf != "" || t.Cancelled() ||
			t.DoneBy == managerstore.DoneBySuperseded || t.RequireAcceptedAfter || t.IsConcern() || read.HasChildren(t.ID) {
			continue
		}
		if chosen == nil || p.CreatedAt.Before(chosen.CreatedAt) || p.CreatedAt.Equal(chosen.CreatedAt) && p.ID < chosen.ID {
			chosen = p
		}
	}
	if chosen != nil {
		return chosen.Tasks[0].TodoID, nil
	}
	return "", nil
}

func (s *Service) planParent(ctx context.Context, self string, tasks []PlanTask, partOf *planwire.Parent) (taskParent, error) {
	ref := ""
	if partOf != nil {
		ref = partOf.Ref
	} else if len(tasks) > 1 {
		// Only existing prerequisites identify related work. A slot in this
		// call neither establishes nor contradicts an existing parent.
		todoRead := s.todos.Read()
		consistent := true
		for _, t := range tasks {
			for _, id := range cleanIDs(t.After) {
				if strings.HasPrefix(id, "#") {
					continue
				}
				dep := todoRead.Item(id)
				if dep == nil || dep.PartOf == "" || ref != "" && ref != dep.PartOf {
					consistent = false
					break
				}
				ref = dep.PartOf
			}
		}
		todoRead.Close()
		if !consistent {
			ref = ""
		}
	}
	grouped := partOf != nil && partOf.Group != ""
	named := ref != "" && !strings.HasPrefix(ref, "todo_")
	if grouped && named && !s.isMain(ctx, self) {
		return taskParent{}, errors.New("only Main can group by title. Use an open root todo_ ID in part_of")
	}
	parent := taskParent{id: ref}
	var err error
	if !grouped || named {
		parent, err = s.resolveTaskParent(ctx, self, ref, partOf == nil || !partOf.Legacy)
		if err != nil {
			return taskParent{}, err
		}
	}
	if named {
		parent.requestedTitle = oneLine(ref)
		if parent.title != "" {
			parent.first, err = s.deferredParentChild(ctx, self, parent.requestedTitle)
			if err != nil {
				return taskParent{}, err
			}
			if !grouped && len(tasks) == 1 && parent.first == "" {
				parent = taskParent{requestedTitle: parent.requestedTitle}
			}
		}
	}
	if grouped {
		parent, err = s.resolveTaskGroup(ctx, self, parent, partOf.Group)
		if err != nil {
			return taskParent{}, err
		}
	}
	if ref != "" {
		for i := range tasks {
			if tasks[i].ReuseTodo != "" && tasks[i].ReuseTodo == parent.first {
				return taskParent{}, errors.New("part_of names the task this plan runs on; omit part_of to keep it on its own")
			}
			tasks[i].PartOf = parent.id
		}
	}
	return parent, nil
}

func (s *Service) refreshTaskParent(ctx context.Context, self string, parent taskParent) (taskParent, error) {
	ref := parent.title
	if parent.first != "" {
		ref = parent.first
	}
	current, err := s.resolveTaskParent(ctx, self, ref, true)
	if current.title != "" && current.first == parent.first {
		current.id = parent.id
	}
	return current, err
}

func (s *Service) createTaskParent(ctx context.Context, self, project string, parent taskParent) error {
	if parent.title == "" {
		return nil
	}
	if first, ok := s.todoNow(parent.first); ok {
		project = first.Project
	}
	row := s.taskTodoRow(ctx, parent.id, parent.title, "", self, "", project)
	if _, err := s.insertTodo(ctx, row); err != nil {
		return err
	}
	if parent.first != "" {
		_, err := s.editTodoGuarded(ctx, parent.first, managerstore.TodoEdit{PartOf: &parent.id}, func(t Todo) error {
			if t.PartOf != "" || t.Cancelled() || t.DoneBy == managerstore.DoneBySuperseded ||
				parent.requestedTitle != "" && t.Origin != self {
				return managerstore.ErrTodoChanged
			}
			return nil
		})
		return err
	}
	return nil
}

func (s *Service) discardEmptyTaskParent(ctx context.Context, parent taskParent) {
	if parent.title == "" {
		return
	}
	ctx = context.WithoutCancel(ctx)
	if parent.rootTitle != "" {
		// A join or failed takeover can leave both new containers empty.
		defer s.discardEmptyTaskParent(ctx, taskParent{id: parent.grandparent, title: parent.rootTitle, first: parent.first})
		parent.first = ""
	}
	if parent.first != "" {
		_, err := s.editTodoGuarded(ctx, parent.first, managerstore.TodoEdit{PartOf: new("")}, func(t Todo) error {
			if t.PartOf != parent.id {
				return managerstore.ErrTodoChanged
			}
			todoRead := s.todos.Read()
			defer todoRead.Close()
			for id, child := range todoRead.Entries() {
				if child.PartOf == parent.id && id != parent.first {
					return managerstore.ErrTodoChanged
				}
			}
			return nil
		})
		if err != nil && !errors.Is(err, managerstore.ErrTodoChanged) {
			s.logf("task %s: restore standalone task: %v", parent.first, err)
		}
	}
	err := s.removeTodoGuarded(ctx, parent.id, func() bool { return !s.todoHasChildren(parent.id) })
	if err != nil && !errors.Is(err, managerstore.ErrTodoChanged) && !errors.Is(err, managerstore.ErrTodoNotFound) {
		s.logf("task %s: remove empty parent: %v", parent.id, err)
	}
}

func (s *Service) reopenTaskParent(ctx context.Context, id string) error {
	for _, at := range slices.Backward(pieces.Lineage(id, s.partOf)) {
		if err := s.reopenTaskContainer(ctx, at); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) reopenTaskContainer(ctx context.Context, id string) error {
	for {
		parent, ok := s.todoNow(id)
		if !ok {
			return managerstore.ErrTodoNotFound
		}
		if parent.Cancelled() || parent.DoneBy == managerstore.DoneBySuperseded {
			return proto.RefuseWork(proto.WorkErrorTodoClosed, fmt.Errorf("part_of: %s was closed without completion", id))
		}
		if parent.DoneAt == nil {
			return nil
		}
		_, err := s.editTodoGuarded(ctx, id, managerstore.TodoEdit{Done: new(false)}, func(current Todo) error {
			if current.DoneAt == nil || !current.DoneAt.Equal(*parent.DoneAt) || current.Cancelled() || current.DoneBy == managerstore.DoneBySuperseded {
				return managerstore.ErrTodoChanged
			}
			return nil
		})
		if !errors.Is(err, managerstore.ErrTodoChanged) {
			return err
		}
	}
}

func (s *Service) discardUnstartedSubtask(ctx context.Context, id string, cause error) error {
	ctx = context.WithoutCancel(ctx)
	if err := s.removeTodo(ctx, id); err != nil && !errors.Is(err, managerstore.ErrTodoNotFound) {
		cause = errors.Join(cause, fmt.Errorf("remove unstarted task %s: %w", id, err))
		s.dropAdoption(ctx, id, cause)
	}
	return cause
}

func (s *Service) taskParentReceipt(id string) string {
	if child, ok := s.todoNow(id); ok {
		if parent, ok := s.todoNow(child.PartOf); ok {
			return prompts.RenderTaskParentReceipt(parent.ID, parent.Title)
		}
		return prompts.RenderTaskParentReceipt("", "")
	}
	return ""
}
