package assistant

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/agentqueue"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo/projection"
	"github.com/shannon0321/jarvis/server/internal/assistant/workerror"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The To-dos view (#10226): what the manager works out for each to-do and for the list, by the pure projection in
// todo/projection (its rules: spec/fixtures/todo-view and spec/fixtures/todo-counts). This file is the adapter: it reads
// the to-dos as GET /api/v1/todos lists them, their runs' sessions and the owner's zone once per read, and hands them
// over as projection.Facts; the places also read the knowledge base's project titles. The routes call it once per read
// (todo_view_routes.go).

// todoProjection is a list's facts and their views, each ranked within its section; facts[i] and views[i] are the
// list's i-th row.
type todoProjection struct {
	facts []projection.Facts
	views []assistantwire.TodoSummary
}

// todoProjectionOf works out the view of every to-do of list at now. list holds the rows as GET /api/v1/todos lists
// them (formatTodo, with ask and orphaned). The sessions read are those of the active runs of the
// to-dos the projection reads as open (a failed start included, whose runs still date its last activity), each
// computer asked once (todoRunSessions), and with them the pending cards of those runs (todoFactsOf).
func (s *Service) todoProjectionOf(ctx context.Context, list []listedTodo, now time.Time) todoProjection {
	facts := s.todoFactsOf(ctx, list)
	return todoProjection{facts: facts, views: projection.Views(facts, now)}
}

// hasParkInteractionLink says whether this park's projection must retain its workers' pending cards, even after release.
func hasParkInteractionLink(v *Supervision) bool {
	return v != nil && v.State == reviewParked && v.Parked != nil && v.Parked.Evidence != nil && v.Parked.Evidence.Kind == parkExternalEvent && v.Parked.Evidence.InteractionID != ""
}

// todoFactsOf are the rows of list as the projection reads them, with their active runs' sessions and those runs'
// pending cards (todoRunCards), which say what a run that asks is asking (todoProjectionOf; todo_view_push.go works
// out the views of a part of the list from them).
func (s *Service) todoFactsOf(ctx context.Context, list []listedTodo) []projection.Facts {
	want := map[string]map[string]bool{} // by computer, the session ids of the open to-dos' active runs
	for i := range list {
		t := &list[i]
		linked := hasParkInteractionLink(t.Supervision)
		if t.DoneAt != nil {
			continue
		}
		for _, a := range t.Agents {
			if a.ReleasedAt != nil && !linked || a.DismissedAt != nil {
				continue
			}
			if want[a.MachineID] == nil {
				want[a.MachineID] = map[string]bool{}
			}
			want[a.MachineID][a.SessionID] = true
		}
		if m, sid, ok := supervisorRef(t.Supervision); ok { // whether it is alive (actorFacts)
			if want[m] == nil {
				want[m] = map[string]bool{}
			}
			want[m][sid] = true
		}
	}
	main, handed := s.handedToMain(ctx)
	if len(handed) > 0 { // whether Main is at work on them
		if want[main.MachineID] == nil {
			want[main.MachineID] = map[string]bool{}
		}
		want[main.MachineID][main.SessionID] = true
	}
	sessions := map[[2]string]proto.Session{}
	failed, unlisted := map[string]bool{}, map[string]bool{} // unlisted: it has not said yet what it runs (machineList)
	for machine, ids := range want {
		l, err := s.todoRunSessions(ctx, machine, ids)
		unlisted[machine] = !s.computerState(machine).listed
		failed[machine] = err != nil || unlisted[machine]
		for _, c := range l {
			c.MachineID = machine
			sessions[[2]string{machine, c.SessionID}] = c
		}
	}
	if row := sessions[[2]string{main.MachineID, main.SessionID}]; row.Status != proto.StatusWorking && row.Status != proto.StatusBlocked {
		maps.DeleteFunc(handed, func(_ string, h projection.Handed) bool { return h.Until.IsZero() }) // its computer, or its process, is gone
	}
	cards, ownerCards, mainPending := s.todoRunCards(want, main.SessionID)
	loc, queued := s.location(ctx), s.decisions.PendingTodos(ctx)
	facts, closeout := make([]projection.Facts, len(list)), s.closeoutStates(ctx, list)
	briefs := s.briefLinksNow().of
	dependencies := s.todoViewDependencies(ctx, list)
	conversation := s.supervisionConversations(ctx, main.SessionID)
	for i := range list {
		t := &list[i]
		linked := hasParkInteractionLink(t.Supervision)
		facts[i] = projectionFacts(*t, sessions, loc)
		if v := t.Supervision; v != nil {
			ref := v.Supervisor
			if t.AwaitingMain() {
				ref = s.closeoutTarget(ctx, t.Todo)
			}
			facts[i].SupervisingConversation = conversation(ref)
		}
		facts[i].Closeout = closeout[t.ID]
		facts[i].WaitingOn, facts[i].Unblocks = dependencies.waiting[t.ID], dependencies.unblocks[t.ID]
		facts[i].Queued = dependencies.queued[t.ID] || t.LaunchState == assistantwire.TodoLaunchQueued
		facts[i].OwnerCards, facts[i].MainPending, facts[i].Handed = ownerCards[t.ID], mainPending[t.ID], handed[t.ID]
		actorFacts(&facts[i], t.Supervision, sessions, unlisted, queued[t.ID])
		if id := briefs[t.ID]; id != "" {
			facts[i].Brief = &projection.Brief{ID: id}
		}
		if t.DoneAt != nil {
			continue
		}
		for _, a := range t.Agents {
			if a.ReleasedAt != nil && !linked || a.DismissedAt != nil {
				continue
			}
			// A computer that did not answer lists nothing: its runs read as offline, and the to-do gets no Inactive
			// mark.
			facts[i].Unreached = facts[i].Unreached || failed[a.MachineID]
			facts[i].Interactions = append(facts[i].Interactions, cards[[2]string{a.MachineID, a.SessionID}]...)
		}
	}
	return facts
}

// handedToMain are Main's conversation and the to-dos the owner gave it in messages it has yet to answer, by their id: such
// a message names the to-do in a context block.
func (s *Service) handedToMain(ctx context.Context) (SessionRef, map[string]projection.Handed) {
	cfg := s.settings(ctx)
	return SessionRef{MachineID: s.canonical(cfg.mainRouteMachine()), SessionID: cfg.Main}, s.handedTo(cfg.Main)
}

func (s *Service) handedTo(conversation string) map[string]projection.Handed {
	out := map[string]projection.Handed{}
	for _, m := range s.turnCtx.Unanswered(conversation) {
		for _, tag := range contextTagRe.FindAllStringSubmatch(m.Text, -1) {
			if id := contextAttrs(tag[1])["todo_id"]; id != "" {
				out[id] = projection.Handed{At: m.At, Until: m.Until}
			}
		}
	}
	return out
}

// turnMoved changes the turn book of a conversation, and tells the apps when what the owner gave Main moved with it.
func (s *Service) turnMoved(conversation string, change func()) {
	before := s.handedTo(conversation)
	change()
	if !maps.Equal(before, s.handedTo(conversation)) && s.isMain(context.Background(), conversation) {
		s.todosPushSoon()
	}
}

// todoRunCards are the pending cards of the sessions in want (by computer, the session ids), by computer and
// session, oldest first. A card of a space's conversation is marked Private on this copy, as the hub's push treats it
// (hub/push_payload.go askQuestion), so the view lets neither be answered from a row or a lock screen.
func (s *Service) todoRunCards(want map[string]map[string]bool, main string) (map[[2]string][]proto.Interaction, map[string][]proto.Interaction, map[string]time.Time) {
	cards, ownerCards, mainPending := map[[2]string][]proto.Interaction{}, map[string][]proto.Interaction{}, map[string]time.Time{}
	s.fleet.mu.Lock()
	for _, p := range s.fleet.interactions {
		if p.claimed {
			continue
		}
		ix := p.ix
		ix.Private = ix.Private || identity.InSpace(ix.Cwd)
		if r := p.route; r != nil && main != "" && r.to == main && ix.CreatedAt.After(mainPending[r.todo]) {
			mainPending[r.todo] = ix.CreatedAt
		}
		if p.told && p.ownerTodo != "" && projection.AdjudicationCard(ix.Kind) {
			if p.ownerMain.SessionID != "" {
				ix.MachineID, ix.SessionID, ix.SessionTitle = p.ownerMain.MachineID, p.ownerMain.SessionID, "Persona"
			}
			ownerCards[p.ownerTodo] = append(ownerCards[p.ownerTodo], ix)
		} else if want[ix.MachineID][ix.SessionID] {
			k := [2]string{ix.MachineID, ix.SessionID}
			cards[k] = append(cards[k], ix)
		}
	}
	s.fleet.mu.Unlock()
	for _, l := range cards {
		projection.OrderRunCards(l)
	}
	return cards, ownerCards, mainPending
}

// todoRunSessions are those of machine's sessions whose id is in want, each as the apps get it: the node's rows read
// as listedSession reads one, and for one the node no longer lists, the archive's row (archivedRow), which reads as
// offline as in the machine's whole list. Neither the computer's other sessions nor its archive's months of records
// are copied: a list read is on every GET /api/v1/todos. Without the fleet in this process, from the node's whole list
// (sessions). An error when the computer is not there or does not answer.
func (s *Service) todoRunSessions(ctx context.Context, machine string, want map[string]bool) ([]proto.Session, error) {
	if !s.fleetOn() || machine == DeviceAll {
		list, err := s.sessions(ctx, machine)
		if err != nil {
			return nil, err
		}
		kept := make([]proto.Session, 0, len(want))
		for i := range list {
			if want[list[i].SessionID] {
				kept = append(kept, list[i])
			}
		}
		return kept, nil
	}
	m, ok := s.fleetMachine(machine)
	if !ok {
		return nil, ErrNoDevice // as sessions.list says
	}
	mark := s.archiveMark()
	rows, _ := s.nodeSessionsWhere(m.ID, func(c *proto.Session) bool { return want[c.SessionID] })
	list, err := s.archivedListed(ctx, m.ID, s.decorateInventory(m.ID, rows, false), mark)
	if err != nil {
		s.logf("load agent archives: %v", err)
	}
	if len(list) < len(want) {
		listed := make(map[string]bool, len(list))
		for i := range list {
			listed[list[i].SessionID] = true
		}
		for sid := range want {
			if listed[sid] {
				continue
			}
			row, found, err := s.archivedRow(ctx, m.ID, sid)
			if err != nil {
				s.logf("load agent archives: %v", err)
			}
			if found {
				list = append(list, row)
			}
		}
	}
	return s.deletionRows(ctx, machine, list, false), nil
}

// supervisorRef is the supervisor Agent v names, when it names one rather than a conversation.
func supervisorRef(v *Supervision) (machine, session string, ok bool) {
	if v == nil {
		return "", "", false
	}
	return parseLeaderRef(v.Supervisor)
}

// actorFacts gives f what its next actor reads beyond the row: the owner's queue decisions about it, whether its
// supervisor Agent is gone as the stall watch reads it (not listed alive among sessions, its computer not one of
// unlisted), and who can recover each of its runs' turn errors.
func actorFacts(f *projection.Facts, v *Supervision, sessions map[[2]string]proto.Session, unlisted map[string]bool, decisions int) {
	f.Decisions = decisions
	if m, sid, ok := supervisorRef(v); ok && !unlisted[m] {
		c, listed := sessions[[2]string{m, sid}]
		f.SupervisorGone = !listed || !supervision.SupervisorAlive([]proto.Session{c}, sid)
	}
	for _, c := range f.Sessions {
		if c.TurnError != "" && f.Recovery == nil {
			f.Recovery = map[string]string{}
		}
		if c.TurnError != "" {
			f.Recovery[c.SessionID] = workerror.RecoverableBy(c.TurnErrorKind, c.TurnError)
		}
	}
}

// counts are the list's numbers.
func (p todoProjection) counts() assistantwire.TodoCounts { return projection.Counts(p.facts, p.views) }

// projectionFacts is listed row t as the projection reads it: the fields a decoder of the row's JSON would fill (the
// test TestProjectionFactsMatchTheList holds the two together), the sessions of its active runs, and the owner's zone.
func projectionFacts(t listedTodo, sessions map[[2]string]proto.Session, loc *time.Location) projection.Facts {
	linked := hasParkInteractionLink(t.Supervision)
	f := projection.Facts{ID: t.ID, Title: t.Title, DoneAt: t.DoneAt, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
		Origin: t.Origin, PlanID: t.PlanID, StartError: t.StartError, StartFailedAt: t.StartFailedAt, DoneBy: t.DoneBy, ReopenedAt: t.ReopenedAt,
		CancelledAt: t.CancelledAt, CancelledReason: t.CancelledReason, Quiet: t.Quiet, PRURL: t.PRURL,
		HasResponsible: t.Responsible != nil, RemindAt: t.RemindAt, DueAt: t.DueAt, DueDate: t.DueDate, Priority: t.Priority, Project: t.Project, Kind: t.Kind, SeenAt: t.SeenAt,
		PartOf: t.PartOf, Loc: loc}
	if t.Brief != nil {
		f.Brief = &projection.Brief{ID: t.Brief.ID}
	}
	f.RestoredAt, f.SomedayUntil = t.RestoredAt, t.SomedayUntil // the owner's marks on the hub
	f.Watched, f.WatchedWhat = t.Holds.Outside, t.Holds.What
	if t.Agents != nil {
		f.Agents = make([]projection.Agent, len(t.Agents))
	}
	for i, a := range t.Agents {
		f.Agents[i] = projection.Agent{MachineID: a.MachineID, SessionID: a.SessionID, ReleasedAt: a.ReleasedAt,
			Title: a.Title, StartError: a.StartError, DismissedAt: a.DismissedAt, Source: a.Source}
		if a.Assignment != nil {
			f.Agents[i].Assignment = &projection.Assignment{Title: a.Assignment.Title}
		}
		if c, ok := sessions[[2]string{a.MachineID, a.SessionID}]; ok && (a.ReleasedAt == nil || linked) && a.DismissedAt == nil {
			f.Sessions = append(f.Sessions, c)
		}
	}
	if v := t.Supervision; v != nil {
		f.Supervision = &projection.Supervision{Supervisor: v.Supervisor, State: v.State, PendingSince: v.PendingSince, UpdatedAt: v.UpdatedAt, NextCheckAt: v.NextCheckAt}
		if e := v.Escalation; e != nil {
			f.Supervision.Escalation = &projection.Escalation{Text: e.Text, At: e.At}
		}
		if p := v.Parked; p != nil {
			parked := &projection.Parked{Reason: p.Reason, Until: p.Until, WaitingOn: p.WaitingOn, Count: p.Count,
				Label: p.Label, Summary: p.Summary, Actor: p.Actor, Link: p.Link, Watch: p.Watch}
			if p.Evidence != nil && p.Evidence.InteractionID != "" {
				parked.Evidence = &projection.ParkEvidence{Kind: p.Evidence.Kind, InteractionID: p.Evidence.InteractionID}
			}
			f.Supervision.Parked = parked
		}
		if v.Reviews != nil {
			f.Supervision.Reviews = make([]projection.Review, len(v.Reviews))
		}
		for i, r := range v.Reviews {
			f.Supervision.Reviews[i] = projection.Review{At: r.At, Verdict: r.Verdict, Note: r.Note, Reason: r.Reason,
				Recommend: r.Recommend}
		}
		if v.Progress != nil {
			f.Supervision.Progress = &projection.Progress{At: v.Progress.At}
		}
	}
	if p := t.PRStatus; p != nil {
		f.PRStatus = &projection.PRStatus{URL: p.URL, State: p.State, Draft: p.Draft, CheckedAt: p.CheckedAt}
	}
	for _, p := range t.OtherPRs {
		f.OtherPRs = append(f.OtherPRs, projection.PRStatus{URL: p.URL, State: p.State, Draft: p.Draft, CheckedAt: p.CheckedAt})
	}
	if d := t.Delivery; d != nil {
		f.Delivery = &projection.Delivery{State: d.State, At: d.At, Owner: d.WaitsForOwner(), Gate: d.Gate}
	}
	if a := t.Ask; a != nil {
		f.Ask = &projection.Ask{Outcome: a.Outcome, Verdict: a.Verdict, Recommend: a.Recommend, AskedAt: a.AskedAt,
			Risk: a.Risk, Question: a.Question, Deadline: a.Deadline, Default: a.Default}
		for _, o := range a.Options {
			f.Ask.Options = append(f.Ask.Options, assistantwire.OwnerAskOption{Label: o.Label, LeadsTo: o.LeadsTo})
		}
	}
	return f
}

type todoViewDependencies struct {
	waiting, unblocks map[string][]assistantwire.TodoDependency
	queued            map[string]bool
}

// The launch projection has already evaluated explicit prerequisites. Add
// queue order here and derive both directions of the view from those edges.
func (s *Service) todoViewDependencies(ctx context.Context, list []listedTodo) todoViewDependencies {
	out := todoViewDependencies{
		waiting:  map[string][]assistantwire.TodoDependency{},
		unblocks: map[string][]assistantwire.TodoDependency{},
		queued:   map[string]bool{},
	}
	type taskRef struct {
		title, parent          string
		closed, ended, pending bool
	}
	book := map[string]taskRef{}
	edges := map[string][]string{}
	visible := make(map[string]bool, len(list))
	for _, t := range list {
		visible[t.ID] = true
		if len(t.PrerequisiteBlockers) != 0 {
			edges[t.ID] = t.PrerequisiteBlockers
		}
	}
	var other []Todo
	todoRead := s.todos.Read()
	for id, t := range todoRead.Entries() {
		pending := pendingTodoStart(*t)
		book[id] = taskRef{title: t.Title, parent: t.PartOf, closed: t.DoneAt != nil,
			ended: t.Cancelled() || t.DoneBy == db.DoneBySuperseded, pending: pending}
		if !visible[id] && pending && (len(t.After) > 0 || t.PlanID != "" || t.Supervision != nil) {
			other = append(other, copyTodoLocked(t))
		}
	}
	todoRead.Close()
	// A partial view still needs the reverse edges from omitted tasks.
	history := s.planHistoryOnce()
	for _, t := range other {
		task, _, err := s.prerequisiteTask(ctx, t, history)
		if err != nil {
			s.logf("task %s: read dependency view: %v", t.ID, err)
			continue
		}
		if blockers := s.requestBlockers(ctx, task); len(blockers) != 0 {
			edges[t.ID] = blockers
		}
	}
	queue, err := s.agentQueue.Waiting(ctx)
	if err != nil {
		s.logf("task view: read Agent queue: %v", err)
	}
	tail := map[agentqueue.Agent]string{}
	for _, entry := range queue {
		if t, ok := book[entry.TodoID]; !ok || t.closed {
			continue
		}
		behindID := cmp.Or(tail[entry.Agent], entry.Behind)
		tail[entry.Agent] = entry.TodoID
		out.queued[entry.TodoID] = true
		if behind, ok := book[behindID]; ok && !behind.closed && !behind.ended {
			edges[entry.TodoID] = append(slices.Clone(edges[entry.TodoID]), behindID)
		}
	}
	ref := func(id, peer string, ended bool) assistantwire.TodoDependency {
		t, ok := book[id]
		r := assistantwire.TodoDependency{ID: id, Title: t.title, Ended: ended}
		if !ok {
			r.Title = id
		}
		if t.parent != book[peer].parent {
			r.Parent = book[t.parent].title
		}
		return r
	}
	for id, deps := range edges {
		t, ok := book[id]
		if !ok || !t.pending {
			continue
		}
		for _, dep := range cleanIDs(deps) {
			other, found := book[dep]
			out.waiting[id] = append(out.waiting[id], ref(dep, id, !found || other.ended))
			out.unblocks[dep] = append(out.unblocks[dep], ref(id, dep, false))
		}
	}
	for _, refs := range out.unblocks {
		slices.SortFunc(refs, func(a, b assistantwire.TodoDependency) int { return strings.Compare(a.ID, b.ID) })
	}
	return out
}
