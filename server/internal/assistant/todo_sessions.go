package assistant

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/agentnaming"
	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
	"github.com/shannon0321/jarvis/server/internal/assistant/fleettext"
	tododomain "github.com/shannon0321/jarvis/server/internal/assistant/todo"
	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The todos and the machines' session lists (sessions.changed, "Following spawned agents", "herdr marks and reconciling"):
// an online agent in a workspace linked to a todo, or spawned by an agent of one, joins it; the herdr panes of the
// agents that work for open todos carry the persona_todo marks (the node keeps them, todo.sync_session_tokens); the
// links keep the agents' titles and start errors for when they are gone from the lists. And what the hub shows of the
// todos: the report in the snapshot (TodoReport).

// Node methods the todos call through device.call.
const (
	deviceTodoTokens = "todo.sync_session_tokens" // {tokens: {session_id: {name: value}}} → {}
	// {session_id, close_terminal: true} → {closed}: the user's "Archive and close" (agent_archive_close.go); without
	// close_terminal a node since #4754 only stops the agent.
	deviceSessionRetire = "session.retire"
	// {session_id, retire?} → {stopped}: the agent quits, its terminal stays (tasks_close.go, tasks_idle.go,
	// supervise_leader.go; node retire.go). A node before #4754 does not know it: a refusal, nothing closed.
	deviceSessionStop = "session.stop"
)

// todosSessionsChanged: machine's node sent its session list.
func (s *Service) todosSessionsChanged(ctx context.Context, d DeviceSessions) {
	if !s.todosLoaded() { // read with the first snapshot; not on every list while the store can't be read
		return
	}
	if s.autoLinkTodos(d.MachineID, d.Sessions) {
		s.linksChanged(ctx)
		s.todosChanged(ctx)
	}
	s.updateTodoAgentSnapshots(ctx, d.MachineID, d.Sessions)
	s.nodeConnected(d.MachineID, d.Connected)
	s.syncTodoTokens(d.MachineID, d.Sessions)
}

// delayedDoneCreationStore is the database's guarded automatic link for an exact done creation-id. Stores without it
// must not fall back to the manual upsert, which could override a newer manual membership.
type delayedDoneCreationStore interface {
	AutoLinkUnlinkedTodoAgentOfDoneTask(ctx context.Context, todoID, machineID, sessionID, title, cwd, agent, startError, source, via string, linkedAt time.Time) (bool, []string, error)
}

