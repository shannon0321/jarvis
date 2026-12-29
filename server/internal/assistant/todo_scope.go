package assistant

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo/events"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// What an extension's token (todos.read, todos.write) is shown of the to-dos (#10941
// "Never shown to extensions"): nothing of one whose history may hold the words of a space hidden from extensions, as
// of a chat of the space. One rule (todosHidden) decides every way a to-do leaves the manager for an extension: GET
// /api/v1/todos leaves it out (extensionRows), every route of one to-do (/api/v1/todos/{id}…) answers 404 as for a
// to-do that does not exist, a write as a read (todoScoped), and neither todo.changed nor todo.decision is sent of it
// (the extension event queue); one whose verdict cannot be told yet (events.Untold) waits for it instead. A
// to-do is hidden with any of its steps, whose asks and line its row's view carries, and with any to-do on its brief,
// whose log and lineage its row carries, so every row an extension is shown is a device's, byte for byte; the list's
// counts are a device's. Nor can an extension take a run in the space, or one off a to-do it is not shown, onto one of
// its own (todoTakeRefused), and what told a to-do's history stays: a link keeps a directory in the space
// (writeTodoAgentLink), and a space's unlink, move or void releases such a link rather than delete it, in the same
// write (spaceLinksOf).

// feedConversationStore reads the conversations of every to-do's history in one query (db.FeedConversations).
type feedConversationStore interface {
	FeedConversations(ctx context.Context, refs, kinds []string) (map[string][]string, error)
}

// The database tells it: a store that is it but lacked it would hide every to-do from an extension.
var _ feedConversationStore = (*managerstore.Store)(nil)

var errNoFeedConversations = errors.New("this store cannot tell the conversations of a to-do's history")

// todoTakeRetrySeconds is the Retry-After of an extension's take of a run its computer does not list yet: a computer
// lists a session it just started within a few seconds.
const todoTakeRetrySeconds = 2

// evidenceOf copies a Todo's privacy-relevant history while the Todo book is locked.
func evidenceOf(t *Todo) *events.Evidence {
	e := &events.Evidence{
		Conversations: []string{t.Origin},
		Open:          t.DoneAt == nil,
		Links:         make([]events.Link, 0, len(t.Agents)),
	}
	if t.Supervision != nil {
		e.Conversations = append(e.Conversations, t.Supervision.Supervisor)
	}
	for _, a := range t.Agents {
		e.Links = append(e.Links, events.Link{MachineID: a.MachineID, SessionID: a.SessionID, Cwd: a.Cwd, Active: a.Active()})
	}
	return e
}

// todosHidden are those of to-dos ids an extension's token is not shown, by id (other to-dos it had to decide too):
// The visibility verdict covers their history and related work.
func (s *Service) todosHidden(ctx context.Context, ids []string, read map[[2]string]proto.Session) map[string]bool {
	v := s.todoVerdicts(ctx, ids, nil, read)
	hidden := make(map[string]bool, len(v))
	for id, verdict := range v {
		hidden[id] = verdict != events.Shown
	}
	return hidden
}

