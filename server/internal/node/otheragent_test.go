package node

import (
	"context"
	"io"
	"log"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/testhome"
)

// runtimeHerdrNode is a node with a fake herdr and a listening runtime socket.
func runtimeHerdrNode(t *testing.T) (*Node, *fakeHerdr, string, *RuntimeHost) {
	t.Helper()
	n, f, home := herdrNode(t)
	dir := testhome.ShortDir(t)
	rh := NewRuntimeHost("test", filepath.Join(dir, "r.sock"))
	rh.logger = log.New(io.Discard, "", 0)
	n.logger = log.New(io.Discard, "", 0)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := rh.Listen(ctx); err != nil {
		t.Fatal(err)
	}
	n.runtimeSock = rh.path
	rh.attach(n)
	return n, f, home, rh
}

func TestUnknownAgentIsListedTerminalOnly(t *testing.T) {
	n, f, _, _ := runtimeHerdrNode(t)
	gem := map[string]any{"agent": "gemini", "agent_status": proto.StatusWorking, "pane_id": "w1:p5", "tab_id": "w1:t4", "workspace_id": "w1",
		"cwd": "/w", "terminal_title_stripped": "Gemini CLI", "terminal_title": "Gemini CLI"}
	none := map[string]any{"agent": "", "agent_status": "unknown", "pane_id": "w1:p6", "tab_id": "w1:t5", "workspace_id": "w1", "cwd": "/w"}
	seedAgents(t, n, f, gem, none)
	var rows []proto.Session
	for _, s := range listSessions(t, n) {
		if s.PaneID == "w1:p5" || s.PaneID == "w1:p6" {
			rows = append(rows, s)
		}
	}
	if len(rows) != 1 {
		t.Fatalf("rows: %+v", rows)
	}
	s := rows[0]
	if s.Agent != "gemini" || s.Status != proto.StatusWorking || s.Title != "Gemini CLI" || s.SessionID != "gemini-w1-p5" || s.ReadOnlyReason != otherNoReader("gemini") {
		t.Fatalf("%+v", s)
	}
	_, err := request(t, n, "session.send", map[string]any{"session_id": s.SessionID, "text": "hi", "client_msg_id": "m-3"})
	if !isRefusal(err, "terminal_only") {
		t.Fatalf("send: %v", err)
	}
	if _, err := request(t, n, "session.items", map[string]any{"session_id": s.SessionID, "turns": 2}); err != nil {
		t.Fatal(err)
	}
	f.setScreen("w1:p5", "gemini> ")
	f.reset()
	if _, err := request(t, n, "session.screen", map[string]any{"session_id": s.SessionID}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(f.trace(), "\n"), "pane.read") {
		t.Fatalf("the screen did not come from herdr: %v", f.trace())
	}
	if _, err := request(t, n, "session.retire", map[string]any{"session_id": s.SessionID}); err == nil {
		t.Fatal("a pane of an agent nobody resumes was closed")
	}
}

func TestOtherSessionID(t *testing.T) {
	for _, c := range []struct{ agent, pane, want string }{
		{"gemini", "w1:p5", "gemini-w1-p5"},
		{"Amp", "wC:p1", "amp-wc-p1"},
		{"x/y", "w1:p2", "x-y-w1-p2"},
	} {
		if got := otherSession(host.Agent{Agent: c.agent, PaneID: c.pane}); got != c.want {
			t.Errorf("otherSession(%s, %s) = %q, want %q", c.agent, c.pane, got, c.want)
		}
	}
}

// A pane of an agent CLI Persona no longer drives (opencode) is listed with its terminal only, like any other agent
// herdr reports, and a send to it is refused without typing into it.
func TestRemovedAgentPaneIsListedTerminalOnly(t *testing.T) {
	n, f, _, _ := runtimeHerdrNode(t)
	for _, agent := range []string{"opencode"} {
		t.Run(agent, func(t *testing.T) {
			pane := map[string]any{"agent": agent, "agent_status": proto.StatusIdle, "pane_id": "w1:p7", "tab_id": "w1:t6", "workspace_id": "w1",
				"cwd": "/w", "terminal_title_stripped": "legacy", "terminal_title": "legacy",
				"agent_session": map[string]any{"agent": agent, "kind": "id", "source": "herdr:" + agent, "value": "ses_legacy0001"}}
			seedAgents(t, n, f, pane)
			var row *proto.Session
			for _, s := range listSessions(t, n) {
				if s.PaneID == "w1:p7" {
					row = &s
				}
			}
			if row == nil || row.Agent != agent || row.SessionID != otherSession(host.Agent{Agent: agent, PaneID: "w1:p7"}) ||
				row.ReadOnlyReason != otherNoReader(agent) {
				t.Fatalf("row: %+v", row)
			}
			_, err := request(t, n, "session.send", map[string]any{"session_id": row.SessionID, "text": "hi", "client_msg_id": "m-legacy"})
			if !isRefusal(err, "terminal_only") {
				t.Fatalf("send: %v", err)
			}
		})
	}
}
