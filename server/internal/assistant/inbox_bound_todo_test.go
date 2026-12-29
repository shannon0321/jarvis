package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/inbox"
	"github.com/shannon0321/jarvis/server/internal/assistant/repository"
	"github.com/shannon0321/jarvis/server/internal/assistant/repositorystore"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// bound_todo through the manager: the to-dos, sessions, resume and supervisor seams its consumer sends by.

// linkedRepos is the ledger's database with repository links of the test's own, and a relay queue that can fail.
type linkedRepos struct {
	*repositorystore.Store
	links      map[string][]repository.TaskRepository
	failRelays atomic.Bool
}

func (l *linkedRepos) ListTodoRepositories(_ context.Context, ids []string) (map[string][]repository.TaskRepository, error) {
	out := map[string][]repository.TaskRepository{}
	for _, id := range ids {
		if rows := l.links[id]; len(rows) > 0 {
			out[id] = rows
		}
	}
	return out, nil
}

func (l *linkedRepos) PutSetting(ctx context.Context, key string, v any) error {
	if key == relayKey && l.failRelays.Load() {
		return errors.New("relay queue write failed")
	}
	return l.Store.PutSetting(ctx, key, v)
}

func boundService(t *testing.T) (*Service, *fakeHub, *linkedRepos, *inbox.InboxItem) {
	t.Helper()
	ledger, err := managerstore.Open(context.Background(), dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ledger.Close)
	st := &linkedRepos{Store: repositorystore.New(ledger), links: map[string][]repository.TaskRepository{}}
	s, f := newQuietServiceOn(t, st)
	s.superviseTimes.gather = time.Hour
	in := newFakeInbox()
	f.inbox, in.svc = in, s
	if err := s.inbox.Ready(context.Background()); err != nil {
		t.Fatal(err)
	}
	it := &inbox.InboxItem{ID: "github:pr401", Source: "github", Kind: inbox.KindMention, Title: "PR #401", Sender: "reviewer",
		Preview: "Please rebase", Last: "c1", UpdatedAt: time.Now(),
		Connector: &inbox.InboxConnector{URL: "https://github.com/example/repo/pull/401"}}
	return s, f, st, it
}

func turnInboxTodoForwardOn(t *testing.T, s *Service) {
	t.Helper()
	setSettings(t, s, func(v *Settings) { on := true; v.InboxTodoForward = &on })
}

// boundPass is a routing round and the sends it plans.
func boundPass(s *Service) {
	s.inbox.RouteTasks(context.Background())
	s.inbox.WaitForTaskRouting()
	for range 3 {
		s.consumers.Step(context.Background())
		s.consumers.Wait()
	}
}

// prTask is a task of conv1's with the secretary sec00001 as its agent, bound to the pull request.
func prTask(t *testing.T, s *Service, f *fakeHub, url string) Todo {
	t.Helper()
	todo := agentTask(t, s, f)
	edit := s.todos.Edit()
	edit.Item(todo.ID).PRURL = url
	edit.Close()
	return todoNow(s, todo.ID)
}

func boundRow(t *testing.T, st *linkedRepos, id string) managerstore.InboxDelivery {
	t.Helper()
	rows, err := st.InboxDeliveriesOf(context.Background(), []string{id})
	if err != nil || len(rows) != 1 || rows[0].RuleID != assistantwire.InboxRuleBoundTodo {
		t.Fatalf("want one bound_todo row of %s: %+v %v", id, rows, err)
	}
	return rows[0]
}

func nodeCalls(f *fakeHub, method string) []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []map[string]any
	for _, c := range f.calls {
		if c.Method == method {
			var p map[string]any
			_ = json.Unmarshal(c.Params, &p)
			out = append(out, p)
		}
	}
	return out
}

// hasFallbackDelivery: the item's fallback reached conversation convID, sent or queued for it.
func hasFallbackDelivery(s *Service, f *fakeHub, convID, itemID string) bool {
	said := func(text string) bool {
		return strings.Contains(text, itemID) && strings.Contains(text, "Inbox auto-forward fallback")
	}
	for _, p := range nodeCalls(f, DeviceAssistantSend) {
		if text, _ := p["text"].(string); p["session_id"] == convID && said(text) {
			return true
		}
	}
	s.relays.mu.Lock()
	defer s.relays.mu.Unlock()
	for _, msg := range s.relays.st.Queue[convID] {
		if said(msg.Text) && msg.source().Kind == proto.SourceInbox {
			return true
		}
	}
	return false
}

