package assistant

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistant/agentnaming"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A todo's decision record (#1618): the calls the user made on it, written by hand in the
// todo or from their answers to the question cards of the agents working on it (interaction.resolved), and handed to
// every agent the todo is given to (assistant.todo_handoff).

const decisionTextMax = 4000 // a question, a choice or a reason

var errNoDecisionStore = errors.New("decisions need the hub's database")

func (s *Service) todoDecisionRoutes() {
	// GET /api/v1/todos/{id}/decisions[?all=1]: the decisions in effect, oldest first; all=1 adds the superseded ones.
	s.handle("GET /api/v1/todos/{id}/decisions", func(w http.ResponseWriter, r *http.Request) {
		st, id, ok := s.decisionTodo(w, r)
		if !ok {
			return
		}
		all := r.URL.Query().Get("all")
		list, err := st.ListTodoDecisions(r.Context(), id, all == "1" || all == "true")
		if err != nil {
			apierr.Write(w, http.StatusInternalServerError, err)
			return
		}
		todo, hasTodo := s.todoNow(id)
		views := make([]TodoDecisionView, 0, len(list))
		settings := s.settings(r.Context())
		var earlierLabel string
		for _, row := range list {
			view := TodoDecisionView{TodoDecisionRow: row, Actor: s.decisionActor(settings, todo, row)}
			if at, ok := completionOfDecision(row); ok {
				view.PhaseCompletedAt = &at
				if _, earlier := earlierOutcomeSummary(todo, row); hasTodo && earlier {
					if earlierLabel == "" {
						earlierLabel = i18n.T(s.requestLang(r), "assistant-tasks.earlier_phase_outcome")
					}
					view.Question = earlierLabel
				}
			}
			views = append(views, view)
		}
		apierr.WriteJSON(w, map[string]any{"decisions": views})
	})

	// POST /api/v1/todos/{id}/decisions: write one {question, choice, reason?, supersedes_id?, source?, ref?}. A device
	// writes one by hand (source manual, the default), an outcome, or on a concern the report of its outcome to the owner
	// (source reported: choice is what they were told; question defaults to the concern's title; it closes the concern,
	// concerns.go); an extension (todos.write) writes only outcomes,
	// such as a scheduler's acceptance evidence, never the user's decisions and never superseding one. ref (an
	// extension's, at most decisionRefMax runes, no '#') makes the write idempotent: the same ref and question is
	// written once, and a replay answers inserted false.
	s.handle("POST /api/v1/todos/{id}/decisions", func(w http.ResponseWriter, r *http.Request) {
		if !todoWriter(r) {
			apierr.Write(w, http.StatusForbidden, errors.New("read-only role cannot modify todos"))
			return
		}
		st, id, ok := s.decisionTodo(w, r)
		if !ok {
			return
		}
		var in struct {
			Question     string `json:"question"`
			Choice       string `json:"choice"`
			Reason       string `json:"reason"`
			SupersedesID string `json:"supersedes_id"`
			Source       string `json:"source"`
			Ref          string `json:"ref"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		if strings.TrimSpace(in.Source) == managerstore.DecisionReported {
			s.reportConcernRoute(w, r, id, in.Choice)
			return
		}
		row := managerstore.TodoDecisionRow{ID: "dec_" + randomHex(8), TodoID: id, Question: decisionText(in.Question),
			Choice: decisionText(in.Choice), Reason: decisionText(in.Reason), Source: managerstore.DecisionManual,
			SupersedesID: strings.TrimSpace(in.SupersedesID), CreatedAt: decisionNow()}
		if err := decisionOrigin(r, &row, strings.TrimSpace(in.Source), strings.TrimSpace(in.Ref)); err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		if row.Question == "" || row.Choice == "" {
			apierr.Write(w, http.StatusBadRequest, errors.New("question and choice cannot be empty"))
			return
		}
		inserted, err := s.insertDecision(r.Context(), st, row)
		if err != nil {
			decisionErr(w, err)
			return
		}
		if inserted {
			s.decisionsChanged(r.Context(), id, row.CreatedAt)
			if row.Source == managerstore.DecisionManual { // written by hand: no Agent has it yet
				s.tellAgentsDecisions(r.Context(), id, []managerstore.TodoDecisionRow{row}, "", "")
			}
		}
		apierr.WriteJSON(w, map[string]any{"decision": row, "inserted": inserted})
	})

	// PATCH /api/v1/todos/{id}/decisions/{did}: {supersedes_id}: mark it as replacing an earlier decision ("" undoes it).
	s.handle("PATCH /api/v1/todos/{id}/decisions/{did}", func(w http.ResponseWriter, r *http.Request) {
		if !fullRole(r) {
			apierr.Write(w, http.StatusForbidden, errors.New("read-only role cannot modify todos"))
			return
		}
		st, id, ok := s.decisionTodo(w, r)
		if !ok {
			return
		}
		var in struct {
			SupersedesID *string `json:"supersedes_id"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		if in.SupersedesID == nil {
			apierr.Write(w, http.StatusBadRequest, errors.New("supersedes_id is required"))
			return
		}
		at := decisionNow()
		row, err := st.SetTodoDecisionSupersedes(r.Context(), id, r.PathValue("did"), strings.TrimSpace(*in.SupersedesID), at)
		if err != nil {
			decisionErr(w, err)
			return
		}
		s.decisionsChanged(r.Context(), id, at)
		apierr.WriteJSON(w, map[string]any{"decision": row})
	})
}

// reportConcernRoute is POST …/decisions {source: "reported", choice}: a device writes the report of concern id's
// outcome, which closes it. Only a device (an extension never reports to the owner for the main conversation).
func (s *Service) reportConcernRoute(w http.ResponseWriter, r *http.Request, id, choice string) {
	if r.Header.Get(RoleHeader) == roleExtension {
		apierr.Write(w, http.StatusBadRequest, errors.New("an extension writes outcomes only"))
		return
	}
	t, closed, err := s.reportConcern(r.Context(), id, choice, "", "")
	switch {
	case errors.Is(err, managerstore.ErrTodoNotFound):
		apierr.Write(w, http.StatusNotFound, err)
	case errors.Is(err, managerstore.ErrNotConcern):
		apierr.Write(w, http.StatusBadRequest, errors.New("source reported is for a concern only"))
	case errors.Is(err, errEmptyReport):
		apierr.Write(w, http.StatusBadRequest, err)
	case err != nil:
		apierr.Write(w, http.StatusInternalServerError, err)
	default:
		apierr.WriteJSON(w, map[string]any{"todo": t, "closed": closed})
	}
}

// TodoDecisionView adds an actor to the decision API without rewriting the recorded source.
type TodoDecisionView struct {
	managerstore.TodoDecisionRow
	Actor            string     `json:"actor,omitempty"`
	PhaseCompletedAt *time.Time `json:"phase_completed_at,omitempty"`
}

func ownerDecision(d managerstore.TodoDecisionRow) bool {
	return d.Source == managerstore.DecisionManual || d.Source == managerstore.DecisionCard || d.Source == managerstore.DecisionThread
}

func (s *Service) decisionActor(cfg Settings, todo Todo, row managerstore.TodoDecisionRow) string {
	if ownerDecision(row) {
		return "owner"
	}
	switch row.Source {
	case managerstore.DecisionSupervisor:
		return "supervisor"
	case managerstore.DecisionAgent:
		if s.legacySupervisorDecision(cfg, todo, row) {
			return "supervisor"
		}
		return "worker"
	default:
		return ""
	}
}

func (s *Service) legacySupervisorDecision(cfg Settings, todo Todo, row managerstore.TodoDecisionRow) bool {
	if row.SourceSession == "" {
		return false
	}
	matches := func(ref string) bool {
		machine, sid, agent := parseLeaderRef(ref)
		if !agent {
			return row.SourceSession == ref
		}
		return row.SourceSession == ref || row.SourceSession == sid && (row.SourceMachine == "" || row.SourceMachine == machine)
	}
	if matches(cfg.Main) || slices.ContainsFunc(cfg.Former, func(f FormerMain) bool { return matches(f.SessionID) }) {
		return true
	}
	visited := map[string]bool{}
	for todo.ID != "" && !visited[todo.ID] {
		visited[todo.ID] = true
		if v := todo.Supervision; v != nil && (matches(v.Supervisor) || matches(v.Above)) {
			return true
		}
		parent := todo.PartOf
		for _, a := range todo.Agents {
			if a.Source == sourceLeader && matches(leaderRef(a.MachineID, a.SessionID)) {
				return true
			}
			if parent == "" && a.Source == sourceWorker && a.Via != todo.ID {
				parent = a.Via
			}
		}
		todo, _ = s.todoNow(parent)
	}
	return false
}

// decisionTodo is the store and the request's todo id once the todos are loaded and it is one of them; otherwise it
// answers.
func (s *Service) decisionTodo(w http.ResponseWriter, r *http.Request) (todoStore, string, bool) {
	st := s.todoDB()
	if st == nil {
		apierr.Write(w, http.StatusServiceUnavailable, errNoDecisionStore)
		return nil, "", false
	}
	if err := s.ensureTodosLoaded(r.Context()); err != nil {
		apierr.Write(w, http.StatusServiceUnavailable, errTodosUnavailable)
		return nil, "", false
	}
	id := r.PathValue("id")
	if _, ok := s.todoNow(id); !ok {
		apierr.Write(w, http.StatusNotFound, errors.New("todo not found"))
		return nil, "", false
	}
	return st, id, true
}

func decisionErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, managerstore.ErrTodoNotFound), errors.Is(err, managerstore.ErrDecisionNotFound):
		apierr.Write(w, http.StatusNotFound, err)
	case errors.Is(err, managerstore.ErrDecisionSupersede):
		apierr.Write(w, http.StatusBadRequest, err)
	default:
		apierr.Write(w, http.StatusInternalServerError, err)
	}
}

