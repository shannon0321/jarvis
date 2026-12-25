package node

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"sync"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/testhome"
)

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
