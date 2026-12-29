package inboxconsumers

// bound_todo (builtin/bound-todo) sends an Inbox item's new version to the open to-do bound to it, without a model: an
// item that names the to-do's pull request or issue (inbox.todo_forward.enabled), and a linked GitHub discussion's new
// messages (assistant.inbox_signals). It goes once per version, to the to-do's latest linked agent, queued while that
// works and resumed if it stopped but not by the owner, else to the conversation that supervises the to-do. A send that
// may have arrived is only sent again by the owner's retry, to the same conversation. Only a connector's item goes: a
// push says of itself whatever its caller wrote.

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// boundContentRunes clips the item's words in the message.
const boundContentRunes = 2400

// Todos is what bound_todo reads of the to-dos, their agents and the owner, and where it notes a send.
type Todos interface {
	// Switches: links is inbox.todo_forward.enabled, an item naming an open to-do's pull request or issue goes to it;
	// comments is assistant.inbox_signals, a linked GitHub discussion's new messages go to its to-do's worker.
	Switches(ctx context.Context) (links, comments bool)
	// Open are the open to-dos.
	Open(ctx context.Context) ([]Todo, error)
	// Current is the open to-do a link to a to-do stands for now: itself, or the one that carries on its closed work.
	Current(id string) (string, bool)
	// Owner is the owner's name: the owner's own words go back to no agent.
	Owner(ctx context.Context) string
	// Sessions are a computer's conversations as it lists them now; why says why they cannot be read.
	Sessions(ctx context.Context, machine string) (list []proto.Session, why string)
	// Noted records in the to-do's feed what became of a version.
	Noted(ctx context.Context, item assistantwire.InboxBoundItem, sent assistantwire.InboxTodoForward)
}

// Todo is an open to-do as bound_todo reads it.
type Todo struct {
	ID, Title string
	URLs      []string     // its pull requests and its repositories' links
	Agents    []BoundAgent // the conversations bound to it
	// Comments: its worker takes a linked discussion's new messages (supervised by a conversation, not by an agent).
	Comments bool
}

// BoundAgent is a conversation bound to a to-do.
type BoundAgent struct {
	Machine, Session string
	LinkedAt         time.Time
}

func (t Todo) bound(machine, session string) bool {
	return slices.ContainsFunc(t.Agents, func(a BoundAgent) bool { return a.Machine == machine && a.Session == session })
}

// PlanBound adds a bound_todo row for each open item whose version a to-do is owed and has none yet. It runs after the
// Inbox has linked items to to-dos (every round); it reads the store, so it runs under no lock.
func (d *Domain) PlanBound(ctx context.Context) {
	st, todos := d.deps.Store(), d.deps.Todos
	if st == nil || todos == nil {
		return
	}
	links, comments := todos.Switches(ctx)
	if !links && !comments {
		return
	}
	items, own, err := d.deps.Book.BoundItems(ctx)
	if err == nil && len(items) == 0 {
		return
	}
	var router *boundRouter
	if err == nil {
		router, err = d.router(ctx, links, comments, own)
	}
	if err != nil {
		d.deps.Logf("inbox: plan the to-do sends: %v", err)
		return
	}
	var due []assistantwire.InboxBoundItem
	var ids []string
	for _, it := range items {
		if m, ok := router.match(it); ok && !sentAlready(it, m.todo.ID) {
			due, ids = append(due, it), append(ids, it.Event.ItemID)
		}
	}
	if len(due) == 0 {
		return
	}
	rows, err := st.InboxDeliveriesOf(ctx, ids)
	if err != nil {
		d.deps.Logf("inbox: plan the to-do sends: %v", err)
		return
	}
	planned := map[[2]string]bool{}
	for _, r := range rows {
		if r.RuleID == assistantwire.InboxRuleBoundTodo {
			planned[[2]string{r.ItemID, r.Version}] = true
		}
	}
	now := d.deps.Clock.Now().UTC()
	for _, it := range due {
		ev := it.Event
		if planned[[2]string{ev.ItemID, ev.Version}] {
			continue
		}
		if _, err := st.AddInboxDelivery(ctx, managerstore.InboxDelivery{RuleID: assistantwire.InboxRuleBoundTodo, ItemID: ev.ItemID,
			Version: ev.Version, Source: ev.Source, AdapterID: ev.AdapterID, BatchKey: ev.ThreadKey,
			State:     assistantwire.InboxDeliveryPending,
			NotBefore: now, CreatedAt: now, UpdatedAt: now}); err != nil {
			d.deps.Logf("inbox: plan the to-do send of %s: %v", ev.ItemID, err)
			continue
		}
		d.Signal()
	}
}

// sentAlready: that version went to that to-do already, as its item notes, also once the ledger's row is purged.
func sentAlready(it assistantwire.InboxBoundItem, todo string) bool {
	s := it.Sent
	return s != nil && s.TodoID == todo && s.Status != assistantwire.InboxForwardFailed &&
		(s.Last == "" || it.Last == "" || s.Last == it.Last)
}

