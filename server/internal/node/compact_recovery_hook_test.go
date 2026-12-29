package node

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/node/launchkey"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestCompactRecoveryNativeHookSharesDeliveryCheckpoint(t *testing.T) {
	const sid = "11111111-2222-3333-4444-555555555555"
	for _, boundaryFirst := range []bool{false, true} {
		t.Run(map[bool]string{false: "hook first", true: "boundary first"}[boundaryFirst], func(t *testing.T) {
			n, _ := compactRecoveryTestNode(t, func(method string, raw json.RawMessage) (any, error) {
				var p struct {
					SessionID    string `json:"session_id"`
					RecoveryID   string `json:"recovery_id"`
					RecoveryOnly bool   `json:"recovery_only"`
				}
				if method != "assistant.context" || json.Unmarshal(raw, &p) != nil || p.SessionID != sid || p.RecoveryID == "" || !p.RecoveryOnly {
					t.Errorf("request: %s %s", method, raw)
				}
				return contextAnswer{RecoveryID: p.RecoveryID, Recovery: "native recovery block"}, nil
			})
			n.procs[sid] = &assistantProc{id: sid, agent: "claude"}
			n.state.Put(sid, sessions.Record{Launcher: "claude", Cwd: "/example"})
			if boundaryFirst {
				n.contextCompacted(sid)
			}
			in := compactStartHook(sid)
			out := n.compactRecoveryStart(t.Context(), sockRequest{Kind: "hook"}, in)
			if out == nil || out.HookSpecificOutput["additionalContext"] != "native recovery block" {
				t.Fatalf("hook output: %+v", out)
			}
			st, _ := n.state.Get(sid)
			if st.RecoveryPending == "" {
				t.Fatal("an unwritten hook reply consumed recovery")
			}
			n.compactRecoveryHookDelivered(out)
			if !boundaryFirst {
				n.contextCompacted(sid)
			}
			st, _ = n.state.Get(sid)
			if st.RecoveryPending != "" || st.RecoveryHookPending {
				t.Fatalf("native hook duplicated the boundary: %+v", st)
			}
			if block, _ := n.turnContext(sid, contextAnswer{RecoveryID: out.checkpoint, Recovery: "native recovery block"}); block != "" {
				t.Fatalf("platform input duplicated native recovery: %q", block)
			}
		})
	}
}

func TestCompactRecoveryNativeHookScopeAndTimeout(t *testing.T) {
	const sid = "11111111-2222-3333-4444-555555555555"
	release := make(chan struct{})
	n, asked := compactRecoveryTestNode(t, func(string, json.RawMessage) (any, error) { <-release; return contextAnswer{}, nil })
	n.procs[sid] = &assistantProc{id: sid, agent: "claude"}
	n.state.Put(sid, sessions.Record{Launcher: "claude", Cwd: "/example"})
	in := compactStartHook(sid)
	if out := n.compactRecoveryStart(t.Context(), sockRequest{ReportOnly: true}, in); out != nil {
		t.Fatal("report-only hook received owner context")
	}
	child := in
	child.AgentID = "child"
	if out := n.compactRecoveryStart(t.Context(), sockRequest{}, child); out != nil {
		t.Fatal("subagent received parent context")
	}
	startup := in
	startup.Source = "startup"
	if out := n.compactRecoveryStart(t.Context(), sockRequest{}, startup); out != nil {
		t.Fatal("ordinary startup received recovery")
	}
	if asked.Load() != 0 {
		t.Fatal("an excluded hook contacted the manager")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if out := n.compactRecoveryStart(ctx, sockRequest{}, in); out != nil {
		t.Fatal("timed out hook returned context")
	}
	close(release)
	st, _ := n.state.Get(sid)
	if st.RecoveryPending == "" {
		t.Fatal("timed out hook lost fallback recovery")
	}
	n.contextCompacted(sid)
	st, _ = n.state.Get(sid)
	if st.RecoveryPending == "" || st.RecoveryHookPending {
		t.Fatal("stream boundary lost the timed-out hook checkpoint")
	}
}

func compactRecoveryTestNode(t *testing.T, answer func(string, json.RawMessage) (any, error)) (n *Node, asked *atomic.Int64) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	n2hR, n2hW := io.Pipe()
	h2nR, h2nW := io.Pipe()
	t.Cleanup(func() { cancel(); n2hW.Close(); h2nW.Close(); n2hR.Close(); h2nR.Close() })
	n, _ = testNode(t)
	n.peer = rpc.New("n", n2hW)
	hub := rpc.New("h", h2nW)
	asked = &atomic.Int64{}
	hub.OnRequest = func(_ context.Context, method string, raw json.RawMessage) (any, error) {
		asked.Add(1)
		return answer(method, raw)
	}
	go hub.Serve(ctx, n2hR)
	go n.peer.Serve(ctx, h2nR)
	return n, asked
}

