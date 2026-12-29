//go:build linux || darwin

package mcpsources

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/mcpscript"
	"github.com/shannon0321/jarvis/server/internal/node/mcpbroker"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestScriptSourcePinsApprovalAndRefusesModifiedBytes(t *testing.T) {
	r := newBroker(t)
	path := filepath.Join(t.TempDir(), "sample.sh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n# demo preview\n"), 0700); err != nil {
		t.Fatal(err)
	}
	var launches atomic.Int32
	var reaped atomic.Int32
	r.broker.deps.Runner = runnerFunc(func(_ context.Context, l Launch) (io.ReadWriteCloser, error) {
		if err := mcpscript.Verify(l.Script, l.ScriptSHA256); err != nil {
			return nil, err
		}
		launches.Add(1)
		return fakeStdio(&reaped, ""), nil
	})
	def := definition{ID: "demo", Transport: script, Script: path}
	if staged := r.settings("add", def, nil); staged.IsError || launches.Load() != 0 {
		t.Fatalf("staging launched script: %+v", staged)
	}
	info, err := mcpscript.Inspect(path)
	if err != nil {
		t.Fatal(err)
	}
	ix := r.cards[0].ix
	if !strings.Contains(ix.Summary, info.Path) || !strings.Contains(ix.Summary, info.SHA256) ||
		!strings.Contains(ix.Summary, "demo preview") || !strings.Contains(string(ix.ToolInput), info.SHA256) {
		t.Fatalf("missing script review information: %s", ix.Summary)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n# changed demo\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := r.allow(nil); err == nil || !strings.Contains(i18n.English(err), "changed after approval") || launches.Load() != 0 {
		t.Fatalf("modified bytes passed authorization: %v", err)
	}
	if staged := r.settings("set", def, nil); staged.IsError || len(r.cards) != 2 {
		t.Fatalf("changed bytes must have a new approval card: %+v", staged)
	}
	if _, err := r.allow(nil); err != nil {
		t.Fatal(err)
	}
	row, _, err := r.db.ExtensionBrick(t.Context(), managerstore.BrickSource, def.ID)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := sourceFrom(row)
	if err != nil || saved.ScriptSHA256 == "" || saved.ScriptSHA256 == info.SHA256 || launches.Load() != 1 || reaped.Load() != 1 {
		t.Fatalf("new approval was not pinned and discovered: %s %v", row.Body, err)
	}
}