func (d *Domain) router(ctx context.Context, links, comments bool, own []string) (*boundRouter, error) {
	open, err := d.deps.Todos.Open(ctx)
	if err != nil {
		return nil, err
	}
	todos := make(map[string]Todo, len(open))
	for _, t := range open {
		todos[t.ID] = t
	}
	return &boundRouter{links: links, comments: comments, todos: todos, index: newBoundIndex(open),
		current: d.deps.Todos.Current, owner: d.deps.Todos.Owner(ctx), ownMail: own}, nil
}

// boundSend is one attempt of a row: the item as it is now and the to-do it goes to.
type boundSend struct {
	row   managerstore.InboxDelivery
	item  assistantwire.InboxBoundItem
	match boundMatch
}

// sendBound sends what the row's item holds now to its to-do, and is the row as that left it. An item deleted, filed or
// moved on to a new version meanwhile, or one no open to-do is bound to any more, has nothing to send.
func (d *Domain) sendBound(ctx context.Context, r managerstore.InboxDelivery) managerstore.InboxDelivery {
	items, own, err := d.deps.Book.BoundItems(ctx, r.ItemID)
	switch {
	case err != nil:
		return ended(r, d.deps.Clock.Now(), "", false, err)
	case len(items) == 0:
		return d.skip(r, assistantwire.InboxReasonFiled)
	case items[0].Event.Version != r.Version:
		return d.skip(r, assistantwire.InboxReasonSuperseded)
	}
	links, comments := d.deps.Todos.Switches(ctx)
	router, err := d.router(ctx, links, comments, own)
	if err != nil {
		return ended(r, d.deps.Clock.Now(), "", false, err)
	}
	m, ok := router.match(items[0])
	if !ok {
		return d.skip(r, assistantwire.InboxReasonUnbound)
	}
	return d.deliverBound(ctx, boundSend{row: r, item: items[0], match: m})
}

func (d *Domain) skip(r managerstore.InboxDelivery, reason string) managerstore.InboxDelivery {
	r = ended(r, d.deps.Clock.Now(), "", false, nil)
	r.State, r.Reason = assistantwire.InboxDeliverySkipped, reason
	return r
}

// deliverBound sends s to the to-do's worker, else to its supervisor. An earlier attempt that may have reached a
// conversation goes to that one or stays uncertain: anywhere else could be the second copy.
func (d *Domain) deliverBound(ctx context.Context, s boundSend) managerstore.InboxDelivery {
	it, todo := s.item, s.match.todo
	machine, session, retry := sessionRef(s.row.OutcomeRef)
	retry = retry && todo.bound(machine, session)
	if retry {
		todo.Agents = []BoundAgent{{Machine: machine, Session: session}}
	}
	msg := prompts.BoundInboxMessage{ID: s.row.RunID, ItemID: it.Event.ItemID, Source: it.Event.Source,
		Title: textfmt.Clip(textfmt.OneLine(it.Title), 200), Author: author(it), URL: s.match.url, Match: s.match.kind,
		TodoID: todo.ID, Content: textfmt.Clip(cmp.Or(strings.TrimSpace(it.Context), strings.TrimSpace(it.Body),
			strings.TrimSpace(it.Preview)), boundContentRunes)}
	worker, why, ok := d.worker(ctx, todo)
	if !ok {
		if retry {
			return uncertainRow(s.row, d.deps.Clock.Now(), s.row.OutcomeRef, fmt.Errorf("%s", why))
		}
		return d.handOver(ctx, s, msg, why)
	}
	stopped := worker.Status == proto.StatusOffline || worker.ReadOnlyReason == "stopped"
	ref, uncertain, err := d.deps.Agents.Deliver(ctx, AgentTarget{Kind: TargetBoundTodo, TodoID: todo.ID, Conversation: worker,
		Stopped: stopped}, AgentDeliveryRequest{RunID: s.row.RunID, Event: it.Event, URL: s.match.url,
		Text: prompts.RenderBoundInboxMessage(msg)})
	to := "session:" + worker.MachineID + "/" + worker.SessionID
	switch {
	case err == nil:
		status := assistantwire.InboxForwardSent
		switch {
		case stopped:
			status = assistantwire.InboxForwardResumed
		case worker.Status == proto.StatusWorking || worker.State == proto.StateWorking:
			status = assistantwire.InboxForwardQueued
		}
		return d.delivered(ctx, s, status, ref, "")
	case uncertain || retry:
		return uncertainRow(s.row, d.deps.Clock.Now(), to, err)
	}
	return d.handOver(ctx, s, msg, textfmt.Clip(textfmt.OneLine(err.Error()), 240))
}

// uncertainRow keeps the conversation that may have the send: the owner's retry goes to it.
func uncertainRow(r managerstore.InboxDelivery, now time.Time, ref string, err error) managerstore.InboxDelivery {
	r = ended(r, now, "", true, err)
	r.OutcomeRef = ref
	return r
}