// decisionRefMax bounds an extension's ref.
const decisionRefMax = 200

// decisionOrigin sets row's source and provenance from who asks: a device's source is manual (the default) or outcome;
// an extension's is outcome only, its machine "extension:<id>", and with a ref its message "ext:<id>:<ref>" (the key
// that keeps a replay from writing twice). An extension may not supersede.
func decisionOrigin(r *http.Request, row *managerstore.TodoDecisionRow, source, ref string) error {
	ext := ""
	if r.Header.Get(RoleHeader) == roleExtension {
		ext = r.Header.Get(ExtensionHeader)
		if ext == "" {
			return errors.New("extension unknown")
		}
	}
	switch {
	case source == "" && ext != "", source == managerstore.DecisionOutcome:
		row.Source = managerstore.DecisionOutcome
	case source == "" || source == managerstore.DecisionManual:
		if ext != "" {
			return errors.New("an extension writes outcomes only")
		}
	default:
		return errors.New("source must be manual or outcome")
	}
	if ext == "" {
		if ref != "" {
			return errors.New("ref is an extension's")
		}
		return nil
	}
	if row.SupersedesID != "" {
		return errors.New("an extension cannot supersede a decision")
	}
	if strings.Contains(ref, "#") || utf8.RuneCountInString(ref) > decisionRefMax {
		return fmt.Errorf("ref must be at most %d characters without '#'", decisionRefMax)
	}
	row.SourceMachine = "extension:" + ext
	if ref != "" {
		row.SourceMessage = "ext:" + ext + ":" + ref
	}
	return nil
}