// linkDelayedDoneCreation handles a session whose persisted creation id names a card closed after its start outcome
// became unknown. It is not a general done-card auto-link: only that exact identity qualifies, prior/dismissed links are
// left alone, and the session does not fall through to workspace or chat adoption. handled means the done identity was
// recognized (including an already linked session), so the ordinary open-todo passes must skip it; linked reports a new
// retained link whose change notifications the outer autoLinkTodos caller publishes with the others.
func (s *Service) linkDelayedDoneCreation(machine string, c proto.Session, creationID, startError string) (handled, linked bool) {
	key := [2]string{machine, c.SessionID}
	finishTodoWrite := s.todos.BeginWrite()
	todoRead := s.todos.Read()
	target := todoRead.Item(creationID)
	done := target != nil && target.DoneAt != nil
	eligible := done && todoRead.ActiveOwner(key) == ""
	if eligible {
		for _, a := range target.Agents {
			if a.MachineID == machine && a.SessionID == c.SessionID {
				eligible = false // automatic links are never reactivated, including dismissed ones
				break
			}
		}
	}
	todoRead.Close()
	if !done {
		finishTodoWrite()
		return false, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if !eligible {
		finishTodoWrite()
		s.retractStartUnknown(ctx, creationID)
		return true, false
	}
	linked, err := s.writeDelayedDoneCreation(ctx, creationID, machine, c, startError, time.Now().UTC())
	finishTodoWrite()
	if err != nil {
		s.logf("todos: delayed creation-id link %s on %s/%s: %v", creationID, machine, c.SessionID, err)
	}
	// The exact done identity is confirmed on every handled path, not only after insertion. The provisional unknown
	// result is stale even when membership was already present, dismissed, or guarded by a newer manual choice (#5732).
	s.retractStartUnknown(ctx, creationID)
	return true, linked
}

// writeDelayedDoneCreation persists an exact done creation-id with the same guards as every other automatic link.
// the Todo write order is held. The database commits first; memory mirrors only an actual insert and its released ids, so a
// newer manual membership that made the guarded insert a no-op is never overridden locally either.
func (s *Service) writeDelayedDoneCreation(ctx context.Context, todoID, machine string, c proto.Session, startError string, linkedAt time.Time) (bool, error) {
	st := s.todoDB()
	if st == nil {
		if _, _, err := s.writeTodoAgentLink(ctx, todoID, machine, c.SessionID, agentnaming.Name(c.Title), c.Cwd, c.Agent, startError, "assistant_start", todoID, tododomain.LinkFinishedAgent); err != nil {
			return false, err
		}
		return true, nil
	}
	safe, ok := st.(delayedDoneCreationStore)
	if !ok {
		return false, fmt.Errorf("store lacks guarded done creation-id auto-link")
	}
	inserted, released, err := safe.AutoLinkUnlinkedTodoAgentOfDoneTask(ctx, todoID, machine, c.SessionID, agentnaming.Name(c.Title), c.Cwd, c.Agent, startError, "assistant_start", todoID, linkedAt)
	if err != nil || !inserted {
		return false, err
	}
	todoEdit := s.todos.Edit()
	defer todoEdit.Close()
	for _, oid := range released {
		other := todoEdit.Item(oid)
		if other == nil {
			continue
		}
		for i := range other.Agents {
			a := &other.Agents[i]
			if a.MachineID == machine && a.SessionID == c.SessionID && a.ReleasedAt == nil {
				a.ReleasedAt = &linkedAt
				other.UpdatedAt = linkedAt
			}
		}
	}
	target := todoEdit.Item(todoID)
	if target != nil {
		// The guarded insert proved no target row existed. Keep that rule in memory too: no dismissed row is revived.
		found := false
		for _, a := range target.Agents {
			found = found || a.MachineID == machine && a.SessionID == c.SessionID
		}
		if !found {
			target.Agents = append(target.Agents, TodoAgent{MachineID: machine, SessionID: c.SessionID, LinkedAt: linkedAt, Title: c.Title,
				Cwd: c.Cwd, Agent: c.Agent, StartError: startError, Source: "assistant_start", Via: todoID})
			target.UpdatedAt = linkedAt
		}
	}
	return true, nil
}

// autoLinkTodos links the online agents of machine that join a todo on their own: spawned by an agent of an open todo
// (persona_from, the session's spawn_from), or in a workspace linked to one; never one that works for another todo
// now, or that was ever on the todo (dismissed included). Open-todo links are memory first, so the report says them at
// once, then go to the store and are undone when it fails; the delayed done-creation path above uses the direct durable
// write shared with the immediate start confirmations. True when any was linked, so the caller publishes every change.
func (s *Service) autoLinkTodos(machine string, sessions []proto.Session) bool {
	ctx, cancel := context.WithTimeout(s.runCtx(), 3*time.Second)
	origins := s.agents.TaskSpawnOrigins(ctx, machine, sessions, s.a2aTaskWorker)
	cancel()
	startErrors := s.startErrorsOf(machine, sessions)
	doneCreations := map[[2]string]bool{}
	doneLinked := false
	for _, c := range sessions {
		if c.Status == proto.StatusOffline {
			continue
		}
		if creationID := c.CreationID(); creationID != "" {
			handled, linked := s.linkDelayedDoneCreation(machine, c, creationID, startErrors.of(c))
			doneCreations[[2]string{machine, c.SessionID}] = handled
			doneLinked = doneLinked || linked
		}
	}

	finishTodoWrite := s.todos.BeginWrite()
	sessions = agents.AnnotateTaskSpawns(machine, sessions, origins, s.a2aTaskWorker)
	now := time.Now().UTC()
	var pending []tododomain.AutoLink

	todoEdit := s.todos.Edit()
	link := func(c proto.Session, target *Todo, source, via string) {
		agent := TodoAgent{MachineID: machine, SessionID: c.SessionID, LinkedAt: now, Title: agentnaming.Name(c.Title),
			Cwd: c.Cwd, Agent: c.Agent, StartError: startErrors.of(c), Source: source, Via: via}
		if entry, ok := todoEdit.ProvisionAgent(target.ID, agent); ok {
			pending = append(pending, entry)
		}
	}
	todoEdit.ObserveBotmux(machine, sessions, now)
	byChat := todoEdit.ChatOwners(now)
	for _, c := range sessions {
		if c.Status == proto.StatusOffline {
			continue
		}
		key := [2]string{machine, c.SessionID}
		if doneCreations[key] {
			continue
		}

		// 1. Assistant start: a to-do made before session.start carries the same creation id. This links an
		// unanswered start without guessing from cwd or adopting a manually opened session (#5732).
		if creationID := c.CreationID(); creationID != "" && todoEdit.ActiveOwner(key) == "" {
			if target, ok := todoEdit.Find(creationID); ok && target.InPlay() {
				link(c, target, "assistant_start", creationID)
			}
		}

		// 2. Spawned derivation: <todo_id>@<parent machine>/<parent session>
		if todoID, parent, ok := strings.Cut(c.SpawnFrom, "@"); ok && todoEdit.ActiveOwner(key) == "" {
			if target, ok := todoEdit.Find(todoID); ok && target.InPlay() {
				link(c, target, "spawned", parent)
			}
		}

		// 3. Space auto link
		if todoEdit.ActiveOwner(key) == "" {
			if spKey := sessionSpaceKey(machine, c); spKey != "" {
				if targetID, ok := todoEdit.FindWorkspaceOwner(spKey); ok {
					if target, ok := todoEdit.Find(targetID); ok && target.InPlay() {
						link(c, target, "space", spKey)
					}
				}
			}
		}

		// 3. botmux dispatch: the topic was opened by `botmux dispatch` from a session working for an open todo
		if c.Topic != "" && todoEdit.ActiveOwner(key) == "" {
			if parent, ok := todoEdit.Dispatcher(c.Topic); ok && parent != key {
				if target, ok := todoEdit.Find(todoEdit.ActiveOwner(parent)); ok && target.DoneAt == nil {
					link(c, target, "spawned", parent[0]+"/"+parent[1])
				}
			}
		}

		// 4. botmux chat: the todo most of the chat's other online agents work for, by twice the next one at least
		if c.Chat != "" && todoEdit.ActiveOwner(key) == "" {
			if targetID := tododomain.ChatMajority(byChat[c.Chat], key); targetID != "" {
				if target, ok := todoEdit.Find(targetID); ok && target.DoneAt == nil {
					link(c, target, "chat", c.Chat)
				}
			}
		}
	}
	todoEdit.Close()
	finishTodoWrite()

	if len(pending) > 0 {
		if st := s.todoDB(); st != nil {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				undone := false
				for _, item := range pending {
					result, err := s.todos.CommitProvisionalAgent(ctx, st, item)
					undone = undone || result.Undone
					if result.Inserted && item.Agent.Source == "assistant_start" {
						s.retractStartUnknown(ctx, item.TodoID)
					}
					if result.StoreRefused {
						s.logf("todos: auto-link %s on %s/%s not kept (rolling back): %v", item.TodoID, item.Agent.MachineID, item.Agent.SessionID, err)
					}
				}
				if undone {
					s.linksChanged(ctx)
					s.todosChanged(ctx)
				}
			}()
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			for _, item := range pending {
				if item.Agent.Source == "assistant_start" {
					s.retractStartUnknown(ctx, item.TodoID)
				}
			}
		}
	}
	return doneLinked || len(pending) > 0
}