// worker is the conversation that takes the to-do's sends: its latest linked agent that runs, else its latest stopped
// one. why says why there is none.
func (d *Domain) worker(ctx context.Context, todo Todo) (proto.Session, string, bool) {
	agents := slices.Clone(todo.Agents)
	slices.Reverse(agents) // of two linked at once, the later listed goes first
	slices.SortStableFunc(agents, func(a, b BoundAgent) int { return b.LinkedAt.Compare(a.LinkedAt) })
	lists, downs := map[string][]proto.Session{}, map[string]string{}
	var stopped *proto.Session
	why := ""
	for _, a := range agents {
		if _, read := lists[a.Machine]; !read {
			lists[a.Machine], downs[a.Machine] = d.deps.Todos.Sessions(ctx, a.Machine)
		}
		if down := downs[a.Machine]; down != "" {
			why = cmp.Or(why, down)
			continue
		}
		i := slices.IndexFunc(lists[a.Machine], func(s proto.Session) bool { return s.SessionID == a.Session })
		if i < 0 {
			why = cmp.Or(why, fmt.Sprintf("bound session %s/%s not found", a.Machine, textfmt.Short(a.Session)))
			continue
		}
		s := lists[a.Machine][i]
		s.MachineID = a.Machine
		if s.Status != proto.StatusOffline && s.ReadOnlyReason != "stopped" {
			return s, "", true
		}
		if stopped == nil {
			stopped = &s
		}
	}
	switch {
	case stopped != nil:
		return *stopped, "", true
	case len(agents) == 0:
		return proto.Session{}, "no bound agent on to-do", false
	}
	return proto.Session{}, cmp.Or(why, "no usable bound agent"), false
}

// handOver gives what the to-do's agent could not take to the conversation that supervises it.
func (d *Domain) handOver(ctx context.Context, s boundSend, msg prompts.BoundInboxMessage, why string) managerstore.InboxDelivery {
	why = textfmt.Clip(textfmt.OneLine(why), 240)
	ref, uncertain, err := d.deps.Agents.Deliver(ctx, AgentTarget{Kind: TargetSupervisor, TodoID: s.match.todo.ID},
		AgentDeliveryRequest{RunID: s.row.RunID, Event: s.item.Event, URL: s.match.url, Text: prompts.RenderBoundInboxFallback(
			prompts.BoundInboxFallback{BoundInboxMessage: msg, Task: textfmt.Clip(textfmt.OneLine(s.match.todo.Title), 120), Reason: why})})
	if err != nil {
		r := ended(s.row, d.deps.Clock.Now(), "", uncertain, fmt.Errorf("%s (%w)", why, err))
		if !uncertain {
			d.note(ctx, s, assistantwire.InboxForwardFailed, "", r.Error, false)
		}
		return r
	}
	return d.delivered(ctx, s, assistantwire.InboxForwardFallback, ref, why)
}

// delivered records a version that went: on the row, on the item and in the to-do's feed.
func (d *Domain) delivered(ctx context.Context, s boundSend, status, ref, why string) managerstore.InboxDelivery {
	r := ended(s.row, d.deps.Clock.Now(), ref, false, nil)
	r.Outcome = d.outcome(ctx, status)
	to := ref
	if status == assistantwire.InboxForwardFallback {
		to = "" // the item notes the to-do's agent it went to, not the supervisor
	}
	d.note(ctx, s, status, to, why, true)
	return r
}

// note records on the item and its to-do what became of the version; a repeated failure is noted once.
func (d *Domain) note(ctx context.Context, s boundSend, status, ref, why string, went bool) {
	sent := assistantwire.InboxTodoForward{TodoID: s.match.todo.ID, TodoTitle: s.match.todo.Title, CanonicalURL: s.match.url,
		MatchKind: s.match.kind, Status: status, Reason: why, ForwardedAt: d.deps.Clock.Now().UTC(), Last: s.item.Last}
	sent.MachineID, sent.SessionID, _ = sessionRef(ref)
	if d.deps.Book.Sent(ctx, s.item.Event.ItemID, sent) || went {
		d.deps.Todos.Noted(ctx, s.item, sent)
	}
}

// outcome is the line a delivered row says.
func (d *Domain) outcome(ctx context.Context, status string) string {
	lang := i18n.Default
	if d.deps.Lang != nil {
		lang = d.deps.Lang(ctx)
	}
	switch status {
	case assistantwire.InboxForwardQueued:
		return i18n.T(lang, "assistant-inboxview.bound_queued")
	case assistantwire.InboxForwardResumed:
		return i18n.T(lang, "assistant-inboxview.bound_resumed")
	case assistantwire.InboxForwardFallback:
		return i18n.T(lang, "assistant-inboxview.bound_fallback")
	}
	return i18n.T(lang, "assistant-inboxview.bound_forwarded")
}

func author(it assistantwire.InboxBoundItem) string {
	s := strings.TrimSpace(it.Sender)
	if s == "" && it.Mail != nil {
		s = strings.TrimSpace(it.Mail.Author)
	}
	return textfmt.OneLine(cmp.Or(s, "unknown"))
}

// sessionRef reads a "session:<machine>/<session>" ref.
func sessionRef(ref string) (machine, session string, ok bool) {
	rest, ok := strings.CutPrefix(ref, "session:")
	if !ok {
		return "", "", false
	}
	return strings.Cut(rest, "/")
}
