package node

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// paseoHello is a runtime running Claude Code and other agents through their SDKs (Paseo).
func paseoHello() map[string]any {
	return map[string]any{"runtime": "paseo", "name": "Paseo", "version": "test",
		"caps": map[string]any{"start": true, "send": true, "interrupt": true, "rename": true, "close": true}}
}

const sdkSession = "dddddddd-0000-4000-8000-000000000001"

// freshOffline drops the cached scan of offline transcripts (20 s), so the next list sees the ones a test just wrote.
func freshOffline() {
	forgetOfflineScan()
}

// sdkTranscript writes the Claude transcript of session id in the test home: a prompt and an answer, padded past the
// size under which a transcript is not listed offline. Returns its path.
func sdkTranscript(t *testing.T, n *Node, id, answer string) string {
	t.Helper()
	t.Cleanup(freshOffline) // the scan is the package's: the next test must not list this test's transcript
	return writeTranscript(t, n.home, "/w/app", id, time.Now().Add(-time.Minute),
		`{"type":"user","uuid":"u1","timestamp":"2026-11-04T10:00:00Z","cwd":"/w/app","message":{"role":"user","content":"fix the build"}}`,
		`{"type":"assistant","uuid":"a1","timestamp":"2026-11-04T10:00:05Z","message":{"role":"assistant","model":"claude-opus-5-5","content":[{"type":"text","text":"`+answer+`"}]}}`,
		strings.Repeat(" ", 4096))
}

// runtimeSessionCall drives the real RPC connection, so watch lifetimes are tested against ConnContext rather than a
// direct handler call's request context.
func runtimeSessionCall(t *testing.T, hub *runtimeHub, method string, params any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := hub.nodePeer.Call(ctx, method, params, nil); err != nil {
		t.Fatal(err)
	}
}

// A runtime may list a session under the id of its Claude transcript (a session that ran in it before it came to
// Persona): one row, the transcript's content, the runtime's control.
func TestRuntimeSessionUnderItsTranscriptID(t *testing.T) {
	n, _ := runtimeNode(t)
	sdkTranscript(t, n, sdkSession, "done")
	host := dialRuntime(t, n, paseoHello())
	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{
		"session_id": sdkSession, "transcript": sdkSession, "agent": "claude", "status": "idle", "cwd": "/w/app"}}})
	waitFor(t, "listed by the runtime", func() bool { freshOffline(); return listed(t, n)[sdkSession].SourceKind == proto.SourceRuntime })
	if s := listed(t, n)[sdkSession]; s.Status != proto.StatusIdle || s.LastText != "done" {
		t.Fatalf("listed as %+v", s)
	}
	raw, err := nodeCall(t, n, "session.items", map[string]any{"session_id": sdkSession, "limit": 20})
	if err != nil || !strings.Contains(string(raw), `"done"`) {
		t.Fatalf("page %s %v", raw, err)
	}
	if _, err := nodeCall(t, n, "session.send", map[string]any{"session_id": sdkSession, "text": "go on", "client_msg_id": "m2"}); err != nil {
		t.Fatal(err)
	}
	if len(host.got("session.send")) != 1 {
		t.Fatal("the send did not reach the runtime (a Claude session resumed in a terminal instead?)")
	}
}

// A transcript this node does not have (a config directory it does not know): the content stays the runtime's.
func TestRuntimeTranscriptNotHere(t *testing.T) {
	n, hub := runtimeNode(t)
	host := dialRuntime(t, n, paseoHello())
	host.answer = func(method string, params json.RawMessage) (any, error) {
		if method == "session.items" {
			return map[string]any{"items": []proto.Item{{ID: "1#0", Seq: 1, Role: "assistant", Kind: proto.KindText, Text: "from the runtime"}},
				"history": "paseo:a2", "to_seq": 1}, nil
		}
		return map[string]any{"ok": true}, nil
	}
	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{
		"session_id": "paseo-a2", "transcript": "dddddddd-0000-4000-8000-0000000000ff", "status": "idle"}}})
	waitFor(t, "listed", func() bool { _, ok := listed(t, n)["paseo-a2"]; return ok })
	raw, err := nodeCall(t, n, "session.items", map[string]any{"session_id": "paseo-a2", "limit": 20})
	if err != nil || !strings.Contains(string(raw), "from the runtime") {
		t.Fatalf("page %s %v", raw, err)
	}
	runtimeSessionCall(t, hub, "session.watch", map[string]any{"session_id": "paseo-a2", "since_seq": 1})
	var w map[string]any
	_ = json.Unmarshal(host.got("session.watch")[0], &w)
	if w["transcript"] != nil || w["since_seq"] != float64(1) {
		t.Fatalf("watch %v", w)
	}
}

// A session started from the phone has no transcript until its first turn: the runtime's content first, then — the
// row names the transcript — the node's, the watch moved to it (another history: the apps take it again from the top).
func TestRuntimeTranscriptComesLater(t *testing.T) {
	n, hub := runtimeNode(t)
	host := dialRuntime(t, n, paseoHello())
	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{"session_id": "paseo-a3", "status": "idle"}}})
	waitFor(t, "listed", func() bool { _, ok := listed(t, n)["paseo-a3"]; return ok })
	runtimeSessionCall(t, hub, "session.watch", map[string]any{"session_id": "paseo-a3", "since_seq": 0})
	path := sdkTranscript(t, n, sdkSession, "started")
	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{
		"session_id": "paseo-a3", "transcript": sdkSession, "status": "working"}}})
	waitFor(t, "the runtime told to stream only", func() bool {
		for _, raw := range host.got("session.watch") {
			if strings.Contains(string(raw), `"transcript":true`) {
				return true
			}
		}
		return false
	})
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	_, _ = f.WriteString(`{"type":"assistant","uuid":"a2","timestamp":"2026-11-04T10:00:09Z","message":{"role":"assistant","content":[{"type":"text","text":"first turn"}]}}` + "\n")
	_ = f.Close()
	waitFor(t, "the transcript's line pushed", func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		for _, raw := range hub.items {
			if strings.Contains(string(raw), "first turn") && strings.Contains(string(raw), `"session_id":"paseo-a3"`) {
				return true
			}
		}
		return false
	})
}