// todoVerdicts are whether an extension's token is shown each of to-dos ids, by id (other to-dos it had to decide
// too), with gone the to-dos no longer kept as they last were (a deletion's todo.changed). A
// to-do's own history may hold a space's words when a conversation it came from or was written in is of a space
// hidden from extensions (its origin, its supervisor, those of the feed's items about it, todoFeedConversations), or one
// of the runs it ever had works there, its link released, dismissed (which the apps' row leaves out) or done included;
// and a to-do is hidden with any of its steps and any to-do on its brief (above). It is decided from the to-dos as the
// manager keeps them, never only from what is live now, and it fails closed as /interactions/history does
// (extensionHiddenCards): a conversation whose space cannot be told (conversationSpaces: not listed, never noted, no
// deletion record), a history whose conversations cannot be read, or a run whose link keeps no directory and whose
// session cannot be read, makes it events.Untold, and a to-do asked about that is no longer kept events.Hidden. read are
// sessions already read of the active runs of the open to-dos (todoFactsOf: a list's view), by computer and id; the
// others its views would read are read in one call a computer, so the verdict is the same whichever route asks, and
// the conversations are told at once.
func (s *Service) todoVerdicts(ctx context.Context, ids []string, gone map[string]*events.Evidence, read map[[2]string]proto.Session) map[string]events.Verdict {
	briefs := s.briefLinksNow()
	asked := make(map[string]bool, len(ids))
	for _, id := range ids {
		asked[id] = true
	}
	// The to-dos to decide: those asked about, and to each its steps and the to-dos on its brief, until none is new.
	ev := map[string]*events.Evidence{} // nil: one not kept
	steps := map[string][]string{}      // by the to-do they are steps of
	todoRead := s.todos.Read()
	for id, t := range todoRead.Entries() {
		if t.PartOf != "" {
			steps[t.PartOf] = append(steps[t.PartOf], id)
		}
	}
	for queue := slices.Clone(ids); len(queue) > 0; queue = queue[1:] {
		id := queue[0]
		if _, ok := ev[id]; ok {
			continue
		}
		if t, ok := todoRead.Find(id); ok {
			ev[id] = evidenceOf(t)
		} else if e, ok := gone[id]; ok {
			ev[id] = e
		} else {
			ev[id] = nil
			continue
		}
		queue = append(queue, steps[id]...)
		for mate := range briefs.on[briefs.of[id]] {
			queue = append(queue, mate)
		}
	}
	todoRead.Close()
	decided := make([]string, 0, len(ev))
	for id := range ev {
		decided = append(decided, id)
	}
	slices.Sort(decided)

	// own: what each to-do's own history says, one for every to-do decided (a caller tells one decided from one it
	// did not ask about). A brief's to-do since deleted says nothing; one asked about is hidden.
	own := make(map[string]events.Verdict, len(ev))
	raise := func(id string, v events.Verdict) { own[id] = max(own[id], v) }
	for _, id := range decided {
		own[id] = events.Shown
		e := ev[id]
		if e == nil {
			if asked[id] {
				own[id] = events.Hidden
			}
			continue
		}
		// Where a run started, as its link keeps it, is its space for good.
		if slices.ContainsFunc(e.Links, func(a events.Link) bool {
			c, seen := read[[2]string{a.MachineID, a.SessionID}]
			return s.trackPolicy(ctx, identity.SpaceAt(a.Cwd)).HideFromExtensions ||
				seen && s.trackPolicy(ctx, runSpace(c)).HideFromExtensions
		}) {
			own[id] = events.Hidden
		}
	}
	// open are the to-dos nothing has hidden yet: those that are only untold are read on, for what would hide them.
	open := func() []string {
		return slices.DeleteFunc(slices.Clone(decided), func(id string) bool { return ev[id] == nil || own[id] == events.Hidden })
	}
	// Then the conversations they came from and those of their history.
	if todos := open(); len(todos) > 0 {
		feed, err := s.todoFeedConversations(ctx, todos)
		if err != nil {
			s.logf("todos: the conversations of their history: %v", err)
		}
		var conversations []string
		for _, id := range todos {
			conversations = append(conversations, ev[id].Conversations...)
			conversations = append(conversations, feed[id]...)
		}
		bad := s.unshownConversations(ctx, conversations)
		var untold []string
		for c, hidden := range bad {
			if !hidden {
				untold = append(untold, c)
			}
		}
		slices.Sort(untold)
		s.spaceBackfillWant(untold) // for their computers to list them, so they are noted (conversation_space_backfill.go)
		for _, id := range todos {
			if err != nil {
				raise(id, events.Untold)
			}
			for _, c := range append(slices.Clone(ev[id].Conversations), feed[id]...) {
				if hidden, unshown := bad[c]; hidden {
					raise(id, events.Hidden)
				} else if unshown {
					raise(id, events.Untold)
				}
			}
		}
	}
	// Last their runs, each computer asked once: the active runs of the open ones the read did not read, and every run
	// whose link keeps no directory. One whose link keeps a directory outside the space is told by it when its computer
	// does not list it; one that keeps none cannot be told then.
	todos, want := open(), map[string]map[string]bool{}
	for _, id := range todos {
		for _, a := range ev[id].Links {
			if _, seen := read[[2]string{a.MachineID, a.SessionID}]; !seen && (a.Cwd == "" || ev[id].Open && a.Active) {
				if want[a.MachineID] == nil {
					want[a.MachineID] = map[string]bool{}
				}
				want[a.MachineID][a.SessionID] = true
			}
		}
	}
	listed := map[[2]string]proto.Session{}
	for machine, sids := range want {
		list, err := s.todoRunSessions(ctx, machine, sids)
		if err != nil {
			continue
		}
		for _, c := range list {
			if sids[c.SessionID] {
				listed[[2]string{machine, c.SessionID}] = c
			}
		}
	}
	for _, id := range todos {
		for _, a := range ev[id].Links {
			run := [2]string{a.MachineID, a.SessionID}
			if _, seen := read[run]; seen {
				continue // told above
			}
			switch c, ok := listed[run]; {
			case ok && s.trackPolicy(ctx, runSpace(c)).HideFromExtensions:
				raise(id, events.Hidden)
			case !ok && a.Cwd == "":
				raise(id, events.Untold)
			}
		}
	}

	// A to-do is hidden with its steps and the to-dos on its brief, as each of them is.
	verdicts := maps.Clone(own)
	for changed := true; changed; {
		changed = false
		for _, id := range decided {
			if ev[id] == nil {
				continue
			}
			v := verdicts[id]
			for _, c := range steps[id] {
				v = max(v, verdicts[c])
			}
			for mate := range briefs.on[briefs.of[id]] {
				v = max(v, verdicts[mate])
			}
			if v != verdicts[id] {
				verdicts[id], changed = v, true
			}
		}
	}
	return verdicts
}

