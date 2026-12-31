package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/agentnaming"
	"github.com/shannon0321/jarvis/server/internal/assistant/responsible"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/compat"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistant/decisions"
	"github.com/shannon0321/jarvis/server/internal/assistant/repository"
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms/roomagent"
	"github.com/shannon0321/jarvis/server/internal/assistant/rowsync"
	"github.com/shannon0321/jarvis/server/internal/assistant/taskleader"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo/media"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo/pieces"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo/projection"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo/related"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo/rows"
	"github.com/shannon0321/jarvis/server/internal/assistant/uplink"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/bus"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// The todos: something to do, handed to one or more agents; a task the assistant hands out is a todo
// whose origin is the conversation (tasks.go). They are the assistant's: it keeps them (the hub's Postgres tables
// todos, todo_spaces, todo_agents, todo_decisions, as they were) and answers the apps' /api/v1/todos… routes, which the
// hub relays. The hub shows what the assistant reports of them (TodoReport, in the snapshot: the todo each agent works
// for, the quiet agents). What follows from the machines' session lists — agents joining the todo of their workspace or
// of the agent that spawned them, the herdr marks, the agents' titles — is todo_sessions.go's, on sessions.changed.

type TodoSpace = todo.TodoSpace

type TodoAgent = todo.TodoAgent

// TodoResponsible is the external responsible party of a to-do (package responsible).
type TodoResponsible = managerstore.TodoResponsible

type Todo = todo.Todo

// todoStore is what the todos keep in the database (internal/db). A Store without it (the unit tests' memStore) keeps
// them in memory only, as with no store at all.
type todoStore interface {
	ListTodos(ctx context.Context) ([]managerstore.TodoRow, error)
	ListAllTodoSpaces(ctx context.Context) ([]managerstore.TodoSpaceRow, error)
	ListAllTodoAgents(ctx context.Context) ([]managerstore.TodoAgentRow, error)
	CreateTodo(ctx context.Context, t managerstore.TodoRow) error
	CloseTodo(ctx context.Context, id string, c managerstore.Close, at time.Time) (*managerstore.TodoRow, bool, error)
	EditTodo(ctx context.Context, id string, e managerstore.TodoEdit, updatedAt time.Time) (*managerstore.TodoRow, error)
	PutTodoScope(ctx context.Context, row managerstore.TodoSupervisionRow, edit managerstore.TodoScopeEdit) error
	SeeTodo(ctx context.Context, id string, at *time.Time) (*managerstore.TodoRow, error)
	ClaimTodoReminder(ctx context.Context, id string, remindAt, now time.Time) (bool, error)
	RetitleTodo(ctx context.Context, id, from, to string, at time.Time) (*managerstore.TodoRow, bool, error)
	FailTodo(ctx context.Context, id, startError string, at time.Time) (*managerstore.TodoRow, error)
	DeleteTodo(ctx context.Context, id string) error
	LinkTodoSpace(ctx context.Context, todoID, machineID, space string, linkedAt time.Time, keep managerstore.KeptLinks) (string, error)
	UnlinkTodoSpace(ctx context.Context, todoID, machineID, space string, keep managerstore.KeptLinks) error
	RenameTodoSpace(ctx context.Context, machineID, oldSpace, newSpace string, keep managerstore.KeptLinks) (bool, error)
	AttachUnassignedTodoAgent(ctx context.Context, todoID, machineID, sessionID, title, cwd, agent string, linkedAt time.Time) (bool, error)
	LinkTodoAgentWithSource(ctx context.Context, todoID, machineID, sessionID, title, cwd, agent, startError, source, via string, linkedAt time.Time) ([]string, error)
	LinkTodoAgentOfDoneTask(ctx context.Context, todoID, machineID, sessionID, title, cwd, agent, startError, source, via string, linkedAt time.Time) ([]string, error)
	AutoLinkUnlinkedTodoAgent(ctx context.Context, todoID, machineID, sessionID, title, cwd, agent, startError, source, via string, linkedAt time.Time) (bool, []string, error)
	UnlinkTodoAgent(ctx context.Context, todoID, machineID, sessionID string) error
	UpdateTodoAgentSnapshot(ctx context.Context, machineID, sessionID, title, startError string) error
	ListTodoDecisions(ctx context.Context, todoID string, all bool) ([]managerstore.TodoDecisionRow, error)
	InsertTodoDecision(ctx context.Context, r managerstore.TodoDecisionRow) (bool, error)
	TodoDecisionExists(ctx context.Context, todoID, id string) (bool, error)
	TodoOutcomeRecorded(ctx context.Context, todoID, key string) (bool, error)
	CommitTodoOutcome(ctx context.Context, todoID, key string, rows []managerstore.TodoDecisionRow) ([]managerstore.TodoDecisionRow, error)
	CommitTodoAnswer(ctx context.Context, id string, decisions []managerstore.TodoDecisionRow, settings map[string]any, c managerstore.Close, at time.Time) (*managerstore.TodoRow, []managerstore.TodoDecisionRow, error)
	SetTodoDecisionSupersedes(ctx context.Context, todoID, id, supersedesID string, at time.Time) (*managerstore.TodoDecisionRow, error)
	ReportConcern(ctx context.Context, r managerstore.TodoDecisionRow, c managerstore.Close) (*managerstore.TodoRow, bool, error)
	ListTodoThreads(ctx context.Context) (map[string]managerstore.TodoThread, error)
	SetTodoThread(ctx context.Context, todoID string, th managerstore.TodoThread, at time.Time) error
	ClearTodoThread(ctx context.Context, todoID string, at time.Time) (bool, error)
	ListTodoSources(ctx context.Context) (map[string]managerstore.TodoSource, error)
	SetTodoSource(ctx context.Context, todoID string, src managerstore.TodoSource) error
	StopTodoSourceReport(ctx context.Context, todoID string, at time.Time) (bool, error)
	PlanTodoSourceReport(ctx context.Context, todoID, text string, due time.Time, fullReply bool, doneAt *time.Time) (bool, error)
	ClaimTodoSourceReport(ctx context.Context, todoID string, now time.Time, maxAttempts int) (int, string, bool, bool, error)
	ReleaseTodoSourceReport(ctx context.Context, todoID string) error
	ClearTodoSourcePlan(ctx context.Context, todoID string) (bool, error)
}

// The database keeps them: a Store that is it but lacked one of these would keep them in memory only.
var _ todoStore = (*managerstore.Store)(nil)

// todoDB is the store the todos are in; nil: they live in memory only.
func (s *Service) todoDB() todoStore { return storeOf[todoStore](s)() }

// todoRuntime joins the Todo inventory with assistant event and scheduling state.
type todoRuntime struct {
	rows rows.History
	todo.Book

	tokensMu sync.Mutex
	tokens   map[string]*tokenSync // by machine (todo_sessions.go)
	linked   map[[2]string]string  // the links the marks were last synced for: todo id and title, by agent

	closeoutNow func() time.Time // the closeout rules' clock in tests (todo_parent_closeout.go)
}

func spaceKey(machineID, space string) string { return todo.SpaceKey(machineID, space) }

// sessionSpaceKey computes the unified space key string for a session.
func sessionSpaceKey(machineID string, c proto.Session) string {
	space := c.SpaceName
	if space == "" {
		space = c.SpaceID
	}
	return spaceKey(machineID, space)
}

// ensureTodosLoaded reads the todos from the store the first time; an error says why they can't be read.
func (s *Service) ensureTodosLoaded(ctx context.Context) error {
	loaded, err := s.loadTodoInventory(ctx)
	if loaded {
		s.finishTodoLoad(ctx)
	}
	return err
}

func (s *Service) finishTodoLoad(ctx context.Context) {
	s.rehomeSupervisedTodos(ctx)
	s.restoreSupervisePending(ctx)
	s.restoreReworkQuestions(ctx)
	s.settleLegacyReviews(ctx)
	s.syncLinkedTodoTokens()
}

// settleLegacyReviews stores, once, the review states of older builds as LegacyState loaded them, and tells each open
// to-do's supervisor to look at it: nothing else would, since what it waited for no longer exists.
func (s *Service) settleLegacyReviews(ctx context.Context) {
	b := &s.supervise
	b.mu.Lock()
	ids := b.legacyReviews
	b.legacyReviews = nil
	b.mu.Unlock()
	for _, id := range ids {
		if err := s.withdrawVerify(ctx, id); err != nil {
			s.logf("task %s: withdraw its old verification: %v", id, err)
		}
		v, _, err := s.updateSupervision(ctx, id, func(*Supervision) bool { return true })
		if err != nil {
			s.logf("task %s: store its review state: %v", id, err)
		} else if t, ok := s.todoNow(id); ok && t.DoneAt == nil {
			s.signal(superviseSignal{Todo: id, Kind: sigWorkerStopped, Key: "legacy-review@" + checkKey(v.UpdatedAt)})
		}
	}
}

// loadTodoInventory reads durable state without publishing session lists.
func (s *Service) loadTodoInventory(ctx context.Context) (bool, error) {
	if s.todos.Loaded() {
		return false, nil
	}
	w := s.todos.Edit()
	defer w.Close()
	if w.Loaded() {
		return false, nil
	}
	st := s.todoDB()
	restored, err := w.ReadDurableInventory(ctx, st)
	if err != nil {
		return false, err
	}
	if st != nil {
		if sst, ok := st.(supervisionStore); ok {
			rows, err := sst.ListTodoSupervision(ctx)
			if err != nil {
				return false, err
			}
			for _, row := range rows {
				if t := restored.Item(row.TodoID); t != nil {
					if t.LoadLedger(supervisionFromRow(row)) {
						s.supervise.mu.Lock()
						s.supervise.legacyReviews = append(s.supervise.legacyReviews, t.ID)
						s.supervise.mu.Unlock()
					}
				}
			}
		}
		if err := s.loadTaskBriefs(ctx); err != nil {
			return false, err
		}
		if err := restored.ReadThreadSources(ctx, st); err != nil {
			return false, err
		}
		for id, stage := range s.todoStages(ctx) {
			if t := restored.Item(id); t != nil {
				t.Stage, t.PRURL, t.PRs, t.StageKind, t.Delivery, t.StageVerified, t.Check = stage.Stage, stage.PR, stage.PRs, stage.Kind, stage.Delivery, stage.Verified, stage.Check
				t.PRStatus, t.OtherPRs = stage.PRStatus, stage.otherPRFacts()
			}
		}
	}
	w.PublishRestoration(restored)
	s.todoMarksBaseline(w.Inventory)
	return true, nil
}

// todosLoaded reports whether the durable inventory has been read.
func (s *Service) todosLoaded() bool { return s.todos.Loaded() }

// todosChanged tells the apps to read the todos again ({"type":"todos"}), once the rest of the write is in
// (todosPushSoon).
func (s *Service) todosChanged(ctx context.Context) {
	s.todosPushSoon()
	s.todoChangedSoon()
	s.todoReminders.Wake()
	s.interruptsSoon() // an interrupted receipt of it may read cancelled, rerouted or done now (interruptions.go)
}