// decisionNow is now as Postgres keeps it (microseconds), so the order checks compare what was stored.
func decisionNow() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }

// decisionText is a decision's text as kept: trimmed, at most decisionTextMax runes.
func decisionText(s string) string { return clip(strings.TrimSpace(s), decisionTextMax) }

// cardDecisions: the user answered a question card (interaction.resolved); when its agent works on a todo, each
// answered question is a decision of that todo. Only Claude Code's option questions (AskUserQuestion) count: approvals
// and permissions are not decisions about the work, and a dismissed or failed card answered nothing.
func (s *Service) cardDecisions(ctx context.Context, ix proto.Interaction, r proto.Resolution, status string) {
	if err := s.ledgerCardDecisions(ctx, ix, r, status); err != nil {
		s.logf("entries: card answer could not be recorded: %v", err)
	}
	st := s.todoDB()
	if st == nil || status != "resolved" || r.Dismiss || ix.Kind != proto.IxQuestion || len(r.Answers) == 0 {
		return
	}
	if r.AnsweredBy == proto.AnsweredByAssistant {
		return // the assistant's call for the user (delegate.go), not one the user made; "Change answer" is
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := s.ensureTodosLoaded(ctx); err != nil {
		s.logf("decisions: card %s: todos not loaded: %v", ix.ID, err)
		return
	}
	todoRead := s.todos.Read()
	todoID := todoRead.ActiveOwner([2]string{ix.MachineID, ix.SessionID})
	todoRead.Close()
	if todoID == "" {
		return
	}
	at := decisionNow()
	var wrote []managerstore.TodoDecisionRow
	last := at
	for i, a := range proto.QuestionAnswers(ix, r) {
		q, c := decisionText(a.Question), decisionText(a.Answer)
		if q == "" || c == "" {
			continue
		}
		// A microsecond apart, so they list in the card's order (the list orders by time, then by the random id).
		at := at.Add(time.Duration(i) * time.Microsecond)
		row := managerstore.TodoDecisionRow{ID: "dec_" + randomHex(8), TodoID: todoID,
			Question: q, Choice: c, Source: managerstore.DecisionCard, SourceMachine: ix.MachineID, SourceSession: ix.SessionID,
			SourceMessage: ix.ID, CreatedAt: at}
		ok, err := s.insertDecision(ctx, st, row)
		if err != nil {
			s.logf("decisions: todo %s, card %s: %v", todoID, ix.ID, err)
			return
		}
		if ok {
			wrote, last = append(wrote, row), at
		}
	}
	if len(wrote) > 0 {
		s.decisionsChanged(ctx, todoID, last)
		s.tellAgentsDecisions(ctx, todoID, wrote, ix.MachineID, ix.SessionID) // the asker has its answer already
	}
}

// recordAgentDecisions writes the decisions agent machine/session made on its open to-do (report_to_supervisor's
// decisions) as the Agent's own calls, and tells the other Agents working on it. The to-do is the Agent's own
// (openTodoOfAgent), never one it names. A retry is the same decision: its id is a hash of what makes it that call, so
// the second one finds the first. recorded are the decisions as they went in, "" for an Agent without an open to-do.
func (s *Service) recordAgentDecisions(ctx context.Context, machine, session string, list []string, now time.Time) (recorded []string, err error) {
	st := s.todoDB()
	if st == nil {
		return nil, errNoDecisionStore
	}
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return nil, errTodosUnavailable
	}
	t, ok := s.openTodoOfAgent(machine, session)
	if !ok {
		return nil, nil
	}
	var wrote []managerstore.TodoDecisionRow
	for i, text := range list {
		row := managerstore.TodoDecisionRow{TodoID: t.ID, Choice: decisionText(text), Source: managerstore.DecisionAgent, SourceMachine: machine,
			SourceSession: session, CreatedAt: now.UTC().Truncate(time.Microsecond).Add(time.Duration(i) * time.Microsecond)}
		if row.Choice == "" {
			continue
		}
		scope, _ := json.Marshal([6]string{t.ID, machine, session, row.Question, row.Choice, row.SupersedesID})
		digest := sha256.Sum256(scope)
		row.ID = fmt.Sprintf("dec_%x", digest[:16])
		row.SourceMessage = "agent:" + row.ID
		recorded = append(recorded, row.Choice)
		exists, err := st.TodoDecisionExists(ctx, t.ID, row.ID)
		if err != nil {
			return nil, err
		}
		if exists {
			continue
		}
		inserted, err := s.insertDecision(ctx, st, row)
		if err != nil {
			return nil, err
		}
		if inserted {
			wrote = append(wrote, row)
			s.decisionsChanged(ctx, t.ID, row.CreatedAt)
			s.logf("todo %s: %s noted decision %s", t.ID, short(session), row.ID)
		}
	}
	s.tellAgentsDecisions(ctx, t.ID, wrote, machine, session)
	return recorded, nil
}