func compactStartHook(sid string) hookInput {
	return hookInput{HookEventName: "SessionStart", SessionID: sid, Cwd: "/example", Source: "compact"}
}

func TestCompactRecoveryNativeHookSupportsSupervisorAgentsAcrossCompactions(t *testing.T) {
	const sid = "22222222-3333-4444-5555-666666666666"
	calls := 0
	n, _ := compactRecoveryTestNode(t, func(method string, raw json.RawMessage) (any, error) {
		calls++
		var p struct {
			SessionID    string `json:"session_id"`
			RecoveryID   string `json:"recovery_id"`
			RecoveryOnly bool   `json:"recovery_only"`
		}
		if method != "assistant.context" || json.Unmarshal(raw, &p) != nil || p.SessionID != sid || p.RecoveryID == "" || !p.RecoveryOnly {
			t.Errorf("request: %s %s", method, raw)
		}
		return contextAnswer{RecoveryID: p.RecoveryID, Recovery: "Monitor and review the Agents working on these to-dos.\n- todo_sub"}, nil
	})
	// Non-assistant Persona-started session (supervisor Agent), NOT in n.procs.
	n.state.Put(sid, sessions.Record{Launcher: "claude-custom", Cwd: "/example"})
	for round := 1; round <= 2; round++ {
		out := n.compactRecoveryStart(t.Context(), sockRequest{Kind: "hook"}, compactStartHook(sid))
		if out == nil || out.HookSpecificOutput["additionalContext"] != "Monitor and review the Agents working on these to-dos.\n- todo_sub" {
			t.Fatalf("round %d: hook output = %+v", round, out)
		}
		n.compactRecoveryHookDelivered(out)
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2 across repeated compactions", calls)
	}
	// Guest sessions never receive recovery.
	n.state.Put(sid, sessions.Record{Launcher: "claude-custom", Cwd: "/example", GuestKind: "share"})
	if out := n.compactRecoveryStart(t.Context(), sockRequest{Kind: "hook"}, compactStartHook(sid)); out != nil {
		t.Fatalf("guest session received recovery: %+v", out)
	}
}

func TestCompactRecoveryRuntimeCompactionTransitionArmsAndSettlesSupervisorRecovery(t *testing.T) {
	const sid = "33333333-4444-5555-6666-777777777777"
	n, _ := compactRecoveryTestNode(t, func(method string, raw json.RawMessage) (any, error) {
		var p struct {
			SessionID    string `json:"session_id"`
			RecoveryID   string `json:"recovery_id"`
			RecoveryOnly bool   `json:"recovery_only"`
		}
		if method != "assistant.context" || json.Unmarshal(raw, &p) != nil || p.SessionID != sid || !p.RecoveryOnly {
			t.Errorf("request: %s %s", method, raw)
		}
		return contextAnswer{RecoveryID: p.RecoveryID, Recovery: "standings summary"}, nil
	})
	n.state.Put(sid, sessions.Record{Launcher: "claude-custom", Cwd: "/example"})
	reg := newRuntimeRegistry()
	h := reg.add(nil)
	reg.setSessions(h, []proto.Session{{
		SessionID:  sid,
		Status:     proto.StatusWorking,
		Compaction: &proto.Compaction{State: proto.CompactionRunning},
	}})
	// Offline crash during compaction must not count as a finished compaction.
	if got := reg.compactionsFinished(h, []proto.Session{{SessionID: sid, Status: proto.StatusOffline}}); len(got) != 0 {
		t.Fatalf("offline crash triggered compaction recovery: %v", got)
	}
	// Normal completion (CompactionRunning -> nil while live) arms RecoveryPending.
	finished := reg.compactionsFinished(h, []proto.Session{{SessionID: sid, Status: proto.StatusIdle}})
	if len(finished) != 1 || finished[0] != sid {
		t.Fatalf("compactionsFinished = %v, want [%s]", finished, sid)
	}
	n.contextCompacted(sid)
	st, _ := n.state.Get(sid)
	if st.RecoveryPending == "" {
		t.Fatal("RecoveryPending was not armed")
	}
	text, id := n.supervisorRecovery(t.Context(), sid, st.RecoveryPending)
	if text != "standings summary" || id != st.RecoveryPending {
		t.Fatalf("supervisorRecovery = %q, %q", text, id)
	}
	n.recoverySettled(sid, id)
	if st, _ = n.state.Get(sid); st.RecoveryPending != "" {
		t.Fatalf("RecoveryPending not settled: %+v", st)
	}
}

