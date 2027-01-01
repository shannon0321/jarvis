package node

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/node/mcpledger"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/testhome"
	"github.com/shannon0321/jarvis/server/internal/update"
)

func TestToolAttemptAcrossManagerReload(t *testing.T) {
	n, home := testNode(t)
	t.Setenv("PERSONA_HOME", home)
	node, manager := net.Pipe()
	defer node.Close()
	defer manager.Close()
	n.peer = rpc.New("n", node)
	peer := rpc.New("h", manager)
	type request struct {
		Attempt string
		Prior   bool
	}
	calls := make(chan request, 4)
	refused := nodeclient.NewAttempt()
	ordinary := nodeclient.NewAttempt()
	peer.OnRequest = func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		var req request
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, err
		}
		var opt struct {
			Retry bool `json:"reload_retry"`
		}
		if err := json.Unmarshal(params, &opt); err != nil || !opt.Retry {
			t.Error("ledger did not opt in to reload refusals")
		}
		calls <- req
		if req.Attempt == ordinary {
			return nil, &rpc.Error{Code: assistantwire.CodeAssistantOffline, Message: "offline"}
		}
		if len(calls) == 1 {
			return nil, &rpc.Error{Code: assistantwire.CodeAssistantOffline, Data: json.RawMessage(assistantwire.ReloadRefusal)}
		}
		return proto.TextResult("completed", false), nil
	}
	go peer.Serve(t.Context(), manager)
	go n.peer.Serve(t.Context(), node)
	ask := func(attempt string, resume bool) map[string]any {
		t.Helper()
		server, client := net.Pipe()
		defer client.Close()
		go n.serveSock(t.Context(), server)
		err := json.NewEncoder(client).Encode(map[string]any{"kind": "mcp.call", "name": "example", "args": map[string]any{},
			"attempt": attempt, "resume": resume})
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		if err := json.NewDecoder(client).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := ask(refused, false); got["retry"] != true {
		t.Fatalf("refused before dispatch: %v", got)
	}
	for range 2 {
		if got := ask(refused, true); callText(got) != "completed" || got["call_ledger"] != true {
			t.Fatalf("resumed: %v", got)
		}
	}
	if got := ask(ordinary, false); got["is_error"] != true || got["retry"] != nil {
		t.Fatalf("a real error was treated as a refusal: %v", got)
	}
	if len(calls) != 3 || <-calls != (request{Attempt: refused}) || <-calls != (request{Attempt: refused}) || <-calls != (request{Attempt: ordinary}) {
		t.Fatal("unexpected replay or prior marker")
	}
}