// todosSettle is how long a {"type":"todos"} waits for the rest of its write. One step of a task writes its to-do from
// several places a few milliseconds apart (the to-do, its report, its check, its supervision, its leader), and every
// event makes every app read the whole list again (#5995): they go out as one.
const todosSettle = 100 * time.Millisecond

// todosPush is the {"type":"todos"} waiting for todosSettle.
type todosPush struct {
	mu      sync.Mutex
	armed   bool
	sending int                             // armed or going out: tests wait for none before they count events
	after   func(d time.Duration, f func()) // tests replace the timer
}

// todosPushSoon sends the apps {"type":"todos"} todosSettle from now, unless one is waiting already. It stops waiting
// before it is sent: a change made from then on, even while it goes out, sends another, so the last read of every
// change starts after it.
func (s *Service) todosPushSoon() {
	p := &s.tpush
	p.mu.Lock()
	if p.armed {
		p.mu.Unlock()
		return
	}
	p.armed = true
	p.sending++
	after := p.after
	p.mu.Unlock()
	send := func() {
		p.mu.Lock()
		p.armed = false
		p.mu.Unlock()
		s.todoViewPushed() // every app reads the list again from here (todo_view_push.go)
		s.rows.Changed(assistantwire.RowsKinds...)
		s.roomAgent.TodosChanged() // the cards of the shared chats' tasks follow their to-dos
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		s.event(ctx, map[string]any{"type": "todos"})
		p.mu.Lock()
		p.sending--
		p.mu.Unlock()
	}
	if after != nil {
		after(todosSettle, send)
		return
	}
	time.AfterFunc(todosSettle, send)
}

// linksChanged: which todo an agent works for changed (or a todo's title, or whether it is done): the hub is told
// (the snapshot's TodoReport: it pushes the session lists that look different now) and the herdr marks follow.
func (s *Service) linksChanged(ctx context.Context) {
	s.taskPlanApproval()
	s.publish(context.WithoutCancel(ctx))
	s.syncLinkedTodoTokens()
}

func (s *Service) leaderLinksChanged(ctx context.Context, leader bool) {
	if leader {
		s.mcpChanges.notifyLeaders()
	}
	s.linksChanged(ctx)
}

// quietTask: a task opened now from conversation origin is quiet (#1731): it comes from the main conversation while
// the user wants those told only there (its own settings: the main conversation, main_tasks_quiet), or from a
// reporting conversation (#3192, reporters.go). The one place this is decided.
func (s *Service) quietTask(ctx context.Context, origin string) bool {
	if origin == "" {
		return false
	}
	if _, ok := s.reporterOf(ctx, origin); ok {
		return true
	}
	return s.settings(ctx).Main == origin && s.mainTasksQuiet(ctx)
}

// removeTodo deletes todo id from the store and from memory (its agents' and spaces' links with it) and tells the
// apps; managerstore.ErrTodoNotFound when it is not there. The DELETE route and the code that must take back a todo it just
// made (a topic that turned out to be taken, feishu_thread_open.go) both go through it.
func (s *Service) removeTodo(ctx context.Context, id string) error {
	return s.removeTodoGuarded(ctx, id, nil)
}

func (s *Service) removeTodoGuarded(ctx context.Context, id string, allow func() bool) error {
	finishTodoWrite := s.todos.BeginWrite()
	if allow != nil && !allow() {
		finishTodoWrite()
		return managerstore.ErrTodoChanged
	}
	if st := s.todoDB(); st != nil {
		if err := st.DeleteTodo(ctx, id); err != nil {
			finishTodoWrite()
			return err
		}
	}

	leaderGone, room := false, ""
	todoEdit := s.todos.Edit()
	if cur, hadSupervisor := todoEdit.Retire(id); cur != nil {
		leaderGone, room = hadSupervisor, cur.RoomID
		s.todoGone(cur)
		todoEdit.Delete(id)
	}
	todoEdit.Close()
	finishTodoWrite()

	if room != "" {
		s.roomAgent.CardGone(room, id)
	}
	s.leaderLinksChanged(ctx, leaderGone)
	s.todosChanged(ctx)
	return nil
}

// createTodo makes a todo (origin and planID set when a plan from an assistant conversation opens it as a task) and
// tells the apps.
func (s *Service) createTodo(ctx context.Context, title, notes, origin, planID string) (Todo, error) {
	return s.newTodo(ctx, title, notes, origin, planID, s.quietTask(ctx, origin))
}

func (s *Service) taskTodoRow(ctx context.Context, id, title, notes, origin, planID, project string) managerstore.TodoRow {
	now := time.Now().UTC()
	return managerstore.TodoRow{ID: id, Title: title, Notes: notes, CreatedAt: now, UpdatedAt: now,
		Origin: origin, PlanID: planID, Quiet: s.quietTask(ctx, origin), Project: project}
}

// newTodo is createTodo, quiet or not as given.
func (s *Service) newTodo(ctx context.Context, title, notes, origin, planID string, quiet bool) (Todo, error) {
	return s.newTodoAs(ctx, "todo_"+randomHex(8), title, notes, origin, planID, quiet)
}

// newTodoAs is newTodo with the id given (a question's to-do has its card's, ask_todo.go).
func (s *Service) newTodoAs(ctx context.Context, id, title, notes, origin, planID string, quiet bool) (Todo, error) {
	now := time.Now().UTC()
	return s.insertTodo(ctx, managerstore.TodoRow{ID: id, Title: title, Notes: notes, CreatedAt: now, UpdatedAt: now, Origin: origin, PlanID: planID,
		Quiet: quiet})
}

// insertTodo stores todo row, puts it in memory and tells the apps.
func (s *Service) insertTodo(ctx context.Context, row managerstore.TodoRow, bindings ...*repository.CreateBindings) (Todo, error) {
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return Todo{}, err
	}
	var out Todo
	var err error
	if row.PartOf != "" || len(row.After) > 0 || len(row.RelatedIDs) > 0 {
		out, err = s.insertPiece(ctx, row, bindings...)
	} else {
		out, err = s.putNewTodo(ctx, row, bindings...)
	}
	if err != nil {
		return Todo{}, err
	}
	s.todosChanged(ctx)
	return out, nil
}

// insertPiece is putNewTodo for a piece of a request: its links checked again and the row stored with the Todo write order
// held, as editTodo writes them (todo_pieces.go).
func (s *Service) insertPiece(ctx context.Context, row managerstore.TodoRow, bindings ...*repository.CreateBindings) (Todo, error) {
	if f := s.pieceWriteHook; f != nil {
		f(row.ID)
	}
	finishTodoWrite := s.todos.BeginWrite()
	defer finishTodoWrite()
	e, err := s.recheckPieces(ctx, "", managerstore.TodoEdit{PartOf: &row.PartOf, After: &row.After})
	if err != nil {
		return Todo{}, err
	}
	row.PartOf, row.After = *e.PartOf, *e.After
	if row.RelatedIDs, err = s.resolveRelated(row.ID, row.RelatedIDs, nil); err != nil {
		return Todo{}, err
	}
	return s.putNewTodo(ctx, row, bindings...)
}

// putNewTodo is insertTodo's store write and memory, without telling anyone.
func (s *Service) putNewTodo(ctx context.Context, row managerstore.TodoRow, bindings ...*repository.CreateBindings) (Todo, error) {
	if len(bindings) > 0 && bindings[0] != nil {
		st, ok := s.store().(todoRepositoryStore)
		if !ok {
			return Todo{}, repository.Problem("store_unavailable")
		}
		if err := st.CreateTodoWithRepositories(ctx, row, *bindings[0]); err != nil {
			return Todo{}, err
		}
	} else if st := s.todoDB(); st != nil {
		if err := st.CreateTodo(ctx, row); err != nil {
			return Todo{}, err
		}
	}
	todoEdit := s.todos.Edit()
	out := formatTodo(todoEdit.InsertRow(row))
	todoEdit.Close()
	return out, nil
}

func (s *Service) resolveRelated(id string, ids, slots []string) ([]string, error) {
	todoRead := s.todos.Read()
	defer todoRead.Close()
	var resolveSlot func(string) (string, error)
	if len(slots) != 0 {
		resolveSlot = func(ref string) (string, error) {
			return pieces.ResolveSlot(ref, slots)
		}
	}
	return related.Resolve(id, ids, func(peer string) bool { return todoRead.Item(peer) != nil }, resolveSlot)
}

func (s *Service) relatedTodoIDs(id string) []string {
	todoRead := s.todos.Read()
	defer todoRead.Close()
	return related.Reachable(id, func(peer string) []string {
		if t := todoRead.Item(peer); t != nil {
			return t.RelatedIDs
		}
		return nil
	})
}

var copyTodoLocked = todo.Snapshot

// formatTodo is a todo as the apps get it: no dismissed agents, the active ones first (newest link first), then those
// that worked for it (latest released first).
func formatTodo(t Todo) Todo {
	out := t
	out.Delivery = currentDelivery(t)
	out.StageDone = stageDone(t) // before the wire's done_by hides a cancellation
	if out.Source != nil && out.Source.ReportFullReply {
		source := *out.Source
		source.ReportText = "" // the delivery payload is not part of the to-do list
		out.Source = &source
	}
	// Existing clients use review for cancellation labels and reasons. Keep that wire value; Cancelled covers both the
	// stored marker and legacy review rows whose supervision verdict records the cancellation (#5732).
	if out.Cancelled() {
		// Cancellation is stored as a closed row. Derive its independent outcome at the API boundary so every client,
		// including one without a supervision ledger, can keep it out of Completed (#5732).
		if out.CancelledAt == nil {
			out.CancelledAt = out.DoneAt
		}
		if out.CancelledReason == "" {
			out.CancelledReason = out.DoneReason
			if out.Supervision != nil {
				for i := len(out.Supervision.Reviews) - 1; i >= 0; i-- {
					if r := out.Supervision.Reviews[i]; r.Verdict == reviewCancelled && r.Note != "" {
						out.CancelledReason = r.Note
						break
					}
				}
			}
		}
		out.DoneBy = managerstore.DoneByReview
	}
	if out.Spaces == nil {
		out.Spaces = []TodoSpace{}
	}
	out.Agents = make([]TodoAgent, 0, len(t.Agents))
	var curr, past []TodoAgent
	for _, a := range t.Agents {
		// Dismissed rows are not returned by the API (#762)
		if a.DismissedAt != nil {
			continue
		}
		a.Title = agentnaming.Name(a.Title) // rows of before kept the beginning of a prompt, and named a part after it
		if part := a.Assignment; part != nil && agentnaming.Opening(part.Title) {
			a.Assignment = part.Clone()
			a.Assignment.Title = agentnaming.Name(part.Title)
		}
		if a.ReleasedAt == nil {
			curr = append(curr, a)
		} else {
			past = append(past, a)
		}
	}
	sort.Slice(curr, func(i, j int) bool {
		return curr[i].LinkedAt.After(curr[j].LinkedAt)
	})
	sort.Slice(past, func(i, j int) bool {
		if past[i].ReleasedAt != nil && past[j].ReleasedAt != nil {
			return past[i].ReleasedAt.After(*past[j].ReleasedAt)
		}
		return false
	})
	out.Agents = append(out.Agents, curr...)
	out.Agents = append(out.Agents, past...)
	if out.Supervision != nil {
		v := *out.Supervision
		v.ControlPhase = v.ControlPhaseFor(out)
		v.ExecutionPauses = v.Control.Pauses()
		out.Supervision = &v
	}
	return out
}