func TestCompactRecoveryManagedHookDeliversOnce(t *testing.T) {
	const sid = "44444444-5555-6666-7777-888888888888"
	for _, tc := range []struct {
		name                     string
		boundaryFirst, lostReply bool
		managerUnavailable       bool
		rewound                  bool
	}{
		{name: "hook before boundary"},
		{name: "boundary before hook", boundaryFirst: true},
		{name: "lost hook reply", lostReply: true},
		{name: "manager unavailable", managerUnavailable: true},
		{name: "rewound native identity", rewound: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.rewound {
				launchKeyHome(t)
			}
			recoveryRead := make(chan string, 4)
			var unavailable atomic.Bool
			unavailable.Store(tc.managerUnavailable)
			n, asked := compactRecoveryTestNode(t, func(method string, raw json.RawMessage) (any, error) {
				var p struct {
					SessionID    string `json:"session_id"`
					RecoveryID   string `json:"recovery_id"`
					RecoveryOnly bool   `json:"recovery_only"`
				}
				if err := json.Unmarshal(raw, &p); err != nil || method != "assistant.context" || p.SessionID != sid || p.RecoveryID == "" || !p.RecoveryOnly {
					return nil, errors.New("unexpected context request")
				}
				recoveryRead <- p.RecoveryID
				if unavailable.Load() {
					return nil, errors.New("manager unavailable")
				}
				return contextAnswer{RecoveryID: p.RecoveryID, Recovery: "supervision records"}, nil
			})
			n.state.Put(sid, sessions.Record{Launcher: "claude", Cwd: n.home})
			watch := watchRules(t, n, hookwire.SessionStart)

			node, driver := net.Pipe()
			t.Cleanup(func() { node.Close(); driver.Close() })
			client, server := rpc.New("node", node), rpc.New("driver", driver)
			n.runtimes = newRuntimeRegistry()
			host := &RuntimeHost{node: n, reg: n.runtimes}
			h := n.runtimes.add(client)
			h.ready, h.builtin = true, "claude"
			h.hello.Runtime, h.hello.Agent, h.hello.Caps.Send = "claude", "claude", true
			inputs := make(chan string, 4)
			server.OnRequest = func(_ context.Context, method string, raw json.RawMessage) (any, error) {
				var p struct {
					Text string `json:"text"`
				}
				if err := json.Unmarshal(raw, &p); err != nil || method != "session.send" {
					return nil, errors.New("unexpected runtime request")
				}
				inputs <- p.Text
				return nil, nil
			}
			go client.Serve(t.Context(), node)
			go server.Serve(t.Context(), driver)

			row := proto.Session{SessionID: sid, Agent: "claude", Status: proto.StatusWorking, Cwd: n.home}
			rows := func(compaction *proto.Compaction) {
				t.Helper()
				row.Compaction = compaction
				raw, err := json.Marshal(map[string]any{"sessions": []proto.Session{row}})
				if err != nil {
					t.Fatal(err)
				}
				host.event(h, "runtime.sessions", raw)
			}
			send := func(text, want string) {
				t.Helper()
				raw, err := json.Marshal(map[string]string{"session_id": sid, "text": text})
				if err != nil {
					t.Fatal(err)
				}
				if _, err, ok := n.runtimeHandle(t.Context(), h, "session.send", raw); err != nil || !ok {
					t.Fatalf("runtime send handled=%t, err=%v", ok, err)
				}
				if got := <-inputs; got != want {
					t.Fatalf("runtime sent %q, want %q", got, want)
				}
			}

			rows(&proto.Compaction{State: proto.CompactionRunning})
			if tc.boundaryFirst {
				rows(nil)
				send("before hook", "before hook")
			}
			hook, sock := net.Pipe()
			t.Cleanup(func() { hook.Close(); sock.Close() })
			finished := make(chan struct{})
			go func() {
				defer close(finished)
				n.serveSock(t.Context(), sock)
			}()
			req := sockRequest{Kind: "hook"}
			native := sid
			if tc.rewound {
				native = "55555555-6666-7777-8888-999999999999"
				if _, err := launchkey.Ensure(nodeclient.LaunchKeyPath()); err != nil {
					t.Fatal(err)
				}
				ticket, err := signRuntimeTools(h, sid)
				if err != nil {
					t.Fatal(err)
				}
				req.SessionID, req.SessionToolTicket = sid, ticket
			}
			in, err := json.Marshal(map[string]string{"hook_event_name": "SessionStart", "source": "compact", "session_id": native, "cwd": n.home})
			if err != nil {
				t.Fatal(err)
			}
			req.Input = in
			if err := json.NewEncoder(hook).Encode(req); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			var checkpoint string
			select {
			case checkpoint = <-recoveryRead:
			case <-ctx.Done():
				t.Fatal("hook did not request recovery")
			}
			if !tc.boundaryFirst {
				rows(nil)
			}
			if !tc.managerUnavailable {
				// The socket reply is still unread, including when the completion row has already arrived.
				send("while replying", "while replying")
			}
			if tc.lostReply {
				hook.Close()
			} else {
				var reply struct {
					Output *compactRecoveryHookOutput `json:"output"`
				}
				if err := json.NewDecoder(hook).Decode(&reply); err != nil {
					t.Fatal(err)
				}
				if tc.managerUnavailable {
					if reply.Output != nil {
						t.Fatalf("unavailable manager returned recovery: %+v", reply.Output)
					}
				} else if reply.Output == nil || reply.Output.HookSpecificOutput["additionalContext"] != "supervision records" {
					t.Fatalf("hook output = %+v", reply.Output)
				}
			}
			<-finished
			observed := watch.next(t)
			var event struct{ Source string }
			if err := json.Unmarshal(observed.Payload, &event); err != nil || observed.Event != hookwire.SessionStart ||
				observed.Session.SessionID != sid || event.Source != "compact" {
				t.Fatalf("SessionStart observer saw %+v, payload %s, error %v", observed, observed.Payload, err)
			}
			row.Status = proto.StatusIdle
			rows(nil)
			if tc.lostReply || tc.managerUnavailable {
				unavailable.Store(false)
				send("next", "supervision records\n\nnext")
				if got := <-recoveryRead; got != checkpoint {
					t.Fatalf("missed hook changed checkpoint from %q to %q", checkpoint, got)
				}
				send("again", "again")
				if got := asked.Load(); got != 2 {
					t.Fatalf("manager calls = %d, want 2", got)
				}
			} else {
				send("next", "next")
				if got := asked.Load(); got != 1 {
					t.Fatalf("manager calls = %d, want 1", got)
				}
			}
		})
	}
}