// A legacy Manager releases its own counter before writing the reply. The
// resident must withhold proof until it receives the result and answers the
// local caller, even as later calls keep arriving.
func TestResidentDrainsToolsBeforeLegacyManagerHandover(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n, dir := testNode(t)
		t.Setenv("PERSONA_HOME", dir)
		n.Version, n.Program, n.uid, n.machineID, n.dir = "new", "personad", "unit", "box", dir
		n.SetResidentReload(NewResidentReload(nil))
		n.logger = log.New(io.Discard, "", 0)
		n.panes = map[string]string{"w1:p1": "session"}
		host := &RuntimeHost{node: n, reg: newRuntimeRegistry()}
		runtime := func() error {
			_, err := host.request(t.Context(), &runtimeConn{}, "mcp.call", json.RawMessage(`{"name":"example","args":{}}`))
			return err
		}
		a, z := net.Pipe()
		defer a.Close()
		defer z.Close()
		n.peer = rpc.New("n", a)
		peer := rpc.New("m", z)
		var executions []string
		peer.OnRequest = func(_ context.Context, method string, raw json.RawMessage) (any, error) {
			var p struct {
				Prior bool
				Name  string
			}
			if err := json.Unmarshal(raw, &p); err != nil || p.Prior {
				t.Error("a local refusal became an uncertain attempt")
			}
			executions = append(executions, method+"/"+p.Name)
			return proto.TextResult("failure", true), nil
		}
		go peer.Serve(t.Context(), z)
		ask := func(kind, name, attempt string, resume bool) map[string]any {
			client, server := net.Pipe()
			defer client.Close()
			go n.serveSock(t.Context(), server)
			err := json.NewEncoder(client).Encode(sockRequest{Kind: kind, Name: name, Attempt: attempt, Resume: resume, Pane: "w1:p1", SessionID: "session", TraceID: "trace-" + attempt})
			if err != nil {
				t.Error(err)
				return nil
			}
			var out map[string]any
			if err := json.NewDecoder(client).Decode(&out); err != nil {
				t.Error(err)
			}
			return out
		}
		done := make(chan map[string]any, 1)
		go func() { done <- ask("mcp.call", "example", nodeclient.NewAttempt(), false) }()
		synctest.Wait()
		receipt := filepath.Join(dir, "releases", "hub", "source-state.json")
		if err := os.MkdirAll(filepath.Dir(receipt), 0700); err != nil {
			t.Fatal(err)
		}
		pin := map[string]string{"resident_generation": n.reload.tools.Generation, "manager_connection": n.managerConnection, "version": n.Version}
		stage := func(phase string, release bool) {
			pending := map[string]any{"changed": []string{"manager", "node"}, "local_node": "box", "resident": map[string]string{"uid": "unit", "version": "old"}, "epoch": 2, "phase": phase, "handover_by": time.Now().Add(18 * time.Second).UnixMilli(), "candidate": map[string]any{"roles": map[string]any{"node": map[string]string{"version": "new"}}}, "manager_drain": pin}
			if release {
				pending["manager_release"] = pin
			}
			body, _ := json.Marshal(map[string]any{"pending": pending})
			if err := os.WriteFile(receipt, body, 0600); err != nil {
				t.Fatal(err)
			}
		}
		stage("verifying", false)
		if ping := ask("ping", "", "", false); ping["manager_drain_epoch"] != nil {
			t.Fatal("acknowledged before the first reply")
		}
		attempt := nodeclient.NewAttempt()
		for range 12 {
			if got := ask("mcp.call", "example", attempt, false); got["retry"] != true {
				t.Fatalf("admitted through fence: %v", got)
			}
			if ping := ask("ping", "", "", false); ping["manager_drain_epoch"] != nil {
				t.Fatal("acknowledged a blocked reply")
			}
		}
		go n.peer.Serve(t.Context(), a)
		if got := <-done; got["is_error"] != true {
			t.Fatalf("lost the admitted failure: %v", got)
		}
		// A retry waiting for its local reader holds no Manager work.
		reader, writer := net.Pipe()
		defer reader.Close()
		go n.serveSock(t.Context(), writer)
		if err := json.NewEncoder(reader).Encode(sockRequest{Kind: "mcp.call", Name: "example", Attempt: attempt, TraceID: "trace-" + attempt, SessionID: "session"}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if ping := ask("ping", "", "", false); ping["manager_drain_epoch"] != float64(2) {
			t.Error("a local retry held the Manager drain")
		}
		var retry struct{ Retry bool }
		if err := json.NewDecoder(reader).Decode(&retry); err != nil || !retry.Retry {
			t.Fatalf("retry: %+v, %v", retry, err)
		}
		for _, kind := range []string{"cli.call", "mcp.call"} {
			got := ask(kind, "agent_read", "", false)
			if got["is_error"] != true || got["error_kind"] != proto.ToolErrorUnavailable || got["retry"] != nil {
				t.Errorf("%s did not get a definite non-delivery: %v", kind, got)
			}
		}
		if err := runtime(); err == nil {
			t.Error("runtime dispatched through a sealed receipt")
		}
		answer := nodeclient.NewAttempt()
		if got := ask("mcp.call", "interaction_answer", answer, false); got["retry"] != true {
			t.Fatalf("late answer not retained: %v", got)
		}
		if got := ask("cli.call", "interaction_answer", "", false); got["error_kind"] != proto.ToolErrorUnavailable || got["retry"] != nil {
			t.Fatalf("anonymous legacy request silently lost: %v", got)
		}
		if err := os.Remove(receipt); err != nil {
			t.Fatal(err)
		}
		if got := ask("mcp.call", "example", attempt, true); got["retry"] != true {
			t.Fatal("missing receipt reopened admission")
		}
		stage("reverting", false)
		if got := ask("mcp.call", "interaction_answer", answer, true); got["retry"] != true {
			t.Fatal("early rollback release")
		}
		stage("reverting", true)
		if got := ask("cli.call", "interaction_answer", "", false); callText(got) != "failure" {
			t.Fatalf("roll-back CLI answer: %v", got)
		}
		if got := ask("mcp.call", "interaction_answer", answer, true); callText(got) != "failure" {
			t.Fatalf("roll-back answer: %v", got)
		}
		if err := runtime(); err != nil {
			t.Fatalf("runtime not restored: %v", err)
		}
		if got := ask("cli.call", "agent_read", "", false); callText(got) != "failure" {
			t.Fatalf("CLI not restored: %v", got)
		}
		for range 2 {
			if got := ask("mcp.call", "example", attempt, true); got["is_error"] != true {
				t.Fatal("lost result on withdrawal")
			}
		}
		synctest.Wait()
		want := []string{"mcp.call/example", "mcp.call/interaction_answer", "mcp.call/interaction_answer", "mcp.call/example", "mcp.call/agent_read", "mcp.call/example"}
		if !slices.Equal(executions, want) {
			t.Fatalf("executions=%v", executions)
		}
	})
}