// unshownConversations are those of conversations (a to-do's origin, supervisor or history; "" the assistant's own)
// that are of a space hidden from extensions (true) or whose space cannot be told (false), as conversationSpaces tells
// them all at once; those of the assistant's own space are left out.
func (s *Service) unshownConversations(ctx context.Context, conversations []string) map[string]bool {
	out := map[string]bool{}
	for c, t := range s.conversationSpaces(ctx, conversations) {
		if !t.known || s.trackPolicy(ctx, t.space).HideFromExtensions {
			out[c] = t.known
		}
	}
	return out
}

// supervisorOf is the conversation that follows to-do t up ("" none).
func supervisorOf(t Todo) string {
	if t.Supervision == nil {
		return ""
	}
	return t.Supervision.Supervisor
}

// conversationSpace is the space of the conversation a to-do names, id ("" the assistant's own, as for no
// conversation), and whether it could be told, as conversationSpaces tells it.
func (s *Service) conversationSpace(ctx context.Context, id string) (string, bool) {
	t := s.conversationSpaces(ctx, []string{id})[id]
	return t.space, t.known
}

// leaderSpace is the space of task leader agent machine/sid, and whether it could be told: a space's when any of its
// links keeps a directory there (identity.SpaceAt: a subfolder counts, this only hides), else outside any when one
// keeps a directory, else as its computer lists it (runSpace).
func (s *Service) leaderSpace(ctx context.Context, machine, sid string) (string, bool) {
	todoRead := s.todos.Read()
	space, kept := "", false
	for _, t := range todoRead.Entries() {
		for _, a := range t.Agents {
			if a.MachineID == machine && a.SessionID == sid && a.Cwd != "" {
				if space == "" {
					space = identity.SpaceAt(a.Cwd)
				}
				kept = true
			}
		}
	}
	todoRead.Close()
	if space != "" {
		return space, true
	} else if kept {
		return "", true
	}
	list, err := s.todoRunSessions(ctx, machine, map[string]bool{sid: true})
	if err != nil {
		return "", false
	}
	for _, c := range list {
		if c.SessionID == sid {
			return runSpace(c), true
		}
	}
	return "", false
}

var todoScopeFeedKinds = []string{feedRouted, feedReceipt, feedAnswered, feedTask, feedReport, feedReview}

// todoFeedConversations are the conversations the feed's items about each of to-dos ids were written in, by to-do
// (every item of todoScopeFeedKinds): from the store in one query, else from memory. An error when the store cannot tell.
func (s *Service) todoFeedConversations(ctx context.Context, ids []string) (map[string][]string, error) {
	if st := s.store(); st != nil {
		fc, ok := st.(feedConversationStore)
		if !ok {
			return nil, errNoFeedConversations
		}
		return fc.FeedConversations(ctx, ids, todoScopeFeedKinds)
	}
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	out := map[string][]string{}
	s.tasks.mu.Lock()
	for _, list := range s.tasks.feed {
		for _, it := range list {
			if want[it.Ref] && slices.Contains(todoScopeFeedKinds, it.Kind) && !slices.Contains(out[it.Ref], it.Conversation) {
				out[it.Ref] = append(out[it.Ref], it.Conversation)
			}
		}
	}
	s.tasks.mu.Unlock()
	return out, nil
}