// A subagent of such a session reads the transcript's subagent file.
func TestRuntimeTranscriptSubagent(t *testing.T) {
	n, _ := runtimeNode(t)
	path := sdkTranscript(t, n, sdkSession, "delegated")
	dir := filepath.Join(strings.TrimSuffix(path, ".jsonl"), "subagents")
	_ = os.MkdirAll(dir, 0o700)
	_ = os.WriteFile(filepath.Join(dir, "agent-x1.jsonl"), []byte(
		`{"type":"assistant","uuid":"s1","timestamp":"2026-11-04T10:00:07Z","isSidechain":true,"message":{"role":"assistant","content":[{"type":"text","text":"subagent says hi"}]}}`+"\n"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "agent-x1.meta.json"), []byte(`{"agentType":"Explore","description":"look around","toolUseId":"toolu_1"}`), 0o600)
	host := dialRuntime(t, n, paseoHello())
	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{
		"session_id": "paseo-a4", "transcript": sdkSession, "status": "working"}}})
	waitFor(t, "listed", func() bool { _, ok := listed(t, n)["paseo-a4"]; return ok })
	subs := listed(t, n)["paseo-a4"].Subagents
	if len(subs) != 1 || subs[0].SessionID != "paseo-a4@x1" {
		t.Fatalf("subagents %+v", subs)
	}
	raw, err := nodeCall(t, n, "session.items", map[string]any{"session_id": "paseo-a4@x1", "limit": 20})
	if err != nil || !strings.Contains(string(raw), "subagent says hi") {
		t.Fatalf("subagent page %s %v", raw, err)
	}
	if len(host.got("session.items")) != 0 {
		t.Fatal("the runtime was asked for the subagent")
	}
}

// The background work a runtime lists for a session stays when its conversation is a transcript here, beside what the
// transcript lists: the agents a Paseo agent created are Paseo's to know, not Claude Code's. Their own rows name the
// session as their parent, and the list gives them its root (#4494).
func TestRuntimeTranscriptKeepsTheRuntimesBackground(t *testing.T) {
	n, _ := runtimeNode(t)
	t.Cleanup(freshOffline)
	now := time.Now().UTC().Format(time.RFC3339)
	writeTranscript(t, n.home, "/w/app", sdkSession, time.Now(),
		`{"type":"user","uuid":"u1","timestamp":"`+now+`","cwd":"/w/app","message":{"role":"user","content":"fix the build"}}`,
		`{"type":"assistant","uuid":"a1","timestamp":"`+now+`","message":{"role":"assistant","content":[{"type":"tool_use","id":"tu1","name":"Bash","input":{"command":"make watch","run_in_background":true}}]}}`,
		`{"type":"user","uuid":"u2","timestamp":"`+now+`","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu1","content":"Command running in background with ID: b1. Output is being written to: /tmp/tasks/b1.output"}]}}`,
		strings.Repeat(" ", 4096))
	host := dialRuntime(t, n, paseoHello())
	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{
		{"session_id": "paseo-a5", "transcript": sdkSession, "agent": "claude", "title": "Fix the build", "cwd": "/w/app",
			"status": "idle", "space_id": "prj_1", "space_name": "app",
			"background": []map[string]any{{"id": "b1", "kind": "shell", "description": "Native background command"},
				{"id": "paseo-b5", "kind": "agent", "description": "Review the fix"}}},
		{"session_id": "paseo-b5", "agent": "codex", "title": "Review the fix", "cwd": "/w/app", "status": "working",
			"space_id": "prj_1", "space_name": "app", "is_subagent": true, "parent_session_id": "paseo-a5"},
	}})
	waitFor(t, "listed", func() bool { _, ok := listed(t, n)["paseo-b5"]; return ok })
	got := listed(t, n)
	var tasks []string
	for _, b := range got["paseo-a5"].Background {
		tasks = append(tasks, b.Kind+" "+b.ID+" "+b.Description)
	}
	if !slices.Equal(tasks, []string{"shell b1 ", "agent paseo-b5 Review the fix"}) {
		t.Fatalf("background %q", tasks)
	}
	if task := got["paseo-a5"].Background[0]; task.Command != "make watch" || task.OutputFile != "/tmp/tasks/b1.output" {
		t.Fatalf("duplicate native task replaced transcript details: %+v", task)
	}
	child := got["paseo-b5"]
	if !child.IsSubagent || child.ParentSessionID != "paseo-a5" || child.RootSessionID != "paseo-a5" ||
		child.SourceKind != proto.SourceRuntime || child.ParentThreadID != "" {
		t.Fatalf("the agent it created: %+v", child)
	}
	if parent := got["paseo-a5"]; parent.IsSubagent || parent.ParentSessionID != "" || parent.RootSessionID != "" {
		t.Fatalf("its creator: %+v", parent)
	}
}

// A runtime's session that runs as a 1M variant has the 1M window from its first reply, not from the first one past
// 200k: the transcript records the model without the suffix (#4496).
func TestRuntimeTranscriptWindowIsTheRunAsModels(t *testing.T) {
	n, _ := runtimeNode(t)
	t.Cleanup(freshOffline)
	writeTranscript(t, n.home, "/w/app", sdkSession, time.Now().Add(-time.Minute),
		`{"type":"user","uuid":"u1","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/w/app","message":{"role":"user","content":"fix the build"}}`,
		ctxReply("msg_1", 2, 80_000, 1_000), strings.Repeat(" ", 4096))
	host := dialRuntime(t, n, paseoHello())
	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{
		{"session_id": "paseo-a6", "transcript": sdkSession, "agent": "claude", "model": "claude-opus-5-5[1m]", "status": "idle"}}})
	waitFor(t, "listed", func() bool { _, ok := listed(t, n)["paseo-a6"]; return ok })
	if s := listed(t, n)["paseo-a6"]; s.Model != "claude-opus-5-5[1m]" || s.ContextTokens != 81_002 || s.ContextWindow != 1_000_000 {
		t.Fatalf("listed with %q %d / %d", s.Model, s.ContextTokens, s.ContextWindow)
	}
}

