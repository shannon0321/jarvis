package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// tty-exec terminals that wait for the owner (assistant/terminalwait): the fleet's lists bring them, the node leaving
// takes them away at once, and a supervision message about the task points at the terminal, never at what is typed.

func ttyRow(machine, session, status string) proto.Session {
	return proto.Session{SessionID: session, MachineID: machine, Cwd: "/code/app", Agent: "claude", Title: "Release worker",
		Status: status, State: proto.StateWorking, UpdatedAt: time.Now(),
		Facets: &proto.SessionFacets{InteractiveTerminal: &proto.InteractiveTerminal{ID: "run-1", PaneID: "w1:p9",
			Command: "/usr/local/bin/vpn-login", Title: "Sign in to the VPN", PromptHint: "Verification code:", StartedAt: time.Now()}}}
}

func (f *fakeHub) eventCount(kind string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, e := range f.events {
		if e == kind {
			n++
		}
	}
	return n
}

func TestInteractiveTerminalsFollowTheFleetAndGoWhenTheNodeLeaves(t *testing.T) {
	ft := newFleetTest(t)
	ft.sessions("mac", ttyRow("mac", "s1", proto.StatusBlocked))
	waitFor(t, "the terminal listed", func() bool { return len(ft.s.terminals.List()) == 1 })
	got := ft.s.terminals.List()[0]
	if got.MachineName != "Mac" || got.SessionID != "s1" || !got.Waiting || got.TerminalURL != "/s/mac/s1?view=term" {
		t.Fatalf("terminal %+v", got)
	}
	sent := ft.f.eventCount("interactive_terminals")
	if sent == 0 {
		t.Fatal("no interactive_terminals event")
	}

	// the node's connection ends: no sessions.changed comes, yet the row must go now
	ft.s.NodeDetached("mac")
	if n := len(ft.s.terminals.List()); n != 0 {
		t.Fatalf("%d terminals still listed after the node left", n)
	}
	if ft.f.eventCount("interactive_terminals") != sent+1 {
		t.Fatal("the cleared list was not sent")
	}

	// a row the devices could not reach (unknown) is nothing to type into; a live one beside it is
	live := ttyRow("mac", "s2", proto.StatusBlocked)
	live.Facets.InteractiveTerminal.ID = "run-2"
	ft.sessions("mac", ttyRow("mac", "s1", proto.StatusUnknown), live)
	waitFor(t, "the live terminal listed", func() bool { return len(ft.s.terminals.List()) == 1 })
	if got := ft.s.terminals.List(); got[0].SessionID != "s2" {
		t.Fatalf("listed %+v", got)
	}
}

func TestSupervisionMessageLinksTheWaitingTerminalWithoutItsInput(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	row := ttyRow("box", "s1abcdef", proto.StatusWorking)
	f.setSessions("box", row)
	if _, err := runJSON(t, s, "conv1", "agent_send", map[string]any{"session_id": "s1abcdef", "text": "go on",
		"task": map[string]any{"title": "Ship the release", "done_when": []string{"tag pushed"}}}); err != nil {
		t.Fatal(err)
	}
	todo := onlyTodo(s)
	// the node's list: the worker runs `personad tty-exec`, and a code prompt is on its screen
	row.Status = proto.StatusBlocked
	s.SessionsChanged(ctx, DeviceSessions{MachineID: "box", Sessions: []proto.Session{row}})
	if list := s.terminals.List(); len(list) != 1 || list[0].TodoID != todo.ID {
		t.Fatalf("terminals %+v, want one for %s", list, todo.ID)
	}

	if res := s.agentTool(ctx, "box", "s1abcdef", "report_to_supervisor",
		json.RawMessage(`{"kind":"blocked","text":"The VPN login needs the one-time code."}`)); res.IsError {
		t.Fatalf("report: %+v", res)
	}
	waitFor(t, "the supervision message", func() bool { return len(f.notices()) == 1 })
	n := f.notices()[0]
	for _, want := range []string{"signal=worker_input", "Terminal waiting for the user on box: Sign in to the VPN (Verification code:), prompting now",
		"/s/box/s1abcdef?view=term", "never ask for the input in chat"} {
		if !strings.Contains(n, want) {
			t.Errorf("message lacks %q:\n%s", want, n)
		}
	}

	if strings.Contains(n, "vpn-login") { // the title stands for the command; its line stays on the computer
		t.Errorf("message carries the command line:\n%s", n)
	}

	// the digest links the terminal by the hub's web address; once the command exits, no line is left
	e, ok := s.digestEntry(ctx, superviseSignal{Todo: todo.ID, Kind: sigWorkerInput, Machine: "box", Session: "s1abcdef"}, "https://hub.example.com")
	if !ok || len(e.Terminals) != 1 || e.Terminals[0].URL != "https://hub.example.com/s/box/s1abcdef?view=term" ||
		e.Terminals[0].Title != "Sign in to the VPN" || e.Terminals[0].Machine != "box" {
		t.Fatalf("digest terminals %+v (ok=%v)", e.Terminals, ok)
	}
	row.Facets = nil
	s.SessionsChanged(ctx, DeviceSessions{MachineID: "box", Sessions: []proto.Session{row}})
	if e, ok := s.digestEntry(ctx, superviseSignal{Todo: todo.ID, Kind: sigWorkerInput, Machine: "box", Session: "s1abcdef"}, "https://hub.example.com"); !ok || len(e.Terminals) != 0 {
		t.Fatalf("after exit the digest still carried %+v (ok=%v)", e.Terminals, ok)
	}
}