func (s *Service) a2aTaskWorker(ref agents.Ref, created time.Time) (string, bool) {
	todoRead := s.todos.Read()
	defer todoRead.Close()
	t := todoRead.AssignedItem([2]string{ref.Machine, ref.Session})
	if t == nil {
		return "", false
	}
	for _, member := range t.Agents {
		if member.MachineID == ref.Machine && member.SessionID == ref.Session && member.Active() {
			if t.Supervision != nil && t.Supervision.Supervisor != "" && member.Source != "leader" && member.Source != "review" &&
				(!created.Before(member.LinkedAt) || member.Source == "spawned") {
				return t.ID, true
			}
			break
		}
	}
	return "", true
}

// updateTodoAgentSnapshots keeps the title and start error of the agents that work for todos as their sessions now
// say (written in the background, once per agent at a time).
func (s *Service) updateTodoAgentSnapshots(ctx context.Context, machine string, list []proto.Session) {
	type update struct{ sessionID, title, startError string }
	var needUpdate []update
	startErrors := s.startErrorsOf(machine, list)
	todoEdit := s.todos.Edit()
	for _, c := range list {
		key := [2]string{machine, c.SessionID}
		if todoEdit.SyncingSnapshot(key) {
			continue // deduplicate in-flight writes
		}
		t := todoEdit.AssignedItem(key)
		if t == nil {
			continue
		}
		for _, a := range t.Agents {
			if a.MachineID == machine && a.SessionID == c.SessionID && a.ReleasedAt == nil {
				title := agentnaming.Snapshot(a.Title, c)
				if startError := startErrors.of(c); title != a.Title || startError != a.StartError {
					todoEdit.SetSnapshotSyncing(key, true)
					needUpdate = append(needUpdate, update{c.SessionID, title, startError})
				}
				break
			}
		}
	}
	todoEdit.Close()
	if len(needUpdate) == 0 {
		return
	}
	st := s.todoDB()
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		changed := false
		for _, item := range needUpdate {
			key := [2]string{machine, item.sessionID}
			var err error
			if st != nil {
				err = st.UpdateTodoAgentSnapshot(ctx, machine, item.sessionID, item.title, item.startError)
			}
			todoEdit := s.todos.Edit()
			todoEdit.SetSnapshotSyncing(key, false)
			if err == nil {
				changed = true
				if t := todoEdit.AssignedItem(key); t != nil {
					for i := range t.Agents {
						if t.Agents[i].MachineID == machine && t.Agents[i].SessionID == item.sessionID && t.Agents[i].ReleasedAt == nil {
							if item.title != "" {
								t.Agents[i].Title = item.title
							}
							t.Agents[i].StartError = item.startError
							break
						}
					}
					t.UpdatedAt = time.Now().UTC()
				}
			} else {
				s.logf("todos: snapshot update %s/%s failed: %v", machine, item.sessionID, err)
			}
			todoEdit.Close()
		}
		if changed {
			s.todosChanged(ctx)
		}
	}()
}