// ---- reading them ----

// todo is todo id; an error when the todos can't be read.
func (s *Service) todo(ctx context.Context, id string) (Todo, bool, error) {
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return Todo{}, false, err
	}
	t, ok := s.todoNow(id)
	return t, ok, nil
}

// todoNow is a copy of todo id as it is now.
func (s *Service) todoNow(id string) (Todo, bool) {
	t, ok := s.todos.Snapshot(id)
	s.fillHolds(&t)
	return t, ok
}

// todosOf are the todos opened from conversation ("*": from any) as tasks; none when they can't be read. A question's
// to-do (ask_todo.go) has its own row in the briefing. The skip also covers older rows that still carry an origin.
func (s *Service) todosOf(ctx context.Context, conversation string) []Todo {
	return s.todosWhere(ctx, conversation, nil)
}

// todosWhere copies matching to-dos. "*" includes owner-created work with a supervisor or a review ledger.
// keep reads the to-do under the to-dos' lock without changing it.
func (s *Service) todosWhere(ctx context.Context, conversation string, keep func(*Todo) bool) []Todo {
	if s.ensureTodosLoaded(ctx) != nil {
		return nil
	}
	todoRead := s.todos.Read()
	list := []Todo{}
	for _, t := range todoRead.Entries() {
		if isAskTodo(t.ID) {
			continue
		}
		inConversation := t.Origin == conversation
		if conversation == "*" {
			_, seated := todoSupervisorAgent(*t)
			inConversation = t.Origin != "" || t.Supervision != nil || seated
		}
		if inConversation && (keep == nil || keep(t)) {
			list = append(list, copyTodoLocked(t))
		}
	}
	todoRead.Close()
	s.fillTodoHolds(list)
	return list
}

func (s *Service) fillTodoHolds(list []Todo) {
	held := make([]*Todo, len(list))
	for i := range list {
		held[i] = &list[i]
	}
	s.fillHolds(held...)
}

// todoView is todo id as the apps get it.
func (s *Service) todoView(ctx context.Context, id string) (json.RawMessage, error) {
	t, ok, err := s.todo(ctx, id)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, managerstore.ErrTodoNotFound
	}
	return json.Marshal(s.withBrief(formatTodo(t)))
}

func (s *Service) taskOf(ctx context.Context, mid, sid string) (Todo, bool) {
	if s.ensureTodosLoaded(ctx) != nil {
		return Todo{}, false
	}
	todoRead := s.todos.Read()
	defer todoRead.Close()
	id, ok := todoRead.FindActiveOwner([2]string{mid, sid})
	if !ok {
		return Todo{}, false
	}
	t := todoRead.Item(id)
	if t == nil || t.Origin == "" && t.Supervision == nil || t.DoneAt != nil {
		return Todo{}, false
	}
	return copyTodoLocked(t), true
}

// completedTodo reports whether mid/sid still belongs to a completed todo and no open one. Unlike closedTaskOf,
// manual todos and user completions count too: a new turn alone does not authorize automatic follow-ups.
func (s *Service) completedTodo(ctx context.Context, mid, sid string) (bool, error) {
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return false, err
	}
	todoRead := s.todos.Read()
	defer todoRead.Close()
	if _, open := todoRead.FindActiveOwner([2]string{mid, sid}); open {
		return false, nil
	}
	for _, t := range todoRead.Entries() {
		if t.DoneAt == nil {
			continue
		}
		for _, a := range t.Agents {
			if a.MachineID == mid && a.SessionID == sid && a.ReleasedAt == nil && a.DismissedAt == nil {
				return true, nil
			}
		}
	}
	return false, nil
}

// closedTaskOf is the task the hub closed (judged done, or accepted by its supervisor) the agent mid/sid still belongs
// to: linked, neither released nor dismissed, and working for no open todo since; the one closed last when there are
// several (#5892). Cancelled tasks and ones the user closed stay theirs to reopen, even when an agent starts work.
func (s *Service) closedTaskOf(ctx context.Context, mid, sid string) (Todo, bool) {
	if s.ensureTodosLoaded(ctx) != nil {
		return Todo{}, false
	}
	todoRead := s.todos.Read()
	defer todoRead.Close()
	if _, open := todoRead.FindActiveOwner([2]string{mid, sid}); open {
		return Todo{}, false
	}
	var found *Todo
	for _, t := range todoRead.Entries() {
		if !hubClosedTask(t) || found != nil && !t.DoneAt.After(*found.DoneAt) {
			continue
		}
		for _, a := range t.Agents {
			if a.MachineID == mid && a.SessionID == sid && a.ReleasedAt == nil && a.DismissedAt == nil {
				found = t
				break
			}
		}
	}
	if found == nil {
		return Todo{}, false
	}
	return copyTodoLocked(found), true
}

// hubClosedTask: t is a task the hub closed, judged done or accepted by a review, and not cancelled: more work for it
// may open it again (closedTaskOf, routeToTaskAs). Older cancellations used done_by=review; the ledger keeps their
// verdict. Cancelled tasks and ones the user closed stay theirs to reopen.
func hubClosedTask(t *Todo) bool {
	return t.Origin != "" && t.DoneAt != nil && (t.DoneBy == managerstore.DoneByAuto || t.DoneBy == managerstore.DoneByReview) &&
		t.ReviewState() != reviewCancelled
}

// todoOfSession is the open todo the agent machine/sid works for, a task or not.
func (s *Service) todoOfSession(ctx context.Context, machine, sid string) (Todo, bool) {
	if s.ensureTodosLoaded(ctx) != nil {
		return Todo{}, false
	}
	return s.openTodoOfAgent(machine, sid)
}

// lightTodo trims a detached row after fingerprinting its full detail.
func lightTodo(t *listedTodo) string {
	t.Lineage, t.Images, t.Notes = nil, nil, clip(t.Notes, 180)
	if b := t.Brief; b != nil {
		t.Brief = &TaskBrief{BriefRecord: briefRecord{ID: b.ID, CreatedAt: b.CreatedAt}}
	}
	if v := t.Supervision; v != nil {
		v.Runs, v.Reviews, v.Checks = rows.Latest(v.Runs), rows.Latest(v.Reviews), nil
		withoutLooks(v)
		if v.Progress != nil {
			v.Progress.Detail = ""
		}
		for i := range v.Reviews {
			v.Reviews[i].Checks, v.Reviews[i].Note = nil, clip(v.Reviews[i].Note, 180)
		}
		for i := range v.Criteria {
			v.Criteria[i].Evidence = ""
		}
	}
	return t.ID
}

// ownerRow is t as the owner's lists have it: what they may do with it, light, and without its place in the list, which
// moves with every other to-do (projection's rank): the apps order the rows themselves.
func ownerRow(t *listedTodo, sessions []proto.Session) string {
	todoActionView(t, true, sessions)
	if t.View != nil {
		view := *t.View
		view.Rank = 0
		t.View = &view
	}
	return lightTodo(t)
}

// todoRowsRecheck is how often the pushed rows are compared with the list though nothing said it changed, so a row
// that did, with no push, is not wrong for longer.
const todoRowsRecheck = 5 * time.Minute

// todoRowsClosedWindow is how long a standalone finished to-do stays in the pushed rows set before moving to
// on-demand lookup (GET /api/v1/todos?q= and GET /api/v1/todos/{id}).
const todoRowsClosedWindow = 72 * time.Hour

const (
	todoSearchDefaultLimit = 20
	todoSearchMaxLimit     = 50
)

func todoClosedTime(t *Todo) time.Time {
	var at time.Time
	if t.DoneAt != nil {
		at = *t.DoneAt
	}
	if t.CancelledAt != nil && t.CancelledAt.After(at) {
		at = *t.CancelledAt
	}
	if at.IsZero() {
		return t.UpdatedAt
	}
	return at
}

// recentTodoIDs are the to-dos pushed through syncrows: every open to-do, every to-do finished within
// todoRowsClosedWindow, every held delivery or open owner ask/decision, the full ancestor+descendant tree of any of
// those (so open-goal step counts stay exact), and prerequisites of open to-dos.
func (s *Service) recentTodoIDs(ctx context.Context, now time.Time) map[string]bool {
	cutoff := now.Add(-todoRowsClosedWindow)
	asks := s.todoAsks(ctx)
	queued := s.decisions.PendingTodos(ctx)
	todoRead := s.todos.Read()
	defer todoRead.Close()
	heads := map[string]bool{}
	for id, t := range todoRead.Entries() {
		if t.DoneAt == nil || !todoClosedTime(t).Before(cutoff) || t.Delivery.Held() || queued[id] > 0 {
			heads[id] = true
			continue
		}
		if _, hasAsk := asks[id]; hasAsk {
			heads[id] = true
		}
	}
	// Include direct prerequisites of open to-dos before goal-tree expansion so a closed prerequisite goal keeps its steps.
	for id := range heads {
		t := todoRead.Item(id)
		if t == nil || t.DoneAt != nil {
			continue
		}
		for _, dep := range t.After {
			if todoRead.Item(dep) != nil {
				heads[dep] = true
			}
		}
	}
	ids := todosAround(todoRead, heads)
	return expandParkLinkedLocked(todoRead, ids)
}

// todoRows are the to-dos as the hub pushes them (assistant/rowsync): only the active window (recentTodoIDs).
func (s *Service) todoRows(ctx context.Context) ([]proto.Row, time.Time, error) {
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return nil, time.Time{}, err
	}
	gen := s.todoViewGen() // before reading to-dos, matching todosViewed so todoRunsRecheck/todoViewWake stay armed
	now := s.todoViewNow()
	ids := s.recentTodoIDs(ctx, now)
	list, p, err := s.todosViewedOf(ctx, true, ids)
	if err != nil {
		return nil, time.Time{}, err
	}
	if s.todoViewsSeen(gen, p, nil) {
		s.todoViewDiffers()
	}
	s.addExpiredAnswerStatuses(ctx, list)
	out := make([]proto.Row, len(list))
	for i := range list {
		id := ownerRow(&list[i], p.facts[i].Sessions)
		raw, err := json.Marshal(&list[i])
		if err != nil {
			return nil, time.Time{}, err
		}
		out[i] = proto.Row{ID: id, Row: raw}
	}
	return out, time.Now().Add(todoRowsRecheck), nil
}

