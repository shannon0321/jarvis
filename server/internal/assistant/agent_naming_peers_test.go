package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// What an Agent is called on a manager that has its computers: in the owner's list (row), on the page of its to-do (copy) and
// in a message it sends (sender).

type namedFleet struct {
	t      *testing.T
	s      *Service
	f      *fakeHub
	d      *fleetDevs
	db     *managerstore.Store
	todo   Todo
	worker proto.Session // the Agent of todo that starts peers
}

func newNamedFleet(t *testing.T) *namedFleet {
	t.Helper()
	database := todoTestDB(t)
	store := &a2aLaunchTestStore{Store: database}
	f := newFakeHub()
	s := newServiceOn(t, f, store)
	store.process = s.agents.ProcessMessage
	d := newFleetDevs()
	d.add("box", "box")
	d.add("server", "server")
	s.devs = d
	setSuperviseTimingsForTest(s, superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour})
	f.mu.Lock()
	f.devices = []Device{{ID: "box", Name: "box", Online: true, Reachable: true}, {ID: "server", Name: "server", Online: true, Reachable: true}}
	f.launcherList = []proto.Launcher{{Name: "claude", Agent: "claude"}}
	f.hello.Assistant.MachineID = "server"
	f.mu.Unlock()
	setSettings(t, s, func(v *Settings) { v.MachineID, v.Main = "server", "conv1" })
	n := &namedFleet{t: t, s: s, f: f, d: d, db: database}
	n.worker = proto.Session{SessionID: "worker01", MachineID: "box", Cwd: "/code/app", Agent: "claude", Launcher: "claude", Model: "sonnet", Title: "Export", TitleSource: proto.TitleSourceRuntime,
		Status: proto.StatusWorking, State: proto.StateWorking, UpdatedAt: time.Now(), StartedByPersona: true}
	todo, err := s.createTodo(t.Context(), "Export with time zones", "", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.superviseTodo(t.Context(), todo.ID, "conv1", []string{"Done"}, 30); err != nil {
		t.Fatal(err)
	}
	n.list("server", proto.Session{SessionID: "conv1", Assistant: true, Status: proto.StatusIdle})
	n.list("box", n.worker)
	if err := s.linkTodoAgentWithSource(t.Context(), todo.ID, "box", n.worker.SessionID, "Export", n.worker.Cwd, "claude", "", "assistant_start", todo.ID); err != nil {
		t.Fatal(err)
	}
	n.todo = todoNow(s, todo.ID)
	return n
}

// list is what machine's node lists from now on, without the manager having heard of it yet.
func (n *namedFleet) list(machine string, rows ...proto.Session) {
	rows = slices.Clone(rows)
	for i := range rows {
		rows[i].MachineID = machine
	}
	n.f.setSessions(machine, slices.Clone(rows)...)
	n.d.setSessions(machine, rows)
}

// heard is the manager reading machine's list, and what that writes in the background.
func (n *namedFleet) heard(machine string) {
	n.t.Helper()
	rows, _ := n.d.Sessions(machine)
	n.s.todosSessionsChanged(n.t.Context(), DeviceSessions{MachineID: machine, Sessions: rows})
	waitFor(n.t, "the to-do's copies to be written", func() bool {
		read := n.s.todos.Read()
		defer read.Close()
		for _, r := range rows {
			if read.SyncingSnapshot([2]string{machine, r.SessionID}) {
				return false
			}
		}
		return true
	})
}

