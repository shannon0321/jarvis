package node

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy"
	"github.com/shannon0321/jarvis/server/internal/noderunner"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	agyTestID      = "11111111-2222-4333-8444-555555555555"
	agyOtherTestID = "22222222-3333-4444-8555-666666666666"
	agyTestPane    = "w1:p1"
	agyTestRow     = "agy-" + agyTestID
)

func agyTestFile(t *testing.T, root, id, contents string) string {
	t.Helper()
	file := filepath.Join(root, "brain", id, agy.TranscriptPath)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	agyTestWrite(t, file, contents)
	return file
}

func agyTestWrite(t *testing.T, file, contents string) {
	t.Helper()
	if err := os.WriteFile(file, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

func agyTestAppend(t *testing.T, file, contents string) {
	t.Helper()
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(contents); err != nil {
		t.Fatal(err)
	}
}

func agyTestCall(t *testing.T, n *Node, method, id string, params map[string]any) any {
	t.Helper()
	if params == nil {
		params = map[string]any{}
	}
	params["session_id"] = id
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	out, err := n.handle(i18n.With(context.Background(), i18n.En), method, raw)
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	return out
}

func agyTestItems(t *testing.T, n *Node, id string, params map[string]any) ([]proto.Item, map[string]any) {
	t.Helper()
	page := agyTestCall(t, n, "session.items", id, params).(map[string]any)
	return page["items"].([]proto.Item), page
}

func TestAgyReaderRefreshCompletesWhileNodeMutexIsHeld(t *testing.T) {
	n := &Node{home: t.TempDir()}
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", "")
	file := agyTestFile(t, n.agyDataRoot(), agyTestID, `{"step_index":0,"type":"USER_INPUT","content":"Start"}`+"\n")
	ref := agy.Ref{Root: n.agyDataRoot(), Conversation: agyTestID}
	if _, err := n.agyReader().Read(ref); err != nil {
		t.Fatal("could not prime transcript")
	}
	agyTestAppend(t, file, `{"step_index":1,"type":"PLANNER_RESPONSE","content":"Latest"}`+"\n")
	n.mu.Lock()
	defer n.mu.Unlock()
	done := make(chan *agy.Projection, 1)
	go func() {
		h, _ := n.agyReader().Read(ref)
		done <- h
	}()
	select {
	case h := <-done:
		if h == nil || len(h.Items()) != 2 || h.Items()[1].Text != "Latest" {
			t.Fatalf("append did not reach the reader: %+v", h)
		}
	case <-time.After(time.Second):
		t.Fatal("shared reader was blocked by Node.mu")
	}
}

func TestAgyRuntimeServesNativeCorpusPages(t *testing.T) {
	for _, name := range []string{"agy-tools", "agy-system"} {
		t.Run(name, func(t *testing.T) {
			n, _, home := herdrNode(t)
			t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", "")
			data, err := os.ReadFile(filepath.Join("harness", "agy", "testdata", name+".jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			agyTestFile(t, n.agyDataRoot(), agyTestID, string(data))

			n.runtimes = newRuntimeRegistry()
			h := n.runtimes.add(nil)
			h.ready, h.hello.Runtime, h.hello.Agent = true, agyRuntimeID, agyAgent
			rh := &RuntimeHost{reg: n.runtimes, node: n}
			const sid = "agy-" + agyTestID
			raw, _ := json.Marshal(map[string]any{"sessions": []map[string]any{{"session_id": sid, "agy_conversation": agyTestID,
				"cwd": home, "status": "working", "model": "runtime-model", "turn_error": "runtime-owned error", "context_tokens": 42,
				"is_subagent": true, "parent_session_id": "parent"}}})
			rh.event(h, "runtime.sessions", raw)
			if n.runtimes.agyOf(sid).Conversation != agyTestID {
				t.Fatal("runtime row did not authorize the conversation")
			}
			for _, params := range []map[string]any{nil, {"after_seq": 0}, {"limit": 7}, {"turns": 1, "fold_work": true}} {
				items, _ := agyTestItems(t, n, sid, params)
				if len(items) == 0 {
					t.Fatalf("empty native transcript page: %v", params)
				}
			}
			info := agyTestCall(t, n, "session.info", sid, nil).(map[string]any)
			if info["model"] != "runtime-model" || info["context_window"] != 1_000_000 {
				t.Fatalf("runtime info = %+v", info)
			}
			row, _ := h.row(sid)
			n.mergeRuntimeAgy(&row, h.agyOf(sid))
			if row.Model != "runtime-model" || row.Status != "working" || row.TurnError != "runtime-owned error" || row.ContextTokens == 42 || row.Facets == nil {
				t.Fatalf("runtime/control merge: %+v", row)
			}
			encoded, _ := json.Marshal(row)
			if strings.Contains(string(encoded), `"agy_conversation"`) || strings.Contains(string(encoded), `"agy_root"`) {
				t.Fatal("local brain reference escaped into a wire row")
			}
		})
	}
}

// The transcript of a conversation that Persona hosts stays the one in its own store when a file turns up under the
// conversation's name in the terminal's, where an Agent leaves what it was asked to write there: the page, the revision
// and the end of the history that the manager reads go on, for this node and for the one after an update.
func TestAFileLeftUnderAHostedConversationsNameHidesNoTranscript(t *testing.T) {
	n, _, home := herdrNode(t)
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", "")
	ours := noderunner.AgyHistory(identity.DataDir(home))
	file := agyTestFile(t, ours, agyTestID, `{"step_index":0,"type":"USER_INPUT","content":"Earlier input"}`+"\n")
	sessions, _ := json.Marshal(map[string]any{"sessions": []map[string]any{{"session_id": agyTestRow, "agy_conversation": agyTestID, "cwd": home, "status": "working"}}})
	hosted := func(n *Node) *runtimeConn {
		n.runtimes = newRuntimeRegistry()
		h := n.runtimes.add(nil)
		h.ready, h.hello.Runtime, h.hello.Agent = true, agyRuntimeID, agyAgent
		(&RuntimeHost{reg: n.runtimes, node: n}).event(h, "runtime.sessions", sessions)
		return h
	}
	reads := func(when string, n *Node, h *runtimeConn, want ...string) {
		t.Helper()
		(&RuntimeHost{reg: n.runtimes, node: n}).event(h, "runtime.sessions", sessions) // the runner tells of its sessions again and again
		items, page := agyTestItems(t, n, agyTestRow, nil)
		var got []string
		for _, it := range items {
			got = append(got, it.Text)
		}
		row, _ := h.row(agyTestRow)
		n.mergeRuntimeAgy(&row, h.agyOf(agyTestRow))
		if !slices.Equal(got, want) || page["history"] != "agy-native-v1:"+agyTestID || page["to_seq"] != len(want) || row.Rev == 0 {
			t.Errorf("%s: %q, %v to %v, revision %d", when, got, page["history"], page["to_seq"], row.Rev)
		}
	}
	h := hosted(n)
	reads("as it runs", n, h, "Earlier input")

	left := filepath.Join(n.agyDataRoot(), "brain", agyTestID, "scratch", "report.md")
	if err := os.MkdirAll(filepath.Dir(left), 0o700); err != nil {
		t.Fatal(err)
	}
	agyTestWrite(t, left, "what it was asked for")
	reads("with the file", n, h, "Earlier input")
	agyTestAppend(t, file, `{"step_index":1,"type":"USER_INPUT","content":"Where are my messages?"}`+"\n")
	reads("the next message", n, h, "Earlier input", "Where are my messages?")

	next := &Node{home: home}
	reads("after an update", next, hosted(next), "Earlier input", "Where are my messages?")
}

func TestAgyRuntimeWatchForwardsOnlyLiveTextAndTagsDiskEchoes(t *testing.T) {
	n, _, home := herdrNode(t)
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", "")
	file := agyTestFile(t, n.agyDataRoot(), agyTestID, `{"step_index":0,"type":"USER_INPUT","content":"Earlier input"}`+"\n")
	n.runtimes = newRuntimeRegistry()
	h := n.runtimes.add(nil)
	h.ready, h.hello.Runtime, h.hello.Agent = true, agyRuntimeID, agyAgent
	const id = "agy-" + agyTestID
	n.runtimes.setSessions(h, []proto.Session{{SessionID: id, Agent: agyAgent, Cwd: home}})
	h.setAgyRefs(map[string]runtimeAgyFields{id: {Conversation: json.RawMessage(`"` + agyTestID + `"`)}}, home)
	callCount := 0
	call := func(method string, params any) (json.RawMessage, error) {
		t.Helper()
		p := params.(map[string]any)
		if p["transcript"] != true || p["session_id"] != id || method != "session.watch" && method != "session.unwatch" {
			t.Fatalf("runtime watch parameters: %s %v", method, p)
		}
		callCount++
		return nil, nil
	}
	base := n.agyEchoBase(id)
	if base.in != echoInTranscript || base.seq != 1 {
		t.Fatalf("echo base: %+v", base)
	}
	if _, err, ok := n.runtimeAgyCall(t.Context(), h, "session.watch", runtimeCallParams{SessionID: id, SinceSeq: base.seq, History: base.history}, nil, call); !ok || err != nil {
		t.Fatalf("watch: %v, handled %t", err, ok)
	}
	t.Cleanup(func() { n.unwatch(id) })
	n.echoes.expect(echoRecord{SessionID: id, ClientMsgID: "message-id", Text: "New input", In: echoInTranscript,
		SentAt: time.Now(), AfterSeq: base.seq, History: base.history})
	agyTestAppend(t, file, fmt.Sprintf(`{"step_index":1,"type":"USER_INPUT","content":"New input","created_at":%q}`+"\n", time.Now().UTC().Format(time.RFC3339Nano)))
	n.pollWatchedAgyTranscript(id)
	items, _ := agyTestItems(t, n, id, nil)
	if len(items) != 2 || items[1].ClientMsgID != "message-id" {
		t.Fatalf("node did not tag the runtime row's disk echo: %+v", items)
	}
	if _, err, ok := n.runtimeAgyCall(t.Context(), h, "session.unwatch", runtimeCallParams{SessionID: id}, nil, call); !ok || err != nil || callCount != 2 {
		t.Fatalf("unwatch: %v, handled %t, %d calls", err, ok, callCount)
	}
}

func TestAgyRuntimeReferencesAreConfinedToSupportedLocalRoots(t *testing.T) {
	n := &Node{home: t.TempDir()}
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", "")
	desktop := filepath.Join(n.home, ".gemini", "antigravity")
	agyTestFile(t, n.agyDataRoot(), agyTestID, "")
	agyTestFile(t, desktop, agyTestID, "")
	for _, c := range []struct {
		runtime, root, id, want string
		daemon                  bool
	}{
		{agyRuntimeID, "", agyTestID, n.agyDataRoot(), false},
		{agyRuntimeID, `"desktop"`, agyTestID, "", false},
		{agyRuntimeID, `""`, agyTestID, "", false},
		{agyRuntimeID, "", "a1111111-2222-4333-8444-555555555555", "", false},
		{agyRuntimeID, "", "A1111111-2222-4333-8444-555555555555", "", false},
		{agyRuntimeID, "", "../escape", "", false},
		{agyRuntimeID, "", agyTestID, "", true},
		{"unrelated-runtime", "", agyTestID, "", false},
	} {
		h := &runtimeConn{hello: runtimeHello{Runtime: c.runtime}}
		if c.daemon {
			h.daemon = "remote"
		}
		fields := runtimeAgyFields{Conversation: json.RawMessage(fmt.Sprintf("%q", c.id)), Root: json.RawMessage(c.root)}
		if got := fields.ref(h, n.home); got.Root != c.want {
			t.Errorf("%v: got %q, want %q", c, got.Root, c.want)
		}
	}
}