// A runtime running several agents: each session's card is its own agent's (Claude Code's for a Claude session), by
// the name its row gives it. One of Paseo's other providers runs under Paseo's own id with its provider's label: its
// card says "Grok", not "Paseo" (#8142); a row without a label of its own keeps the runtime's name.
func TestRuntimeCardIsTheSessionsAgent(t *testing.T) {
	n, hub := runtimeNode(t)
	host := dialRuntime(t, n, paseoHello())
	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{
		{"session_id": "paseo-c1", "agent": "claude", "status": "working"},
		{"session_id": "paseo-o1", "status": "working"},
		{"session_id": "paseo-g1", "agent": "paseo", "agent_label": "Grok", "launcher": "grok", "status": "working"},
	}})
	waitFor(t, "listed", func() bool { _, ok := listed(t, n)["paseo-g1"]; return ok })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var res proto.Resolution
	for _, id := range []string{"paseo-c1", "paseo-o1", "paseo-g1"} {
		if err := host.peer.Call(ctx, "interaction.create", map[string]any{"interaction": map[string]any{
			"kind": "permission", "session_id": id, "tool_name": "Bash", "tool_input": map[string]any{"command": "ls"}}}, &res); err != nil {
			t.Fatal(err)
		}
	}
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if a := hub.asked[0]; a.Agent != "" || a.AgentLabel != "" {
		t.Fatalf("a Claude session's card: %q %q", a.Agent, a.AgentLabel)
	}
	if a := hub.asked[1]; a.Agent != "paseo" || a.AgentLabel != "Paseo" {
		t.Fatalf("another agent's card: %q %q", a.Agent, a.AgentLabel)
	}
	if a := hub.asked[2]; a.Agent != "paseo" || a.AgentLabel != "Grok" {
		t.Fatalf("a provider's card under the runtime's own id: %q %q", a.Agent, a.AgentLabel)
	}
}

// What a runtime's session info says without a transcript: the counts the apps decode as numbers are there (zero).
func TestRuntimeSessionInfoCounts(t *testing.T) {
	n, _ := runtimeNode(t)
	host := dialRuntime(t, n, dshHello())
	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{"session_id": "session-i1", "model": "m1", "cwd": "/w"}}})
	waitFor(t, "listed", func() bool { _, ok := listed(t, n)["session-i1"]; return ok })
	raw, err := nodeCall(t, n, "session.info", map[string]any{"session_id": "session-i1"})
	if err != nil {
		t.Fatal(err)
	}
	var in map[string]any
	_ = json.Unmarshal(raw, &in)
	for _, k := range []string{"context_tokens", "output_tokens", "compactions", "turns"} {
		if in[k] != float64(0) {
			t.Fatalf("%s: %v", k, in[k])
		}
	}
	if in["model"] != "m1" || in["cwd"] != "/w" {
		t.Fatalf("info %v", in)
	}
}

// A runtime may name a transcript before Claude Code has written it (its first turn just started): the content stays
// the runtime's until the file is there, then the session moves to it with the next list.
func TestRuntimeTranscriptWrittenLater(t *testing.T) {
	n, hub := runtimeNode(t)
	host := dialRuntime(t, n, paseoHello())
	list := map[string]any{"sessions": []map[string]any{{"session_id": "paseo-a5", "transcript": sdkSession, "status": "working"}}}
	_ = host.peer.Notify("runtime.sessions", list)
	waitFor(t, "listed", func() bool { _, ok := listed(t, n)["paseo-a5"]; return ok })
	if n.runtimes.transcriptOf("paseo-a5") != "" {
		t.Fatal("a transcript not written yet counts")
	}
	runtimeSessionCall(t, hub, "session.watch", map[string]any{"session_id": "paseo-a5", "since_seq": 0})
	var w map[string]any
	_ = json.Unmarshal(host.got("session.watch")[0], &w)
	if w["transcript"] != nil {
		t.Fatalf("watched as a transcript before there is one: %v", w)
	}
	path := sdkTranscript(t, n, sdkSession, "written now")
	_ = host.peer.Notify("runtime.sessions", list)
	waitFor(t, "moved to the transcript", func() bool { return n.runtimes.transcriptOf("paseo-a5") == sdkSession })
	waitFor(t, "the runtime told to stream only", func() bool {
		for _, raw := range host.got("session.watch") {
			if strings.Contains(string(raw), `"transcript":true`) {
				return true
			}
		}
		return false
	})
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	_, _ = f.WriteString(`{"type":"assistant","uuid":"a9","timestamp":"2026-11-04T10:00:09Z","message":{"role":"assistant","content":[{"type":"text","text":"next line"}]}}` + "\n")
	_ = f.Close()
	waitFor(t, "the transcript's line pushed", func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		for _, raw := range hub.items {
			if strings.Contains(string(raw), "next line") && strings.Contains(string(raw), `"session_id":"paseo-a5"`) {
				return true
			}
		}
		return false
	})
}

// A message the phone sends to such a session is found in its transcript (the runtime gives the line its own id):
// the line goes out with the message's client_msg_id, so the app's pending bubble becomes it.
func TestRuntimeTranscriptEcho(t *testing.T) {
	n, hub := runtimeNode(t)
	path := sdkTranscript(t, n, sdkSession, "ready")
	host := dialRuntime(t, n, paseoHello())
	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{
		"session_id": "paseo-a6", "transcript": sdkSession, "agent": "claude", "status": "idle"}}})
	waitFor(t, "listed", func() bool { return n.runtimes.transcriptOf("paseo-a6") == sdkSession })
	runtimeSessionCall(t, hub, "session.watch", map[string]any{"session_id": "paseo-a6", "since_seq": 3})
	if _, err := nodeCall(t, n, "session.send", map[string]any{"session_id": "paseo-a6", "text": "run the tests please", "client_msg_id": "cm-echo"}); err != nil {
		t.Fatal(err)
	}
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	_, _ = f.WriteString(`{"type":"user","uuid":"u9","timestamp":"` + time.Now().UTC().Format(time.RFC3339Nano) + `","message":{"role":"user","content":"run the tests please"}}` + "\n")
	_ = f.Close()
	waitFor(t, "the line pushed with the message's id", func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		for _, raw := range hub.items {
			if strings.Contains(string(raw), "run the tests please") && strings.Contains(string(raw), `"client_msg_id":"cm-echo"`) {
				return true
			}
		}
		return false
	})
	raw, err := nodeCall(t, n, "session.items", map[string]any{"session_id": "paseo-a6", "limit": 20})
	if err != nil || !strings.Contains(string(raw), `"client_msg_id":"cm-echo"`) {
		t.Fatalf("page %s %v", raw, err)
	}
}

