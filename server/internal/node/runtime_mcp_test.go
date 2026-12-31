package node

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/launchkey"
	"github.com/shannon0321/jarvis/server/internal/node/runnergen"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"
	"github.com/shannon0321/jarvis/server/internal/noderunner"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestSettingsProofFollowsTheSessionRunner(t *testing.T) {
	launchKeyHome(t)
	if _, err := launchkey.Ensure(nodeclient.LaunchKeyPath()); err != nil {
		t.Fatal(err)
	}
	n, hub := runtimeNode(t)
	const id = "agy-main"
	n.state.Put(id, sessions.Record{Cwd: identity.AssistantDir(n.home)})
	left, right := net.Pipe()
	client, server := rpc.New("node", left), rpc.New("runner", right)
	t.Cleanup(func() { client.Close(nil); server.Close(nil); left.Close(); right.Close() })
	server.OnRequest = func(_ context.Context, method string, raw json.RawMessage) (any, error) {
		var q proto.SessionEchoParams
		if method != proto.MethodRuntimeInputPermission || json.Unmarshal(raw, &q) != nil || q.SessionID != id {
			t.Errorf("unexpected permission query: %s %s", method, raw)
		}
		return proto.RuntimeInputPermission{Mode: proto.ModeDefault}, nil
	}
	go client.Serve(t.Context(), left)
	go server.Serve(t.Context(), right)
	runner := func(peer *rpc.Peer, instance string) *runtimeConn {
		h := n.runtimes.add(peer)
		h.mu.Lock()
		h.builtin, h.builtinAgy, h.ready = agyRuntimeID, true, true
		h.hello.Runtime, h.hello.Caps.Assistant = agyRuntimeID, true
		h.runner = &noderunner.Record{Kind: agyRuntimeID, Instance: instance}
		h.mu.Unlock()
		return h
	}
	owner := runner(client, "active")
	n.runtimes.setSessions(owner, []proto.Session{{SessionID: id, Status: proto.StatusWorking}})
	ticket, err := signRuntimeTools(owner, id)
	if err != nil {
		t.Fatal(err)
	}
	args := json.RawMessage(`{"key":"launchers","action":"add","value":{"name":"sample","model":"a<b","base_url":"https://example.com"}}`)
	hub.mu.Lock()
	hub.answer = func(method string, raw json.RawMessage) (any, error, bool) {
		var call struct {
			Session   string                 `json:"session_id"`
			Name      string                 `json:"name"`
			Args      json.RawMessage        `json:"args"`
			Assistant bool                   `json:"assistant"`
			Proof     proto.SourcePermission `json:"source_permission"`
		}
		if err := json.Unmarshal(raw, &call); err != nil {
			return nil, err, true
		}
		if method == "mcp.tools" {
			return proto.MCPToolsSnapshot{Tools: []proto.Tool{{Name: "persona_settings", DeferLoading: true}}, Assistant: new(call.Assistant)}, nil, true
		}
		if method != "mcp.call" || !call.Assistant || call.Session != id || call.Name != "persona_settings" || !call.Proof.Matches(id, call.Name, args) || !call.Proof.Matches(id, call.Name, call.Args) || call.Proof.Class != "prompting" {
			return proto.TextResult("missing or incorrect proof", true), nil, true
		}
		return proto.TextResult("verified", false), nil, true
	}
	hub.mu.Unlock()
	req := sockRequest{Kind: "mcp.call", SessionID: id, SessionToolTicket: ticket, Name: "persona_settings", Args: args}
	check := func() {
		t.Helper()
		var list proto.MCPToolsSnapshot
		runtimeMCPRequest(t, n, sockRequest{Kind: "mcp.tools", SessionID: id, SessionToolTicket: ticket}, &list)
		if list.Session != id || len(list.Tools) != 1 || !list.Tools[0].DeferLoading {
			t.Errorf("missing deferred settings catalog: %+v", list)
		}
		var got proto.ToolResult
		runtimeMCPRequest(t, n, req, &got)
		if got.IsError || len(got.Content) != 1 || got.Content[0].Text != "verified" {
			t.Errorf("settings proof: %+v", got)
		}
	}
	check()
	owner.mu.Lock()
	owner.drain = runnergen.Draining
	owner.mu.Unlock()
	next := runner(nil, "next")
	check()
	direct, err := json.Marshal(map[string]any{"session_id": id, "name": req.Name, "args": args, "assistant": true})
	if err != nil {
		t.Fatal(err)
	}
	result, err := n.runtimeHost.request(t.Context(), owner, "mcp.call", direct)
	var got proto.ToolResult
	response, ok := result.(json.RawMessage)
	if err != nil || !ok || json.Unmarshal(response, &got) != nil || got.IsError || len(got.Content) != 1 || got.Content[0].Text != "verified" {
		t.Fatalf("runtime assistant proof: %+v %v", got, err)
	}
	req.SessionToolTicket, err = signRuntimeTools(next, id)
	if err != nil {
		t.Fatal(err)
	}
	var denied proto.ToolResult
	runtimeMCPRequest(t, n, req, &denied)
	if !denied.IsError {
		t.Fatal("non-owner ticket admitted")
	}
	// The next runner has started its server already, and the host takes the one before it for the owner still: that is no
	// empty catalog, which the server would keep, but a list to ask for again.
	early := sockRequest{Kind: "mcp.tools", SessionID: id, SessionToolTicket: req.SessionToolTicket}
	var list proto.MCPToolsSnapshot
	if runtimeMCPRequest(t, n, early, &list); list.Error == "" || len(list.Tools) != 0 {
		t.Fatalf("a list for a runner that is not the owner yet: %+v, want an error", list)
	}
	n.runtimes.setSessions(owner, nil)
	n.runtimes.setSessions(next, []proto.Session{{SessionID: id, Status: proto.StatusWorking}})
	list = proto.MCPToolsSnapshot{}
	if runtimeMCPRequest(t, n, early, &list); list.Error != "" || len(list.Tools) != 1 {
		t.Fatalf("the same ticket once its runner is the owner: %+v", list)
	}
}

