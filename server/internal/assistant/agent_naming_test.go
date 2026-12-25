package assistant

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/agentnaming"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestAgentNameLedgerPersists(t *testing.T) {
	database := todoTestDB(t)
	f := newFakeHub().withMachine()
	s := newServiceOn(t, f, database)
	key := agentNameKey("server", "s1")
	rec := agentNameRecord{Machine: "server", Session: "s1", Title: "Fix export", RawTitle: "Claude Code", Changes: 1, NamedAt: time.Now(), NamedOutput: 100}
	s.agentNames.mu.Lock()
	if !s.agentNamesLocked(context.Background()) {
		t.Fatal("ledger failed to read")
	}
	if err := s.putAgentNameLocked(context.Background(), key, rec); err != nil {
		t.Fatal(err)
	}
	s.agentNames.mu.Unlock()
	restarted := newServiceOn(t, f, database)
	restarted.agentNames.mu.Lock()
	if !restarted.agentNamesLocked(context.Background()) {
		t.Fatal("restarted ledger failed to read")
	}
	got := restarted.agentNames.records[key]
	restarted.agentNames.mu.Unlock()
	if got.Title != rec.Title || got.Changes != 1 || got.NamedOutput != 100 {
		t.Fatalf("lost durable state: %+v", got)
	}
}

func TestAgentNameManualRenamePersistsWithoutBackgroundModel(t *testing.T) {
	f := newFakeHub().withMachine()
	f.setSessions("server", proto.Session{SessionID: "s1", Title: "◐ Claude Code", TitleSource: proto.TitleSourcePrompt, Status: proto.StatusWorking})
	s := newTestService(t, f)
	if _, err := s.Rename(context.Background(), RenameParams{MachineID: "server", SessionID: "s1", Params: map[string]any{"title": "我选的名字"}}); err != nil {
		t.Fatal(err)
	}
	c := f.sessions["server"][0]
	if got := s.agentDisplayName("server", c); got != "我选的名字" {
		t.Fatalf("manual rename not shown: %q", got)
	}
	if len(f.modelCalls()) != 0 {
		t.Fatalf("unexpected model calls: %d", len(f.modelCalls()))
	}
}

func TestAgentDisplayReusesNativeRuntimeTitle(t *testing.T) {
	c := proto.Session{SessionID: "agy-fixture", Agent: "agy", Title: "Repair cache eviction", TitleSource: proto.TitleSourceRuntime}
	title, manual := agentnaming.Display(agentNameRecord{}, c)
	if title != "" || manual {
		t.Fatalf("native runtime title should be reused directly (empty override): got %q manual=%v", title, manual)
	}
	r := agentNameRecord{Title: "Saved title", Manual: true}
	title, requested := agentnaming.Display(r, c)
	if title != "Saved title" || requested {
		t.Fatalf("manual title should override runtime title: got %q requested=%v", title, requested)
	}
}

// agentDisplayName is the name the Agents list shows for c.
func (s *Service) agentDisplayName(machine string, c proto.Session) string {
	title, _ := s.agentDisplay(machine, c)
	return title
}

func agentNameRecordOf(s *Service, machine, session string) agentNameRecord {
	s.agentNames.mu.Lock()
	defer s.agentNames.mu.Unlock()
	_ = s.agentNamesLocked(context.Background())
	return s.agentNames.records[agentNameKey(machine, session)]
}

// A name an Agent was given reaches the to-do's own copy of it, and outlives the prompt its CLI calls it by; a row that kept
// such a prompt from before is not told.
func TestAnAgentIsNeverCalledByTheBeginningOfItsPrompt(t *testing.T) {
	s, f, todo, w := zeroStallTask(t)
	ctx := t.Context()
	const prompt = "Reply in English. You are **the release lead** of the export"
	row := workerRow(w, proto.StatusWorking, time.Now())
	row.Title, row.TitleSource = prompt, proto.TitleSourcePrompt
	peer := proto.Session{MachineID: w.MachineID, SessionID: "peer0001", Agent: "claude", Cwd: "/code/app", Status: proto.StatusWorking,
		Title: "Server review", SpawnFrom: todo.ID + "@" + w.MachineID + "/" + w.SessionID}
	f.setSessions(w.MachineID, row, peer)
	s.todosSessionsChanged(ctx, DeviceSessions{MachineID: w.MachineID, Sessions: []proto.Session{row, peer}})
	peer.Title, peer.TitleSource = "Assigned scope Server only, in this che…", proto.TitleSourcePrompt
	f.setSessions(w.MachineID, row, peer)
	s.todosSessionsChanged(ctx, DeviceSessions{MachineID: w.MachineID, Sessions: []proto.Session{row, peer}})
	titles := func() map[string]string {
		out := map[string]string{}
		for _, a := range formatTodo(todoNow(s, todo.ID)).Agents {
			out[a.SessionID] = a.Title
		}
		return out
	}
	waitFor(t, "the to-do's copies to settle", func() bool { return titles()["peer0001"] == "Server review" })
	if got := titles()[w.SessionID]; strings.Contains(got, "Reply in English") {
		t.Fatalf("the worker is called %q", got)
	}

	edit := s.todos.Edit()
	for i := range edit.Item(todo.ID).Agents {
		if a := &edit.Item(todo.ID).Agents[i]; a.SessionID == w.SessionID {
			a.Title = prompt
		}
	}
	edit.Close()
	if got := titles()[w.SessionID]; got != "" {
		t.Fatalf("a row of before is told as %q", got)
	}
}