// pageTags is the client_msg_id of each of the user's words on session id's page, as the node serves it.
func pageTags(t *testing.T, n *Node, id string) map[string]string {
	t.Helper()
	raw, err := nodeCall(t, n, "session.items", map[string]any{"session_id": id, "limit": 50})
	if err != nil {
		t.Fatal(err)
	}
	var page struct {
		Items []proto.Item `json:"items"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, it := range page.Items {
		if it.Role == "user" && it.Kind == proto.KindText {
			out[it.Text] = it.ClientMsgID
		}
	}
	return out
}

// A runtime's session reads its runtime's own items until its row names a transcript here (a new session before its
// first turn, a takeover answered without one). Messages sent meanwhile keep their client_msg_id once it reads the
// transcript (#8358): one the runtime tied to its own line while that was the content, and one it had not pushed yet,
// sent after the runtime's items had counted further than the transcript does. Before, the first id stayed on the
// runtime's line and the second was looked for past the transcript's seq 41: neither line carried its id there, and
// the app's bubbles stayed pending or the messages showed twice.
func TestRuntimeTranscriptEchoAcrossTheMove(t *testing.T) {
	n, hub := runtimeNode(t)
	t.Cleanup(freshOffline)
	host := dialRuntime(t, n, paseoHello())
	row := map[string]any{"session_id": "paseo-a7", "agent": "claude", "cwd": "/w/app", "status": "working"}
	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{row}})
	waitFor(t, "listed", func() bool { _, ok := listed(t, n)["paseo-a7"]; return ok })
	runtimeSessionCall(t, hub, "session.watch", map[string]any{"session_id": "paseo-a7", "since_seq": 0})
	_ = host.peer.Notify("session.items", map[string]any{"session_id": "paseo-a7", "to_seq": 40, "items": []proto.Item{
		{ID: "40#0", Seq: 40, Role: "assistant", Kind: proto.KindText, Text: "ready"}}})
	waitFor(t, "the runtime's items pushed", func() bool { return n.runtimes.lastPushed("paseo-a7") == 40 })
	send := func(cm, text string) {
		t.Helper()
		if _, err := nodeCall(t, n, "session.send", map[string]any{"session_id": "paseo-a7", "text": text, "client_msg_id": cm}); err != nil {
			t.Fatal(err)
		}
	}
	send("cm-tied", "run the tests please")
	_ = host.peer.Notify("session.items", map[string]any{"session_id": "paseo-a7", "to_seq": 41, "items": []proto.Item{
		{ID: "41#0", Seq: 41, Role: "user", Kind: proto.KindText, Text: "run the tests please", ClientMsgID: "cm-tied", TS: time.Now()}}})
	waitFor(t, "the runtime's line pushed", func() bool { return n.runtimes.lastPushed("paseo-a7") == 41 })
	send("cm-late", "and then deploy")
	// Claude Code has written both into the transcript, and the runtime's list names it now.
	now := time.Now()
	writeTranscript(t, n.home, "/w/app", sdkSession, now, userLine("u1", now, "run the tests please"),
		assistantLine("a1", now, "running them"), userLine("u2", now, "and then deploy"))
	row["transcript"] = sdkSession
	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{row}})
	waitFor(t, "moved to the transcript", func() bool { return n.runtimes.transcriptOf("paseo-a7") == sdkSession })
	if got := pageTags(t, n, "paseo-a7"); got["run the tests please"] != "cm-tied" || got["and then deploy"] != "cm-late" {
		t.Fatalf("the transcript's lines carry %v", got)
	}
}

// A runtime's session in a Claude transcript shows the agent's plan, as the same transcript in a terminal does
// (#5421 set Session.plan on the pane and background rows only).
func TestRuntimeTranscriptShowsThePlan(t *testing.T) {
	n, _ := runtimeNode(t)
	t.Cleanup(freshOffline)
	list := `{"todos":[{"content":"a","status":"completed","activeForm":"Doing a"},{"content":"b","status":"in_progress","activeForm":"Reproducing the crash"},{"content":"c","status":"pending","activeForm":"Doing c"}]}`
	writeTranscript(t, n.home, "/w/app", sdkSession, time.Now().Add(-time.Minute),
		`{"type":"user","uuid":"u1","timestamp":"2026-11-06T10:00:00Z","cwd":"/w/app","message":{"role":"user","content":"fix the crash"}}`,
		`{"type":"assistant","uuid":"c1","timestamp":"2026-11-06T10:00:02Z","message":{"role":"assistant","model":"claude-opus-5-5","content":[{"type":"tool_use","id":"toolu_1","name":"TodoWrite","input":`+list+`}]}}`,
		`{"type":"user","uuid":"r1","timestamp":"2026-11-06T10:00:03Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"ok"}]}}`,
		strings.Repeat(" ", 4096))
	host := dialRuntime(t, n, paseoHello())
	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{
		"session_id": "paseo-a1", "transcript": sdkSession, "agent": "claude", "title": "Fix the crash", "cwd": "/w/app", "status": "working"}}})
	waitFor(t, "listed with its plan", func() bool {
		freshOffline()
		s, ok := listed(t, n)["paseo-a1"]
		return ok && s.Plan != nil && s.Plan.Done == 1 && s.Plan.Total == 3 && s.Plan.Current == "Reproducing the crash"
	})
}