func runtimeMCPRequest(t *testing.T, n *Node, req sockRequest, result any) {
	t.Helper()
	client, server := net.Pipe()
	defer client.Close()
	if err := client.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	go n.serveSock(t.Context(), server)
	if err := json.NewEncoder(client).Encode(req); err != nil {
		t.Fatal(err)
	}
	if err := json.NewDecoder(client).Decode(result); err != nil {
		t.Fatal(err)
	}
}

func TestRuntimeMCPTicketChecksScopeAndEpoch(t *testing.T) {
	launchKeyHome(t)
	if _, err := launchkey.Ensure(nodeclient.LaunchKeyPath()); err != nil {
		t.Fatal(err)
	}
	n, hub := runtimeNode(t)
	const sessionID = "runtime-agent"
	var discovered string
	type callParams struct {
		Session     string `json:"session_id"`
		Name        string `json:"name"`
		Assistant   bool   `json:"assistant"`
		Guest       bool   `json:"guest"`
		Origin      string `json:"origin"`
		WaitUpdates bool   `json:"wait_updates"`
		CallID      string `json:"call_id"`
	}
	var called callParams
	managerAssistant := true
	hub.mu.Lock()
	hub.answer = func(method string, params json.RawMessage) (any, error, bool) {
		var p callParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err, true
		}
		hub.mu.Lock()
		defer hub.mu.Unlock()
		switch method {
		case "mcp.tools":
			discovered = p.Session
			return proto.MCPToolsSnapshot{Tools: []proto.Tool{{Name: "phone_contacts", CoreRank: 1}, {Name: "a2a_sessions"}},
				Revision: "1", Assistant: new(p.Assistant && managerAssistant)}, nil, true
		case "mcp.call":
			called = p
			return proto.TextResult("ok", false), nil, true
		}
		return nil, nil, false
	}
	hub.mu.Unlock()
	provider, err := helloAt(t, n.runtimeSock, withInstance(dshHello(), "provider"))
	if err != nil {
		t.Fatal(err)
	}
	if err := provider.peer.Call(t.Context(), "runtime.a2a_mcp", map[string]string{"session_id": sessionID}, nil); err == nil {
		t.Fatal("the retired runtime RPC still issues separate A2A tickets")
	}
	publish := func(f *fakeRuntime, id string) {
		t.Helper()
		if err := f.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{"session_id": id, "status": "idle"}}}); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "runtime session listed", func() bool { return listed(t, n)[id].SessionID == id })
	}
	var unified struct{ Token string }
	if err := provider.peer.Call(t.Context(), "runtime.session_mcp", map[string]string{"session_id": sessionID}, &unified); err != nil || unified.Token == "" {
		t.Fatalf("session tool ticket: %v", err)
	}
	fullList := sockRequest{Kind: "mcp.tools", SessionID: sessionID, SessionToolTicket: unified.Token}
	fullCall := sockRequest{Kind: "mcp.call", SessionID: sessionID, SessionToolTicket: unified.Token, Name: "report_to_supervisor"}
	call := func(req sockRequest) proto.ToolResult {
		var res proto.ToolResult
		runtimeMCPRequest(t, n, req, &res)
		return res
	}
	lastCall := func() callParams {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return called
	}
	if got := call(fullCall); !got.IsError {
		t.Fatal("the unified ticket granted a call before the session was registered")
	}
	publish(provider, sessionID)
	var snapshot proto.MCPToolsSnapshot
	runtimeMCPRequest(t, n, fullList, &snapshot)
	hub.mu.Lock()
	listedSession := discovered
	hub.mu.Unlock()
	if len(snapshot.Tools) != 2 || snapshot.Revision != "1" || listedSession != sessionID || snapshot.Assistant == nil || *snapshot.Assistant {
		t.Fatalf("the unified catalog lost tools or session identity: %+v", snapshot)
	}
	if got := call(fullCall); got.IsError || lastCall() != (callParams{Session: sessionID, Name: fullCall.Name}) {
		t.Fatalf("ordinary call through the same ticket: %+v (%+v)", got, lastCall())
	}
	fullCall.Name = "a2a_sessions"
	if got := call(fullCall); got.IsError || lastCall() != (callParams{Session: sessionID, Name: fullCall.Name}) {
		t.Fatalf("A2A call through the same ticket: %+v (%+v)", got, lastCall())
	}
	otherSession := fullCall
	otherSession.SessionID = "other-agent"
	if got := call(otherSession); !got.IsError {
		t.Fatal("session catalog accepted a different session")
	}
	other := dshHello()
	other["runtime"] = "other"
	second, err := helloAt(t, n.runtimeSock, other)
	if err != nil {
		t.Fatal(err)
	}
	publish(second, "other-agent")
	wrongRuntime := fullCall
	var otherTicket struct{ Token string }
	if err := second.peer.Call(t.Context(), "runtime.session_mcp", map[string]string{"session_id": sessionID}, &otherTicket); err != nil {
		t.Fatal(err)
	}
	wrongRuntime.SessionToolTicket = otherTicket.Token
	if got := call(wrongRuntime); !got.IsError {
		t.Fatal("ticket granted a call outside the requesting runtime")
	}
	owner, _, _ := n.runtimes.belongs(sessionID)
	if err := owner.catalogEpoch.Activate(assistantwire.PrepareToolsRequest{SessionID: sessionID, Epoch: 1}); err != nil {
		t.Fatal(err)
	}
	if got := call(fullCall); !got.IsError {
		t.Fatal("a ticket issued before role activation remained valid")
	}
	if err := provider.peer.Call(t.Context(), "runtime.session_mcp", map[string]string{"session_id": sessionID}, &unified); err != nil {
		t.Fatal(err)
	}
	fullCall.SessionToolTicket = unified.Token
	if got := call(fullCall); got.IsError {
		t.Fatalf("the token for the current epoch could not call: %+v", got)
	}
	reconnected, err := helloAt(t, n.runtimeSock, withInstance(dshHello(), "provider"))
	if err != nil {
		t.Fatal(err)
	}
	publish(reconnected, sessionID)
	if got := call(fullCall); !got.IsError {
		t.Fatal("the reconnected runtime accepted a prior connection's catalog ticket")
	}
	if err := reconnected.peer.Call(t.Context(), "runtime.session_mcp", map[string]string{"session_id": sessionID}, &unified); err != nil {
		t.Fatal(err)
	}
	fullCall.SessionToolTicket = unified.Token
	if got := call(fullCall); got.IsError {
		t.Fatalf("the new connection's unified ticket was refused: %+v", got)
	}
	if _, err := n.runtimeHost.runtimeMCPToken(&runtimeConn{daemon: "container"}, json.RawMessage(`{"session_id":"runtime-agent"}`)); err == nil {
		t.Fatal("daemon minted a local MCP ticket")
	}

	owner, _, _ = n.runtimes.belongs(sessionID)
	owner.mu.Lock()
	owner.builtinAgy = true
	owner.mu.Unlock()
	n.state.Put(sessionID, sessions.Record{Cwd: identity.AssistantDir(n.home)})
	skills := t.TempDir()
	t.Setenv("PERSONA_SKILLS_DIR", skills)
	gate := exampleGate("")
	gate.Tool = &proto.GateTool{Name: "chat_api", Description: "Use the gated chat API."}
	script := filepath.Join(skills, gate.Script)
	if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	n.mu.Lock()
	n.larkCfg, n.larkCfgAt = proto.AssistantLark{Gates: []proto.CommandGate{gate}}, time.Now()
	n.mu.Unlock()

	fullList.SessionToolTicket = unified.Token
	runtimeMCPRequest(t, n, fullList, &snapshot)
	if snapshot.Assistant == nil || !*snapshot.Assistant || len(snapshot.Tools) != 3 ||
		snapshot.Tools[0].CoreRank != 1 || snapshot.Tools[2].Name != gate.Tool.Name {
		t.Fatalf("verified assistant did not receive ranked and local tools: %+v", snapshot)
	}
	n.hubMCPWait.Store(true)
	fullCall.WaitUpdates, fullCall.Name = true, "phone_contacts"
	got := call(fullCall)
	forwarded := lastCall()
	if got.IsError || !proto.ValidMCPWaitCallID(forwarded.CallID) {
		t.Fatalf("ordinary assistant tool did not opt into wait updates: %+v, %+v", got, forwarded)
	}
	forwarded.CallID = ""
	if want := (callParams{Session: sessionID, Name: fullCall.Name, Assistant: true, WaitUpdates: true}); forwarded != want {
		t.Fatalf("forwarded call %+v, want %+v", forwarded, want)
	}
	fullCall.Name, fullCall.Args = gate.Tool.Name, json.RawMessage(`{}`)
	if got := call(fullCall); !got.IsError || len(got.Content) != 1 || !strings.HasPrefix(got.Content[0].Text, "args:") || lastCall().Name != "phone_contacts" {
		t.Fatalf("gated tool did not validate its arguments locally: %+v", got)
	}

	fullList.Guest = true
	runtimeMCPRequest(t, n, fullList, &snapshot)
	if snapshot.Assistant == nil || *snapshot.Assistant || len(snapshot.Tools) != 2 {
		t.Fatalf("guest received assistant declarations: %+v", snapshot)
	}
	fullList.Guest = false
	hub.mu.Lock()
	managerAssistant = false
	hub.mu.Unlock()
	runtimeMCPRequest(t, n, fullList, &snapshot)
	if snapshot.Assistant == nil || *snapshot.Assistant || len(snapshot.Tools) != 2 {
		t.Fatalf("node overrode the manager's restricted catalog: %+v", snapshot)
	}
}