// start has the worker (or any other caller) start a peer with args, whose CLI calls it called.
func (n *namedFleet) start(from agents.Ref, args map[string]any, called string, source proto.TitleSource) string {
	n.t.Helper()
	n.f.mu.Lock()
	n.f.startReply = func(a map[string]any, row *proto.Session) {
		*row = proto.Session{SessionID: a["session_id"].(string), MachineID: "box", Cwd: "/code/app", Agent: "claude", Launcher: "claude", Model: "sonnet",
			Status: proto.StatusWorking, State: proto.StateWorking, Title: called, TitleSource: source, UpdatedAt: time.Now(), StartedByPersona: true}
		n.f.sessions["box"] = append(n.f.sessions["box"], *row)
		n.d.mu.Lock()
		n.d.machines["box"].sessions = append(n.d.machines["box"].sessions, *row)
		n.d.mu.Unlock()
	}
	n.f.mu.Unlock()
	args["machine_id"], args["cwd"], args["launcher"], args["model"] = "box", "/code/app", "claude", "sonnet"
	raw, _ := json.Marshal(args)
	ctx, cancel := context.WithTimeout(n.t.Context(), 20*time.Second)
	defer cancel()
	res := n.s.agents.Tool(ctx, from, "a2a_create", raw)
	var created struct {
		Session string `json:"session_id"`
	}
	if res.IsError || json.Unmarshal([]byte(resultText(res)), &created) != nil || created.Session == "" {
		n.t.Fatalf("a2a_create: %s", resultText(res))
	}
	waitFor(n.t, "the started peer's name to be recorded", func() bool {
		name, err := n.s.agentName(ctx, "box", created.Session)
		return err == nil && (name.InitialTitle != "" || name.DerivedTitle != "")
	})
	return created.Session
}

// row is what the owner reads in the Agents list, copy what the to-do's page reads of its Agent.
func (n *namedFleet) row(session string) string {
	n.t.Helper()
	row, ok := n.s.decoratedSession("box", session)
	if !ok {
		n.t.Fatalf("no row of %s", session)
	}
	return row.Title
}

func (n *namedFleet) copy(session string) string {
	n.t.Helper()
	for _, a := range formatTodo(todoNow(n.s, n.todo.ID)).Agents {
		if a.SessionID == session {
			return a.Title
		}
	}
	n.t.Fatalf("%s is not on the to-do", session)
	return ""
}

// sender is the name session goes by in a message it sends to to.
func (n *namedFleet) sender(from agents.Ref, to string) string {
	n.t.Helper()
	res := n.s.agents.Tool(n.t.Context(), from, "a2a_send", mustJSON(map[string]any{"machine_id": "box", "session_id": to, "text": "Done, from " + from.Session}))
	var sent struct {
		Input string `json:"input_id"`
	}
	if res.IsError || json.Unmarshal([]byte(resultText(res)), &sent) != nil || sent.Input == "" {
		n.t.Fatalf("a2a_send: %s", resultText(res))
	}
	row, err := n.db.A2AGet(n.t.Context(), strings.TrimPrefix(sent.Input, proto.A2ADeliveryPrefix))
	if err != nil || row == nil {
		n.t.Fatalf("message %s: %v", sent.Input, err)
	}
	var body struct {
		Title string `json:"source_title"`
	}
	if err := json.Unmarshal(row.Body, &body); err != nil {
		n.t.Fatal(err)
	}
	return body.Title
}

func (n *namedFleet) from() agents.Ref {
	return agents.Ref{Machine: "box", Session: n.worker.SessionID}
}

// change edits what box lists, and has the manager read it.
func (n *namedFleet) change(edit func(row *proto.Session)) {
	n.t.Helper()
	rows, _ := n.d.Sessions("box")
	for i := range rows {
		edit(&rows[i])
	}
	n.list("box", rows...)
	n.heard("box")
}

// call has box call every Agent title from now on.
func (n *namedFleet) call(title string, source proto.TitleSource) {
	n.t.Helper()
	n.change(func(row *proto.Session) { row.Title, row.TitleSource = title, source })
}

const scopedPrompt = "Assigned scope Server only, in this che…"