// matchTodoSearch scores t against normalized lowercase query q (matching palette-search.ts matchPaletteWords).
func matchTodoSearch(t *Todo, q string, words []string) int {
	title := strings.ToLower(t.Title)
	if strings.HasPrefix(title, q) {
		return 100
	}
	id := strings.ToLower(t.ID)
	if id == q || strings.HasPrefix(id, q) {
		return 90
	}
	if strings.Contains(title, q) {
		return 80
	}
	hay := strings.ToLower(t.Notes + " " + t.Project + " " + t.ID)
	for _, w := range words {
		if !strings.Contains(title, w) && !strings.Contains(hay, w) {
			return 0
		}
	}
	return 40
}

func (s *Service) handleTodoSearch(w http.ResponseWriter, r *http.Request, rawQuery string) {
	limit := todoSearchDefaultLimit
	if rawLimit := strings.TrimSpace(r.URL.Query().Get("limit")); rawLimit != "" {
		n, err := strconv.Atoi(rawLimit)
		if err != nil || n <= 0 {
			apierr.Write(w, http.StatusBadRequest, errors.New("limit must be a positive integer"))
			return
		}
		limit = min(n, todoSearchMaxLimit)
	}
	if err := s.ensureTodosLoaded(r.Context()); err != nil {
		apierr.Write(w, http.StatusServiceUnavailable, errTodosUnavailable)
		return
	}
	q := strings.ToLower(strings.Join(strings.Fields(rawQuery), " "))
	if q == "" {
		apierr.WriteJSON(w, map[string]any{"todos": []listedTodo{}})
		return
	}
	words := strings.Fields(q)
	type scored struct {
		id      string
		score   int
		done    bool
		closed  time.Time
		created time.Time
	}
	todoRead := s.todos.Read()
	var hits []scored
	for _, t := range todoRead.Entries() {
		sc := matchTodoSearch(t, q, words)
		if sc == 0 {
			continue
		}
		hits = append(hits, scored{
			id:      t.ID,
			score:   sc,
			done:    t.DoneAt != nil,
			closed:  todoClosedTime(t),
			created: t.CreatedAt,
		})
	}
	sort.Slice(hits, func(i, j int) bool {
		a, b := hits[i], hits[j]
		if a.score != b.score {
			return a.score > b.score
		}
		if a.done != b.done {
			return !a.done
		}
		if a.done {
			if !a.closed.Equal(b.closed) {
				return a.closed.After(b.closed)
			}
		}
		if !a.created.Equal(b.created) {
			return a.created.After(b.created)
		}
		return a.id < b.id
	})
	ext := r.Header.Get(RoleHeader) == roleExtension
	if len(hits) == 0 {
		todoRead.Close()
		apierr.WriteJSON(w, map[string]any{"todos": []listedTodo{}})
		return
	}
	if !ext && len(hits) > limit {
		hits = hits[:limit]
	}
	matched := make(map[string]bool, len(hits))
	for _, h := range hits {
		matched[h.id] = true
	}
	ids := expandParkLinkedLocked(todoRead, todosAround(todoRead, matched))
	todoRead.Close()
	list, p, err := s.todosViewedOf(r.Context(), true, ids)
	if err != nil {
		apierr.Write(w, http.StatusServiceUnavailable, errTodosUnavailable)
		return
	}
	if ext {
		list = s.extensionRows(r.Context(), list, p)
	} else if fullRole(r) {
		s.addExpiredAnswerStatuses(r.Context(), list)
	}
	byID := make(map[string]listedTodo, len(list))
	for i := range list {
		if !matched[list[i].ID] {
			continue
		}
		var sessions []proto.Session
		if !ext && i < len(p.facts) {
			sessions = p.facts[i].Sessions
		}
		todoActionView(&list[i], fullRole(r), sessions)
		if list[i].View != nil {
			view := *list[i].View
			view.Rank = 0
			list[i].View = &view
		}
		lightTodo(&list[i])
		byID[list[i].ID] = list[i]
	}
	out := make([]listedTodo, 0, min(len(hits), limit))
	for _, h := range hits {
		if row, ok := byID[h.id]; ok {
			out = append(out, row)
			if len(out) == limit {
				break
			}
		}
	}
	apierr.WriteJSON(w, map[string]any{"todos": out})
}

// rowsPut is the hub's rows.put; a hub in the tests has none, as an older one.
func (s *Service) rowsPut(ctx context.Context, p assistantwire.RowsPut) (assistantwire.RowsPutResult, error) {
	h, ok := s.hub.(interface {
		RowsPut(context.Context, assistantwire.RowsPut) (assistantwire.RowsPutResult, error)
	})
	if !ok {
		return assistantwire.RowsPutResult{}, &rpc.Error{Code: bus.CodeUnknownMethod, Message: assistantwire.MethodRowsPut}
	}
	return h.RowsPut(ctx, p)
}

func (s *Service) newRowSync() *rowsync.Domain {
	d := rowsync.New(rowsync.Dependencies{Put: s.rowsPut, Logf: s.logf})
	d.Add(proto.RowsTodo, s.todoRows)
	d.Add(proto.RowsDecision, s.decisions.Rows)
	d.Add(proto.RowsPairing, s.peerA2A.PairingRows)
	d.Add(proto.RowsRoom, s.rooms.Rows)
	d.Add(proto.RowsReaction, s.reactions.Rows)
	return d
}

// roomTodos are the to-dos of the chats shared with colleagues (assistant/rooms/roomagent).
type roomTodos struct{ s *Service }

// trackCheckAfter is when the supervisor of a to-do that waits for a colleague's answer looks at it again.
const trackCheckAfter = 24 * time.Hour

// Track makes the to-do that waits for a colleague's answer. The chat's conversation supervises it, so that it closes
// it when the answer comes; the one that asked, when another, hears that it did.
func (r roomTodos) Track(ctx context.Context, t roomagent.Tracked) (string, error) {
	s := r.s
	owner := cmp.Or(t.Chat, t.Caller)
	above := ""
	if t.Caller != owner {
		above = t.Caller
	}
	now := time.Now().UTC()
	row := managerstore.TodoRow{ID: t.ID, Title: t.Title, CreatedAt: now, UpdatedAt: now, Origin: owner, RoomID: t.Room,
		Notes:       i18n.T(s.lang(ctx), "assistant-roomagent.asked_note", i18n.Args{"text": i18n.Verbatim(t.Asked)}),
		Responsible: &managerstore.TodoResponsible{Kind: managerstore.ResponsibleSession, Name: cmp.Or(t.Assistant, t.Room)}}
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return "", err
	}
	todo, ok := s.todoNow(row.ID)
	if !ok {
		var err error
		if todo, err = s.insertTodo(ctx, row); err != nil {
			return "", err
		}
	}
	check := now.Add(trackCheckAfter)
	_, armed, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool {
		if v.Supervisor != "" {
			return false
		}
		v.Supervisor, v.SupervisorSource, v.Above, v.NextCheckAt = owner, "plan", above, &check
		if above != "" {
			v.OnDone = uplink.OnDoneWake
		}
		return true
	})
	if err == nil && armed && t.Call != "" {
		var ready bool
		ready, err = s.rooms.TrackedAnswer(ctx, t.Room, t.Call)
		if err == nil && ready {
			err = r.Answered(ctx, t.Room, todo.ID, t.Call)
		}
	}
	return todo.ID, err
}

// Conflict records the private notice in the same durable relay as other
// one-way room notices. The receiver deduplicates the proposal identity.
func (r roomTodos) Conflict(session, room, line string) error {
	_, err := r.s.queueRelayDurable(session, relayMsg{RoomID: room, Tool: "conversation_send", From: room, OnceID: "room-conflict:" + line,
		At: time.Now().UTC(), Text: prompts.RenderRoomConflict(room, line)})
	return err
}

// Answered brings forward the existing private check. Its deadline and note
// are committed together, so replay cannot schedule a second review.
func (r roomTodos) Answered(ctx context.Context, room, id, call string) error {
	s := r.s
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return err
	}
	now := time.Now().UTC()
	_, _, err := s.updateSupervisionGuardedAt(ctx, id, now, func(t Todo) bool {
		return t.RoomID == room && t.Responsible != nil && t.DoneAt == nil
	}, func(v *Supervision) bool {
		if v.NextCheckAt == nil || !v.NextCheckAt.After(now) || v.Parking() != nil {
			return false
		}
		v.NextCheckAt = &now
		v.CheckNote = prompts.RenderRoomTracked(room, call)
		return true
	})
	if errors.Is(err, managerstore.ErrTodoNotFound) {
		return nil
	}
	return err
}

// Waiting are the chat's open to-dos that a colleague's answer may close.
func (r roomTodos) Waiting(ctx context.Context, room string) []roomagent.Waiting {
	var out []roomagent.Waiting
	for _, t := range r.s.openTodos(ctx, func(t *Todo) bool { return t.RoomID == room && t.Responsible != nil }) {
		out = append(out, roomagent.Waiting{ID: t.ID, Title: t.Title})
	}
	return out
}

// Cards are the cards of the chats' to-dos, each in the state the owner's panel places it in.
func (r roomTodos) Cards(ctx context.Context) ([]rooms.Card, bool) {
	s := r.s
	if s.ensureTodosLoaded(ctx) != nil {
		return nil, false
	}
	cards, heads := map[string]rooms.Card{}, map[string]bool{}
	read := s.todos.Read()
	for id, t := range read.Entries() {
		if t.RoomID != "" && t.PublicTitle != "" {
			cards[id], heads[id] = rooms.Card{Room: t.RoomID, Todo: id, Title: t.PublicTitle}, true
		}
	}
	ids := read.Around(heads)
	read.Close()
	if len(heads) == 0 {
		return nil, true
	}
	p, err := s.todoViewsOf(ctx, ids, s.todoViewNow())
	if err != nil {
		s.logf("rooms: cards: %v", err)
		return nil, false
	}
	out := make([]rooms.Card, 0, len(cards))
	for i, f := range p.facts {
		if c, ok := cards[f.ID]; ok {
			c.State = projection.CardState(p.views[i])
			if c.State == assistantwire.RoomCardDone {
				if t, ok := s.todoNow(c.Todo); ok && t.PlanID != "" {
					if plan, i, err := s.currentPlanAssignment(ctx, t); err == nil {
						c.Call = rooms.AnsweredLine(plan.Tasks[i].RoomCall)
					}
				}
			}
			out = append(out, c)
		}
	}
	return out, true
}

var errTodosUnavailable = errors.New("todos service unavailable")