// A runtime's session whose conversation is a Claude transcript here can be branched (#6298): the copy is of that
// transcript, under a new Claude id written into every line, named after the session, listed offline at once (the node
// keeps state for it, so the copy is not taken for a script's run); not while its turn is being written, nor a session
// without a transcript here.
func TestRuntimeSessionForksFromItsTranscript(t *testing.T) {
	n, _ := runtimeNode(t)
	path := sdkTranscript(t, n, sdkSession, "the build is fixed")
	host := dialRuntime(t, n, paseoHello())
	row := func(status string) map[string]any {
		return map[string]any{"session_id": "paseo-a1", "transcript": sdkSession, "agent": "claude", "title": "Fix the build", "cwd": "/w/app",
			"status": status, "model": "claude-opus-5-5"}
	}
	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{row("idle"),
		{"session_id": "paseo-g1", "agent": "paseo", "title": "Grok", "cwd": "/w/app", "status": "idle"}}})
	waitFor(t, "listed", func() bool { _, ok := listed(t, n)["paseo-g1"]; return ok })
	got := listed(t, n)
	if !got["paseo-a1"].CanFork || got["paseo-g1"].CanFork {
		t.Fatalf("can_fork: transcript %v, none %v", got["paseo-a1"].CanFork, got["paseo-g1"].CanFork)
	}
	id, err := n.fork(context.Background(), "paseo-a1", "")
	if err != nil || !validID(id) || id == sdkSession {
		t.Fatalf("fork: %q %v", id, err)
	}
	b, err := os.ReadFile(filepath.Join(filepath.Dir(path), id+".jsonl"))
	if err != nil || strings.Contains(string(b), sdkSession) || !strings.Contains(string(b), "the build is fixed") {
		t.Fatalf("the copy: %v\n%s", err, b)
	}
	if !strings.Contains(string(b), "分支 · Fix the build") {
		t.Fatalf("named after the session:\n%s", b)
	}
	if st, ok := n.state.Get(id); !ok || st.Cwd != "/w/app" || st.Model != "claude-opus-5-5" {
		t.Fatalf("its state: %+v %v", st, ok)
	}
	waitFor(t, "the branch listed", func() bool { s, ok := listed(t, n)[id]; return ok && s.Status == proto.StatusOffline })
	if _, err := n.fork(context.Background(), "paseo-g1", ""); rpcCode(err) != "fork_unsupported" {
		t.Fatalf("a session without a transcript: %v", err)
	}
	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{row("working")}})
	waitFor(t, "working", func() bool { return listed(t, n)["paseo-a1"].Status == proto.StatusWorking })
	if _, err := n.fork(context.Background(), "paseo-a1", ""); rpcCode(err) != "fork_turn_running" {
		t.Fatalf("its turn still being written: %v", err)
	}
}

// session.seen goes to a runtime that keeps an unread mark of its own (caps.seen, #6299); any other is answered here.
func TestRuntimeNativeForkListsAgentAndAssistantBranches(t *testing.T) {
	n, hub := runtimeNode(t)
	rt := dialRuntime(t, n, map[string]any{"runtime": "agy", "launcher": "agy",
		"caps": map[string]any{"fork": true, "send": true, "assistant": true}})
	const agent, assistant = "agy-agent", "agy-assistant"
	const reply = "4@identity#1"
	work := t.TempDir()
	assistantDir := filepath.Join(work, ".persona", "tracks", "qa-private")
	n.state.Put(assistant, sessions.Record{Cwd: assistantDir, Launcher: "agy", Model: "test-model", AppMode: "plan", TaskID: "source-task"})
	const main = "agy-main"
	n.state.Put(main, sessions.Record{IsMain: true})
	forkCaps := &proto.SessionCapabilities{Fork: true, Harness: &proto.HarnessCapabilities{SupportsFork: true}}
	rt.mu.Lock()
	rt.answer = func(method string, params json.RawMessage) (any, error) {
		var input struct {
			ID        string `json:"session_id"`
			At        string `json:"at_item_id"`
			Assistant bool   `json:"assistant"`
			Text      string `json:"text"`
		}
		_ = json.Unmarshal(params, &input)
		id := input.ID
		switch method {
		case "session.fork":
			if input.At != reply || (id != agent && id != assistant) {
				return nil, &rpc.Error{Code: "fork_mismatch", Message: "Reply not found"}
			}
			if input.Assistant != (id == assistant) {
				return nil, fmt.Errorf("unexpected assistant flag for %s: %t", id, input.Assistant)
			}
			cwd := work
			if id == assistant {
				cwd = assistantDir
			}
			return map[string]any{"session_id": id + "-fork", "session": proto.Session{
				SessionID: id + "-fork", Cwd: cwd, Title: "Example branch", Launcher: "agy", Status: proto.StatusIdle, Capabilities: forkCaps,
			}}, nil
		case "session.items":
			return nil, &rpc.Error{Code: "not_found", Message: "Conversation not found"}
		case "session.send":
			if input.Assistant && id == assistant+"-fork" && input.Text == "Continue the branch" {
				return map[string]any{"ok": true}, nil
			}
		}
		return nil, fmt.Errorf("unexpected method %s", method)
	}
	rt.mu.Unlock()
	if err := rt.peer.Notify("runtime.sessions", map[string]any{"sessions": []proto.Session{
		{SessionID: agent, Cwd: work, Capabilities: forkCaps}, {SessionID: assistant, Cwd: assistantDir, Capabilities: forkCaps},
		{SessionID: "agy-starting", Starting: true, Capabilities: forkCaps}, {SessionID: "agy-child", IsSubagent: true, Capabilities: forkCaps},
		{SessionID: "agy-unsupported"}, {SessionID: main, Capabilities: forkCaps},
	}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "runtime listed", func() bool { return listed(t, n)[assistant].SessionID != "" })
	rows := listed(t, n)
	for _, id := range []string{agent, assistant} {
		if row := rows[id]; !row.CanFork || row.Capabilities == nil || !row.Capabilities.Fork {
			t.Fatalf("%s is not forkable: %+v", id, row)
		}
		out, err := nodeCall(t, n, "session.fork", map[string]string{"session_id": id, "at_item_id": reply})
		want := id + "-fork"
		if err != nil || string(out) != `{"session_id":"`+want+`"}` {
			t.Fatalf("fork %s: %s, %v", id, out, err)
		}
		waitFor(t, "branch published", func() bool {
			return slices.ContainsFunc(hub.lastList(), func(row proto.Session) bool {
				return row.SessionID == want && row.Cwd == rows[id].Cwd && row.CanFork && row.Title == "Example branch"
			})
		})
	}
	if st, ok := n.state.Get(assistant + "-fork"); !ok || !n.runtimeAssistant(assistant+"-fork") ||
		st.Launcher != "agy" || st.Model != "test-model" || st.AppMode != "plan" || st.IsMain || st.TaskID != "" {
		t.Fatalf("assistant branch state: %+v", st)
	}
	if _, err := nodeCallWithoutAttestation(t, n, "session.send", map[string]string{
		"session_id": assistant + "-fork", "client_msg_id": "branch-follow-up", "text": "Continue the branch",
	}); err != nil {
		t.Fatalf("continue assistant branch before origin backfill: %v", err)
	}
	for _, id := range []string{"agy-starting", "agy-child", "agy-unsupported", main} {
		if rows[id].CanFork {
			t.Fatalf("%s is forkable", id)
		}
		if _, err := nodeCall(t, n, "session.fork", map[string]string{"session_id": id}); rpcCode(err) != "fork_unsupported" {
			t.Fatalf("fork %s: %v", id, err)
		}
	}
	for id, code := range map[string]string{agent: "fork_mismatch", "agy-missing": "not_found"} {
		if _, err := nodeCall(t, n, "session.fork", map[string]string{"session_id": id, "at_item_id": "stale"}); rpcCode(err) != code {
			t.Fatalf("fork %s: %v, want %s", id, err, code)
		}
	}
}

func TestRuntimeSeenGoesToARuntimeThatAsks(t *testing.T) {
	for _, asks := range []bool{true, false} {
		n, _ := runtimeNode(t)
		hello := paseoHello()
		if asks {
			hello["caps"].(map[string]any)["seen"] = true
		}
		host := dialRuntime(t, n, hello)
		_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{"session_id": "paseo-a1", "status": "done"}}})
		waitFor(t, "listed", func() bool { _, ok := listed(t, n)["paseo-a1"]; return ok })
		if _, err := nodeCall(t, n, "session.seen", map[string]any{"session_id": "paseo-a1"}); err != nil {
			t.Fatalf("seen (asks %v): %v", asks, err)
		}
		if got := len(host.got("session.seen")); got != map[bool]int{true: 1, false: 0}[asks] {
			t.Fatalf("told %d times (asks %v)", got, asks)
		}
	}
	n, _ := runtimeNode(t)
	if _, err := nodeCall(t, n, "session.seen", map[string]any{"session_id": "11111111-2222-4333-8444-555555555555"}); err != nil {
		t.Fatalf("a session of no runtime: %v", err)
	}
}

