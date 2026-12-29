package mcpsources

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/mcpscript"
)

func TestReloadReplacesTheCachedConnectionAndPublishesDiscovery(t *testing.T) {
	t.Parallel()
	r := newBroker(t)
	var renamed atomic.Bool
	var discoveries atomic.Int32
	u := &upstream{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var call struct {
			Method string
			ID     json.RawMessage
		}
		if json.NewDecoder(req.Body).Decode(&call) != nil {
			t.Error("invalid JSON-RPC request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch call.Method {
		case "initialize":
			u.starts.Add(1)
			reply(w, call.ID, `{"protocolVersion":"2025-06-18","serverInfo":{"name":"demo","version":"1"},"capabilities":{"tools":{}}}`)
		case "tools/list":
			discoveries.Add(1)
			name := "get-item"
			if renamed.Load() {
				name = "new-item"
			}
			reply(w, call.ID, `{"tools":[{"name":"`+name+`","inputSchema":`+sampleSchema+`}]}`)
		case "tools/call":
			reply(w, call.ID, `{"content":[{"type":"text","text":"demo"}]}`)
		default:
			w.WriteHeader(http.StatusAccepted)
		}
	}))
	defer srv.Close()
	const id = "demo"
	r.add(definition{ID: id, Transport: streamableHTTP, URL: srv.URL, SecretHeaders: []string{"Authorization"}},
		map[string]string{"demo.header.Authorization": "sample-owner-value"})
	oldTool := r.catalog()[0]
	if _, err := r.invoke(oldTool, `{"item":"demo"}`, false); err != nil {
		t.Fatal(err)
	}
	state := r.broker.state(id)
	oldClient := state.conn.client
	before, _, err := r.db.ExtensionBrick(t.Context(), managerstore.BrickSource, id)
	if err != nil {
		t.Fatal(err)
	}
	starts, listed, changed := u.starts.Load(), discoveries.Load(), r.changes.Load()
	renamed.Store(true)
	res := r.settings("reload", nil, map[string]any{"id": id})
	var result assistantwire.MCPSourceReloadResult
	if res.IsError || json.Unmarshal([]byte(res.Content[0].Text), &result) != nil || !slices.Equal(result.Tools, []string{"demo_new_item"}) ||
		!oldClient.Closed() || u.starts.Load() != starts+1 || discoveries.Load() != listed+1 || r.changes.Load() != changed+1 || len(r.cards) != 1 {
		t.Fatalf("reload did not replace the connection and notify the new catalog: %+v", res)
	}
	after, _, err := r.db.ExtensionBrick(t.Context(), managerstore.BrickSource, id)
	if err != nil || before.ToolCatalog == after.ToolCatalog {
		t.Fatalf("reload did not publish a changed catalog: %v", err)
	}
	after.ToolCatalog = before.ToolCatalog
	if after != before {
		t.Fatal("reload changed approved configuration, secrets, or revision")
	}
	if _, err := r.invoke(oldTool, `{"item":"demo"}`, false); err == nil {
		t.Fatal("an old tool declaration still dispatches after reload")
	}
	if _, err := r.invoke(r.catalog()[0], `{"item":"demo"}`, false); err != nil || u.starts.Load() != starts+1 {
		t.Fatalf("new tool did not use the reloaded connection: %v", err)
	}
	if _, err := r.db.PauseExtensionBrick(t.Context(), managerstore.BrickSource, id, "owner", "", before.Revision); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"demo", "missing"} {
		if res := r.settings("reload", nil, map[string]any{"id": id}); !res.IsError || u.starts.Load() != starts+1 || r.changes.Load() != changed+1 {
			t.Fatalf("reload ran for unavailable source %q", id)
		}
	}
}

func TestReloadRejectsAChangedScriptPin(t *testing.T) {
	t.Parallel()
	r := newBroker(t)
	path := filepath.Join(t.TempDir(), "demo.sh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n# pinned\n"), 0700); err != nil {
		t.Fatal(err)
	}
	info, err := mcpscript.Inspect(path)
	if err != nil {
		t.Fatal(err)
	}
	d := definition{ID: "demo", Transport: script, Script: info.Path, ScriptSHA256: info.SHA256, TimeoutSec: 30, IdleTimeoutSec: 300}
	body := jsonString(d)
	changes := []managerstore.SourceChange{{ID: d.ID, Body: body, Catalog: "[]"}}
	if err := r.db.StageExtensionSources(t.Context(), changes, "demo-card"); err != nil {
		t.Fatal(err)
	}
	if err := r.db.SaveExtensionSources(t.Context(), changes, "demo-card"); err != nil {
		t.Fatal(err)
	}
	r.broker.deps.Runner = runnerFunc(func(_ context.Context, launch Launch) (io.ReadWriteCloser, error) {
		if launch.ScriptSHA256 != info.SHA256 {
			t.Error("reload lost the approved pin")
		}
		return nil, mcpscript.Verify(launch.Script, launch.ScriptSHA256)
	})
	if err := os.WriteFile(path, []byte("#!/bin/sh\n# modified\n"), 0700); err != nil {
		t.Fatal(err)
	}
	res := r.settings("reload", nil, map[string]any{"id": d.ID})
	if !res.IsError || !strings.Contains(res.Content[0].Text, "changed after approval") || r.changes.Load() != 0 || len(r.cards) != 0 {
		t.Fatalf("reload failed to enforce the script pin: %+v", res)
	}
	row, _, err := r.db.ExtensionBrick(t.Context(), managerstore.BrickSource, d.ID)
	if err != nil || row.Body != body || row.ToolCatalog != "[]" || !row.Approved() || row.Paused {
		t.Fatal("tampered script reload changed the stored definition or catalog")
	}
}