// A peer keeps the title it was started with, whatever that begins with, and whatever its computer calls it: what its CLI or
// its folder is called before the first message, then that message, said to be one or not. So does the to-do's own Agent.
func TestAPeerKeepsTheTitleItWasStartedWith(t *testing.T) {
	prompt := proto.Session{Title: scopedPrompt, TitleSource: proto.TitleSourcePrompt}
	for _, c := range []struct {
		name, title string
		calls       []proto.Session
	}{
		{"its first message", "Server review", []proto.Session{prompt}},
		{"nobody says that this is its first message", "Server review", []proto.Session{{Title: scopedPrompt}}},
		{"its CLI before that", "Server review", []proto.Session{{Title: "Claude Code"}, prompt}},
		{"its folder before that", "Server review", []proto.Session{{Title: "app", TitleSource: proto.TitleSourceRuntime}, prompt}},
		{"a title about a command", "/goal in the composer", []proto.Session{prompt}},
		{"a title with a label", "任务：导出加时区", []proto.Session{prompt}},
	} {
		t.Run(c.name, func(t *testing.T) {
			n := newNamedFleet(t)
			peer := n.start(n.from(), map[string]any{"title": c.title, "scope": "Server only, in this checkout", "prompt": "Review it."}, c.calls[0].Title, c.calls[0].TitleSource)
			for _, call := range c.calls {
				n.call(call.Title, call.TitleSource)
			}
			if row, copy, sender := n.row(peer), n.copy(peer), n.sender(agents.Ref{Machine: "box", Session: peer}, n.worker.SessionID); row != "协作 1 · "+c.title || copy != c.title || !strings.HasSuffix(sender, c.title) {
				t.Errorf("row %q, copy %q, sender %q", row, copy, sender)
			}
			if copy := n.copy(n.worker.SessionID); copy != "Export" {
				t.Errorf("the to-do's own Agent is called %q", copy)
			}
		})
	}
}

// The owner's word is the name everywhere, whatever it begins with.
func TestTheOwnersRenameReachesTheToDo(t *testing.T) {
	const title = "任务：导出加时区"
	n := newNamedFleet(t)
	peer := n.start(n.from(), map[string]any{"title": "Server review", "prompt": "Review it."}, "Review it.", proto.TitleSourcePrompt)
	if _, err := n.s.Rename(t.Context(), RenameParams{MachineID: "box", SessionID: peer, Params: map[string]any{"title": title}}); err != nil {
		t.Fatal(err)
	}
	n.change(func(row *proto.Session) {
		if row.SessionID == peer { // as the node lists it once it took the rename
			row.Title, row.TitleManual, row.TitleSource = title, true, proto.TitleSourceManual
		}
	})
	if row, copy := n.row(peer), n.copy(peer); row != title || copy != title {
		t.Fatalf("row %q, the to-do's page %q", row, copy)
	}
}

// A peer nobody titled goes by what it was given to do, until its CLI has a title for it.
func TestAPeerWithoutATitleGoesByWhatItWasGivenToDo(t *testing.T) {
	for _, c := range []struct{ scope, prompt, want string }{
		{"Server only, in this checkout", "Review it.", "Server only"},
		{"1. Read server/internal/db only\n2. Do not edit web", "Review it.", "Read server/internal/db only"},
		{"", "任务：给导出加时区", "给导出加时区"},
	} {
		n := newNamedFleet(t)
		args := map[string]any{"prompt": c.prompt}
		if c.scope != "" {
			args["scope"] = c.scope
		}
		peer := n.start(n.from(), args, "A first message", proto.TitleSourcePrompt)
		n.heard("box")
		if row := n.row(peer); row != "协作 1 · "+c.want {
			t.Errorf("scope %q, prompt %q: %q, want … · %s", c.scope, c.prompt, row, c.want)
		}
	}

	n := newNamedFleet(t) // by an Agent on no to-do: a row of its own, no copy
	free := n.worker
	free.SessionID = "free0001"
	n.list("box", n.worker, free)
	peer := n.start(agents.Ref{Machine: "box", Session: "free0001"}, map[string]any{"prompt": "Look at the letters of last week. Then sort them."}, "Look at the letters of last week. Then so…", proto.TitleSourcePrompt)
	n.heard("box")
	before := n.row(peer)
	n.call("14 letters are doubles", proto.TitleSourceRuntime)
	if after := n.row(peer); before != "Look at the letters of last week" || after != "14 letters are doubles" {
		t.Errorf("first %q, then %q", before, after)
	}
}