// A second sessionList build with no changes reuses the cached offline runtime row and resting transcript rows
// without repeating disk transcript lookups (View 2 P1-6); mutating the runtime row or state invalidates the entry.
func TestSecondListBuildSkipsOfflineTranscriptLookups(t *testing.T) {
	n, _ := runtimeNode(t)
	t.Cleanup(freshOffline)
	host := dialRuntime(t, n, paseoHello())
	now := time.Now()
	trPath := writeTranscript(t, n.home, "/w/app", sdkSession, now,
		userLine("u1", now, "original prompt"), assistantLine("a1", now, "original answer"))
	row := map[string]any{"session_id": "paseo-off", "agent": "claude", "cwd": "/w/app", "status": "offline", "transcript": sdkSession}
	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{row}})
	waitFor(t, "offline runtime listed", func() bool {
		r, ok := listed(t, n)["paseo-off"]
		return ok && r.LastText == "original answer"
	})
	first := listed(t, n)["paseo-off"]
	if first.Capabilities == nil || !first.Capabilities.Fork {
		t.Fatalf("first build fork support = %+v, want true", first.Capabilities)
	}

	// Remove the transcript file from disk AND drop n.paths without changing the runtime row or invalidating
	// OfflineCache: pass #2 must serve the cached offline row and fork support without looking up the transcript
	// on disk (neither in mergeRuntimeTranscript nor via runtimeAssistant).
	if err := os.Remove(trPath); err != nil {
		t.Fatal(err)
	}
	n.mu.Lock()
	delete(n.paths, sdkSession)
	n.mu.Unlock()
	second := listed(t, n)["paseo-off"]
	if second.Rev != first.Rev || second.LastText != "original answer" || second.Capabilities == nil || !second.Capabilities.Fork {
		t.Fatalf("second build re-read transcript instead of hitting offline cache: %+v", second)
	}
	n.mu.Lock()
	_, pathRecached := n.paths[sdkSession]
	n.mu.Unlock()
	if pathRecached {
		t.Fatal("second build re-probed transcript path on disk")
	}

	// Updating modes/effort or RunnerStale invalidates the cache key immediately.
	n.noteModes("paseo-off", "plan", "high")
	writeTranscript(t, n.home, "/w/app", sdkSession, now,
		userLine("u1", now, "original prompt"), assistantLine("a1", now, "original answer"))
	afterMode := listed(t, n)["paseo-off"]
	if afterMode.PermissionMode != "plan" || afterMode.Effort != "high" {
		t.Fatalf("after noteModes, got mode=%q effort=%q", afterMode.PermissionMode, afterMode.Effort)
	}

	h, _, _ := n.runtimes.belongs("paseo-off")
	h.mu.Lock()
	h.runnerStale = true
	h.mu.Unlock()
	afterStale := listed(t, n)["paseo-off"]
	if !afterStale.RunnerStale {
		t.Fatal("flipping runnerStale on runtimeConn was masked by RuntimeOfflineCache")
	}

	// An in-progress compaction with FinishedAt == nil must not panic when keying RuntimeOfflineCache.
	if _, err := n.runtimes.beginCompaction(context.Background(), h, "paseo-off", false); err != nil {
		t.Fatal(err)
	}
	afterCompact := listed(t, n)["paseo-off"]
	if afterCompact.Compaction == nil || afterCompact.Compaction.State != proto.CompactionRunning || afterCompact.Compaction.FinishedAt != nil {
		t.Fatalf("in-progress compaction on offline row = %+v", afterCompact.Compaction)
	}
	n.runtimes.mu.Lock()
	delete(n.runtimes.compactions, "paseo-off")
	n.runtimes.mu.Unlock()

	// Appending to the transcript and updating the runtime row (or forgetting offline cache) refreshes from disk.
	writeTranscript(t, n.home, "/w/app", sdkSession, now.Add(time.Second),
		userLine("u1", now, "original prompt"), assistantLine("a1", now, "original answer"),
		userLine("u2", now.Add(time.Second), "follow up"), assistantLine("a2", now.Add(time.Second), "updated answer after refresh"))
	row["title"] = "Renamed offline session"
	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{row}})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		r, ok := listed(t, n)["paseo-off"]
		if ok && r.Title == "Renamed offline session" && r.Rev > first.Rev {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("after runtime row change, got %+v (first.Rev=%d)", listed(t, n)["paseo-off"], first.Rev)
}