// A tool call with an attempt says the node keeps a ledger (call_ledger), sends its attempt on, and a repeat of it is
// answered by the first run: the hub is asked once.
func TestMCPCallWithAttemptIsAnsweredOnce(t *testing.T) {
	t.Setenv("PERSONA_HOME", t.TempDir()) // the ledger's journal is the data directory's: never the user's
	n, hub := runtimeNode(t)
	var mu sync.Mutex
	var relayed []map[string]any
	hub.mu.Lock()
	hub.answer = func(method string, params json.RawMessage) (any, error, bool) {
		if method == "mcp.tools" {
			return map[string]any{"tools": []proto.Tool{}}, nil, true
		}
		if method != "mcp.call" {
			return nil, nil, false
		}
		var p map[string]any
		_ = json.Unmarshal(params, &p)
		mu.Lock()
		relayed = append(relayed, p)
		mu.Unlock()
		return proto.TextResult("ran", false), nil, true
	}
	hub.mu.Unlock()
	dir := testhome.ShortDir(t)
	ln, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go n.serveSock(ctx, c)
		}
	}()
	ask := func(req map[string]any) map[string]any {
		c, err := net.Dial("unix", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		b, _ := json.Marshal(req)
		_, _ = c.Write(append(b, '\n'))
		line, err := bufio.NewReader(c).ReadBytes('\n')
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		_ = json.Unmarshal(line, &out)
		return out
	}
	if tools := ask(map[string]any{"kind": "mcp.tools"}); tools["call_ledger"] != true {
		t.Fatalf("tools/list did not say the node keeps a ledger: %v", tools)
	}
	call := map[string]any{"kind": "mcp.call", "name": "machines_list", "args": map[string]any{}, "attempt": "attempt-0123456789"}
	first := ask(call)
	call["resume"] = true
	again := ask(call)
	if first["call_ledger"] != true || again["call_ledger"] != true {
		t.Fatalf("answers did not say the node keeps a ledger: %v %v", first, again)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(relayed) != 1 || relayed[0]["attempt"] != "attempt-0123456789" || relayed[0]["prior"] != false {
		t.Fatalf("the hub was asked %d times: %v", len(relayed), relayed)
	}
}

// One resident across actual Manager RPC channels. A new connection does not
// authorize a fresh launch or a second execution of the retained answer.
func TestAttachedResidentAcrossFirstManagerCut(t *testing.T) {
	for _, phase := range []string{"verifying", "reverting"} {
		t.Run(phase, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				root := t.TempDir()
				t.Setenv("PERSONA_HOME", root)
				resident := NewResidentReload(nil)
				var executions []string
				attach := func() (*Node, *rpc.Peer) {
					n, _ := testNode(t)
					n.logger = log.New(io.Discard, "", 0)
					n.uid, n.dir, n.Version, n.Program = "device", root, "candidate", "personad"
					n.resumeWindow = time.Minute
					n.SetResidentReload(resident)
					a, b := net.Pipe()
					t.Cleanup(func() { a.Close(); b.Close() })
					n.peer = rpc.New("n", a)
					n.peer.TrackReplies = true
					n.peer.OnRequest = n.handle
					p := rpc.New("m", b)
					p.OnRequest = func(ctx context.Context, method string, raw json.RawMessage) (any, error) {
						if method != "mcp.call" {
							return map[string]any{}, nil
						}
						var call struct {
							Attempt string
							Prior   bool
						}
						if err := json.Unmarshal(raw, &call); err != nil || call.Prior {
							t.Error("not a fresh original")
						}
						executions = append(executions, call.Attempt)
						return proto.TextResult("one reply", false), nil
					}
					go n.peer.Serve(t.Context(), a)
					go p.Serve(t.Context(), b)
					return n, p
				}
				n, p := attach()
				ask := func(req sockRequest) map[string]any {
					a, b := net.Pipe()
					defer b.Close()
					go n.serveSock(t.Context(), a)
					if err := json.NewEncoder(b).Encode(req); err != nil {
						t.Fatal(err)
					}
					var out map[string]any
					if err := json.NewDecoder(b).Decode(&out); err != nil {
						t.Fatal(err)
					}
					return out
				}
				var w update.ManagerWindow
				w.Machine, w.UID, w.Epoch, w.Phase = "box", "device", 4, "verifying"
				configure := func() {
					if err := p.Call(t.Context(), "node.configure", map[string]any{"machine_id": "box", "manager_window": w, "keep_sessions": []string{}}, nil); err != nil {
						t.Fatal(err)
					}
				}
				proof := func() map[string]any {
					var got map[string]any
					if err := p.Call(t.Context(), nodeproto.MethodManagerDrain, w, &got); err != nil {
						t.Fatal(err)
					}
					return got
				}
				start := func() {
					if err := p.Call(t.Context(), "session.start", map[string]string{"session_id": "worker"}, nil); rpcCode(err) != "draining" {
						t.Fatalf("start escaped: %v", err)
					}
				}
				req := sockRequest{Kind: "mcp.call", Name: "interaction_answer", Attempt: nodeclient.NewAttempt(), SessionID: "owner", TraceID: "answer-trace", Args: json.RawMessage(`{"interaction_id":"card"}`)}
				start()
				if ask(req)["retry"] != true {
					t.Fatal("admitted before first configure")
				}
				w.Pin = &update.ManagerBinding{Resident: resident.tools.Generation, Connection: n.managerConnection, Version: n.Version}
				configure()
				before := proof()
				if before["manager_drain_epoch"] != float64(4) {
					t.Fatalf("missing participant seal: %v", before)
				}
				if ask(req)["retry"] != true {
					t.Fatal("late call escaped")
				}
				denied := req
				denied.Attempt, denied.TraceID, denied.SessionToolTicket = nodeclient.NewAttempt(), "denied-trace", "invalid"
				if ask(denied)["retry"] != true {
					t.Fatal("did not hold original")
				}
				n, p = attach()
				w.Phase = phase
				start()
				configure()
				start()
				w.Release = w.Pin
				current := proof()
				if current["manager_connection"] == before["manager_connection"] || current["manager_drain"].(map[string]any)["released"] != false {
					t.Fatalf("old grant accepted: %v", current)
				}
				w.Release = &update.ManagerBinding{Resident: resident.tools.Generation, Connection: n.managerConnection}
				if !proof()["manager_drain"].(map[string]any)["released"].(bool) {
					t.Fatal("fresh grant refused")
				}
				req.Resume, denied.Resume = true, true
				for range 2 {
					if callText(ask(req)) != "one reply" {
						t.Fatal("reply lost")
					}
				}
				if ask(denied)["is_error"] != true {
					t.Fatal("authorization denial lost")
				}
				synctest.Wait()
				w.Settled = true
				end := proof()
				rows := end["manager_drain"].(map[string]any)["receipts"].([]any)
				states := map[any]any{}
				for _, value := range rows {
					r := value.(map[string]any)
					states[r["attempt"]] = r["state"]
				}
				if end["settled"] != true || len(rows) != 2 || states[req.Attempt] != "completed" || states[denied.Attempt] != "failed" || !slices.Equal(executions, []string{req.Attempt}) {
					t.Fatalf("states=%v executions=%v", states, executions)
				}
				t.Logf("phase=%s held=2 same-ID rejoin=true completed=1 denied=1 executed=1", phase)
			})
		})
	}
}