// Nobody is called by the beginning of a prompt: not whom a message is from, on a to-do or on none, and not one of several a
// supervisor chooses from, whose folder then tells it apart.
func TestNobodyIsCalledByTheBeginningOfAPrompt(t *testing.T) {
	const prompt = "You are the release lead of the export. Reply in English"
	n := newNamedFleet(t)
	rows, _ := n.d.Sessions("box")
	rows[0].Title, rows[0].TitleSource = prompt, proto.TitleSourcePrompt
	target := proto.Session{SessionID: "target01", Cwd: "/code/app", Agent: "claude", Title: "Target", Status: proto.StatusIdle, UpdatedAt: time.Now()}
	free, old := target, target
	free.SessionID, free.Title, free.TitleSource = "free0001", prompt, proto.TitleSourcePrompt
	old.SessionID, old.Title, old.TitleSource = "old00001", scopedPrompt, proto.TitleSourcePrompt
	n.list("box", append(rows, target, free, old)...)
	n.list("server", proto.Session{SessionID: "conv1", Cwd: "/home/u/.persona/assistant", Agent: "claude", Title: prompt, TitleSource: proto.TitleSourcePrompt, Status: proto.StatusWorking})
	for _, from := range []agents.Ref{n.from(), {Machine: "box", Session: "free0001"}, {Machine: "box", Session: "old00001"}, {Machine: "server", Session: "conv1"}} {
		if got := n.sender(from, "target01"); strings.Contains(got, "You are") || strings.Contains(got, "Assigned scope") {
			t.Errorf("a message of %s is from %q", from.Session, got)
		}
	}

	// rows that kept a prompt from before (one member and one helper, so both memberFor and todo_get are covered)
	for i, c := range []struct{ title, source, via string }{
		{scopedPrompt, "manual", ""},
		{prompt, "spawned", "box/" + n.worker.SessionID},
	} {
		id := fmt.Sprintf("kept000%d", i)
		if err := n.s.linkTodoAgentWithSource(t.Context(), n.todo.ID, "box", id, c.title, "/code/app", "claude", "", c.source, c.via); err != nil {
			t.Fatal(err)
		}
	}
	_, choose := n.s.memberFor(todoNow(n.s, n.todo.ID), "")
	get, err := runJSON(t, n.s, "conv1", "todo_get", map[string]any{"id": n.todo.ID})
	if choose == nil || err != nil {
		t.Fatalf("members: %v; todo_get: %v", choose, err)
	}
	for what, text := range map[string]string{"the members to choose from": choose.Error(), "todo_get": get} {
		if strings.Contains(text, "You are") || strings.Contains(text, "Assigned scope") || strings.Contains(text, "(, ") || strings.Contains(text, `"" works on it`) || !strings.Contains(text, "Server only") {
			t.Errorf("%s: %s", what, text)
		}
	}
}

// A helper's number is its place on one to-do. Moved to another, it takes its name along, and not that.
func TestAHelperMovedToAnotherToDoTakesItsNameAlong(t *testing.T) {
	n := newNamedFleet(t)
	peer := n.start(n.from(), map[string]any{"title": "Server review", "prompt": "Review it."}, "Review it.", proto.TitleSourcePrompt)
	n.heard("box")
	other, err := n.s.createTodo(t.Context(), "Another to-do", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	(&todoEnv{t: t, s: n.s, f: n.f}).must("PUT", "/api/v1/todos/"+other.ID+"/agents/box/"+peer, "")
	n.heard("box")
	n.todo = todoNow(n.s, other.ID)
	if got := n.copy(peer); got != "Server review" {
		t.Fatalf("there it is called %q", got)
	}
}