// ---- the herdr marks ----

// nodeConnected forgets what machine's node was told when its connection to the hub is a new one: a node that
// restarted has no marks (it only reconciles once told), so the next list sends them all again.
func (s *Service) nodeConnected(machine string, at time.Time) {
	ts := s.tokenSyncOf(machine)
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if !at.Equal(ts.connected) {
		ts.connected, ts.told = at, false
	}
}

// tokenSync is one machine's marks: its latest session list, what its node was last told, one send at a time.
type tokenSync struct {
	mu       sync.Mutex
	sessions []tokenRow // nil: no list from its node since the assistant started
	dirty    bool
	sending  bool
	last     map[string]map[string]string
	told     bool // the node has last (it was sent since its connection began)
	// connected: when the node's connection began, as its last list said (nodeConnected).
	connected time.Time
}

func (s *Service) tokenSyncOf(machine string) *tokenSync {
	b := &s.todos
	b.tokensMu.Lock()
	defer b.tokensMu.Unlock()
	if b.tokens == nil {
		b.tokens = map[string]*tokenSync{}
	}
	ts := b.tokens[machine]
	if ts == nil {
		ts = &tokenSync{}
		b.tokens[machine] = ts
	}
	return ts
}

// syncTodoTokens tells machine's node the marks its panes should carry, from its session list (nil: the last one its
// node sent, or the hub's), when they changed; one send at a time per machine.
func (s *Service) syncTodoTokens(machine string, sessions []proto.Session) {
	ts := s.tokenSyncOf(machine)
	ts.mu.Lock()
	if sessions != nil {
		ts.sessions = tokenRows(sessions)
	}
	ts.dirty = true
	if ts.sending {
		ts.mu.Unlock()
		return
	}
	ts.sending = true
	ts.mu.Unlock()

	go func() {
		for {
			ts.mu.Lock()
			if !ts.dirty {
				ts.sending = false
				ts.mu.Unlock()
				return
			}
			ts.dirty = false
			list := ts.sessions
			ts.mu.Unlock()
			if list == nil { // no list from its node since the assistant started: the hub's
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				got, err := s.sessions(ctx, machine)
				cancel()
				if err != nil {
					continue
				}
				list = tokenRows(got)
			}

			expected := s.expectedTodoTokens(machine, list)

			ts.mu.Lock()
			// Nothing to mark and nothing told yet: nothing to say (a machine without herdr would refuse every list).
			same := sameTokens(ts.last, expected) && (ts.told || len(expected) == 0)
			ts.mu.Unlock()
			if same {
				continue
			}

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			err := s.call(ctx, machine, deviceTodoTokens, map[string]any{"tokens": expected}, nil)
			cancel()

			ts.mu.Lock()
			if err != nil {
				s.logf("todos: sync tokens to %s failed: %v", machine, err)
				ts.told = false
			} else {
				ts.last, ts.told = cloneTokens(expected), true
			}
			ts.mu.Unlock()
		}
	}()
}

