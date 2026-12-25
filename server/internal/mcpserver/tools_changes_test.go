package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/prefixobs"
)

func TestLeaderOldNodeKeepsOneShotDiscovery(t *testing.T) {
	fakeNode(t, func(int) ([]byte, error) { return []byte(`{"tools":[{"name":"report_to_supervisor"}]}`), nil })
	result, err := handle(context.Background(), "test", listRequest())
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(result)
	if !strings.Contains(string(b), "report_to_supervisor") {
		t.Fatalf("old node list: %s", b)
	}
}

// A session that changes over to another runner starts its server in the middle of it, and its ticket is refused for a
// moment. Once taken for an empty catalog, that left the owner's main conversation without a single tool of Persona's.
func TestASessionRefusedAtFirstGetsItsTools(t *testing.T) {
	const refusal, empty = `{"tools":null,"error":"Session tools are temporarily unavailable"}`, `{"tools":[],"assistant":false}`
	for name, c := range map[string]struct {
		says  string // the node, as long as it takes another runner for the owner
		lasts time.Duration
		late  bool // the client is given an empty list first, and told of the change
	}{
		"for a second":                     {refusal, time.Second, false},
		"for longer than a client waits":   {refusal, 20 * time.Second, true},
		"by a node that calls it no tools": {empty, time.Second, true},
		"by such a node, for a minute":     {empty, time.Minute, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("PERSONA_SESSION_ID", "agy-example")
			saved := dialNode
			t.Cleanup(func() { dialNode = saved })
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				dialNode = func(ctx context.Context, req any) ([]byte, error) {
					if time.Since(start) < c.lasts {
						return []byte(c.says), nil
					}
					if req.(map[string]any)["input"].(map[string]string)["revision"] != "" {
						<-ctx.Done() // nothing changes any more
						return nil, ctx.Err()
					}
					return []byte(`{"tools":[{"name":"report_to_supervisor"}],"revision":"1","session":"agy-example"}`), nil
				}
				client, server := net.Pipe()
				done := make(chan error, 1)
				go func() {
					defer server.Close()
					done <- ServeAgy(t.Context(), "test", server, server, func() (string, error) { return "test-ticket", nil })
				}()
				type message struct {
					Method string
					Error  *rpcError
					Result struct{ Tools []declaration }
				}
				dec := json.NewDecoder(client)
				next := func() (m message) {
					t.Helper()
					if err := dec.Decode(&m); err != nil {
						t.Fatal(err)
					}
					return m
				}
				ask := func() message {
					t.Helper()
					if _, err := io.WriteString(client, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n"); err != nil {
						t.Fatal(err)
					}
					return next()
				}
				got := ask()
				if c.late {
					if got.Error != nil || len(got.Result.Tools) != 0 {
						t.Fatalf("the first list: %+v, want an empty one that keeps the connection", got)
					}
					if told := next(); told.Method != "notifications/tools/list_changed" {
						t.Fatalf("the client was told %+v, want that its tools changed", told)
					}
					got = ask()
				}
				if got.Error != nil || len(got.Result.Tools) != 1 || got.Result.Tools[0].Name != "report_to_supervisor" {
					t.Fatalf("the session's tools: %+v", got)
				}
				client.Close()
				if err := <-done; err != nil {
					t.Error(err)
				}
			})
		})
	}
}

func TestToolSnapshotFingerprintIgnoresRankOnlyReorder(t *testing.T) {
	first := toolSnapshot{
		Progressive: true,
		Tools: []declaration{
			{Name: "agent_read", Description: "Read agent.", InputSchema: json.RawMessage(`{"type":"object"}`), rank: 1},
			{Name: "todo_get", Description: "Read todo.", InputSchema: json.RawMessage(`{"type":"object"}`), rank: 2},
		},
	}
	reordered := toolSnapshot{
		Progressive: true,
		Tools: []declaration{
			{Name: "todo_get", Description: "Read todo.", InputSchema: json.RawMessage(`{"type":"object"}`), rank: 1},
			{Name: "agent_read", Description: "Read agent.", InputSchema: json.RawMessage(`{"type":"object"}`), rank: 2},
		},
	}
	if first.fingerprint() != reordered.fingerprint() {
		t.Fatalf("rank-only reorder changed fingerprint:\nfirst:\n%s\nreordered:\n%s", first.fingerprint(), reordered.fingerprint())
	}

	added := toolSnapshot{
		Progressive: true,
		Tools: append(slices.Clone(first.Tools), declaration{
			Name: "browser_look", Description: "Look.", InputSchema: json.RawMessage(`{"type":"object"}`),
		}),
	}
	if first.fingerprint() == added.fingerprint() {
		t.Fatal("adding a real tool did not change fingerprint")
	}
}

// The discovery fingerprint ignores order. The effective declaration does not.
func TestPrefixCatalogSeparatesHiddenChangesFromVisibleOrder(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	r := prefixobs.New(time.Now, log.New(&logs, "", 0).Printf)
	catalog := progressiveCatalog{}
	s := toolSnapshot{Tools: []declaration{
		{Name: "first", Description: "private-value"}, {Name: "second"}, {Name: "hidden", Description: "private-old", deferred: true},
	}}
	send := func() {
		tools, _ := catalog.declarations(s, false)
		s.observe(r, tools)
	}
	send()
	s.Tools[2].Description = "private-changed"
	send()
	s.Tools[0], s.Tools[1] = s.Tools[1], s.Tools[0]
	send()
	send()
	catalog.selected = map[string]bool{"hidden": true}
	send()
	got := logs.String()
	if strings.Contains(got, "private") || strings.Contains(got, "hidden") || strings.Count(got, "prefix catalog") != 4 ||
		!strings.Contains(got, "discovery_changed=true projection_changed=false") ||
		strings.Count(got, "discovery_changed=false projection_changed=true") != 2 {
		t.Fatal(got)
	}
}

func TestOrderedProjectionIgnoresUnloadedEditsAndDropsRevokedSelections(t *testing.T) {
	t.Parallel()
	snapshot := func(desc string, reverse bool) toolSnapshot {
		one, two := 1, 2
		if reverse {
			one, two = two, one
		}
		def := func(name, description string, rank int) declaration {
			return declaration{Name: name, Description: description, InputSchema: json.RawMessage(`{"type":"object"}`), rank: rank, deferred: name == "todo_list"}
		}
		return toolSnapshot{Tools: []declaration{def("agent_read", "read", one), def("todo_get", "get", two), def("todo_list", desc, 3)}}
	}
	for _, agy := range []bool{false, true} {
		c := &progressiveCatalog{}
		first, edit := snapshot("hidden", false), snapshot("revision", false)
		if c.changed(first, edit, agy) || !c.changed(first, snapshot("hidden", true), agy) {
			t.Fatal("wrong projection delta")
		}
		c.load(first, []string{"todo_list"}, agy)
		if c.changed(first, edit, agy) == agy {
			t.Fatal("load visibility not respected")
		}
		revoked := snapshot("hidden", false)
		revoked.Tools = revoked.Tools[:2]
		if !c.changed(edit, revoked, agy) || c.selected["todo_list"] || findTool(revoked, "todo_list") != nil {
			t.Fatal("selection survived revocation")
		}
	}
}
