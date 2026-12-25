package node

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/launchkey"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"
	"github.com/shannon0321/jarvis/server/internal/noderunner"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// lineWriter hands each line a logger writes to a func.
type lineWriter func(string)

func (w lineWriter) Write(p []byte) (int, error) { w(string(p)); return len(p), nil }

// reloadedHost is a resident host in its first moments after a reload. Agent sidA is a Claude Code session whose
// transcript says no more than that a turn of it began.
type reloadedHost struct {
	ctx   context.Context
	dials chan net.Conn
	looks chan struct{} // closed once the host waits for its runners
}

func reloadHost(t *testing.T) *reloadedHost {
	t.Helper()
	lineage := nodeLineage
	nodeLineage = func() []int { return nil } // the fake runner runs in the node's own process
	t.Cleanup(func() { nodeLineage = lineage })
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	h := &reloadedHost{ctx: ctx, dials: make(chan net.Conn), looks: make(chan struct{})}
	rh := NewRuntimeHost("test", "")
	rh.logger = log.New(lineWriter(func(line string) {
		if strings.Contains(line, "waiting for what these runners run: claude v1") {
			close(h.looks)
		}
	}), "", 0)
	done := make(chan error, 1)
	go func() {
		done <- Attach(ctx, func() (*Node, error) {
			n, err := New("test")
			if err == nil {
				n.logger.SetOutput(io.Discard)
			}
			return n, err
		}, h.dials, rh)
	}()
	t.Cleanup(func() { cancel(); <-done })
	return h
}

// dialingManager is a manager as it dials the host: what it is asked, and what it answers.
type dialingManager struct {
	h      *reloadedHost
	peer   *rpc.Peer
	conn   net.Conn
	asked  chan proto.Interaction
	answer chan proto.Resolution
}