func TestUnpinnedResidentNeverRetainsLateWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n, dir := testNode(t)
		n.dir, n.uid, n.Version = dir, "late-device", "current"
		n.logger = log.New(io.Discard, "", 0)
		n.SetResidentReload(NewResidentReload(nil))
		a, b := net.Pipe()
		defer a.Close()
		defer b.Close()
		n.peer = rpc.New("n", a)
		n.peer.OnRequest = n.handle
		m := rpc.New("m", b)
		admitted := false
		m.OnRequest = func(_ context.Context, method string, _ json.RawMessage) (any, error) {
			if method == nodeproto.MethodManagerAdmission {
				return map[string]bool{"admitted": admitted}, nil
			}
			return map[string]any{}, nil
		}
		go m.Serve(t.Context(), b)
		go n.peer.Serve(t.Context(), a)
		if err := m.Call(t.Context(), "node.configure", map[string]any{"machine_id": "late", "manager_excluded": true, "keep_sessions": []string{}}, nil); err != nil {
			t.Fatal(err)
		}
		w := update.ManagerWindow{Machine: "late", Epoch: 9, Phase: "verifying", ManagerPeer: update.ManagerPeer{UID: n.uid}}
		if got := n.residentProbe(&w); got["manager_drain"] != nil {
			t.Fatal("implicit enrollment")
		}
		req := mcpledger.Intent{Attempt: nodeclient.NewAttempt(), Trace: "trace", Session: "session", Name: "interaction_answer"}
		if _, _, err := n.enterManagerTool(t.Context(), req); err == nil || errors.Is(err, mcpledger.ErrHeld) {
			t.Fatalf("expected definite refusal: %v", err)
		}
		if n.reload.tools.Armed() {
			t.Fatal("orphaned late hold")
		}
		if _, err := os.Stat(filepath.Join(dir, "manager-tools.sealed")); !os.IsNotExist(err) {
			t.Fatal("unexpected late journal")
		}
		synctest.Wait()
		admitted = true
		_, finish, err := n.enterManagerTool(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		finish()
		if n.reload.tools.Armed() || n.managerExcluded.Load() {
			t.Fatal("grantless withdrawal did not restore admission")
		}
		t.Log("late resident enrollment=0 holds=0 pre-dispatch refusal=true restored=true")
	})
}