// The stream-json Claude runtime's starts load only the hook for a compaction's end, and only where Claude Code takes
// plugins and the plugin is written.
func TestRuntimeClaudeStartsLoadTheCompactionHook(t *testing.T) {
	n, _ := testNode(t)
	n.dir, n.bin = t.TempDir(), "/persona/bin/personad"
	host := &RuntimeHost{node: n, path: n.runtimePath()}
	plugin := func(kind string) string {
		t.Helper()
		for _, spec := range host.launchersOf(kind, "", "") {
			if i := slices.Index(spec.Args, "--plugin-dir"); spec.Name == kind && i >= 0 {
				return spec.Args[i+1]
			}
		}
		return ""
	}
	n.claudeV.set("2.1.330")
	if got := plugin("claude"); got != "" {
		t.Fatalf("plugin before it is written: %q", got)
	}
	if err := writeGeneratedConfig(n.dir, n.bin); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(n.dir, "runtime-hooks")
	if got := plugin("claude"); got != dir {
		t.Fatalf("claude plugin = %q, want %q", got, dir)
	}
	if got := plugin("agy"); got != "" {
		t.Fatalf("agy took a Claude plugin: %q", got)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "hooks", "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	var hooks struct {
		Hooks map[string][]struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Command string   `json:"command"`
				Args    []string `json:"args"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(raw, &hooks); err != nil {
		t.Fatal(err)
	}
	start := hooks.Hooks["SessionStart"]
	if len(hooks.Hooks) != 1 || len(start) != 1 || start[0].Matcher != "compact" || len(start[0].Hooks) != 1 {
		t.Fatalf("runtime hooks = %s", raw)
	}
	command := start[0].Hooks[0]
	if runtime.GOOS == "windows" {
		if command.Command != n.bin || !slices.Equal(command.Args, []string{"hook", nodeclient.HomeFlag, n.dir}) {
			t.Fatalf("runtime hook argv = %+v", command)
		}
	} else if !strings.HasSuffix(command.Command, " hook") {
		t.Fatalf("runtime hook command = %q", command.Command)
	}
	n.claudeV.set("2.0.0")
	if got := plugin("claude"); got != "" {
		t.Fatalf("a claude without plugins got %q", got)
	}
}