// tellAgentsDecisions hands decisions just added to to-do todoID to the Agents working on it, as one message each:
// every Agent but the one (exceptMachine/exceptSession) that already has them, because it made them or was asked
// them. An Agent that has stopped is not woken: a successor's first message carries the decisions in force.
func (s *Service) tellAgentsDecisions(ctx context.Context, todoID string, rows []managerstore.TodoDecisionRow, exceptMachine, exceptSession string) {
	if len(rows) == 0 {
		return
	}
	t, ok := s.todoNow(todoID)
	if !ok || t.DoneAt != nil {
		return
	}
	live := liveTaskAgents(s.taskAgents(ctx, t))
	live = slices.DeleteFunc(live, func(c proto.Session) bool {
		return s.canonical(c.MachineID) == s.canonical(exceptMachine) && c.SessionID == exceptSession
	})
	if len(live) == 0 {
		return
	}
	text := s.renderDecisionRows(ctx, todoID, []string{todoID}, rows, true)
	for _, c := range live {
		if err := s.sendToSession(context.WithoutCancel(ctx), c.MachineID, c.SessionID, text); err != nil {
			s.logf("todo %s: decision to %s/%s: %v", todoID, c.MachineID, short(c.SessionID), err)
		}
	}
}

// decisionsChanged: the store bumped the todo's updated_at with its decisions; the kept todo follows, and the apps
// refetch (they reload a todo's decisions when its updated_at moves).
func (s *Service) decisionsChanged(ctx context.Context, todoID string, at time.Time) {
	todoEdit := s.todos.Edit()
	if t, ok := todoEdit.Find(todoID); ok && at.After(t.UpdatedAt) {
		t.UpdatedAt = at
	}
	todoEdit.Close()
	s.todosChanged(ctx)
}

