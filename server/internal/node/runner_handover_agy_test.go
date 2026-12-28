package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyhost"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime"
	"github.com/shannon0321/jarvis/server/internal/node/launchkey"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"
	"github.com/shannon0321/jarvis/server/internal/noderunner"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

const (
	agyMain     = "agy-11111111-2222-4333-8444-555555555555"
	agyMainConv = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
)

// agyMachine is a computer with several generations of the Antigravity runner: each the real driver, on the socket
// protocol of the real host, over the State and the conversation they share.
type agyMachine struct {
	t                      *testing.T
	home, dir, state, data string
	door                   string // the method that brings the conversation its messages
	rh                     *RuntimeHost
	n                      *Node
	manager                *rpc.Peer
	initializeDelay        time.Duration
	refreshBinding         func(context.Context, string, string) error
	hosts                  *agyhost.Manager
	bindingDir             string
	pull                   func() (any, error) // answers the node when it fetches a managed launcher's settings
	mu                     sync.Mutex
	servers                []*agyServer
	steps                  int
}

// agyServer is a language server in memory: it answers the handshake and holds each prompt until finish.
type agyServer struct {
	m       *agyMachine
	gen     string
	id, dir string // its session, and that one's host directory
	bypass  bool
	in      *io.PipeWriter
	out     *io.PipeReader
	reply   *io.PipeWriter
	done    chan struct{}
	stop    sync.Once
	delay   time.Duration // before it answers the handshake
	mu      sync.Mutex
	tools   string // the list that one got when the conversation opened
	model   string
	prompts []json.RawMessage
}

func (s *agyServer) Input() io.WriteCloser { return s.in }
func (s *agyServer) Output() io.ReadCloser { return s.out }
func (s *agyServer) Done() <-chan struct{} { return s.done }
func (s *agyServer) Stop() error {
	s.stop.Do(func() { _ = s.in.Close(); _ = s.reply.Close(); close(s.done) })
	return nil
}

func (s *agyServer) answer(id json.RawMessage, result any) {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
	_, _ = s.reply.Write(append(b, '\n'))
}

func (s *agyServer) serve(in io.Reader) {
	var state = map[string]any{"sessionId": agyMainConv,
		"models": map[string]any{"currentModelId": "example-high", "availableModels": []map[string]string{
			{"modelId": "example-high", "name": "Example (High)"}, {"modelId": "example-low", "name": "Example (Low)"}}},
		"modes": map[string]any{"currentModeId": "default", "availableModes": []map[string]string{{"id": "default"}}}}
	for dec := json.NewDecoder(in); ; {
		var f struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				ModelID string `json:"modelId"`
			} `json:"params"`
		}
		if dec.Decode(&f) != nil {
			return
		}
		switch f.Method {
		case "initialize":
			timer := time.NewTimer(s.delay)
			select {
			case <-timer.C:
			case <-s.done:
				timer.Stop()
				return
			}
			s.answer(f.ID, map[string]any{"protocolVersion": 1})
		case "session/new", "session/resume":
			binding, _, err := agyhost.MCP(s.dir)
			if err != nil {
				s.m.t.Error(err)
			}
			tools, _ := json.Marshal(s.m.n.scopedRuntimeMCP(s.m.t.Context(), sockRequest{Kind: "mcp.tools", SessionID: s.id, SessionToolTicket: binding.Ticket}, nil))
			s.mu.Lock()
			s.model, s.tools = "example-high", string(tools)
			s.mu.Unlock()
			s.answer(f.ID, state)
		case "session/set_model":
			s.mu.Lock()
			s.model = f.Params.ModelID
			s.mu.Unlock()
			s.answer(f.ID, map[string]any{})
		case "session/prompt":
			s.mu.Lock()
			s.prompts = append(s.prompts, f.ID)
			s.mu.Unlock()
			s.m.export()
		case "session/cancel", "":
		default:
			s.answer(f.ID, map[string]any{"protocolVersion": 1})
		}
	}
}