// inboxDispatchTurn: the conversation received a rule-generated Inbox input.
func inboxDispatchTurn(t *testing.T, st *linkedRepos, machine, session string) {
	t.Helper()
	state, err := st.CausalState(context.Background(), machine, session)
	if err != nil || state.Trust != "internal" || state.DispatchGen != 1 {
		t.Fatalf("%s/%s causal %+v %v", machine, session, state, err)
	}
}

// The setting is off until changed, and the apps read and change it with the other assistant settings.
func TestBoundTodoForwardSettingDefaultOffAndToggle(t *testing.T) {
	ctx := context.Background()
	s, f, _, it := boundService(t)
	if s.inboxTodoForwardOn(ctx) {
		t.Fatal("expected inbox.todo_forward.enabled to default to false")
	}
	found := false
	for _, st := range s.ownSettings() {
		if st.Key == inboxTodoForwardSettingKey {
			found = true
			if got, err := st.get(ctx); err != nil || got != "false" {
				t.Fatalf("persona_settings get %s = (%q, %v), want false", st.Key, got, err)
			}
		}
	}
	if !found {
		t.Fatalf("persona_settings missing %s", inboxTodoForwardSettingKey)
	}
	prTask(t, s, f, it.Connector.URL)
	putItems(t, s, it)
	before := len(sentToAgent(f))
	boundPass(s)
	if got := len(sentToAgent(f)) - before; got != 0 || inboxRow(s, it.ID).TodoForward != nil {
		t.Fatalf("off, yet sent %d and noted %+v", got, inboxRow(s, it.ID).TodoForward)
	}
	req := httptest.NewRequest(http.MethodPut, "/api/v1/assistant", strings.NewReader(`{"inbox_todo_forward":true}`))
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	var view map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("PUT %d %s", rec.Code, rec.Body.String())
	}
	if view["inbox_todo_forward"] != true || !s.inboxTodoForwardOn(ctx) {
		t.Fatalf("expected inbox_todo_forward=true after PUT, got %v", view["inbox_todo_forward"])
	}
}