// syncLinkedTodoTokens: the links changed: the machines whose agents' links look different from the last time get
// their marks again.
func (s *Service) syncLinkedTodoTokens() {
	now := map[[2]string]string{}
	todoRead := s.todos.Read()
	for key, id := range todoRead.ActiveOwners() {
		if t := todoRead.Item(id); t != nil && t.DoneAt == nil {
			now[key] = t.ID + "\x00" + t.Title
		}
	}
	todoRead.Close()
	b := &s.todos
	b.tokensMu.Lock()
	machines := map[string]bool{}
	for key, v := range now {
		if b.linked[key] != v {
			machines[key[0]] = true
		}
	}
	for key := range b.linked {
		if _, ok := now[key]; !ok {
			machines[key[0]] = true
		}
	}
	b.linked = now
	b.tokensMu.Unlock()
	for id := range machines {
		s.syncTodoTokens(id, nil)
	}
}

// tokenRow is what of a session its marks are worked out from (expectedTodoTokens): a list of these is kept for each
// machine while the todos are loaded, not a copy of its whole sessions.
type tokenRow struct {
	SessionID, Status, PaneID, SpaceKind string
}

// tokenRows are list's token rows; non-nil for a non-nil list, even an empty one.
func tokenRows(list []proto.Session) []tokenRow {
	out := make([]tokenRow, 0, len(list))
	for i := range list { // by index: a range value copies every (large) session it passes
		out = append(out, tokenRow{SessionID: list[i].SessionID, Status: list[i].Status, PaneID: list[i].PaneID,
			SpaceKind: list[i].SpaceKind})
	}
	return out
}

// expectedTodoTokens are the marks of machine's online herdr panes whose agents work for open todos, by session id
// (#873).
func (s *Service) expectedTodoTokens(machine string, list []tokenRow) map[string]map[string]string {
	byID := make(map[string]tokenRow, len(list))
	for _, c := range list {
		byID[c.SessionID] = c
	}
	todoRead := s.todos.Read()
	defer todoRead.Close()
	expected := make(map[string]map[string]string)
	for key, todoID := range todoRead.ActiveOwners() {
		if key[0] != machine {
			continue
		}
		t, ok := todoRead.Find(todoID)
		if !ok || t.DoneAt != nil {
			continue
		}
		c, ok := byID[key[1]]
		if !ok || c.Status == proto.StatusOffline || c.PaneID == "" {
			continue
		}
		// only herdr host panes receive metadata tokens
		if c.SpaceKind != "" && c.SpaceKind != host.Herdr || host.ParsePane(c.PaneID).Kind != host.Herdr {
			continue
		}
		expected[key[1]] = map[string]string{
			"persona_todo":     t.Title,
			"persona_todo_ref": fmt.Sprintf("%s@%s/%s", t.ID, machine, key[1]),
		}
	}
	return expected
}