// A missing record on one task must not erase the other decisions in a handoff.
func (s *Service) decisionsInForce(ctx context.Context, id string) []managerstore.TodoDecisionRow {
	st := s.todoDB()
	if st == nil {
		return nil
	}
	rows, err := st.ListTodoDecisions(ctx, id, false)
	if err != nil {
		s.logf("decisions: todo %s: %v", id, err)
	}
	return rows
}

// Compare only with decisions that the recipient will see. A brief read can
// omit a local copy without losing the owner's answer on the goal.
func (s *Service) parentDecisions(ctx context.Context, parents []string, shown []managerstore.TodoDecisionRow) []managerstore.TodoDecisionRow {
	seen := map[[3]string]bool{}
	remember := func(d managerstore.TodoDecisionRow) bool {
		key := [3]string{d.Question, d.Choice, d.Reason}
		if !ownerDecision(d) || seen[key] {
			return false
		}
		seen[key] = true
		return true
	}
	for _, d := range shown {
		remember(d)
	}
	var out []managerstore.TodoDecisionRow
	for _, id := range parents {
		for _, d := range s.decisionsInForce(ctx, id) {
			if remember(d) {
				out = append(out, d)
			}
		}
	}
	return out
}

func (s *Service) todoHandoffDecisionsContext(ctx context.Context, todoID string) string {
	return s.renderTodoDecisionsContext(ctx, todoID, s.continuationTodos(todoID))
}

func (s *Service) renderTodoDecisionsContext(ctx context.Context, todoID string, ids []string) string {
	t, _ := s.todoNow(todoID)
	parents := slices.DeleteFunc(s.ancestorsOf(t), func(id string) bool { return slices.Contains(ids, id) })
	var list []managerstore.TodoDecisionRow
	for _, id := range ids {
		list = append(list, s.decisionsInForce(ctx, id)...)
	}
	list = append(list, s.parentDecisions(ctx, parents, list)...)
	if len(list) == 0 {
		return ""
	}
	return s.renderDecisionRows(ctx, todoID, slices.Concat(ids, parents), list, false)
}

