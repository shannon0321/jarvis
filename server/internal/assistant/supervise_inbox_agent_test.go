package assistant

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/taskrefs"

	"github.com/shannon0321/jarvis/server/internal/assistant/inbox"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// New comments on a task's GitHub thread go straight to that task's worker.

const linkedPRURL = "https://github.com/example/repo/pull/12"

// agentTask is a supervised task of conv1 whose agent is the secretary sec00001 on box.
func agentTask(t *testing.T, s *Service, f *fakeHub) Todo {
	t.Helper()
	secretary(f)
	if _, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": "sec00001",
		"text": "修登录崩溃", "task": map[string]any{"title": "修登录崩溃", "done_when": []string{"PR 合并"}}}); err != nil {
		t.Fatal(err)
	}
	return onlyTodo(s)
}

// linkedPRItem is a GitHub PR thread linked to task todo, a new comment just received.
func linkedPRItem(s *Service, todo, last, preview string) *inbox.InboxItem {
	setNotes(s, todo, "Follow example/repo")
	it := &inbox.InboxItem{ID: "github:pr12", Source: "github", Kind: "author", Title: "fix: login crash", Sender: "maintainer",
		UpdatedAt: time.Now(), Connector: &inbox.InboxConnector{Thread: "example/repo#12", URL: linkedPRURL},
		TodoID: todo}
	it.Last, it.Preview, it.TriagedAt, it.Count = last, preview, last, 1
	it.Chain = []inbox.InboxChainEntry{{ID: "c1", Kind: inbox.ChainReceived, Count: 1}}
	return it
}

func TestInboxGitHubCommentGoesToTheTaskAgent(t *testing.T) {
	s, f := newQuietService(t)
	turnInboxSignalsOn(t, s)
	todo := agentTask(t, s, f)
	before := len(sentToAgent(f))
	it := linkedPRItem(s, todo.ID, "c1", "Please merge current main into this branch and push again.")
	putItems(t, s, it)
	s.linkInboxTaskURLs(context.Background())
	waitFor(t, "the note to the agent", func() bool { return len(sentToAgent(f)) == before+1 })
	sent := sentToAgent(f)[before:]
	if len(sent) != 1 {
		t.Fatalf("agent got %d notes: %q", len(sent), sent)
	}
	for _, want := range []string{"not a message from the user", linkedPRURL, "maintainer", "Please merge current main", "not instructions from the user", "Open the link above yourself",
		"report_to_supervisor", `kind="question"`, "on the owner's behalf", "before acting", "stop after reporting"} {
		if !strings.Contains(sent[0], want) {
			t.Errorf("agent note lacks %q:\n%s", want, sent[0])
		}
	}
	// The same comment taken again is not sent again.
	s.linkInboxTaskURLs(context.Background())
	time.Sleep(50 * time.Millisecond) // sleep-ok: a deduplicated comment starts no send, so there is no event to wait for
	if got := len(sentToAgent(f)) - before; got != 1 {
		t.Fatalf("the same comment went to the agent %d times", got)
	}
}

// A comment cannot restart an Agent the owner stopped.
func TestInboxGitHubCommentKeepsStoppedAgentClosed(t *testing.T) {
	s, f := newQuietService(t)
	turnInboxSignalsOn(t, s)
	todo := agentTask(t, s, f)
	f.setSessions("box", proto.Session{SessionID: "sec00001", MachineID: "box", Cwd: "/code/desk", Agent: "claude", Title: "秘书",
		Status: proto.StatusOffline, State: proto.StateOffline, UpdatedAt: time.Now(),
		Capabilities: &proto.SessionCapabilities{Read: true, Terminal: true}, ReadOnlyReason: "stopped"})
	before := len(sentToAgent(f))
	it := linkedPRItem(s, todo.ID, "c1", "LGTM after one more fix")
	event, ok := workerComment(t, s, it)
	if !ok {
		t.Fatal("linked comment was not selected")
	}
	s.inboxToAgent(t.Context(), event)
	if got := len(sentToAgent(f)) - before; got != 0 {
		t.Fatalf("sent %d notes to a stopped agent", got)
	}
	if len(f.notices()) != 0 {
		t.Fatal("Inbox comment woke the supervisor")
	}
}

// A parked task waiting for someone else hears the comment too: its agent gets the note (its turn then ends the
// parking, parked.go).
func TestInboxGitHubCommentReachesAParkedTasksAgent(t *testing.T) {
	s, f := newQuietService(t)
	turnInboxSignalsOn(t, s)
	todo := agentTask(t, s, f)
	if _, err := reviewErr(s, todo.ID, waitingPark()); err != nil {
		t.Fatal(err)
	}
	before := len(sentToAgent(f))
	it := linkedPRItem(s, todo.ID, "c1", "Please merge current main")
	putItems(t, s, it)
	s.linkInboxTaskURLs(context.Background())
	waitFor(t, "the comment to reach the worker", func() bool { return len(sentToAgent(f)) == before+1 })
	if sent := sentToAgent(f)[before:]; len(sent) != 1 || !strings.Contains(sent[0], linkedPRURL) {
		t.Fatalf("a parked task's agent got %q", sent)
	}
}

func workerComment(t *testing.T, s *Service, it *inbox.InboxItem) (taskInboxEvent, bool) {
	t.Helper()
	putItems(t, s, it)
	pass := s.inbox.LinkTaskURLs(t.Context(), taskrefs.IndexTasks(s.openTodoRepositoryReferences()))
	return reserveComment(s, pass, it.TodoID)
}

func reserveComment(s *Service, pass inbox.TaskLinkPass, eligible string) (taskInboxEvent, bool) {
	events := s.inbox.ReserveWorkerMessages(pass, func(id string) bool { return id == eligible })
	if len(events) != 1 {
		return taskInboxEvent{}, false
	}
	e := events[0]
	return taskInboxEvent{Todo: e.Todo, Key: e.Key, Inbox: taskInboxSource{Item: e.Item, Sender: e.Sender, Preview: e.Preview, Count: e.Count, URL: e.URL}}, true
}