func sameTokens(a, b map[string]map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for id, m1 := range a {
		m2, ok := b[id]
		if !ok || len(m1) != len(m2) {
			return false
		}
		for k, v1 := range m1 {
			if v2, ok := m2[k]; !ok || v1 != v2 {
				return false
			}
		}
	}
	return true
}

func cloneTokens(m map[string]map[string]string) map[string]map[string]string {
	if m == nil {
		return nil
	}
	out := make(map[string]map[string]string, len(m))
	for id, tokens := range m {
		inner := make(map[string]string, len(tokens))
		for k, v := range tokens {
			inner[k] = v
		}
		out[id] = inner
	}
	return out
}

// ---- what the hub shows ----

// Older nodes can still report the rollout's active copy of a task goal.
// Settle only that task's generated objective after its Agent has stopped.
func (s *Service) settleClosedTaskGoals(machine string, list []proto.Session) {
	var candidates map[string]int
	for i := range list {
		row := &list[i]
		if (row.Agent != "codex" && row.Agent != "claude") || row.Goal == nil || row.Goal.Status != proto.GoalActive ||
			row.Goal.UpdatedAt.IsZero() || row.Starting || row.Status == proto.StatusWorking {
			continue
		}
		if candidates == nil {
			candidates = map[string]int{}
		}
		candidates[row.SessionID] = i
	}
	if len(candidates) == 0 {
		return
	}
	todoRead := s.todos.Read()
	defer todoRead.Close()
	outcomes := map[string]*Todo{}
	for _, t := range todoRead.Entries() {
		if t.DoneAt == nil || t.Supervision == nil || len(t.Supervision.DoneWhen) == 0 {
			continue
		}
		objective := ""
		for _, a := range t.Agents {
			i, ok := candidates[a.SessionID]
			if a.MachineID != machine || !ok {
				continue
			}
			row := &list[i]
			if row.Goal.UpdatedAt.After(*t.DoneAt) || row.Goal.UpdatedAt.Before(t.CreatedAt) {
				continue
			}
			if old := outcomes[a.SessionID]; old != nil && !t.DoneAt.After(*old.DoneAt) {
				continue
			}
			if objective == "" {
				objective = strings.Join(strings.Fields(prompts.RenderTaskGoal(t.Supervision.DoneWhen)), " ")
			}
			if row.Goal.Objective == objective {
				outcomes[a.SessionID] = t
			}
		}
	}
	for sid, t := range outcomes {
		row := &list[candidates[sid]]
		if t.Cancelled() {
			row.Goal = nil
		} else {
			goal := *row.Goal
			goal.Status, goal.UpdatedAt = proto.GoalComplete, *t.DoneAt
			row.Goal = &goal
		}
	}
}

// quietKeep is how long after its task was done an agent of a quiet task stays quiet in the report (the hub's pushes
// leave it out); older ones are dropped to keep the report small.
const quietKeep = 7 * 24 * time.Hour