// renderDecisionRows renders list (decisions of the to-dos ids, todoID the one the text is for) oldest first; added
// says they are decisions just made, not the ones in force so far.
func (s *Service) renderDecisionRows(ctx context.Context, todoID string, ids []string, list []managerstore.TodoDecisionRow, added bool) string {
	slices.SortFunc(list, func(a, b managerstore.TodoDecisionRow) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	todos := map[string]Todo{}
	agents := map[[2]string]string{}
	for _, id := range ids {
		if t, ok := s.todoNow(id); ok {
			todos[id] = t
			for _, a := range t.Agents {
				agents[[2]string{a.MachineID, a.SessionID}] = agentnaming.Name(a.Title)
			}
		}
	}
	loc := s.location(ctx)
	d := prompts.TodoDecisions{Language: s.replyLang(ctx, s.hello(ctx).Locale), Title: contextText(todos[todoID].Title), Added: added}
	for i, r := range list {
		var source, asker, ancestor string
		switch r.Source {
		case managerstore.DecisionOutcome: // todo_outcome.go: pulled out of a reply, the user did not make it
			source = prompts.TodoDecisionOutcome
			if todo, ok := todos[r.TodoID]; ok {
				if _, earlier := earlierPhase(todo, r); earlier {
					source = prompts.TodoDecisionEarlierOutcome
				}
			}
		case managerstore.DecisionAgent, managerstore.DecisionSupervisor: // an Agent made this call
			source = prompts.TodoDecisionAgent
		case managerstore.DecisionThread:
			source = prompts.TodoDecisionThread
		case managerstore.DecisionCard:
			source = prompts.TodoDecisionCard
			asker = contextText(oneLine(strings.TrimSpace(agents[[2]string{r.SourceMachine, r.SourceSession}])))
		}
		if r.TodoID != todoID {
			ancestor = strings.TrimSpace(todos[r.TodoID].Title)
			if ancestor == "" {
				ancestor = r.TodoID
			}
			ancestor = contextText(oneLine(ancestor))
		}
		d.Decisions = append(d.Decisions, prompts.TodoDecision{N: i + 1, Question: contextText(r.Question),
			Choice: contextText(r.Choice), Reason: contextText(r.Reason), When: r.CreatedAt.In(loc).Format("01-02 15:04"),
			Source: source, Asker: asker, Ancestor: ancestor})
	}
	return prompts.RenderTodoDecisions(d)
}

// contextText keeps a text from closing the context block it is put in (prompts.ContextBody), and indents its later lines under the item, so a text cannot pass for a
// decision of its own (a "\n2. Chose: …" line).
func contextText(s string) string {
	return strings.ReplaceAll(strings.TrimSpace(prompts.ContextBody(s)), "\n", "\n      ")
}

// withTodoDecisions puts the todo's and its continuation ancestors' decisions before text handed to an agent;
// text as it is without any.
func (s *Service) withTodoDecisions(ctx context.Context, todoID, text string) string {
	if strings.TrimSpace(text) == "" {
		return text
	}
	if c := s.todoHandoffDecisionsContext(ctx, todoID); c != "" {
		return c + "\n\n" + text
	}
	return text
}

func (s *Service) activeTodoOf(machine, session string) string {
	todoRead := s.todos.Read()
	defer todoRead.Close()
	return todoRead.ActiveOwner([2]string{machine, session})
}

func (s *Service) insertDecision(ctx context.Context, st todoStore, row managerstore.TodoDecisionRow) (bool, error) {
	ok, err := st.InsertTodoDecision(ctx, row)
	if err == nil && ok {
		s.decisionInserted(ctx, row)
	}
	return ok, err
}

func (s *Service) decisionInserted(ctx context.Context, row managerstore.TodoDecisionRow) {
	s.todoDecisionEvent(row)
	if row.Source == managerstore.DecisionManual {
		s.askTodoDecided(context.WithoutCancel(ctx), row)
	}
	s.parkDecided(context.WithoutCancel(ctx), row)
}