// Concurrent sessionList calls hitting RuntimeOfflineCache while bgScans/turnmodel applies plan facets must never
// race on or mutate the cached row's Facets pointer (P1-2).
func TestConcurrentSessionListWithCachedOfflineFacetsIsRaceFree(t *testing.T) {
	n, _ := runtimeNode(t)
	t.Cleanup(freshOffline)
	host := dialRuntime(t, n, paseoHello())
	now := time.Now()
	list := `{"todos":[{"content":"a","status":"in_progress","activeForm":"Working"}]}`
	writeTranscript(t, n.home, "/w/app", sdkSession, now,
		`{"type":"user","uuid":"u1","timestamp":"2026-11-06T10:00:00Z","cwd":"/w/app","message":{"role":"user","content":"fix"}}`,
		`{"type":"assistant","uuid":"c1","timestamp":"2026-11-06T10:00:02Z","message":{"role":"assistant","model":"claude-sonnet-4-5","content":[{"type":"tool_use","id":"toolu_1","name":"TodoWrite","input":`+list+`}]}}`,
		`{"type":"user","uuid":"r1","timestamp":"2026-11-06T10:00:03Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"ok"}]}}`)
	row := map[string]any{
		"session_id": "paseo-facets", "agent": "claude", "cwd": "/w/app", "status": "offline", "transcript": sdkSession,
		"facets": map[string]any{"progress": map[string]any{"label": "cached"}},
	}
	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{row}})
	waitFor(t, "offline facets listed", func() bool {
		r, ok := listed(t, n)["paseo-facets"]
		return ok && r.Facets != nil
	})
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				rows := n.sessionList(context.Background(), false)
				for _, r := range rows {
					if r.SessionID == "paseo-facets" && r.Facets != nil {
						_ = r.Facets.Plan
						_ = r.Facets.Progress
					}
				}
			}
		}()
	}
	wg.Wait()
}

func TestRuntimeInventoryCachesOnlyTheScopedTranscript(t *testing.T) {
	n, h := listNode(t)
	h.hello.Runtime = "recorder"
	const id = "shared"
	row := proto.Session{SessionID: id, SourceKind: proto.SourceRuntime, Status: proto.StatusOffline,
		Agent: "claude", Cwd: "/w/private", Capabilities: &proto.SessionCapabilities{}}
	publish := func(tr, text string) {
		t.Helper()
		sdkTranscript(t, n, tr, text)
		n.runtimes.publishSessions(h, []proto.Session{row}, rowExtras{transcripts: n.foundTranscripts(map[string]string{id: tr})})
	}
	check := func(want, hidden string) {
		t.Helper()
		a := sessionInventory{n: n, pass: newListPass()}
		seen := map[string]bool{}
		rows, _ := a.AppendRuntime(nil, seen)
		a.DecorateKeptRow(&rows[0])
		s := rows[0]
		if s.LastText != want || s.Capabilities.Fork != (hidden != "") ||
			seen[listID(1)] != (hidden == listID(1)) || seen[listID(2)] != (hidden == listID(2)) {
			t.Fatalf("last text %q, fork %v, seen %v, want %q hiding %q", s.LastText, s.Capabilities.Fork, seen, want, hidden)
		}
	}
	publish(listID(1), "first")
	check("first", listID(1))
	check("first", listID(1))
	// Only the validated reference changes, not the connection or the row version.
	publish(listID(2), "second")
	check("second", listID(2))
	n.sessionScope = &nodeSessionScope{dir: row.Cwd, claude: filepath.Join(n.home, ".claude"), codex: filepath.Join(n.home, ".codex")}
	check("", "")
	if got := n.runtimeTranscript(id); got != "" {
		t.Fatalf("scoped RPC exposed transcript %q", got)
	}
}

func TestRuntimeInventoryKeepsTheFirstRowsReferences(t *testing.T) {
	n, h := listNode(t)
	h.ready, h.hello.Runtime, h.builtin = true, "codex", "codex"
	rh := RuntimeHost{reg: n.runtimes}
	const id = "duplicate"
	for _, first := range []string{listID(1), ""} {
		for _, unlisted := range []string{"[]", "false"} {
			raw := fmt.Sprintf(`{"sessions":[
				{"session_id":"duplicate","title":"first","codex_thread":%q,"transcript":%q},
				{"session_id":"duplicate","title":"other","codex_thread":%q,"transcript":%q}],
				"unlisted_transcripts":%s}`, first, first, listID(2), listID(2), unlisted)
			rh.event(h, "runtime.sessions", json.RawMessage(raw))
			rows, inv := n.runtimes.appendSessionsMeta(nil)
			if len(rows) != 1 || rows[0].Title != "first" || rows[0].SourceThreadID != first || n.runtimes.transcriptOf(id) != first ||
				inv.threads[listID(2)].session != "" || (inv.threads[first].session == id) != (first != "") {
				t.Fatalf("first reference %q, rows %+v, claims %+v", first, rows, inv.threads)
			}
		}
	}
}