func TestRemoteMCPSourceReplaysManagerPolicyAndNodeReap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newBroker(t)
		r.broker.deps.Now = time.Now
		var launches, reaped, seq, rpcCalls atomic.Int32
		r.broker.deps.Random = func() string { return fmt.Sprint(seq.Add(1)) }
		const secret = "synthetic-demo-value"
		node := mcpbroker.New(runnerFunc(func(_ context.Context, l Launch) (io.ReadWriteCloser, error) {
			if l.Env["DEMO_TOKEN"] != secret || len(l.AllowedHosts) != 1 || l.AllowedHosts[0] != "api.example.com" {
				return nil, errors.New("wrong remote grant")
			}
			launches.Add(1)
			return fakeStdio(&reaped, secret), nil
		}))
		defer node.Close()
		r.broker.deps.NodeCall = func(ctx context.Context, machine, method string, arg, out any) error {
			rpcCalls.Add(1)
			if machine != "remote" {
				return fmt.Errorf("unexpected target %q", machine)
			}
			raw, err := json.Marshal(arg)
			if err != nil {
				return err
			}
			res, err := node.Handle(ctx, method, raw)
			if err != nil || out == nil {
				return err
			}
			raw, err = json.Marshal(res)
			if err != nil {
				return err
			}
			return json.Unmarshal(raw, out)
		}
		announced := false
		r.broker.deps.Announced = func(machine, cap string) bool { return announced && machine == "remote" && cap == mcpbroker.Capability }
		r.broker.deps.Canonical = func(machine string) string {
			if machine == "alias" {
				return "remote"
			}
			return machine
		}
		r.broker.deps.Work = func(string) bool { return true }
		def := definition{ID: "demo", Transport: stdio, MachineID: "alias", MachineScope: "source_machine", Command: []string{"/demo"},
			SecretEnv: []string{"DEMO_TOKEN"}, AllowedHosts: []string{"api.example.com"}, IdleTimeoutSec: 1}
		if res := r.settings("add", def, nil); !res.IsError {
			t.Fatal("old node accepted a remote source")
		}
		announced = true
		if res := r.settings("add", def, nil); !res.IsError || len(r.cards) != 0 || rpcCalls.Load() != 0 {
			t.Fatal("unapproved work node reached the RPC boundary")
		}
		def.WorkComputers = true
		r.add(def, map[string]string{"demo.env.DEMO_TOKEN": secret})
		if launches.Load() != 1 || reaped.Load() != 1 {
			t.Fatal("temporary discovery was not reaped")
		}
		row, _, err := r.db.ExtensionBrick(t.Context(), managerstore.BrickSource, def.ID)
		if err != nil || strings.Contains(row.Body, secret) || !strings.Contains(row.Body, `"machine_id":"remote"`) {
			t.Fatalf("remote route or secret persisted incorrectly: %v", err)
		}
		tool := r.catalog()[0]
		invoke := func() (proto.ToolResult, error) {
			return r.broker.Invoke(t.Context(), tool, Call{TargetMachine: "remote", Arguments: json.RawMessage(`{"item":"demo"}`)}, true)
		}
		if _, err := r.invoke(tool, `{"item":"demo"}`, true); err == nil || launches.Load() != 1 {
			t.Fatal("a node source accepted an invocation without a server-selected machine")
		}
		r.deny.Store(true)
		if _, err := invoke(); err == nil || launches.Load() != 1 {
			t.Fatal("Manager-denied call reached the node")
		}
		r.deny.Store(false)
		result, err := invoke()
		if err != nil || !strings.Contains(jsonString(result), "[redacted]") || strings.Contains(jsonString(result), secret) {
			t.Fatalf("redacted remote reply: %+v %v", result, err)
		}
		node.Drain()
		if reaped.Load() != 2 {
			t.Fatalf("drain returned before reaping: %d", reaped.Load())
		}
		if _, err := invoke(); err == nil || launches.Load() != 2 {
			t.Fatal("a call lost across drain must not be replayed")
		}
		// A new call can connect after the resident reopens admission.
		time.Sleep(time.Second)
		if _, err := invoke(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if reaped.Load() != 3 || launches.Load() != 3 {
			t.Fatalf("idle reap: launched %d reaped %d", launches.Load(), reaped.Load())
		}
	})
}

func TestNodeHTTPSourceRejectsInvalidEndpointsAtBothBoundaries(t *testing.T) {
	t.Parallel()
	node := mcpbroker.New(nil)
	defer node.Close()
	def := definition{ID: "demo", Transport: streamableHTTP, MachineID: "remote"}
	for _, endpoint := range []string{"http://localhost/mcp", "http://127.0.0.1:3888/mcp", "https://[::1]:3888/mcp"} {
		def.URL = endpoint
		if err := def.check(func(string) bool { return false }); err != nil {
			t.Errorf("rejected loopback endpoint %q: %v", endpoint, err)
		}
	}
	for _, endpoint := range []string{
		"https://example.com/mcp", "http://localhost.example.com", "http://127.0.0.2", "http://[::ffff:127.0.0.1]",
		"http://[localhost]", "http://user@localhost", "http://localhost/mcp#fragment", "http://localhost/mcp#",
	} {
		def.URL = endpoint
		if err := def.check(func(string) bool { return false }); err == nil {
			t.Errorf("Manager accepted %q", endpoint)
		}
		in := proto.MCPSourceDiscoverRequest{MCPSourceKey: proto.MCPSourceKey{SourceID: "demo", Generation: "one"},
			Launch: &Launch{URL: endpoint}, DeadlineMS: 1000, IdleTimeoutMS: 1000}
		_, err := node.Handle(t.Context(), nodeproto.MCPSourceDiscover, json.RawMessage(jsonString(in)))
		if nodeCode(err) != "invalid_params" {
			t.Errorf("Node accepted %q: %v", endpoint, err)
		}
	}
}