func (s *Service) todoRoutes() {
	s.todoImageRoutes()
	s.todoRepositoryRoutes()
	s.todoDecisionRoutes()
	s.todoThreadRoutes()
	s.todoSeenRoutes()
	s.todoViewRoutes()
	// Owner rows and full detail share the same triage and action projection.
	s.handle("GET /api/v1/todos", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("q") {
			s.handleTodoSearch(w, r, r.URL.Query().Get("q"))
			return
		}
		list, p, err := s.todosViewed(r.Context(), true)
		if err != nil {
			apierr.Write(w, http.StatusServiceUnavailable, errTodosUnavailable)
			return
		}
		if r.Header.Get(RoleHeader) == roleExtension {
			list = s.extensionRows(r.Context(), list, p)
		} else if fullRole(r) {
			s.addExpiredAnswerStatuses(r.Context(), list)
		}
		for i := range list {
			var sessions []proto.Session
			if r.Header.Get(RoleHeader) != roleExtension {
				sessions = p.facts[i].Sessions
			}
			todoActionView(&list[i], fullRole(r), sessions)
			withoutLooks(list[i].Supervision)
		}
		if fullRole(r) && r.Header.Get(assistantwire.ScopesHeader) == "" && r.URL.Query().Get("rows") == "1" {
			for i := range list { // its place moves with every other to-do and no app reads it: not a change of the row
				view := *list[i].View
				view.Rank, list[i].View = 0, &view
			}
			page, err := rows.Select(&s.todos.rows, r.URL.Query()["since"], list, p.counts(), lightTodo)
			if err != nil {
				apierr.Write(w, http.StatusInternalServerError, err)
				return
			}
			apierr.WriteJSON(w, page)
			return
		}
		apierr.WriteJSON(w, todosList{Todos: list, Counts: p.counts()})
	})

	// POST /api/v1/todos: create todo {title, notes, due_at | due_date, remind_at, priority, project, kind}; kind concern
	// records one of the owner's concerns (concerns.go): it closes only once its outcome is reported (…/decisions
	// {source: "reported"}).
	s.handle("POST /api/v1/todos", func(w http.ResponseWriter, r *http.Request) {
		if !todoWriter(r) {
			apierr.Write(w, http.StatusForbidden, errors.New("read-only role cannot modify todos"))
			return
		}
		if err := s.ensureTodosLoaded(r.Context()); err != nil {
			apierr.Write(w, http.StatusServiceUnavailable, errTodosUnavailable)
			return
		}
		var in struct {
			Title              string          `json:"title"`
			Notes              string          `json:"notes"`
			Images             []media.Input   `json:"images"`
			Project            *string         `json:"project"`
			Kind               string          `json:"kind"`
			RepositoryBindings json.RawMessage `json:"repository_bindings"`
			Responsible        json.RawMessage `json:"responsible"`
			todo.PlanInput
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		images, imageStatus, err := media.Parse(in.Images, newTodoImageID)
		if err != nil {
			apierr.Write(w, imageStatus, err)
			return
		}
		title := strings.TrimSpace(in.Title)
		if title == "" {
			apierr.Write(w, http.StatusBadRequest, errors.New("title cannot be empty"))
			return
		}
		kind, err := todoKind(in.Kind)
		if err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		var plan managerstore.TodoEdit
		if setResp, respVal, err := responsible.ParsePatch(in.Responsible); err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		} else if setResp {
			plan.SetResponsible, plan.Responsible = true, respVal
		}
		if err := in.PlanInput.Apply(&plan); err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		if err := s.setTodoProject(r.Context(), in.Project, &plan); err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		bindings, err := parseCreateBindings(in.RepositoryBindings)
		if err == nil {
			err = s.todoRepositories.ResolveCreateBindings(r.Context(), bindings) // before the store, outside todos.writing
		}
		if err != nil {
			taskRepositoriesError(w, err)
			return
		}
		var resTodo Todo
		if kind == managerstore.KindConcern {
			resTodo, err = s.createConcernWithImages(r.Context(), title, strings.TrimSpace(in.Notes), plan, images, bindings)
		} else {
			resTodo, err = s.createPlainTodoWithImages(r.Context(), title, in.Notes, plan, images, bindings)
		}
		if bindings != nil && err != nil {
			taskRepositoriesError(w, err)
			return
		}
		if errors.Is(err, errConcernNoStore) {
			apierr.Write(w, http.StatusServiceUnavailable, err)
			return
		}
		if err != nil {
			apierr.Write(w, http.StatusInternalServerError, err)
			return
		}
		apierr.WriteJSON(w, map[string]any{"todo": resTodo})
	})

	// PATCH /api/v1/todos/{id}: update title, notes, done, due_at | due_date, remind_at, priority, project ("" clears it),
	// part_of ("" clears it), after ([] clears it), and responsible (null clears it), checked as todo_pieces.go and
	// todo_responsible.go say; supervisor_choice (the owner's: "agent", "main", "" as its request has it) says who
	// supervises it and its parts (supervise_leader.go)
	s.handle("PATCH /api/v1/todos/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !todoWriter(r) {
			apierr.Write(w, http.StatusForbidden, errors.New("read-only role cannot modify todos"))
			return
		}
		if err := s.ensureTodosLoaded(r.Context()); err != nil {
			apierr.Write(w, http.StatusServiceUnavailable, errTodosUnavailable)
			return
		}
		id := r.PathValue("id")
		cur, ok := s.todoNow(id)
		if !ok {
			apierr.Write(w, http.StatusNotFound, errors.New("todo not found"))
			return
		}

		var in struct {
			Title             *string         `json:"title"`
			Notes             *string         `json:"notes"`
			Done              *bool           `json:"done"`
			Pinned            *bool           `json:"pinned"`
			ExpectedUpdatedAt *time.Time      `json:"expected_updated_at"`
			Project           *string         `json:"project"`
			PartOf            json.RawMessage `json:"part_of"`
			After             json.RawMessage `json:"after"`
			Responsible       json.RawMessage `json:"responsible"`
			SupervisorChoice  *string         `json:"supervisor_choice"`
			todo.PlanInput
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&in); err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		var choice taskleader.Choice
		if in.SupervisorChoice != nil {
			if !fullRole(r) {
				apierr.Write(w, http.StatusForbidden, i18n.Err("http-status.forbidden"))
				return
			}
			var err error
			if choice, err = taskleader.ReadChoice(*in.SupervisorChoice); err != nil {
				apierr.Write(w, http.StatusBadRequest, err)
				return
			}
		}
		if in.Pinned != nil && !fullRole(r) || in.ExpectedUpdatedAt != nil && (!fullRole(r) || in.Done == nil || !*in.Done) {
			apierr.Write(w, http.StatusForbidden, i18n.Err("http-status.forbidden"))
			return
		}
		e := managerstore.TodoEdit{Title: in.Title, Notes: in.Notes, Done: in.Done, Pinned: in.Pinned, ExpectedUpdatedAt: in.ExpectedUpdatedAt}
		if in.Title != nil {
			t := strings.TrimSpace(*in.Title)
			if t == "" {
				apierr.Write(w, http.StatusBadRequest, errors.New("title cannot be empty"))
				return
			}
			e.Title = &t
		}
		if setResp, respVal, err := responsible.ParsePatch(in.Responsible); err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		} else if setResp {
			e.SetResponsible, e.Responsible = true, respVal
		}
		if err := in.PlanInput.Apply(&e); err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		if err := s.setTodoProject(r.Context(), in.Project, &e); err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		pieces, err := pieceArgs(in.PartOf, in.After)
		if err == nil && pieces.set() && cur.IsConcern() {
			err = errors.New("a concern is no piece of a request")
		}
		var links managerstore.TodoEdit
		if err == nil {
			links, err = s.checkPieces(r.Context(), id, pieces)
		}
		if err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		e.PartOf, e.After = links.PartOf, links.After
		resTodo, err := s.editTodo(r.Context(), id, e)
		if err != nil {
			if errors.Is(err, managerstore.ErrTodoNotFound) {
				apierr.Write(w, http.StatusNotFound, err)
			} else if errors.Is(err, managerstore.ErrTodoChanged) {
				apierr.WriteCode(w, http.StatusConflict, "todo_action_changed", i18n.Err("assistant-reports.already_handled"))
			} else if errors.Is(err, errOutsideDecisionPending) {
				apierr.WriteCode(w, http.StatusConflict, "outside_decision_pending", err)
			} else if errors.Is(err, managerstore.ErrConcernUnreported) {
				apierr.Write(w, http.StatusConflict, err) // report its outcome instead: POST …/decisions {source: "reported"}
			} else if pe := (*pieceError)(nil); errors.As(err, &pe) {
				apierr.Write(w, http.StatusBadRequest, err) // another write changed the request since it was checked
			} else {
				apierr.Write(w, http.StatusInternalServerError, err)
			}
			return
		}
		if in.SupervisorChoice != nil {
			if err := s.chooseSupervisor(r.Context(), id, choice, ""); err != nil {
				apierr.Write(w, http.StatusInternalServerError, err)
				return
			}
			resTodo, _ = s.todoNow(id)
		}
		apierr.WriteJSON(w, map[string]any{"todo": resTodo})
	})

	// DELETE /api/v1/todos/{id}: delete todo
	s.handle("DELETE /api/v1/todos/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !fullRole(r) {
			apierr.Write(w, http.StatusForbidden, errors.New("read-only role cannot modify todos"))
			return
		}
		if err := s.ensureTodosLoaded(r.Context()); err != nil {
			apierr.Write(w, http.StatusServiceUnavailable, errTodosUnavailable)
			return
		}
		id := r.PathValue("id")
		if _, ok := s.todoNow(id); !ok {
			apierr.Write(w, http.StatusNotFound, errors.New("todo not found"))
			return
		}
		if err := s.deleteTodo(r.Context(), id); err != nil {
			if errors.Is(err, managerstore.ErrTodoNotFound) {
				apierr.Write(w, http.StatusNotFound, err)
			} else if errors.Is(err, errOutsideDecisionPending) {
				apierr.WriteCode(w, http.StatusConflict, "outside_decision_pending", err)
			} else {
				apierr.Write(w, http.StatusInternalServerError, err)
			}
			return
		}
		apierr.WriteJSON(w, map[string]any{"ok": true})
	})

	// PUT /api/v1/todos/{id}/spaces/{mid}/{space...}: link whole space to todo
	s.handle("PUT /api/v1/todos/{id}/spaces/{mid}/{space...}", func(w http.ResponseWriter, r *http.Request) {
		if !todoWriter(r) {
			apierr.Write(w, http.StatusForbidden, errors.New("read-only role cannot modify todos"))
			return
		}
		if err := s.ensureTodosLoaded(r.Context()); err != nil {
			apierr.Write(w, http.StatusServiceUnavailable, errTodosUnavailable)
			return
		}
		todoID := r.PathValue("id")
		mid := r.PathValue("mid")
		space := r.PathValue("space")
		if space == "" {
			apierr.Write(w, http.StatusBadRequest, errors.New("space is required"))
			return
		}

		tInfo, ok := s.todoNow(todoID)
		if !ok {
			apierr.Write(w, http.StatusNotFound, errors.New("todo not found"))
			return
		}
		if tInfo.DoneAt != nil {
			apierr.Write(w, http.StatusConflict, errors.New("todo is already completed"))
			return
		}
		if r.Header.Get(RoleHeader) == roleExtension && s.spaceTakeRefused(r.Context(), todoID, mid, space) {
			apierr.Write(w, http.StatusNotFound, errors.New("space not found")) // what it is not shown (todo_scope.go)
			return
		}

		linkedCount, err := s.linkTodoSpace(r.Context(), todoID, mid, space)
		if err != nil {
			todoErr(w, err)
			return
		}

		apierr.WriteJSON(w, map[string]any{"ok": true, "linked": linkedCount})
	})

	// DELETE /api/v1/todos/{id}/spaces/{mid}/{space...}: unlink space from todo
	s.handle("DELETE /api/v1/todos/{id}/spaces/{mid}/{space...}", func(w http.ResponseWriter, r *http.Request) {
		if !todoWriter(r) {
			apierr.Write(w, http.StatusForbidden, errors.New("read-only role cannot modify todos"))
			return
		}
		if err := s.ensureTodosLoaded(r.Context()); err != nil {
			apierr.Write(w, http.StatusServiceUnavailable, errTodosUnavailable)
			return
		}
		todoID := r.PathValue("id")
		if _, ok := s.todoNow(todoID); !ok {
			apierr.Write(w, http.StatusNotFound, errors.New("todo not found"))
			return
		}
		if err := s.unlinkTodoSpace(r.Context(), todoID, r.PathValue("mid"), r.PathValue("space")); err != nil {
			todoErr(w, err)
			return
		}
		apierr.WriteJSON(w, map[string]any{"ok": true})
	})

	// PUT /api/v1/todos/{id}/agents/{mid}/{sid}: link existing agent
	linkAgent := func(keepOwner bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !todoWriter(r) || (keepOwner && !fullRole(r)) {
				apierr.Write(w, http.StatusForbidden, errors.New("read-only role cannot modify todos"))
				return
			}
			if err := s.ensureTodosLoaded(r.Context()); err != nil {
				apierr.Write(w, http.StatusServiceUnavailable, errTodosUnavailable)
				return
			}
			todoID := r.PathValue("id")
			mid := r.PathValue("mid")
			sid := r.PathValue("sid")

			tInfo, ok := s.todoNow(todoID)
			if !ok {
				apierr.Write(w, http.StatusNotFound, errors.New("todo not found"))
				return
			}
			if tInfo.DoneAt != nil {
				apierr.Write(w, http.StatusConflict, errors.New("todo is already completed"))
				return
			}

			var title, cwd, agent string
			c, found := s.session(r.Context(), mid, sid)
			if found {
				title, cwd, agent = c.Title, c.Cwd, c.Agent
				if row, listed := s.nodeSession(s.canonical(mid), sid); listed { // not by its place on the to-do it leaves
					title = s.ownAgentTitle(s.canonical(mid), row)
				}
			}
			// An extension's token takes no run it cannot be shown (todo_scope.go): one in a hidden space or one off a
			// to-do it is not shown answers 404; one the computer does not list yet, whose space cannot be told, 409
			// agent_not_listed, to be tried again (a session just started is answered before its computer lists it).
			if keepOwner || r.Header.Get(RoleHeader) == roleExtension {
				if !found {
					w.Header().Set("Retry-After", strconv.Itoa(todoTakeRetrySeconds))
					apierr.WriteCode(w, http.StatusConflict, "agent_not_listed", i18n.Err("assistant-todos.agent_not_listed"))
					return
				}
				if (keepOwner && (c.Archived || c.Assistant || c.HiddenByDirectory() || c.FoldedUnder() != "")) || (r.Header.Get(RoleHeader) == roleExtension && s.todoTakeRefused(r.Context(), mid, c)) {
					apierr.Write(w, http.StatusNotFound, errors.New("agent not found"))
					return
				}
			}
			policy := todo.MoveAgent
			if keepOwner {
				policy = todo.AttachAgent
			}
			changed, err := s.linkTodoAgentWithPolicy(r.Context(), todoID, mid, sid, title, cwd, agent, "", "manual", "", policy)
			if err != nil {
				todoErr(w, err)
				return
			}
			if changed {
				s.superviseLinkedTodo(r.Context(), todoID) // the user's own todo gets a supervisor (agent_tasks.go)
			}
			apierr.WriteJSON(w, map[string]any{"ok": true})
		}
	}
	s.handle("PUT /api/v1/todos/{id}/agents/{mid}/{sid}", linkAgent(false))
	s.handle("PUT /api/v1/todos/{id}/agents/{mid}/{sid}/attach", linkAgent(true))

	// DELETE /api/v1/todos/{id}/agents/{mid}/{sid}: unlink agent (soft unlink: dismissed_at + released_at #762)
	s.handle("DELETE /api/v1/todos/{id}/agents/{mid}/{sid}", func(w http.ResponseWriter, r *http.Request) {
		if !todoWriter(r) {
			apierr.Write(w, http.StatusForbidden, errors.New("read-only role cannot modify todos"))
			return
		}
		if err := s.ensureTodosLoaded(r.Context()); err != nil {
			apierr.Write(w, http.StatusServiceUnavailable, errTodosUnavailable)
			return
		}
		todoID := r.PathValue("id")
		mid := r.PathValue("mid")
		sid := r.PathValue("sid")

		target, ok := s.todoNow(todoID)
		if !ok {
			apierr.Write(w, http.StatusNotFound, errors.New("todo not found"))
			return
		}
		agentFound := false
		for _, a := range target.Agents {
			if a.MachineID == mid && a.SessionID == sid {
				agentFound = true
				break
			}
		}
		if !agentFound {
			apierr.Write(w, http.StatusNotFound, errors.New("agent link not found"))
			return
		}

		finishTodoWrite := s.todos.BeginWrite()
		if st := s.todoDB(); st != nil {
			if err := st.UnlinkTodoAgent(r.Context(), todoID, mid, sid); err != nil {
				finishTodoWrite()
				todoErr(w, err)
				return
			}
		}

		now := time.Now().UTC()
		todoEdit := s.todos.Edit()
		_, leaderUnlinked := todoEdit.DismissAgent(todoID, mid, sid, now)
		todoEdit.Close()
		finishTodoWrite()

		s.leaderLinksChanged(r.Context(), leaderUnlinked)
		s.todosChanged(r.Context())
		apierr.WriteJSON(w, map[string]any{"ok": true})
	})
}