// A working agent gets the event queued: fenced, once under the run's id, as the Inbox's and never the owner's words, its
// turn outside content one dispatch on, with no model call, and noted on the to-do.
func TestBoundTodoQueuesForAWorkingAgent(t *testing.T) {
	s, f, st, it := boundService(t)
	model, calls := captureModel(t, `{"task_id":"wrong"}`)
	f.inbox.setModel(model)
	turnInboxTodoForwardOn(t, s)
	todo := prTask(t, s, f, it.Connector.URL)
	f.setSessions("box", proto.Session{SessionID: "sec00001", MachineID: "box", Cwd: "/code/desk", Agent: "claude", Title: "Working",
		Status: proto.StatusWorking, State: proto.StateWorking, UpdatedAt: time.Now()})
	putItems(t, s, it)
	before := len(nodeCalls(f, DeviceSessionSend))
	boundPass(s)

	sends := nodeCalls(f, DeviceSessionSend)[before:]
	row := boundRow(t, st, it.ID)
	if len(sends) != 1 || row.State != assistantwire.InboxDeliveryDelivered || row.OutcomeRef != "session:box/sec00001" {
		t.Fatalf("sends %v, row %+v", sends, row)
	}
	p := sends[0]
	if p["session_id"] != "sec00001" || p["once_id"] != row.RunID || p["resume_only"] != true {
		t.Fatalf("send %v", p)
	}
	if _, has := p["client_msg_id"]; has {
		t.Fatalf("sent as the owner's own message: %v", p)
	}
	if src, _ := p["message_source"].(map[string]any); src == nil || src["kind"] != proto.SourceInbox || src["turn_id"] != row.RunID {
		t.Fatalf("message source %v", p["message_source"])
	}
	for _, want := range []string{`"kind":"inbox"`, "<persona-envelope>", "Persona forwarded this event from an external Inbox source.", "todo_id: " + todo.ID} {
		if text, _ := p["text"].(string); !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
	inboxDispatchTurn(t, st, "box", "sec00001")
	if len(calls()) != 0 {
		t.Fatalf("a deterministic send made %d model calls", len(calls()))
	}
	got := inboxRow(s, it.ID)
	if got.TodoForward == nil || got.TodoForward.Status != assistantwire.InboxForwardQueued || got.TodoID != todo.ID {
		t.Fatalf("item %+v", got.TodoForward)
	}
	feed, err := s.todoFeed(context.Background(), todo.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	noted := 0
	for _, e := range feed {
		if e.Kind == feedRouted && strings.Contains(string(e.Body), it.Connector.URL) && strings.Contains(string(e.Body), "queued") {
			noted++
		}
	}
	if noted != 1 {
		t.Fatalf("to-do feed %+v", feed)
	}

	// A manager that restarts reads the ledger and the item's note: nothing goes again.
	again := New(Options{Hub: f, Store: func() Store { return st }, Logf: testLogf(t)})
	f.inbox.svc = again
	if err := again.inbox.Ready(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := again.ensureTodosLoaded(context.Background()); err != nil {
		t.Fatal(err)
	}
	boundPass(again)
	if got := len(nodeCalls(f, DeviceSessionSend)) - before; got != 1 {
		t.Fatalf("sent %d times across a restart", got)
	}
}

// An agent stopped for being idle is resumed with the event as its first message.
func TestBoundTodoResumesAStoppedAgent(t *testing.T) {
	s, f, st, it := boundService(t)
	turnInboxTodoForwardOn(t, s)
	prTask(t, s, f, it.Connector.URL)
	f.setSessions("box", proto.Session{SessionID: "sec00001", MachineID: "box", Cwd: "/code/desk", Agent: "claude", Title: "Idle-stopped",
		Status: proto.StatusOffline, State: proto.StateOffline, ReadOnlyReason: "stopped", UpdatedAt: time.Now(),
		Capabilities: &proto.SessionCapabilities{Read: true, Terminal: true, StopCause: proto.StopIdle}})
	resumingNode(f)
	// The agent's opening turn was the owner's and is over. Its start named no input, so the session id names it: the
	// resume must not read as a retry of it, which would keep the owner's trust for the Inbox's words.
	if err := st.UpdateCausalState(context.Background(), "box", "sec00001", time.Now(), func(managerstore.CausalState) managerstore.CausalState {
		return managerstore.CausalState{CausalLineage: managerstore.CausalLineage{RootID: "own:sec00001", Trust: string(hookwire.TrustOwner)},
			SourceEvent: "sec00001"}
	}); err != nil {
		t.Fatal(err)
	}
	putItems(t, s, it)
	boundPass(s)
	starts := nodeCalls(f, DeviceSessionStart)
	if len(starts) != 1 || starts[0]["resume_session_id"] != "sec00001" || starts[0]["resume_automatic"] != true {
		t.Fatalf("starts %v", starts)
	}
	prompt, _ := starts[0]["prompt"].(string)
	if !strings.Contains(prompt, `"kind":"inbox"`) || !strings.Contains(prompt, "Persona forwarded this event from an external Inbox source.") {
		t.Fatalf("resume prompt:\n%s", prompt)
	}
	if got := inboxRow(s, it.ID).TodoForward; got == nil || got.Status != assistantwire.InboxForwardResumed || got.SessionID != "sec00001" {
		t.Fatalf("noted %+v", got)
	}
	if row := boundRow(t, st, it.ID); row.State != assistantwire.InboxDeliveryDelivered {
		t.Fatalf("row %+v", row)
	}
	inboxDispatchTurn(t, st, "box", "sec00001")
	feed, _, err := s.feed(context.Background(), "conv1", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range feed {
		if strings.Contains(string(e.Body), "message-source") {
			t.Fatalf("the feed shows the wire text: %s", e.Body)
		}
	}
}

// What the to-do's agent cannot take goes to its supervisor, with the item kept open: a stop the owner made, a send the
// computer refused, a computer that is offline, a to-do with no agent. It does not need assistant.inbox_signals.
func TestBoundTodoFallsBackToTheSupervisor(t *testing.T) {
	for _, c := range []struct {
		name, reason string
		arrange      func(s *Service, f *fakeHub, todo Todo)
	}{
		{"stopped by the owner", "", func(_ *Service, f *fakeHub, _ Todo) {
			f.setSessions("box", proto.Session{SessionID: "sec00001", MachineID: "box", Cwd: "/code/desk", Agent: "claude",
				Status: proto.StatusOffline, State: proto.StateOffline, ReadOnlyReason: "stopped", UpdatedAt: time.Now(),
				Capabilities: &proto.SessionCapabilities{Read: true, Terminal: true, StopCause: proto.StopUser}})
		}},
		{"a refused send", "refused by the node", func(_ *Service, f *fakeHub, _ Todo) {
			f.mu.Lock()
			f.failSend = errors.New("refused by the node")
			f.mu.Unlock()
		}},
		{"offline computer", "offline", func(_ *Service, f *fakeHub, _ Todo) {
			f.mu.Lock()
			f.down = map[string]bool{"box": true}
			f.mu.Unlock()
		}},
		{"no bound agent", "no bound agent", func(s *Service, _ *fakeHub, todo Todo) {
			edit := s.todos.Edit()
			edit.Item(todo.ID).Agents = nil
			edit.Close()
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, f, st, it := boundService(t)
			turnInboxTodoForwardOn(t, s)
			todo := prTask(t, s, f, it.Connector.URL)
			c.arrange(s, f, todo)
			putItems(t, s, it)
			before := len(sentToAgent(f))
			boundPass(s)
			if got := len(sentToAgent(f)) - before; got != 0 {
				t.Fatalf("sent %d to the agent", got)
			}
			got := inboxRow(s, it.ID)
			if got.TodoForward == nil || got.TodoForward.Status != assistantwire.InboxForwardFallback ||
				got.TodoForward.Reason == "" || !strings.Contains(got.TodoForward.Reason, c.reason) {
				t.Fatalf("noted %+v", got.TodoForward)
			}
			if !inboxItemOpen(got) || !hasFallbackDelivery(s, f, "conv1", it.ID) {
				t.Fatal("expected the item open and its supervisor told")
			}
			if row := boundRow(t, st, it.ID); row.State != assistantwire.InboxDeliveryDelivered || row.OutcomeRef != "session:server/conv1" {
				t.Fatalf("row %+v", row)
			}
			inboxDispatchTurn(t, st, "server", "conv1")
			if s.taskInboxRecipient(context.Background(), todo.ID, "box", "sec00001") {
				t.Fatal("nothing went to the agent, yet its turns are watched for it")
			}
		})
	}
}

// A task that a leader's agent supervises hands the fallback to the conversation above the leader.
func TestBoundTodoFallbackGoesAboveALeader(t *testing.T) {
	s, f, _, it := boundService(t)
	turnInboxTodoForwardOn(t, s)
	lead, worker := supervisedTodo(t, s, "Leader task"), supervisedTodo(t, s, "Worker PR task")
	edit := s.todos.Edit()
	edit.Item(lead.ID).Agents = []TodoAgent{{MachineID: "box", SessionID: "lead0001", LinkedAt: time.Now()}}
	edit.Item(worker.ID).PRURL = it.Connector.URL
	edit.Item(worker.ID).Supervision.Supervisor = leaderRef("box", "lead0001")
	edit.Close()
	putItems(t, s, it)
	boundPass(s)
	if got := inboxRow(s, it.ID).TodoForward; got == nil || got.Status != assistantwire.InboxForwardFallback {
		t.Fatalf("noted %+v", got)
	}
	if !hasFallbackDelivery(s, f, "conv1", it.ID) {
		t.Fatal("expected the fallback to reach the conversation above the leader")
	}
}

// A supervisor that cannot be queued leaves the send owed and the item marked failed.
func TestBoundTodoUnqueuedFallbackStaysOwed(t *testing.T) {
	s, f, st, it := boundService(t)
	turnInboxTodoForwardOn(t, s)
	todo := supervisedTodo(t, s, "Queue-failing fallback task")
	edit := s.todos.Edit()
	edit.Item(todo.ID).PRURL = it.Connector.URL
	edit.Close()
	f.setSessions("server") // conv1 is away: the fallback goes to its queue
	st.failRelays.Store(true)
	putItems(t, s, it)
	boundPass(s)
	got := inboxRow(s, it.ID).TodoForward
	if row := boundRow(t, st, it.ID); row.State != assistantwire.InboxDeliveryPending || got == nil || got.Status != assistantwire.InboxForwardFailed {
		t.Fatalf("row %+v, noted %+v", row, got)
	}
	if hasFallbackDelivery(s, f, "conv1", it.ID) {
		t.Fatal("an unsaved queue kept the fallback")
	}
}

// A send whose answer was lost is never sent again by itself nor handed on; the owner's retry goes to the same agent under
// the same run.
func TestBoundTodoUncertainSendWaitsForTheOwner(t *testing.T) {
	s, f, st, it := boundService(t)
	turnInboxTodoForwardOn(t, s)
	prTask(t, s, f, it.Connector.URL)
	putItems(t, s, it)
	f.mu.Lock()
	f.failSend = context.DeadlineExceeded
	f.mu.Unlock()
	boundPass(s)
	row := boundRow(t, st, it.ID)
	if row.State != assistantwire.InboxDeliveryUncertain || inboxRow(s, it.ID).TodoForward != nil || hasFallbackDelivery(s, f, "conv1", it.ID) {
		t.Fatalf("row %+v", row)
	}
	boundPass(s)
	f.mu.Lock()
	f.failSend = nil
	f.mu.Unlock()
	before := len(sentToAgent(f))
	if code, body := post(t, s, "/api/v1/inbox/runs/"+row.RunID+"/retry"); code != http.StatusOK {
		t.Fatalf("retry %d %s", code, body)
	}
	boundPass(s)
	calls := nodeCalls(f, DeviceSessionSend)
	if got := len(sentToAgent(f)) - before; got != 1 || calls[len(calls)-1]["once_id"] != row.RunID || calls[len(calls)-1]["session_id"] != "sec00001" {
		t.Fatalf("retry sent %d: %v", got, calls)
	}
	if got := boundRow(t, st, it.ID); got.State != assistantwire.InboxDeliveryDelivered || hasFallbackDelivery(s, f, "conv1", it.ID) {
		t.Fatalf("row %+v", got)
	}
}

// The to-dos bound_todo reads: open ones only, their repository links as well as pr_url, a pull request's before an
// issue's.
func TestBoundTodoReadsOpenTodosAndTheirRepositoryLinks(t *testing.T) {
	s, f, st, it := boundService(t)
	turnInboxTodoForwardOn(t, s)
	byPR := agentTask(t, s, f)
	byIssue := supervisedTodo(t, s, "Issue 200 task")
	closed := supervisedTodo(t, s, "Closed PR task")
	now := time.Now()
	edit := s.todos.Edit()
	edit.Item(byIssue.ID).Agents = []TodoAgent{{MachineID: "box", SessionID: "issue001", LinkedAt: now}}
	edit.Item(closed.ID).PRURL, edit.Item(closed.ID).DoneAt = "https://github.com/example/repo/pull/88", &now
	edit.Close()
	f.setSessions("box", proto.Session{SessionID: "sec00001", MachineID: "box", Status: proto.StatusIdle, State: proto.StateIdle},
		proto.Session{SessionID: "issue001", MachineID: "box", Status: proto.StatusIdle, State: proto.StateIdle})
	st.links[byPR.ID] = []repository.TaskRepository{{RepoID: "repo-1",
		Links: []repository.TaskLink{{Kind: "pull_request", Number: "100", CanonicalURL: "https://github.com/example/repo/pull/100"}}}}
	st.links[byIssue.ID] = []repository.TaskRepository{{RepoID: "repo-1",
		Links: []repository.TaskLink{{Kind: "issue", Number: "200", CanonicalURL: "https://github.com/example/repo/issues/200"}}}}
	it.ID, it.Preview = "github:pr100", "Fixes https://github.com/example/repo/issues/200"
	it.Connector.URL = "https://github.com/example/repo/pull/100"
	done := &inbox.InboxItem{ID: "github:pr88", Source: "github", Kind: inbox.KindMention, Title: "PR #88", Sender: "bob", Last: "c1",
		UpdatedAt: now, Connector: &inbox.InboxConnector{URL: "https://github.com/example/repo/pull/88"}}
	putItems(t, s, it, done)
	boundPass(s)
	if got := inboxRow(s, it.ID).TodoForward; got == nil || got.TodoID != byPR.ID || got.MatchKind != "pull_request" {
		t.Fatalf("noted %+v", got)
	}
	if got := inboxRow(s, done.ID).TodoForward; got != nil {
		t.Fatalf("a closed to-do took %+v", got)
	}
}