func TestNodeHTTPSourceDoesNotFollowRedirects(t *testing.T) {
	t.Parallel()
	var redirected atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirected" {
			redirected.Store(true)
			return
		}
		http.Redirect(w, r, "/redirected", http.StatusSeeOther)
	}))
	defer srv.Close()
	node := mcpbroker.New(nil)
	defer node.Close()
	in := proto.MCPSourceDiscoverRequest{MCPSourceKey: proto.MCPSourceKey{SourceID: "demo", Generation: "one"},
		Launch: &Launch{URL: srv.URL}, DeadlineMS: 1000, IdleTimeoutMS: 1000}
	_, err := node.Handle(t.Context(), nodeproto.MCPSourceDiscover, json.RawMessage(jsonString(in)))
	if nodeCode(err) != "mcp_source_handshake_failed" || redirected.Load() {
		t.Fatalf("redirected launch: %v, followed=%v", err, redirected.Load())
	}
}

func TestNodeHTTPSourceReplaysApprovedCallAndImageOverRPC(t *testing.T) {
	t.Parallel()
	const secret = "synthetic-demo-value"
	image := base64.StdEncoding.EncodeToString(make([]byte, 8<<20))
	u := &upstream{handle: func(w http.ResponseWriter, r *http.Request, id json.RawMessage) {
		if r.Header.Get("Authorization") != secret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		reply(w, id, `{"content":[{"type":"text","text":`+jsonString(secret)+`},{"type":"image","mimeType":"image/png","data":"`+image+`"}]}`)
	}}
	srv := httptest.NewServer(http.HandlerFunc(u.serve))
	defer srv.Close()
	node := mcpbroker.New(nil)
	defer node.Close()
	managerConn, nodeConn := net.Pipe()
	managerPeer, nodePeer := rpc.New("manager", managerConn), rpc.New("node", nodeConn)
	nodePeer.OnRequest = node.Handle
	var peers sync.WaitGroup
	peers.Go(func() { _ = managerPeer.Serve(t.Context(), managerConn) })
	peers.Go(func() { _ = nodePeer.Serve(t.Context(), nodeConn) })
	defer func() {
		_ = managerConn.Close()
		_ = nodeConn.Close()
		peers.Wait()
	}()
	r := newBroker(t)
	defer r.broker.Close()
	r.broker.http.DialContext = func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("Manager cannot dial the Node's endpoint")
	}
	r.broker.deps.NodeCall = func(ctx context.Context, target, method string, arg, out any) error {
		if target != "remote" {
			return fmt.Errorf("unexpected machine %q", target)
		}
		return managerPeer.Call(ctx, method, arg, out)
	}
	r.broker.deps.Canonical = func(machine string) string { return machine }
	r.broker.deps.Work = func(string) bool { return false }
	r.broker.deps.Announced = func(_, cap string) bool { return cap == nodeproto.MCPSourceBroker }
	def := definition{ID: "demo", Transport: streamableHTTP, MachineID: "remote",
		URL: strings.Replace(srv.URL, "127.0.0.1", "localhost", 1), SecretHeaders: []string{"Authorization"}}
	if out := r.settings("add", def, nil); !out.IsError || len(r.cards) != 0 || u.starts.Load() != 0 {
		t.Fatal("Node with only the stdio broker capability accepted an HTTP source")
	}
	r.broker.deps.Announced = func(_, cap string) bool { return cap == nodeproto.MCPSourceLoopbackHTTP }
	r.add(def, map[string]string{"demo.header.Authorization": secret})
	tool := r.catalog()[0]
	call := Call{Machine: "caller", Arguments: json.RawMessage(`{"item":"demo"}`)}
	spoofed := call
	spoofed.TargetMachine = "caller"
	if _, err := r.broker.Invoke(t.Context(), tool, spoofed, false); err == nil || u.calls.Load() != 0 {
		t.Fatal("a target override reached the legacy Node endpoint")
	}
	r.deny.Store(true)
	if _, err := r.broker.Invoke(t.Context(), tool, call, true); err == nil || u.calls.Load() != 0 {
		t.Fatal("Manager-denied call reached the Node endpoint")
	}
	r.deny.Store(false)
	result, err := r.broker.Invoke(t.Context(), tool, call, true)
	if err != nil || u.calls.Load() != 1 || len(result.Content) != 2 || result.Content[0].Text != "[redacted]" ||
		result.Content[1].Type != "image" || result.Content[1].MimeType != "image/png" || result.Content[1].Data != image {
		t.Fatalf("Node HTTP round trip: %v, calls=%d, content blocks=%d", err, u.calls.Load(), len(result.Content))
	}
}