// todoErr answers a todo write that failed: no such todo 404, a done one 409, anything else 500.
func todoErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, managerstore.ErrTodoNotFound):
		apierr.Write(w, http.StatusNotFound, err)
	case errors.Is(err, managerstore.ErrTodoCompleted):
		apierr.Write(w, http.StatusConflict, err)
	case errors.Is(err, managerstore.ErrTodoAgentAssigned):
		apierr.WriteCode(w, http.StatusConflict, "todo_agent_link_conflict", i18n.Err("assistant-todos.agent_link_conflict"))
	default:
		apierr.Write(w, http.StatusInternalServerError, err)
	}
}

// ---- writing them ----

// linkTodoSpace binds a workspace and then scans its live sessions for fanout.
func (s *Service) linkTodoSpace(ctx context.Context, todoID, mid, space string) (int, error) {
	now, err := s.todos.LinkWorkspace(ctx, s.todoWorkspaceStore, todoID, mid, space)
	if err != nil {
		return 0, err
	}
	spKey := spaceKey(mid, space)

	// Link all online agents currently in this space
	linkedCount, leaderChanged := 0, false
	list, _ := s.sessions(ctx, mid)
	for _, c := range list {
		if sessionSpaceKey(mid, c) != spKey || c.Status == proto.StatusOffline {
			continue
		}
		if linked, lc, err := s.linkTodoSpaceAgent(ctx, todoID, mid, spKey, now, c); err == nil && linked {
			linkedCount++
			leaderChanged = leaderChanged || lc
		}
	}

	s.leaderLinksChanged(ctx, leaderChanged)
	s.todosChanged(ctx)
	return linkedCount, nil
}

// setTodoRow applies a row whose admission was decided by the caller or store.
func (s *Service) setTodoRow(id string, row managerstore.TodoRow) (Todo, [][2]string, bool) {
	out, change, ok := s.publishTodoRow(id, row, nil)
	return out, change.Released, ok
}

func (s *Service) publishTodoRow(id string, row managerstore.TodoRow, ledger *Supervision) (Todo, todo.RowChange, bool) {
	edit := s.todos.Edit()
	change, ok := edit.ApplyRow(id, row)
	if !ok {
		edit.Close()
		return Todo{}, todo.RowChange{}, false
	}
	if ledger != nil {
		cur := edit.Item(id)
		ledger.Progress = cur.Supervision.Progress
		cur.Supervision = ledger.Clone()
		change.Current = copyTodoLocked(cur)
	}
	edit.Close()
	s.fillHolds(&change.Current)
	out := formatTodo(change.Current)
	if change.SupervisorChanged {
		defer s.mcpChanges.notifyLeaders()
	}
	if reopened := change.Reopened; reopened != nil {
		s.dropSourcePlan(id)
		s.dropReopenedCheck(id)
		s.workEvent("", "", todoReopenedEvent, map[string]any{
			"todo": id, "done_by": reopened.DoneBy, "judge": reopened.ClosedByJudge,
			"after": reopened.ClosedFor.Seconds(), "was_finished": reopened.WasFinished,
		})
	}
	return out, change, true
}

// todoRowSet tells everyone what setTodoRow changed: the hub and the herdr marks, the apps, and the done agents'
// pending work withdrawn.
func (s *Service) todoRowSet(ctx context.Context, doneKeys [][2]string) {
	s.linksChanged(ctx)
	s.todosChanged(ctx)
	if len(doneKeys) > 0 {
		s.retireTodoWork(doneKeys...)
	}
}

func (s *Service) todoWorkspaceStore() todo.WorkspaceStore { return s.todoDB() }

func (s *Service) unlinkTodoSpace(ctx context.Context, todoID, mid, space string) error {
	if err := s.todos.UnlinkWorkspace(ctx, s.todoWorkspaceStore, todoID, mid, space); err != nil {
		return err
	}

	s.linksChanged(ctx)
	s.todosChanged(ctx)
	return nil
}