// feedByRef are the feed's items of kinds about ref in every conversation (the origin's, a supervisor's, "" for a
// hand-written to-do's relays), the newest limit of them, newest first: from the store (FeedByRef), else from memory.
func (s *Service) feedByRef(ctx context.Context, ref string, kinds []string, limit int) ([]managerstore.FeedRow, error) {
	if st := s.store(); st != nil {
		return st.FeedByRef(ctx, ref, kinds, limit)
	}
	var rows []managerstore.FeedRow
	s.tasks.mu.Lock()
	for _, list := range s.tasks.feed {
		for _, it := range list {
			if it.Ref == ref && slices.Contains(kinds, it.Kind) {
				rows = append(rows, managerstore.FeedRow{ID: it.ID, Conversation: it.Conversation, At: it.At, Kind: it.Kind, Ref: it.Ref, Body: it.Body})
			}
		}
	}
	s.tasks.mu.Unlock()
	slices.SortFunc(rows, func(a, b managerstore.FeedRow) int { return cmp.Or(b.At.Compare(a.At), strings.Compare(b.ID, a.ID)) })
	return rows[:min(len(rows), limit)], nil
}

// extensionRows are the rows of list (GET /api/v1/todos, p its projection) an extension's token is shown: those of
// the to-dos todosHidden does not hide, each as a device reads it. The views' sessions are not read again.
func (s *Service) extensionRows(ctx context.Context, list []listedTodo, p todoProjection) []listedTodo {
	read := map[[2]string]proto.Session{}
	for _, f := range p.facts {
		for _, c := range f.Sessions {
			read[[2]string{c.MachineID, c.SessionID}] = c
		}
	}
	ids := make([]string, len(list))
	for i := range list {
		ids[i] = list[i].ID
	}
	hidden := s.todosHidden(ctx, ids, read)
	out := make([]listedTodo, 0, len(list))
	for _, t := range list {
		if !hidden[t.ID] {
			out = append(out, t)
		}
	}
	return out
}

// todoScoped is route fn of one to-do (/api/v1/todos/{id}…) as an extension's token reaches it: a to-do it is not
// shown answers 404 as one that does not exist, a write as a read, before the route reads or changes anything (a
// space run's title echoed by a write, a link that told its history taken off). s.handle puts every such route
// behind it, so a route added later is too.
func (s *Service) todoScoped(fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(RoleHeader) == roleExtension {
			ctx, id := r.Context(), r.PathValue("id")
			if err := s.ensureTodosLoaded(ctx); err != nil {
				apierr.Write(w, http.StatusServiceUnavailable, errTodosUnavailable)
				return
			}
			todoRead := s.todos.Read()
			_, kept := todoRead.Find(id)
			todoRead.Close()
			if kept && s.todosHidden(ctx, []string{id}, nil)[id] {
				apierr.WriteCode(w, http.StatusNotFound, "todo_not_found", i18n.Err("assistant-todos.not_found"))
				return
			}
		}
		fn(w, r)
	}
}

// todoTakeRefused says whether an extension's token may not take run c of computer mid onto a to-do (PUT
// …/agents/{mid}/{sid}, and each run a PUT …/spaces brings): one in a space hidden from extensions, as /sessions answers
// 404 for a chat of the space, and one linked to a to-do it is not shown, since the link would move the run off it.
func (s *Service) todoTakeRefused(ctx context.Context, mid string, c proto.Session) bool {
	if s.trackPolicy(ctx, runSpace(c)).HideFromExtensions {
		return true
	}
	var holders []string
	todoRead := s.todos.Read()
	for id, t := range todoRead.Entries() {
		if slices.ContainsFunc(t.Agents, func(a TodoAgent) bool {
			return a.MachineID == mid && a.SessionID == c.SessionID && a.ReleasedAt == nil
		}) {
			holders = append(holders, id)
		}
	}
	todoRead.Close()
	hidden := s.todosHidden(ctx, holders, nil)
	return slices.ContainsFunc(holders, func(id string) bool { return hidden[id] })
}

// spaceTakeRefused says whether an extension's token may not link space mid/space to to-do id: the space is another
// to-do's that it is not shown (the link would take it and its runs off that one), or a run in it now is one
// todoTakeRefused refuses.
func (s *Service) spaceTakeRefused(ctx context.Context, id, mid, space string) bool {
	key := spaceKey(mid, space)
	todoRead := s.todos.Read()
	holder := todoRead.WorkspaceOwner(key)
	todoRead.Close()
	if holder != "" && holder != id && s.todosHidden(ctx, []string{holder}, nil)[holder] {
		return true
	}
	list, _ := s.sessions(ctx, mid) // none read: the link takes none of them either (linkTodoSpace)
	return slices.ContainsFunc(list, func(c proto.Session) bool {
		return sessionSpaceKey(mid, c) == key && c.Status != proto.StatusOffline && s.todoTakeRefused(ctx, mid, c)
	})
}