func TestRemoteMCPBrokerCancelsCallsAndReapsOnDisconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var reaped atomic.Int32
		started := make(chan struct{}, 2)
		cancelled := make(chan struct{}, 2)
		node := mcpbroker.New(runnerFunc(func(context.Context, Launch) (io.ReadWriteCloser, error) {
			return serveFakeStdio(&reaped, func(_ io.Writer, _ json.RawMessage) { started <- struct{}{} }, cancelled), nil
		}))
		defer node.Close()
		handle := func(method string, in any) error {
			_, err := node.Handle(t.Context(), method, json.RawMessage(jsonString(in)))
			return err
		}
		key := proto.MCPSourceKey{SourceID: "demo", Generation: "one"}
		if err := handle(nodeproto.MCPSourceDiscover, proto.MCPSourceDiscoverRequest{
			MCPSourceKey: key, Launch: &Launch{Command: []string{"/demo"}}, DeadlineMS: 1000, IdleTimeoutMS: 1000,
		}); err != nil {
			t.Fatal(err)
		}
		call := proto.MCPSourceCallRequest{MCPSourceKey: key, CallID: "first", Tool: "get-item", Args: json.RawMessage(`{}`), DeadlineMS: 1000}
		done := make(chan error, 1)
		go func() { done <- handle(nodeproto.MCPSourceCall, call) }()
		<-started
		// The peer can read the frame before the caller finishes writing it.
		synctest.Wait()
		if err := handle(nodeproto.MCPSourceCall, proto.MCPSourceCallRequest{MCPSourceKey: key, CallID: "first", Cancel: true}); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err == nil {
			t.Fatal("cancelled call returned a result")
		}
		<-cancelled
		go func() {
			call.CallID = "second"
			done <- handle(nodeproto.MCPSourceCall, call)
		}()
		<-started
		node.Close()
		if err := <-done; err == nil || reaped.Load() != 1 {
			t.Fatalf("disconnect did not interrupt and reap the running source: %v, %d", err, reaped.Load())
		}
	})
}

type pipeChild struct {
	net.Conn
	ended <-chan struct{}
}

func (p pipeChild) Close() error {
	err := p.Conn.Close()
	<-p.ended
	return err
}

func fakeStdio(reaped *atomic.Int32, text string) io.ReadWriteCloser {
	return serveFakeStdio(reaped, func(w io.Writer, id json.RawMessage) {
		reply(w, id, `{"content":[{"type":"text","text":`+jsonString(text)+`}]}`)
	}, nil)
}

func serveFakeStdio(reaped *atomic.Int32, call func(io.Writer, json.RawMessage), cancelled chan<- struct{}) io.ReadWriteCloser {
	client, server := net.Pipe()
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		defer server.Close()
		defer reaped.Add(1)
		lines := bufio.NewScanner(server)
		for lines.Scan() {
			var req struct {
				ID     json.RawMessage
				Method string
			}
			if json.Unmarshal(lines.Bytes(), &req) != nil {
				return
			}
			switch req.Method {
			case "initialize":
				reply(server, req.ID, `{"protocolVersion":"2025-06-18","serverInfo":{"name":"demo","version":"1"},"capabilities":{"tools":{}}}`)
			case "tools/list":
				reply(server, req.ID, `{"tools":[{"name":"get-item","inputSchema":`+sampleSchema+`}]}`)
			case "tools/call":
				call(server, req.ID)
			case "notifications/cancelled":
				if cancelled != nil {
					cancelled <- struct{}{}
				}
			}
		}
	}()
	return pipeChild{client, ended}
}