func (h *reloadedHost) dial() *dialingManager {
	node, end := net.Pipe()
	m := &dialingManager{h: h, peer: rpc.New("h", end), conn: end, asked: make(chan proto.Interaction, 4), answer: make(chan proto.Resolution, 1)}
	m.peer.OnRequest = func(ctx context.Context, method string, raw json.RawMessage) (any, error) {
		var p struct {
			SessionID   string            `json:"session_id"`
			Interaction proto.Interaction `json:"interaction"`
		}
		_ = json.Unmarshal(raw, &p)
		switch {
		case method == "mcp.call":
			return proto.TextResult("reviewed", false), nil
		case method == "mcp.tools" && p.SessionID == sidA: // any other caller has none of the task's tools
			return proto.MCPToolsSnapshot{Tools: []proto.Tool{{Name: "task_review"}}}, nil
		case method == "interaction.create":
			m.asked <- p.Interaction
			select {
			case answer := <-m.answer:
				return answer, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return map[string]any{}, nil
	}
	go func() { _ = m.peer.Serve(h.ctx, end) }()
	go func() {
		select {
		case h.dials <- node:
			_ = m.peer.Call(h.ctx, "node.info", map[string]any{}, nil) // a manager's first words
		case <-h.ctx.Done():
		}
	}()
	return m
}

// listed is Agent sidA in the list the manager gets.
func (m *dialingManager) listed(t *testing.T) proto.Session {
	t.Helper()
	var list struct {
		Sessions []proto.Session `json:"sessions"`
	}
	if err := m.peer.Call(m.h.ctx, "sessions.list", map[string]any{}, &list); err != nil {
		t.Error(err)
	}
	for _, s := range list.Sessions {
		if s.SessionID == sidA {
			return s
		}
	}
	return proto.Session{Status: "not listed"}
}

// runnerOutlivesHost registers the runner that has Agent sidA, alive in this process.
func runnerOutlivesHost(t *testing.T) *noderunner.Lease {
	t.Helper()
	home := shortHome(t)
	t.Setenv(noderunner.Env, "claude")
	if err := os.MkdirAll(filepath.Dir(nodeclient.LaunchKeyPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := launchkey.Ensure(nodeclient.LaunchKeyPath()); err != nil {
		t.Fatal(err)
	}
	bgTranscript(t, home, home, sidA, "a turn that runs on")
	lease, err := noderunner.Register(noderunner.Dir(filepath.Dir(RuntimeSocketPath())),
		noderunner.Record{Kind: "claude", Gen: "v1", Instance: "runner-secret"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lease.Close)
	return lease
}

// runnerBack is that runner on the new host's socket, with its hello still to come.
func (h *reloadedHost) runnerBack(t *testing.T) *rpc.Peer {
	t.Helper()
	var c net.Conn
	waitFor(t, "the runtime socket", func() (ok bool) {
		var err error
		c, err = net.Dial("unix", RuntimeSocketPath())
		return err == nil
	})
	t.Cleanup(func() { _ = c.Close() })
	peer := rpc.New("runner", c)
	go func() { _ = peer.Serve(h.ctx, c) }()
	return peer
}

func (h *reloadedHost) hello(t *testing.T, runner *rpc.Peer) {
	t.Helper()
	if err := runner.Call(h.ctx, "runtime.hello", map[string]any{"runtime": "claude", "agent": "claude", "instance": "runner-secret",
		"caps": map[string]any{"start": true, "send": true}}, nil); err != nil {
		t.Fatal(err)
	}
}

// listsAfter has the runner tell what it runs, Agent sidA with this status, once each of before happened.
func (h *reloadedHost) listsAfter(runner *rpc.Peer, status string, before ...chan struct{}) {
	go func() {
		for _, happened := range before {
			select {
			case <-happened:
			case <-h.ctx.Done():
				return
			}
		}
		_ = runner.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{
			{"session_id": sidA, "agent": "claude", "status": status, "cwd": "/work"}}})
	}()
}

// A reload replaces the host while a runner goes on with an Agent's turn. The manager dials the new host, the Agent calls
// a tool, and the runner is the last to tell the host what it runs. The manager is told that the Agent works all the
// same, and the call is run: the host said "stopped" and "not the session's owner" for as long as it had not heard the
// runner, which the manager took for lost workers.
func TestAReloadedHostStandsByTheAgentsOfItsRunners(t *testing.T) {
	runnerOutlivesHost(t)
	h := reloadHost(t)
	manager, runner := h.dial(), h.runnerBack(t)
	h.hello(t, runner)
	var issued struct {
		Ticket string `json:"ticket"`
	}
	if err := runner.Call(h.ctx, "runner.ticket", map[string]string{"session_id": sidA}, &issued); err != nil || issued.Ticket == "" {
		t.Fatalf("the Agent's tool ticket: %q (%v)", issued.Ticket, err)
	}
	// The runner speaks once the host has looked for it and a call was turned away, never on its own.
	turnedAway, first := make(chan struct{}), sync.Once{}
	h.listsAfter(runner, proto.StatusWorking, h.looks, turnedAway)
	row := make(chan proto.Session, 1)
	go func() { row <- manager.listed(t) }()

	// As `personad mcp` asks: again while no node takes the request.
	ask := func(kind string, answer any) {
		t.Helper()
		waitFor(t, "an answer to "+kind, func() bool {
			line, err := nodeclient.Dial(h.ctx, nodeclient.Request{Kind: kind, AwayOK: true, Name: "task_review", Args: json.RawMessage(`{}`),
				SessionID: sidA, SessionToolTicket: issued.Ticket, Attempt: "attempt-" + strings.ReplaceAll(kind, ".", "-")})
			if errors.Is(err, nodeclient.ErrNoNode) {
				first.Do(func() { close(turnedAway) })
				return false
			}
			if err == nil {
				err = json.Unmarshal(line, answer)
			}
			if err != nil {
				t.Fatalf("%s: %v", kind, err)
			}
			return true
		})
	}
	var result proto.ToolResult
	if ask("mcp.call", &result); result.IsError || len(result.Content) != 1 || result.Content[0].Text != "reviewed" {
		t.Errorf("the working Agent's tool call was answered %+v", result)
	}
	var tools proto.MCPToolsSnapshot
	if ask("mcp.tools", &tools); len(tools.Tools) != 1 || tools.Tools[0].Name != "task_review" {
		t.Errorf("the working Agent has the tools %+v, want its task's", tools.Tools)
	}
	if s := <-row; s.Status != proto.StatusWorking {
		t.Errorf("the manager is told that the working Agent is %q", s.Status)
	}
}

// A runner that ended with the host is nothing to wait for: its Agent is told as stopped with the first list, at once.
func TestAReloadedHostSaysWhichAgentsEndedWithIt(t *testing.T) {
	runnerOutlivesHost(t).Close()
	h := reloadHost(t)
	if s := h.dial().listed(t); s.Status != proto.StatusOffline {
		t.Fatalf("the manager is told that an Agent with no process is %q", s.Status)
	}
	select {
	case <-h.looks:
		t.Fatal("the host waited for a runner that is gone")
	default:
	}
}

// An Agent's question is open while its host is reloaded, and then while the manager restarts. Its runner asks the new
// host first of all, before that has a manager, and does not ask it again: the host puts the question to each manager
// that comes, the same one, until one answers.
func TestARunnersQuestionStaysOpenUntilAManagerAnswers(t *testing.T) {
	runnerOutlivesHost(t)
	h := reloadHost(t)
	runner, driver, answered := h.runnerBack(t), &harness.PeerRef{}, make(chan proto.Resolution, 1)
	driver.SetLive()
	driver.Set(runner)
	refused := make(chan error, 1)
	go func() {
		var answer proto.Resolution
		if err := driver.Call(h.ctx, "interaction.create", map[string]any{"interaction": proto.Interaction{ID: "ix-1", SessionID: sidA,
			Kind: proto.IxQuestion, ToolName: "AskUserQuestion"}}, &answer); err != nil {
			refused <- err
			return
		}
		answered <- answer
	}()
	h.hello(t, runner)
	h.listsAfter(runner, proto.StatusBlocked, h.looks)
	put := func(m *dialingManager, which string) {
		t.Helper()
		select {
		case ix := <-m.asked:
			if ix.ID != "ix-1" || ix.SessionID != sidA {
				t.Fatalf("%s is asked %q of %q", which, ix.ID, ix.SessionID)
			}
		case err := <-refused:
			t.Fatalf("the Agent's question ended before %s was asked: %v", which, err)
		case <-time.After(5 * time.Second):
			t.Fatalf("%s is not asked what the Agent waits for", which)
		}
	}
	first := h.dial()
	put(first, "the manager of the reloaded host")
	_ = first.conn.Close()
	second := h.dial()
	put(second, "the manager after it")
	second.answer <- proto.Resolution{Answers: map[string]string{"Which one?": "The left one"}}
	select {
	case answer := <-answered:
		if answer.Answers["Which one?"] != "The left one" {
			t.Fatalf("the Agent is answered %+v", answer)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the answer does not reach the Agent")
	}
}