func TestRuntimeInventoryFinalizesOnlyTheCapturedTranscript(t *testing.T) {
	n, h := listNode(t)
	h.hello.Runtime = "recorder"
	const id = "shared"
	publish := func(tr string) {
		n.runtimes.publishSessions(h, []proto.Session{{
			SessionID: id, Status: proto.StatusWorking, Agent: "claude", SourceKind: proto.SourceRuntime,
		}}, rowExtras{transcripts: map[string]string{id: tr}})
	}
	first := sdkTranscript(t, n, listID(1), "first")
	second := writeTranscript(t, n.home, "/w/app", listID(2), time.Now(),
		`{"type":"user","uuid":"u1","timestamp":"2026-11-06T10:00:00Z","message":{"role":"user","content":"make a plan"}}`,
		`{"type":"assistant","uuid":"a","timestamp":"2026-11-06T10:00:02Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"tu","name":"TodoWrite","input":{"todos":[{"content":"second","status":"in_progress","activeForm":"second"}]}}]}}`,
		`{"type":"user","uuid":"u2","timestamp":"2026-11-06T10:00:03Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu","content":"ok"}]}}`)
	for i, path := range []string{first, second} {
		dir := transcriptSubagentDir(path)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		writeSubagent(t, dir, "child", fmt.Sprintf(`{"finished":%t}`, i == 1), time.Minute)
	}
	publish(listID(1))
	a := sessionInventory{n: n, pass: newListPass()}
	rows, _ := a.AppendRuntime(nil, map[string]bool{})
	publish(listID(2))
	f, err := n.file(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Refresh(); err != nil {
		t.Fatal(err)
	}
	if f.TurnSnapshot().Plan == nil {
		t.Fatal("replacement turn has no plan")
	}
	rows = a.FinalizeRows(t.Context(), rows, time.Now())
	if len(rows) != 1 || rows[0].LastText != "first" || rows[0].Plan != nil || len(rows[0].Subagents) != 1 || !rows[0].Subagents[0].Running {
		t.Fatalf("replacement changed the captured turn: %+v", rows)
	}

	// A different connection has no previous reference to invalidate. Its
	// own session must not inherit the plan still open under the public ID.
	next := n.runtimes.add(nil)
	next.ready, next.hello.Runtime = true, "replacement"
	rh := RuntimeHost{reg: n.runtimes, node: n}
	rh.event(next, "runtime.sessions", json.RawMessage(`{"sessions":[{"session_id":"shared","agent":"claude","status":"working","title":"replacement"}]}`))
	current := sessionInventory{n: n, pass: newListPass()}
	rows, _ = current.AppendRuntime(nil, map[string]bool{})
	rows = current.FinalizeRows(t.Context(), rows, time.Now())
	if len(rows) != 1 || rows[0].Title != "replacement" || rows[0].Plan != nil || len(rows[0].Subagents) != 0 {
		t.Fatalf("unbound replacement inherited the recorder: %+v", rows)
	}
}

func TestRuntimeInventoryCompactionUsesTheIncomingTranscript(t *testing.T) {
	n, h := listNode(t)
	h.ready, h.hello.Runtime = true, "recorder"
	rh := RuntimeHost{reg: n.runtimes, node: n}
	const id = "shared"
	n.state.Put(id, sessions.Record{Cwd: "/work"})
	sdkTranscript(t, n, listID(1), "regular")
	writeTranscript(t, n.home, n.assistantProject(), listID(2), time.Now(), "{}")
	for _, pair := range [][2]int{{1, 2}, {2, 1}} {
		rh.event(h, "runtime.sessions", json.RawMessage(fmt.Sprintf(`{"sessions":[{"session_id":"shared","status":"working","compaction":{"state":"running"},"transcript":%q}]}`, listID(pair[0]))))
		rh.event(h, "runtime.sessions", json.RawMessage(fmt.Sprintf(`{"sessions":[{"session_id":"shared","status":"idle","transcript":%q}]}`, listID(pair[1]))))
		st, _ := n.state.Get(id)
		if (st.RecoveryPending != "") != (pair[1] == 1) {
			t.Fatalf("transition %v armed recovery = %v", pair, st.RecoveryPending != "")
		}
	}
}

func TestRuntimeInventoryChangesThreadClaimsOnlyAtPublication(t *testing.T) {
	n, h := listNode(t)
	h.builtin, h.hello.Runtime = "codex", "codex"
	const id = "shared"
	first, second := listID(1), listID(2)
	prepare := func(thread string) ([]proto.Session, rowExtras) {
		refs := rowExtras{threads: map[string]string{id: thread}}
		return normalizeRuntimeRows(h, []proto.Session{{SessionID: id, Agent: "codex"}}, refs.threads), refs
	}
	check := func(want string) {
		t.Helper()
		rows, inv := n.runtimes.appendSessionsMeta(nil)
		if len(rows) != 1 || rows[0].SourceThreadID != want || len(inv.threads) != 1 || inv.threads[want].session != id {
			t.Fatalf("want thread %q, rows %+v, claims %+v", want, rows, inv.threads)
		}
	}
	rows, refs := prepare(first)
	n.runtimes.publishSessions(h, rows, refs)
	rows, refs = prepare(second)
	check(first)
	n.runtimes.publishSessions(h, rows, refs)
	check(second)
}

func TestRuntimeInventoryUsesTheCapturedResumeAuthority(t *testing.T) {
	n, h := listNode(t)
	h.hello.Runtime = "original"
	h.hello.Caps.ToolPreparation.ResumeExisting = true
	const id = "shared"
	row := proto.Session{SessionID: id, SourceKind: proto.SourceRuntime, Status: proto.StatusOffline, Capabilities: &proto.SessionCapabilities{}}
	n.runtimes.setSessions(h, []proto.Session{row})
	rows, inv := n.runtimes.appendSessionsMeta(nil)
	next := n.runtimes.add(nil)
	next.hello.Runtime = "replacement"
	n.runtimes.setSessions(next, []proto.Session{row})
	a := sessionInventory{n: n, pass: newListPass()}
	rows, _ = a.mergeRuntimeRows(rows, 0, inv, map[string]bool{})
	current, _ := a.AppendRuntime(nil, map[string]bool{})
	if !rows[0].Capabilities.DelegatedResume || current[0].Capabilities.DelegatedResume {
		t.Fatalf("resume with original %v, replacement %v", rows[0].Capabilities.DelegatedResume, current[0].Capabilities.DelegatedResume)
	}
}