// todoReport is the report for the snapshot; nil when the todos can't be read.
func (s *Service) todoReport(ctx context.Context) *TodoReport {
	if s.ensureTodosLoaded(ctx) != nil {
		return nil
	}
	now := time.Now()
	todoRead := s.todos.Read()
	defer todoRead.Close()
	r := &TodoReport{Links: []TodoLink{}}
	for key, id := range todoRead.ActiveOwners() {
		if t := todoRead.Item(id); t != nil && t.DoneAt == nil {
			r.Links = append(r.Links, TodoLink{MachineID: key[0], SessionID: key[1], TodoID: t.ID, Title: t.Title, Task: t.Origin != ""})
		}
	}
	completed := map[[2]string]*Todo{}
	for _, t := range todoRead.Entries() {
		// CompletedTodo is a "Completed" navigation label, not a closed-row dump: cancellation is a separate outcome (#5732).
		if t.DoneAt == nil || t.Cancelled() {
			continue
		}
		for _, a := range t.Agents {
			key := [2]string{a.MachineID, a.SessionID}
			if a.DismissedAt != nil || todoRead.ActiveOwner(key) != "" {
				continue
			}
			old := completed[key]
			if old == nil || t.DoneAt.After(*old.DoneAt) || t.DoneAt.Equal(*old.DoneAt) && t.ID > old.ID {
				completed[key] = t
			}
		}
	}
	for key, t := range completed {
		r.Completed = append(r.Completed, TodoLink{MachineID: key[0], SessionID: key[1], TodoID: t.ID, Title: t.Title})
	}
	for key := range s.quietSessionsLocked(todoRead, now) {
		r.Quiet = append(r.Quiet, SessionRef{MachineID: key[0], SessionID: key[1]})
	}
	for key := range todoRead.SupervisorSessions() {
		r.Supervisors = append(r.Supervisors, SessionRef{MachineID: key[0], SessionID: key[1]})
	}
	sort.Slice(r.Links, func(i, j int) bool {
		return r.Links[i].MachineID+"/"+r.Links[i].SessionID < r.Links[j].MachineID+"/"+r.Links[j].SessionID
	})
	sort.Slice(r.Completed, func(i, j int) bool {
		return r.Completed[i].MachineID+"/"+r.Completed[i].SessionID < r.Completed[j].MachineID+"/"+r.Completed[j].SessionID
	})
	sort.Slice(r.Quiet, func(i, j int) bool {
		return r.Quiet[i].MachineID+"/"+r.Quiet[i].SessionID < r.Quiet[j].MachineID+"/"+r.Quiet[j].SessionID
	})
	sort.Slice(r.Supervisors, func(i, j int) bool {
		return r.Supervisors[i].MachineID+"/"+r.Supervisors[i].SessionID < r.Supervisors[j].MachineID+"/"+r.Supervisors[j].SessionID
	})
	return r
}

// quietSessionsLocked are the agents (machine, session) of quiet tasks (#1731), done ones too (for quietKeep): a quiet
// task's agent stays out of pushes and badges after the task is closed, unless it now works for another todo that is
// not quiet. the inventory is pinned.
func (s *Service) quietSessionsLocked(todoRead tododomain.Inventory, now time.Time) map[[2]string]bool {
	out := map[[2]string]bool{}
	for _, t := range todoRead.Entries() {
		if !t.Quiet || t.DoneAt != nil && now.Sub(*t.DoneAt) > quietKeep {
			continue
		}
		for _, a := range t.Agents {
			if a.DismissedAt == nil {
				out[[2]string{a.MachineID, a.SessionID}] = true
			}
		}
	}
	for key, id := range todoRead.ActiveOwners() {
		if t := todoRead.Item(id); out[key] && t != nil && !t.Quiet {
			delete(out, key)
		}
	}
	for key := range reviewerSessionsIn(todoRead) { // a review's reviewer never pushes (supervise_autoreview.go)
		out[key] = true
	}
	return out
}

// sessionStartErrors are the start_error of a session list's coded refusals as the apps get them (decorateInventory),
// by session: the hub's sentence in the user's language, naming the machine (#1642). A todo's agent keeps the same.
type sessionStartErrors map[string]string

// of is c's start_error: its sentence when it has one, else the node's text.
func (e sessionStartErrors) of(c proto.Session) string {
	if text, ok := e[c.SessionID]; ok {
		return text
	}
	return c.StartError
}

// startErrorsOf words list's coded refusals on machine (nil: none has one). Before any lock: it reads the settings.
func (s *Service) startErrorsOf(machine string, list []proto.Session) sessionStartErrors {
	var out sessionStartErrors
	var lang i18n.Lang
	for _, c := range list {
		if c.StartErrorCode == "" {
			continue
		}
		if out == nil {
			out, lang = sessionStartErrors{}, s.lang(context.Background())
		}
		out[c.SessionID] = fleettext.StartErrorText(lang, s.machineName(machine), c)
	}
	return out
}

// openTodoOfAgent is the open todo agent mid/sid is active on, whoever opened it (taskOf: only an assistant
// conversation's).
func (s *Service) openTodoOfAgent(mid, sid string) (Todo, bool) {
	todoRead := s.todos.Read()
	t := todoRead.AssignedItem([2]string{mid, sid})
	if t == nil || t.DoneAt != nil {
		todoRead.Close()
		return Todo{}, false
	}
	out := copyTodoLocked(t)
	todoRead.Close()
	s.fillHolds(&out)
	return out, true
}