// finish ends the turns of every prompt the server holds.
func (s *agyServer) finish() {
	s.mu.Lock()
	held := s.prompts
	s.prompts = nil
	s.mu.Unlock()
	for _, id := range held {
		s.answer(id, map[string]any{"stopReason": "end_turn", "usage": map[string]int{"totalTokens": 3}})
		synctest.Wait()
	}
}

// export writes the user input the CLI took into the conversation's transcript.
func (m *agyMachine) export() {
	m.mu.Lock()
	defer m.mu.Unlock()
	path := filepath.Join(m.data, "brain", agyMainConv, ".system_generated", "logs", "transcript.jsonl")
	line, _ := json.Marshal(map[string]any{"step_index": m.steps, "type": "USER_INPUT", "status": "DONE", "created_at": time.Now().UTC().Format(time.RFC3339Nano)})
	m.steps++
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err == nil {
		_, err = f.Write(append(line, '\n'))
		_ = f.Close()
	}
	if err != nil {
		m.t.Error(err)
	}
}

func newAgyMachine(t *testing.T) *agyMachine {
	t.Helper()
	m := &agyMachine{home: shortHome(t)}
	t.Setenv(noderunner.Env, "agy")
	m.dir, m.state, m.data = noderunner.Dir(filepath.Dir(RuntimeSocketPath())), filepath.Join(m.home, "sessions.json"), filepath.Join(m.home, "agy")
	hosts := filepath.Join(m.home, "hosts")
	m.hosts = agyhost.New(agyhost.Config{Root: hosts})
	m.refreshBinding = m.hosts.RefreshBinding
	m.bindingDir = filepath.Join(hosts, agyMain)
	for _, d := range []string{filepath.Dir(RuntimeSocketPath()), filepath.Dir(nodeclient.LaunchKeyPath()), filepath.Join(m.home, "work"), identity.AssistantDir(m.home),
		filepath.Join(m.data, "conversations"), filepath.Join(m.data, "cache"), filepath.Join(m.data, "brain", agyMainConv, ".system_generated", "logs"), m.bindingDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := launchkey.Ensure(nodeclient.LaunchKeyPath()); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"conversations/" + agyMainConv + ".db": "conversation", "cache/conversation_metadata.json": `{"conversations":{}}`} {
		if err := os.WriteFile(filepath.Join(m.data, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

// host is the host that starts: it knows nothing of what the one before told the runners.
func (m *agyMachine) host() {
	m.rh = NewRuntimeHost("fixture", RuntimeSocketPath())
	m.rh.EnableAutoCompanions()
	m.n, _ = testNode(m.t)
	m.n.home, m.n.logger, m.n.modes = m.home, log.New(io.Discard, "", 0), map[string]sessionModes{}
	node, manager := net.Pipe()
	m.n.peer = rpc.New("node", node)
	m.n.peer.OnRequest = m.n.handle
	peer := rpc.New("manager", manager)
	m.manager = peer
	peer.OnRequest = func(_ context.Context, method string, _ json.RawMessage) (any, error) {
		switch method {
		case "mcp.tools":
			return proto.MCPToolsSnapshot{Tools: []proto.Tool{
				{Name: "todo_create"}, {Name: "todo_get"}, {Name: "agent_read"}, {Name: "report_to_supervisor"}, {Name: "task_review"},
			}, Revision: "1"}, nil
		case "mcp.call":
			return proto.TextResult("manager reached", false), nil
		case "launchers.pull":
			if m.pull != nil {
				return m.pull()
			}
		}
		return map[string]any{}, nil
	}
	go func() { _ = m.n.peer.Serve(m.t.Context(), node) }()
	go func() { _ = peer.Serve(m.t.Context(), manager) }()
	m.t.Cleanup(func() { _ = node.Close(); _ = manager.Close(); synctest.Wait() })
	m.rh.attach(m.n)
}

type agyGeneration struct {
	lease *noderunner.Lease
	m     *agyMachine
	drv   *agyruntime.Runtime
	life  context.Context
	h     *runtimeConn
	cut   func()
	// disowns is how the runner takes a failed start's launch record back; a killed one does not.
	disowns func(string) error
}

// generation is the runner of build gen, installed when exe is the installed program.
func (m *agyMachine) generation(gen, exe string) *agyGeneration {
	m.t.Helper()
	time.Sleep(time.Second) // each registers later than the one before
	rec := noderunner.Record{Kind: "agy", Gen: gen, Instance: "runner-" + gen, Exe: exe}
	lease, err := noderunner.Register(m.dir, rec)
	if err != nil {
		m.t.Fatal(err)
	}
	g := &agyGeneration{m: m, lease: lease, disowns: m.hosts.DisownSession}
	g.drv = agyruntime.NewRuntime(agyruntime.RuntimeConfig{Instance: rec.Instance, Generation: gen, State: m.state, Home: m.home, Data: m.data,
		Logf: func(string, ...any) {}, Elder: func() bool { return noderunner.Elder(m.dir, rec) },
		RefreshBinding: m.refreshBinding, OwnsSession: m.hosts.OwnsSession, DisownSession: func(id string) error { return g.disowns(id) },
		Start: func(_ context.Context, id, _, _, ticket string, p agyruntime.ServerProfile) (agyruntime.Server, error) {
			binding, err := json.Marshal(agyhost.Binding{SessionID: id, Ticket: ticket})
			if err != nil {
				return nil, err
			}
			dir := filepath.Join(filepath.Dir(m.bindingDir), id)
			if err := errors.Join(os.MkdirAll(dir, 0o700), os.WriteFile(filepath.Join(dir, "launch.json"), []byte("{}"), 0o600),
				os.WriteFile(filepath.Join(dir, "binding.json"), binding, 0o600)); err != nil {
				return nil, err
			}
			in, inW := io.Pipe()
			out, outW := io.Pipe()
			s := &agyServer{m: m, gen: gen, id: id, dir: dir, bypass: p.Bypass, in: inW, out: out, reply: outW, done: make(chan struct{})}
			m.mu.Lock()
			s.delay = m.initializeDelay
			m.servers = append(m.servers, s)
			m.mu.Unlock()
			go s.serve(in)
			return s, nil
		}})
	life, end := context.WithCancel(m.t.Context())
	g.life = life
	g.drv.Live(life)
	m.t.Cleanup(func() {
		g.cut()
		end()
		for _, s := range m.open() {
			_ = s.Stop()
		}
		lease.Close()
		synctest.Wait()
	})
	return g
}

// dial connects the runner to the host there is now.
func (g *agyGeneration) dial() {
	rh := g.m.rh
	host, side := net.Pipe()
	peer := rpc.New("runner", host)
	h := rh.reg.add(peer)
	h.pid = os.Getpid()
	peer.OnRequest = func(ctx context.Context, method string, p json.RawMessage) (any, error) {
		return rh.request(ctx, h, method, p)
	}
	peer.OnEvent = func(event string, p json.RawMessage) { rh.event(h, event, p) }
	ctx, cancel := context.WithCancel(g.life)
	go func() { _ = peer.Serve(ctx, host) }()
	go func() { _ = g.drv.Serve(ctx, side) }()
	g.h, g.cut = h, func() { cancel(); _ = host.Close(); _ = side.Close(); rh.reg.remove(h) }
	synctest.Wait()
}

// end is the runner's: it leaves the host, and its record.
func (g *agyGeneration) end() {
	g.cut()
	g.lease.Close()
	synctest.Wait()
}

func (g *agyGeneration) call(method string, params map[string]any) {
	g.m.t.Helper()
	params["session_id"] = agyMain
	if err := g.h.peer.Call(g.m.t.Context(), method, params, nil); err != nil {
		g.m.t.Fatalf("%s: %v", method, err)
	}
	synctest.Wait()
}

// opensIn is how long each server started from now on takes to open.
func (m *agyMachine) opensIn(d time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initializeDelay = d
}

// open are the servers that run on the conversation now.
func (m *agyMachine) open() []*agyServer {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(m.servers), func(s *agyServer) bool {
		select {
		case <-s.done:
			return true
		default:
			return false
		}
	})
}

// toolless are the open servers whose first list of tools was refused or empty.
func (m *agyMachine) toolless() (out []string) {
	for _, s := range m.open() {
		s.mu.Lock()
		if !strings.Contains(s.tools, `"todo_create"`) {
			out = append(out, s.gen+": "+s.tools)
		}
		s.mu.Unlock()
	}
	return out
}

func (m *agyMachine) running() string {
	var out []string
	for _, s := range m.open() {
		s.mu.Lock()
		out = append(out, fmt.Sprintf("%s's on %s, bypass %v, %d turns", s.gen, s.model, s.bypass, len(s.prompts)))
		s.mu.Unlock()
	}
	return fmt.Sprint(out)
}

// send gives the conversation a message through the node, as the manager does; from is who it is of, "" the owner.
func (m *agyMachine) send(text, from string) error {
	params := map[string]any{"session_id": agyMain, "launcher": "agy", "text": text, "client_msg_id": text,
		"permission_mode": proto.ModeDefault, "origin_known": true}
	if from != "" {
		params["message_source"] = proto.MessageSource{Kind: from}
	}
	raw, _ := json.Marshal(params)
	_, err := m.n.handle(m.t.Context(), m.door, raw)
	synctest.Wait()
	return err
}

func (m *agyMachine) message(text string) {
	m.t.Helper()
	if err := m.send(text, ""); err != nil {
		m.t.Fatalf("%s: %v", text, err)
	}
}

func TestAgyColdStartReturnsTheRunnersOutcomeOverNodeRPC(t *testing.T) {
	for _, tc := range []struct {
		name  string
		delay time.Duration
		code  string
	}{
		{name: "slow native handshake", delay: 65 * time.Second},
		{name: "hung native handshake", delay: 3 * time.Minute, code: "agy_start_timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newAgyMachine(t)
			m.initializeDelay = tc.delay
			synctest.Test(t, func(t *testing.T) {
				m.t = t
				m.host()
				m.generation("v1", noderunner.Installed()).dial()
				ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
				defer cancel()
				var out struct{ Session proto.Session }
				err := m.manager.Call(ctx, "session.start", map[string]any{
					"cwd": filepath.Join(m.home, "work"), "launcher": "agy", "session_id": agyMain,
					"prompt": "Check the example workspace.", "client_msg_id": proto.A2ADeliveryPrefix + "probe"}, &out)
				if tc.code == "" {
					if err != nil || out.Session.SessionID != agyMain {
						t.Fatalf("cold start = %q, %v", out.Session.SessionID, err)
					}
					synctest.Wait()
					if m.steps != 1 || len(m.open()) != 1 {
						t.Fatalf("cold start delivered %d prompts across %d servers", m.steps, len(m.open()))
					}
					return
				}
				var refusal *rpc.Error
				var detail struct{ Delivered string }
				if !errors.As(err, &refusal) || refusal.Code != tc.code || json.Unmarshal(refusal.Data, &detail) != nil || detail.Delivered != "none" {
					t.Fatalf("start error = %#v, want %s with nothing delivered", err, tc.code)
				}
				if len(m.open()) != 0 {
					t.Fatal("the runner left the hung server alive")
				}
			})
		})
	}
}

func TestAgyHandoverRefreshesTheWarmSupervisorToolTicket(t *testing.T) {
	m := newAgyMachine(t)
	synctest.Test(t, func(t *testing.T) {
		m.t, m.door = t, "session.send"
		type pause struct{ entered, resume chan struct{} }
		pauses := make(chan pause, 1)
		refresh := m.refreshBinding
		m.refreshBinding = func(ctx context.Context, id, ticket string) error {
			select {
			case p := <-pauses:
				close(p.entered)
				<-p.resume
			default:
			}
			return refresh(ctx, id, ticket)
		}
		m.host()
		first := m.generation("v1", "build-1")
		first.dial()
		first.call("session.start", map[string]any{"cwd": filepath.Join(m.home, "work"), "first_input_deferred": true})
		call := func(ticket string) proto.ToolResult {
			var out proto.ToolResult
			runtimeMCPRequest(t, m.n, sockRequest{Kind: "mcp.call", SessionID: agyMain, SessionToolTicket: ticket, Name: "todo_get", Args: json.RawMessage(`{}`)}, &out)
			return out
		}
		check := func(phase string) string {
			t.Helper()
			binding, _, err := agyhost.MCP(m.bindingDir)
			if err != nil {
				t.Fatal(err)
			}
			if out := call(binding.Ticket); out.IsError || len(out.Content) != 1 || out.Content[0].Text != "manager reached" {
				t.Errorf("%s: MCP call returned %+v", phase, out)
			}
			return binding.Ticket
		}
		firstTicket := check("before handover")
		next := m.generation("v2", noderunner.Installed())
		next.dial()
		first.drv.Drain(true)
		record, err := first.drv.Release(agyMain)
		if err != nil {
			t.Fatal(err)
		}
		if err := next.drv.Adopt(agyMain, record); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		m.message("resume on successor")
		warm := m.open()[0]
		if warm.gen != "v2" || m.rh.reg.ownerOf(agyMain) != next.h {
			t.Fatal("the successor did not resume the session")
		}
		last := check("resumed turn")
		if out := call(firstTicket); !out.IsError {
			t.Error("the predecessor's ticket still worked")
		}
		checkWarm := func(phase string) {
			t.Helper()
			if got := m.open(); len(got) != 1 || got[0] != warm {
				t.Fatalf("%s: tool preparation replaced the surviving server", phase)
			}
			if out := call(last); !out.IsError {
				t.Errorf("%s: the prior epoch's ticket still worked", phase)
			}
			last = check(phase)
		}
		wake := func(epoch int) error { return m.n.syncSupervisorWake(t.Context(), next.h, agyMain, &epoch) }
		if err := wake(1); err != nil {
			t.Fatal(err)
		}
		checkWarm("busy server")
		warm.finish()

		pauseReconnect := func() func() {
			t.Helper()
			p := pause{entered: make(chan struct{}), resume: make(chan struct{})}
			resume := sync.OnceFunc(func() { close(p.resume) })
			t.Cleanup(resume)
			pauses <- p
			if err := next.h.peer.Notify("runtime.hub", map[string]bool{"connected": true}); err != nil {
				t.Fatal(err)
			}
			select {
			case <-p.entered:
			case <-time.After(500 * time.Millisecond):
				t.Fatal("the reconnect did not try to refresh the surviving host")
			}
			return resume
		}
		// The reconnect refresh already holds the previous ticket when the idle
		// supervisor wake changes the epoch on the same runner.
		resumeRefresh := pauseReconnect()
		prepared := make(chan error, 1)
		go func() { prepared <- wake(2) }()
		synctest.Wait()
		if len(prepared) != 0 {
			t.Error("the supervisor reported readiness ahead of the older binding write")
		}
		resumeRefresh()
		if err := <-prepared; err != nil {
			t.Fatal(err)
		}
		checkWarm("idle server with the same catalog")

		// An owner mode change queues a replacement during an older reconnect
		// refresh. The replacement must install the ticket for the new epoch last.
		resumeRefresh = pauseReconnect()
		if err := next.h.catalogEpoch.Activate(assistantwire.PrepareToolsRequest{SessionID: agyMain, Epoch: 3}); err != nil {
			t.Fatal(err)
		}
		next.call("session.modes", map[string]any{"permission_mode": proto.ModePlan})
		sent := make(chan error, 1)
		go func() {
			sent <- next.h.peer.Call(t.Context(), "session.send", map[string]any{"session_id": agyMain, "text": "plan on replacement"}, nil)
		}()
		synctest.Wait()
		if got := m.open(); len(got) != 1 || got[0] != warm {
			t.Error("a replacement started ahead of the old binding write")
		}
		resumeRefresh()
		if err := <-sent; err != nil {
			t.Fatal(err)
		}
		if got := m.open(); len(got) != 1 || got[0] == warm {
			t.Fatal("the owner mode change did not replace the idle server")
		}
		check("replacement after the old refresh completes")
	})
}

// A computer that was updated while its main conversation worked can have three runners around it: one from before that
// kept a copy of the session and runs nothing, the one that has a turn in it, and the new build's. The host that takes
// over hears them in any order. Through the update the conversation has one server, and keeps its turn, its model, its
// mode and its title; the runner with the copy is rid of it and can end.
func TestAnUpdateLeavesTheMainConversationOneServerAndItsSettings(t *testing.T) {
	type update struct {
		order [3]int
		door  string
	}
	var updates []update
	for _, door := range []string{"session.send", "assistant.send"} { // an Agent's, and an Assistant's as the main one is
		for _, order := range [][3]int{{0, 1, 2}, {1, 0, 2}, {2, 1, 0}, {2, 0, 1}} {
			updates = append(updates, update{order, door})
		}
	}
	for _, u := range updates {
		t.Run(fmt.Sprint(u.door, u.order), func(t *testing.T) {
			m := newAgyMachine(t)
			m.door = u.door
			synctest.Test(t, func(t *testing.T) {
				m.t = t
				m.host()
				before := m.generation("v1", "build-1")
				before.dial()
				assistant, cwd := u.door == "assistant.send", filepath.Join(m.home, "work")
				if assistant {
					cwd = identity.AssistantDir(m.home)
				}
				before.call("session.start", map[string]any{"cwd": cwd, "assistant": assistant, "is_main": true, "model": "example-low", "permission_mode": proto.ModeBypass})
				before.call("session.rename", map[string]any{"title": "Before"})
				before.call("session.send", map[string]any{"text": "first", "client_msg_id": "first"})
				m.open()[0].finish()

				atWork := m.generation("v2", "build-2")
				atWork.dial()
				before.drv.Drain(true)
				record, err := before.drv.Release(agyMain)
				if err == nil {
					err = atWork.drv.Adopt(agyMain, record)
				}
				if err == nil {
					err = before.drv.Adopt(agyMain, record) // what an older host did when the other one refused it: the copy
				}
				if err != nil {
					t.Fatal(err)
				}
				atWork.call("session.send", map[string]any{"text": "second", "client_msg_id": "second"})
				m.open()[0].finish()
				atWork.call("session.modes", map[string]any{"model": "example-high", "permission_mode": proto.ModeDefault})
				atWork.call("session.rename", map[string]any{"title": "Now"})
				atWork.call("session.send", map[string]any{"text": "a long job", "client_msg_id": "a long job"})
				time.Sleep(time.Minute)
				before.cut()
				atWork.cut()

				m.host()
				installed := m.generation("v3", noderunner.Installed())
				runners := []*agyGeneration{before, atWork, installed}
				for _, i := range u.order {
					runners[i].dial()
				}
				m.rh.generationPass(t.Context())
				time.Sleep(31 * time.Second) // the new runner has looked at its inventory again
				synctest.Wait()
				if row, _, ok := m.rh.reg.rowOf(agyMain); !ok || row.Status != proto.StatusWorking || row.Title != "Now" || m.rh.reg.ownerOf(agyMain) != atWork.h {
					t.Errorf("during its turn the host lists it %s %q; want it working, on the runner that has the turn", row.Status, row.Title)
				}
				if held, _ := before.drv.Held(); held != 0 {
					t.Error("the runner with the copy cannot end")
				}
				m.message("during")
				if got := m.running(); got != "[v2's on example-high, bypass false, 2 turns]" {
					t.Fatalf("during its turn a message made it %s", got)
				}
				if assistant {
					// A message of the supervision waits for the turn's end: the runner at work says so. The new one had no
					// turn, took it, and served the conversation beside the other.
					if err := m.send("signal", proto.SourceSupervision); rpcCode(err) != assistantwire.CodeConversationBusy {
						t.Errorf("a supervision message during the turn: %v, want it refused as busy", err)
					}
					if err := m.n.checkTaskDirectory(agyMain, cwd, "agy"); err != nil {
						t.Errorf("a routine of the conversation: %v", err)
					}
					if _, _, err := m.n.agySkillRuntime(skillCatalogRequest{SessionID: agyMain, Launcher: "agy"}); err != nil {
						t.Errorf("a skill picked in the conversation: %v", err)
					}
				}
				m.open()[0].finish()
				m.message("after")
				if got := m.running(); got != "[v3's on example-high, bypass false, 1 turns]" {
					t.Fatalf("after its turn a message made it %s", got)
				}
				if none := m.toolless(); none != nil {
					t.Fatalf("its new server has no tools: %v", none)
				}
				if row, _, _ := m.rh.reg.rowOf(agyMain); row.Title != "Now" || row.TurnErrorCode != "" {
					t.Errorf("moved, it is called %q with error %q", row.Title, row.TurnErrorCode)
				}
			})
		})
	}
}

// Two runners of older builds each have a server on the conversation, which is what a message past its owner left behind.
// The turn is on the newer one's, and the host that takes over hears them in any order: the conversation's messages go
// there, the other one is rid of it at the first pass, and after the turn there is one server, the new build's.
func TestAConversationThatTwoRunnersServeEndsWithOne(t *testing.T) {
	for _, order := range [][3]int{{0, 1, 2}, {1, 0, 2}, {2, 1, 0}, {2, 0, 1}} {
		t.Run(fmt.Sprint(order), func(t *testing.T) {
			m := newAgyMachine(t)
			m.door = "assistant.send"
			synctest.Test(t, func(t *testing.T) {
				m.t = t
				m.host()
				first := m.generation("v1", "build-1")
				first.dial()
				first.call("session.start", map[string]any{"cwd": identity.AssistantDir(m.home), "assistant": true, "is_main": true, "model": "example-high", "permission_mode": proto.ModeDefault})
				first.call("session.send", map[string]any{"text": "first", "client_msg_id": "first"})
				second := m.generation("v2", "build-2")
				second.dial()
				second.call("session.send", map[string]any{"text": "second", "client_msg_id": "second"})
				if got := m.running(); got != "[v1's on example-high, bypass false, 1 turns v2's on example-high, bypass false, 1 turns]" {
					t.Fatalf("the fixture: %s", got)
				}
				first.cut()
				second.cut()

				m.host()
				installed := m.generation("v3", noderunner.Installed())
				runners := []*agyGeneration{first, second, installed}
				for _, i := range order {
					runners[i].dial()
				}
				m.rh.generationPass(t.Context())
				m.message("during")
				if got := m.running(); got != "[v1's on example-high, bypass false, 1 turns v2's on example-high, bypass false, 2 turns]" {
					t.Fatalf("a message during both turns made it %s", got)
				}
				for _, s := range m.open() {
					s.finish()
				}
				m.message("after")
				time.Sleep(time.Minute)
				m.rh.generationPass(t.Context())
				if got := m.running(); got != "[v3's on example-high, bypass false, 1 turns]" {
					t.Fatalf("after them it is %s", got)
				}
				if none := m.toolless(); none != nil {
					t.Fatalf("the server that is left has no tools: %v", none)
				}
			})
		})
	}
}