func TestResidentReloadHoldsWhileManagerDrainUnsettled(t *testing.T) {
	t.Run("local", func(t *testing.T) {
		n, dir := testNode(t)
		n.dir, n.machineID, n.uid, n.Version = dir, "box", "unit", "old"
		n.logger = log.New(io.Discard, "", 0)
		rt := NewRuntimeHost("old", filepath.Join(dir, "runtime.sock"))
		rt.node = n
		n.SetResidentReload(NewResidentReload(rt))
		pin := map[string]any{
			"resident_generation": n.reload.tools.Generation,
			"manager_connection":  n.managerConnection,
			"version":             "old",
		}
		receipt := filepath.Join(dir, "releases", "hub", "source-state.json")
		if err := os.MkdirAll(filepath.Dir(receipt), 0o700); err != nil {
			t.Fatal(err)
		}
		writeState := func(pending any) {
			t.Helper()
			body := map[string]any{"epoch": 7, "active": map[string]any{"roles": map[string]any{"manager": map[string]string{"version": "old"}}}}
			if pending != nil {
				body["pending"] = pending
			}
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(receipt, raw, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		writeState(map[string]any{
			"epoch": 7, "phase": "verifying", "changed": []string{"manager", "node"}, "local_node": "box",
			"resident":      map[string]string{"uid": "unit", "version": "old"},
			"candidate":     map[string]any{"roles": map[string]any{"node": map[string]string{"version": "new"}}},
			"manager_drain": pin,
		})
		if got := n.residentProbe(nil); got["manager_drain_epoch"] != uint64(7) {
			t.Fatalf("expected active enrollment, got %#v", got)
		}
		if held := n.reload.holder(); held != "a Manager handover drain" {
			t.Fatalf("holder while unsettled = %q, want handover drain", held)
		}
		// Clearing pending (e.g., an older publisher finishing without resident_settled) retires via Observe.
		writeState(nil)
		if held := n.reload.holder(); held != "" {
			t.Fatalf("holder after pending cleared = %q, want empty", held)
		}
	})

	t.Run("remote", func(t *testing.T) {
		n, dir := testNode(t)
		n.dir, n.machineID, n.uid, n.Version = dir, "remote", "unit-r", "new"
		n.logger = log.New(io.Discard, "", 0)
		rt := NewRuntimeHost("old", filepath.Join(dir, "runtime.sock"))
		rt.node = n
		n.SetResidentReload(NewResidentReload(rt))
		pin := &update.ManagerBinding{Resident: n.reload.tools.Generation, Connection: n.managerConnection, Version: "new"}
		w := update.ManagerWindow{
			Epoch: 9, Phase: "reverting", Machine: "remote",
			ManagerPeer: update.ManagerPeer{UID: "unit-r", Pin: pin},
		}
		if got := n.residentProbe(&w); got["manager_drain_epoch"] != uint64(9) {
			t.Fatalf("expected remote enrollment, got %#v", got)
		}
		if held := n.reload.holder(); held != "a Manager handover drain" {
			t.Fatalf("remote holder while unsettled = %q, want handover drain", held)
		}
		w.Release = &update.ManagerBinding{Resident: pin.Resident, Connection: pin.Connection}
		w.Settled = true
		if got := n.residentProbe(&w); got["settled"] != true {
			t.Fatalf("expected remote settlement, got %#v", got)
		}
		if held := n.reload.holder(); held != "" {
			t.Fatalf("remote holder after settled = %q, want empty", held)
		}
	})
}