// lastTodoOfAgent preserves ownership for completed work until its Agent is reassigned.
func (s *Service) lastTodoOfAgent(ctx context.Context, machine, id string) string {
	if s.ensureTodosLoaded(ctx) != nil {
		return ""
	}
	todoRead := s.todos.Read()
	defer todoRead.Close()
	if todo := todoRead.ActiveOwner([2]string{machine, id}); todo != "" {
		return todo
	}
	// A completed task still owns its Agent's subsequent requests until it is reassigned.
	var latest time.Time
	var found string
	for _, todo := range todoRead.Entries() {
		for _, agent := range todo.Agents {
			if agent.MachineID == machine && agent.SessionID == id && (found == "" || agent.LinkedAt.After(latest) || agent.LinkedAt.Equal(latest) && todo.ID > found) {
				found, latest = todo.ID, agent.LinkedAt
			}
		}
	}
	return found
}

// openTaskOf reports the active ownership and last activity of a session's task.
func (s *Service) openTaskOf(key [2]string) (open bool, touched time.Time) {
	todoRead := s.todos.Read()
	defer todoRead.Close()
	id, ok := todoRead.FindActiveOwner(key)
	if !ok {
		return false, time.Time{}
	}
	t := todoRead.Item(id)
	if t == nil {
		return true, time.Time{}
	}
	return true, t.UpdatedAt
}

// openTodoSessionIDs is the sessions on machine linked to a still-open todo. An adoption must never take one: it
// already belongs to another task, however fresh and same-directory it looks. The bool is false when the todo book
// could not be read, in which case callers fail closed and skip the heuristic for this attempt.
func (s *Service) openTodoSessionIDs(ctx context.Context, machine string) (map[string]bool, bool) {
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return nil, false
	}
	todoRead := s.todos.Read()
	defer todoRead.Close()
	out := make(map[string]bool)
	for key := range todoRead.ActiveOwners() {
		if key[0] == machine {
			out[key[1]] = true
		}
	}
	return out, true
}

func (s *Service) parkedSession(machine, session string) bool {
	todoRead := s.todos.Read()
	defer todoRead.Close()
	t := todoRead.AssignedItem([2]string{machine, session})
	return t != nil && t.DoneAt == nil && t.Supervision.Parking() != nil
}

func (s *Service) leaderWorkerLinked(id string, agent TodoAgent) bool {
	machine := s.canonical(agent.MachineID)
	if !agent.Active() || s.isWorkMachine(machine) {
		return false
	}
	todoRead := s.todos.Read()
	defer todoRead.Close()
	todo := todoRead.Item(id)
	if todo == nil || !slices.ContainsFunc(todo.Agents, func(a TodoAgent) bool {
		return a.Active() && a.Source != sourceLeader && a.SessionID == agent.SessionID &&
			s.sameMachine(a.MachineID, machine) && a.LinkedAt.Equal(agent.LinkedAt)
	}) {
		return false
	}
	if open := todoRead.ActiveOwner([2]string{machine, agent.SessionID}); open != "" {
		return open == id
	}
	// A later link to another todo can leave this session's old row intact.
	for other, t := range todoRead.Entries() {
		if other != id && slices.ContainsFunc(t.Agents, func(a TodoAgent) bool {
			return a.SessionID == agent.SessionID && s.sameMachine(a.MachineID, machine) && !a.LinkedAt.Before(agent.LinkedAt)
		}) {
			return false
		}
	}
	return true
}

func (s *Service) hasSupervisedTodo(machine, session string) bool {
	todoRead := s.todos.Read()
	defer todoRead.Close()
	t := todoRead.AssignedItem([2]string{machine, session})
	return t != nil && t.DoneAt == nil && t.Supervision != nil && t.Supervision.Supervisor != ""
}

func (s *Service) supervises(ref string) bool {
	todoRead := s.todos.Read()
	defer todoRead.Close()
	for _, t := range todoRead.Entries() {
		if t.DoneAt == nil && t.Supervision != nil && t.Supervision.Supervisor == ref {
			return true
		}
	}
	return false
}