// TodoSpaceRenamed: the hub renamed a workspace (todos.space_renamed): todo_spaces and the agents' via follow; when
// the new name is already linked to another todo, the old link is void (#873).
func (s *Service) TodoSpaceRenamed(ctx context.Context, r TodoSpaceRenamed) {
	if r.Old == "" || r.New == "" || r.Old == r.New {
		return
	}
	if err := s.ensureTodosLoaded(ctx); err != nil {
		s.logf("rename space: todos not loaded: %v", err)
		return
	}
	finishTodoWrite := s.todos.BeginWrite()
	oldKey := spaceKey(r.MachineID, r.Old)
	todoRead := s.todos.Read()
	_, voided := todoRead.FindWorkspaceOwner(spaceKey(r.MachineID, r.New))
	holder := todoRead.WorkspaceOwner(oldKey)
	todoRead.Close()
	// The holder's links in an assistant space stay when the rename voids the space, in the same write (the store
	// decides whether it does).
	var keep managerstore.KeptLinks
	if holder != "" {
		keep = s.todos.WorkspaceLinksToKeep(holder, r.MachineID, oldKey, time.Now().UTC())
	}
	if st := s.todoDB(); st != nil {
		var err error
		if voided, err = st.RenameTodoSpace(ctx, r.MachineID, r.Old, r.New, keep); err != nil {
			finishTodoWrite()
			s.logf("rename space: migrate todo spaces in db from %s/%s to %s failed: %v", r.MachineID, r.Old, r.New, err)
			return
		}
	}
	if voided {
		s.logf("rename space: target space %s/%s already linked to another todo; voiding old link for %s", r.MachineID, r.New, r.Old)
		if holder != "" {
			todoEdit := s.todos.Edit()
			todoEdit.KeepWorkspaceLinks(holder, r.MachineID, oldKey, keep)
			todoEdit.Close()
		}
		s.voidTodoSpaceInMemory(r.MachineID, r.Old)
	} else {
		s.renameTodoSpaceInMemory(r.MachineID, r.Old, r.New)
	}
	finishTodoWrite()
	if voided {
		s.linksChanged(ctx)
	}
	s.todosChanged(ctx)
}

// renameTodoSpaceInMemory carries todo_spaces and agent via over when space is renamed.
func (s *Service) renameTodoSpaceInMemory(machineID, oldSpace, newSpace string) {
	oldKey := spaceKey(machineID, oldSpace)
	newKey := spaceKey(machineID, newSpace)
	now := time.Now().UTC()

	todoEdit := s.todos.Edit()
	defer todoEdit.Close()

	if tid, ok := todoEdit.FindWorkspaceOwner(oldKey); ok {
		todoEdit.UnbindWorkspace(oldKey)
		todoEdit.BindWorkspace(newKey, tid)
		if t, ok := todoEdit.Find(tid); ok {
			for i := range t.Spaces {
				if t.Spaces[i].MachineID == machineID && t.Spaces[i].Space == oldSpace {
					t.Spaces[i].Space = newSpace
					break
				}
			}
			for i := range t.Agents {
				if t.Agents[i].Source == "space" && t.Agents[i].Via == oldKey {
					t.Agents[i].Via = newKey
				}
			}
			t.UpdatedAt = now
		}
	}
}

// voidTodoSpaceInMemory cleans up a space link and its space-derived agents from memory when voided due to unique conflict (#873).
func (s *Service) voidTodoSpaceInMemory(machineID, oldSpace string) {
	oldKey := spaceKey(machineID, oldSpace)
	now := time.Now().UTC()

	todoEdit := s.todos.Edit()
	defer todoEdit.Close()

	if tid, ok := todoEdit.FindWorkspaceOwner(oldKey); ok {
		todoEdit.UnbindWorkspace(oldKey)
		if t, ok := todoEdit.Find(tid); ok {
			var keptSpaces []TodoSpace
			for _, sp := range t.Spaces {
				if !(sp.MachineID == machineID && sp.Space == oldSpace) {
					keptSpaces = append(keptSpaces, sp)
				}
			}
			t.Spaces = keptSpaces
			var keptAgents []TodoAgent
			for _, a := range t.Agents {
				if a.Source == "space" && a.Via == oldKey {
					if actTid, ok := todoEdit.FindActiveOwner([2]string{a.MachineID, a.SessionID}); ok && actTid == tid {
						todoEdit.DeactivateAgent([2]string{a.MachineID, a.SessionID})
					}
					continue
				}
				keptAgents = append(keptAgents, a)
			}
			t.Agents = keptAgents
			t.UpdatedAt = now
		}
	}
}

// linkTodoAgent links or reactivates an agent by hand on todoID (the user's link, a task's started agent, a hand-off).
func (s *Service) linkTodoAgent(ctx context.Context, todoID, mid, sid, title, cwd, agent string) error {
	return s.linkTodoAgentWithSource(ctx, todoID, mid, sid, title, cwd, agent, "", "manual", "")
}

// linkTodoAgentOfDoneTask links the agent of a task that started while the user finished it, to that done todo: the
// task keeps the agent (and shows it) instead of the start reading as failed, and the close loop (tasks_close.go)
// retires it. Unlike linkTodoAgent, a finished todo is not refused.
func (s *Service) linkTodoAgentOfDoneTask(ctx context.Context, todoID, mid, sid, title, cwd, agent string) error {
	return s.linkTodoAgentWithSourceAllowingDone(ctx, todoID, mid, sid, title, cwd, agent, "", "manual", "", true)
}

// linkTodoAgentWithSource links an agent with a specific source ("manual", "space", "spawned") and via.
func (s *Service) linkTodoAgentWithSource(ctx context.Context, todoID, mid, sid, title, cwd, agent, startError, source, via string) error {
	return s.linkTodoAgentWithSourceAllowingDone(ctx, todoID, mid, sid, title, cwd, agent, startError, source, via, false)
}

// linkTodoAgentWithSourceAllowingDone also accepts a run that started while its to-do was being completed.
func (s *Service) linkTodoAgentWithSourceAllowingDone(ctx context.Context, todoID, mid, sid, title, cwd, agent, startError, source, via string, allowDone bool) error {
	policy := todo.MoveAgent
	if allowDone {
		policy = todo.LinkFinishedAgent
	}
	_, err := s.linkTodoAgentWithPolicy(ctx, todoID, mid, sid, title, cwd, agent, startError, source, via, policy)
	return err
}

// linkTodoAgentWithPolicy links the agent and broadcasts only after the ownership write succeeds.
func (s *Service) linkTodoAgentWithPolicy(ctx context.Context, todoID, mid, sid, title, cwd, agent, startError, source, via string, policy todo.AgentLinkPolicy) (bool, error) {
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return false, err
	}
	finishTodoWrite := s.todos.BeginWrite()
	changed, leaderChanged, err := s.writeTodoAgentLink(ctx, todoID, mid, sid, title, cwd, agent, startError, source, via, policy)
	finishTodoWrite()
	if err != nil || !changed {
		return false, err
	}
	s.leaderLinksChanged(ctx, leaderChanged)
	s.todosChanged(ctx)
	return true, nil
}

// linkTodoSpaceAgent retires fanout when a newer move/unlink published while the
// session lookup was in flight. Check and write share the ownership write boundary.
func (s *Service) linkTodoSpaceAgent(ctx context.Context, todoID, mid, key string, linkedAt time.Time, c proto.Session) (bool, bool, error) {
	link := TodoAgent{MachineID: mid, SessionID: c.SessionID, Title: c.Title, Cwd: c.Cwd, Agent: c.Agent, StartError: c.StartError, Source: "space", Via: key}
	return s.todos.BindWorkspaceAgent(ctx, s.todoAgentLinkStore, todoID, link, linkedAt)
}

func (s *Service) todoAgentLinkStore() todo.AgentLinkStore { return s.todoDB() }

// writeTodoAgentLink binds a membership while the book's write order is held.
func (s *Service) writeTodoAgentLink(ctx context.Context, todoID, mid, sid, title, cwd, agent, startError, source, via string, policy todo.AgentLinkPolicy) (bool, bool, error) {
	link := TodoAgent{MachineID: mid, SessionID: sid, Title: title, Cwd: cwd, Agent: agent, StartError: startError, Source: source, Via: via, LinkedAt: time.Now().UTC()}
	return s.todos.BindAgent(ctx, s.todoDB(), todoID, link, policy)
}

// failTodo records that a todo's agent did not start, and why: it waits on the owner, and its agents no longer count for it.
func (s *Service) failTodo(ctx context.Context, id, reason string) error {
	_, err := s.failTodoIf(ctx, id, reason, nil)
	return err
}

// failTodoIf admits a failure under the same write locks as completion, agent linking and terminal review.
// An open concern can report the dispatch failure without closing, but is never failed by startup recovery.
func (s *Service) failTodoIf(ctx context.Context, id, reason string, keep func(Todo) bool) (bool, error) {
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return false, err
	}
	finishTodoWrite := s.todos.BeginWrite()
	s.supervise.writeMu.Lock()
	unlock := func() {
		s.supervise.writeMu.Unlock()
		finishTodoWrite()
	}
	before, ok := s.todoNow(id)
	if !ok || before.ClosedForGood() || keep != nil && !keep(before) {
		unlock()
		return false, nil
	}
	if before.IsConcern() {
		unlock()
		return keep == nil, nil
	}
	now := time.Now().UTC()
	if st := s.todoDB(); st != nil {
		row, err := st.FailTodo(ctx, id, reason, now)
		if err != nil || row.StartError == "" { // closed meanwhile by another writer
			unlock()
			return false, err
		}
	}
	todoEdit := s.todos.Edit()
	failKeys := todoEdit.RecordStartFailure(id, reason, now)
	todoEdit.Close()
	unlock()
	s.retireTodoWork(failKeys...)
	_, hadLeader := todoSupervisorAgent(before)
	s.leaderLinksChanged(ctx, hadLeader)
	s.todosChanged(ctx)
	return true, nil
}

// ---- closing and reopening ----

// lockTodoLedger holds the to-dos' and the ledgers' write order, so that a close or a reopen changes both or neither.
func (s *Service) lockTodoLedger() (unlock func()) {
	finishTodoWrite := s.todos.BeginWrite()
	s.supervise.writeMu.Lock()
	return func() {
		s.supervise.writeMu.Unlock()
		finishTodoWrite()
	}
}

// closing completes c with what closing t at at writes beside its row: its ledger, ended by the verdict; the dependents
// of a superseded to-do; and the open decisions whose answers would be dropped. lockTodoLedger is held.
func (s *Service) closing(t Todo, c managerstore.Close, at time.Time) managerstore.Close {
	if v := t.Supervision.Clone(); v != nil {
		v.Close(c.By, at)
		row := v.Row(t.ID)
		c.Ledger = &row
	}
	c.After, c.Withdraw = s.followers(t.ID, c.Successor), decisions.EndWithTodo
	return c
}

// followers are the open to-dos that wait for to-do old, each with its prerequisites once successor stands in for it. A
// to-do the successor itself waits for, and the successor, only lose the old one: they cannot wait for what waits for
// them.
func (s *Service) followers(old, successor string) map[string][]string {
	if successor == "" {
		return nil
	}
	todoRead := s.todos.Read()
	defer todoRead.Close()
	before := map[string]bool{} // what the successor waits for, itself included
	for next := []string{successor}; len(next) > 0; next = next[1:] {
		if t := todoRead.Item(next[0]); t != nil && !before[next[0]] {
			next = append(next, t.After...)
		}
		before[next[0]] = true
	}
	out := map[string][]string{}
	for _, t := range todoRead.Entries() {
		if i := slices.Index(t.After, old); i >= 0 && t.DoneAt == nil {
			after := slices.Clone(t.After)
			if after[i] = successor; before[t.ID] {
				after = slices.Delete(after, i, i+1)
			}
			out[t.ID] = cleanIDs(after)
		}
	}
	return out
}

// writeClose closes to-do id by c in one write (db.CloseTodo), and memory follows it. still, given, is asked with the
// writers held: false closes nothing. follow, nil when nothing closed, runs what comes of the close (closed); a caller
// that still has to record something about it calls it after that.
func (s *Service) writeClose(ctx context.Context, id string, c managerstore.Close, still func(Todo) bool) (follow func(context.Context), err error) {
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return nil, err
	}
	unlock := s.lockTodoLedger()
	defer unlock()
	t, ok := s.todoNow(id)
	if !ok {
		return nil, managerstore.ErrTodoNotFound
	}
	if still != nil && !still(t) {
		return nil, nil
	}
	row, err := s.commitClose(ctx, t, t.Supervision, &c, time.Now().UTC())
	if err != nil || row == nil {
		return nil, err
	}
	return s.publishClose(id, *row, c), nil
}

// commitClose commits close c of t, whose ledger v it ends with it, and returns the closed row; nil when it did not close
// (managerstore.Close.Apply). lockTodoLedger is held.
func (s *Service) commitClose(ctx context.Context, t Todo, v *Supervision, c *managerstore.Close, at time.Time) (*managerstore.TodoRow, error) {
	t.Supervision = v
	*c = s.closing(t, *c, at)
	st := s.todoDB()
	if st == nil {
		row := todoRowOf(t)
		if !c.Apply(&row, at) {
			return nil, nil
		}
		return &row, nil
	}
	row, closed, err := st.CloseTodo(ctx, t.ID, *c, at)
	if err != nil || !closed {
		return nil, err
	}
	return row, nil
}

// closeTodo is writeClose with what comes of the close, and whether it closed the to-do.
func (s *Service) closeTodo(ctx context.Context, id string, c managerstore.Close, still func(Todo) bool) (bool, error) {
	follow, err := s.writeClose(ctx, id, c, still)
	if err != nil || follow == nil {
		return false, err
	}
	follow(ctx)
	return true, nil
}

// publishClose has memory follow the committed close c of to-do id (lockTodoLedger held), and returns what comes of it,
// to run once the writers are let go.
func (s *Service) publishClose(id string, row managerstore.TodoRow, c managerstore.Close) func(context.Context) {
	todoEdit := s.todos.Edit()
	for dependent, after := range c.After {
		if t := todoEdit.Item(dependent); t != nil {
			t.After = after
		}
	}
	todoEdit.Close()
	_, change, ok := s.publishTodoRow(id, row, nil)
	if c.Successor != "" {
		todoEdit = s.todos.Edit()
		if t := todoEdit.Item(id); t != nil {
			for i := range t.Agents {
				if t.Agents[i].ReleasedAt == nil {
					t.Agents[i].ReleasedAt = row.DoneAt
				}
			}
		}
		todoEdit.Close()
	}
	if !ok {
		return func(context.Context) {} // deleted meanwhile
	}
	return func(ctx context.Context) {
		s.todoRowSet(ctx, change.Released)
		s.closed(ctx, change.Before, row)
	}
}

// closed is what comes of every close of a to-do, once, after its write; before is the to-do as it stood. A cancelled
// or superseded one stops its Agents, whose cards end with them; any other only ends the cards they still show, so an
// approval left open counts as not given. Its dependents, its parent, its workspace, its supervisor Agent and whoever
// asked for it go on from here.
func (s *Service) closed(ctx context.Context, before Todo, row managerstore.TodoRow) {
	if before.DoneAt != nil {
		return
	}
	satisfied := row.DoneBy != managerstore.DoneByCancelled && row.DoneBy != managerstore.DoneBySuperseded
	if satisfied {
		for _, a := range before.Agents {
			if a.Active() && a.SessionID != "" && !isTodoSupervisorRow(before, a) {
				s.endSessionCardsThrough(a.MachineID, a.SessionID, *row.DoneAt)
			}
		}
		if !before.FailedStart() {
			s.goRecordTaskOutcome(before, *row.DoneAt) // what the task came to (todo_outcome.go, #2820)
		}
	} else {
		s.stopTaskAgents(ctx, before)
	}
	s.askTodoClosed(context.WithoutCancel(ctx), before.ID, row.Title) // a question's to-do closed unanswered (ask_todo.go)
	s.evaluateTodoAfterDependents(ctx, before.ID)
	s.kickAdmissionQueue() // its Agent may be free for the next task planned for it
	s.evaluateParentCloseoutForChild(ctx, before.ID)
	if current, ok := s.todoNow(before.ID); ok && current.DoneAt != nil {
		s.wakeAbove(ctx, current, supervision.SpecEditor(ctx))
	}
	if t, ok := s.todoNow(before.ID); ok && (row.DoneBy == managerstore.DoneByReview || row.DoneBy == managerstore.DoneByCancelled) {
		// A side conversation's task the main conversation supervised: the planning conversation hears it ended (#4669).
		go s.taskEndedNotice(context.WithoutCancel(ctx), t, row.DoneBy == managerstore.DoneByReview, row.DoneReason)
	}
}

// reopenTodo reopens done todo id as the user's PATCH {done: false} does (reopened_at set: the stretch of work before
// does not close it again).
func (s *Service) reopenTodo(ctx context.Context, id string) error {
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return err
	}
	if cur, ok := s.todoNow(id); ok && cur.DoneAt == nil {
		return nil
	}
	open := false
	_, err := s.editTodo(ctx, id, managerstore.TodoEdit{Done: &open})
	return err
}

// reopenFailedTodo reopens a task whose agent did not start, for its start again (retryTask): its error cleared, the
// same todo; not ok when something else, another assistant sharing the store too, reopened or settled it first (the
// todo as it is then).
func (s *Service) reopenFailedTodo(ctx context.Context, id string) (Todo, bool, error) {
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return Todo{}, false, err
	}
	open := false
	out, err := s.editTodoGuarded(ctx, id, managerstore.TodoEdit{Done: &open, Retry: true}, func(t Todo) error {
		if !t.FailedStart() {
			return managerstore.ErrTodoChanged
		}
		return nil
	})
	if errors.Is(err, managerstore.ErrTodoChanged) {
		cur, _ := s.todoNow(id)
		return formatTodo(cur), false, nil
	}
	return out, err == nil, err
}

// ---- what the hub asks about them ----

// TodoHandoff: an agent is handed work for todo h.TodoID (assistant.todo_handoff, POST /api/v1/sessions or
// …/messages with todo_id): the todo as it is, whether the hand-off may go (no such todo: 404, a done one: 409, the
// words the hub answers with), and the text with the todo's and its actual continuation ancestors' decisions in
// effect before it (#1618) and, for a new agent, its project's background before those (#2820); a blank text stays as it is.
func (s *Service) TodoHandoff(ctx context.Context, h TodoHandoff) (TodoHandoffResult, error) {
	t, ok, err := s.todo(ctx, h.TodoID)
	if err != nil {
		return TodoHandoffResult{}, err
	}
	if !ok {
		return TodoHandoffResult{Text: h.Text, Status: http.StatusNotFound, Error: "todo not found"}, nil
	}
	if h.ActionRevision != "" {
		current, sessions, found, err := s.viewedTodoRuns(ctx, h.TodoID)
		if err != nil {
			return TodoHandoffResult{}, err
		}
		todoActionView(&current, true, sessions)
		if !found || current.View == nil || current.View.Attention == nil ||
			current.View.Attention.Revision != h.ActionRevision ||
			!slices.ContainsFunc(current.View.Actions, func(action assistantwire.TodoAction) bool {
				if h.ResumeSessionID != "" {
					return action.Kind == "resume_bound_agent" && action.SessionID == h.ResumeSessionID && action.MachineID == h.MachineID
				}
				return action.Kind == "assign_agent"
			}) {
			return TodoHandoffResult{Status: http.StatusConflict, Error: i18n.Localize(i18n.Err("assistant-reports.already_handled"), s.requestCtxLang(ctx))}, nil
		}
	}

	text := h.Text
	if strings.TrimSpace(text) != "" {
		text = s.withTodoDecisions(ctx, h.TodoID, text)
	}
	res := TodoHandoffResult{Found: true, ActionValidated: h.ActionRevision != "", Title: t.Title, DoneAt: t.DoneAt, Text: text}
	if t.DoneAt == nil && len(t.Images) > 0 {
		images, err := s.todoImageContents(ctx, t)
		if err != nil {
			return TodoHandoffResult{}, err
		}
		res.Images = todoProtoImages(images)
	}
	if t.DoneAt != nil {
		res.Status, res.Error = http.StatusConflict, "todo is already completed"
	}
	return res, nil
}

// TodoLink: the agent handed work for a todo works for it from now on (assistant.todo_link); the todo's title.
// Without a title the link's comes from the prompt the agent was started with.
func (s *Service) TodoLink(ctx context.Context, p TodoLinkParams) (TodoLinkResult, error) {
	title := p.Title
	if title == "" {
		title = cleanPromptTitle(p.Prompt)
	}
	if err := s.linkTodoAgent(ctx, p.TodoID, p.MachineID, p.SessionID, title, p.Cwd, p.Agent); err != nil {
		return TodoLinkResult{}, err
	}
	s.superviseLinkedTodo(ctx, p.TodoID) // the user's own todo gets a supervisor (agent_tasks.go)
	res := TodoLinkResult{Title: title}
	if t, ok, err := s.todo(ctx, p.TodoID); err == nil && ok {
		res.Title = t.Title
	}
	return res, nil
}

// contextLeadRe and contextCloseRe are where a prompt's context block starts and ends (contextOpenRe: channels_plugin.go).
var (
	contextLeadRe  = lazyre.New(`^<` + compat.ContextPattern() + `\b`)
	contextCloseRe = lazyre.New(`</` + compat.ContextPattern() + `>`)
)

// cleanPromptTitle is a title for an agent from the prompt it was started with: its first line past a
// context block (<persona-context>, as older ones were, #3182).
func cleanPromptTitle(prompt string) string {
	s := strings.TrimSpace(prompt)
	if contextLeadRe.MatchString(s) {
		if loc := contextCloseRe.FindStringIndex(s); loc != nil {
			s = s[loc[1]:]
		} else if endTagIdx := strings.Index(s, ">"); endTagIdx != -1 {
			s = s[endTagIdx+1:]
		} else {
			s = ""
		}
	}
	for _, line := range strings.Split(s, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" && !contextOpenRe.MatchString(trimmed) {
			return trimmed
		}
	}
	return ""
}

// todoClosedAt is what PruneFingerprints asks of to-do id: when it closed, whether it exists, and whether the to-dos
// are loaded at all.
func (s *Service) todoClosedAt(id string) (*time.Time, bool, bool) {
	todoRead := s.todos.Read()
	defer todoRead.Close()
	if t := todoRead.Item(id); t != nil {
		if t.DoneAt == nil {
			return nil, true, todoRead.Loaded()
		}
		at := *t.DoneAt
		return &at, true, todoRead.Loaded()
	}
	return nil, false, todoRead.Loaded()
}
