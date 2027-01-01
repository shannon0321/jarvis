package node

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

type emptyStartInput struct {
	Type    string `json:"type"`
	Message struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"message"`
}

func emptyStartUserInputs(t *testing.T, stdin string) []emptyStartInput {
	t.Helper()
	var inputs []emptyStartInput
	for line := range strings.SplitSeq(strings.TrimSpace(stdin), "\n") {
		if line == "" {
			continue
		}
		var input emptyStartInput
		if err := json.Unmarshal([]byte(line), &input); err != nil {
			t.Fatal(err)
		}
		if input.Type == "user" {
			inputs = append(inputs, input)
		}
	}
	return inputs
}

// Android allocates a conversation before draining its outbox. Allocation must not
// consume one-off notices, acknowledge view errors, or send a context-only model turn.
func TestAssistantEmptyStartWaitsForFirstMessage(t *testing.T) {
	for _, text := range []string{"", " \t\n"} {
		name := "empty"
		if text != "" {
			name += "/whitespace"
		}
		t.Run(name, func(t *testing.T) {
			f := cliTest(t)
			cwd := t.TempDir()
			var contextCalls atomic.Int32
			f.fh.mu.Lock()
			f.fh.context = viewErrorsAnswer
			f.fh.onContext = func(context.Context) { contextCalls.Add(1) }
			f.fh.mu.Unlock()
			id, err := f.n.assistantSend(context.Background(), "", cwd, "claude", text, nil, "default", "", cliExec())
			if err != nil || id == "" {
				t.Fatalf("start: id=%q, error=%v", id, err)
			}
			// Acknowledging a later control proves the CLI consumed all earlier stdin.
			if err := f.n.setModes(context.Background(), id, "plan", ""); err != nil {
				t.Fatal(err)
			}
			if inputs := emptyStartUserInputs(t, f.file("stdin.jsonl")); len(inputs) != 0 {
				t.Fatalf("empty creation sent %d model inputs: %+v", len(inputs), inputs)
			}
			if contextCalls.Load() != 0 || f.fh.ackCount() != 0 {
				t.Fatal("empty creation consumed context or acknowledged undelivered view errors")
			}
			if !f.turnOver(id) {
				t.Fatal("empty creation left the process busy")
			}
			if s := f.session(t, id); s.Status != proto.StatusIdle {
				t.Fatalf("empty creation was listed as %q", s.Status)
			}
			if st, ok := f.n.state.Get(id); !ok || !st.AwaitingFirstMessage {
				t.Fatal("empty creation lost its pending first message")
			}
			const message = "The first real message"
			got, err := f.n.assistantSend(context.Background(), id, cwd, "claude", message, nil, "plan", "", cliExec())
			if err != nil || got != id {
				t.Fatalf("first message: id=%q, error=%v", got, err)
			}
			f.idle(t, id)
			inputs := emptyStartUserInputs(t, f.file("stdin.jsonl"))
			if len(inputs) != 1 {
				t.Fatalf("first message produced %d model inputs", len(inputs))
			}
			content := inputs[0].Message.Content
			if len(content) != 2 || strings.Contains(content[0].Text, legacySnapshot) ||
				!strings.Contains(content[0].Text, "<persona-view-errors>") || content[1].Text != message {
				t.Fatalf("first message lost context or words: %+v", content)
			}
			cliWait(t, "the first message's context receipt", func() bool { return f.fh.ackCount() == 1 })
			if contextCalls.Load() != 1 {
				t.Fatalf("made %d context requests for one message", contextCalls.Load())
			}
			if st, _ := f.n.state.Get(id); st.AwaitingFirstMessage {
				t.Fatal("delivered message left the conversation waiting for its first input")
			}
		})
	}
}

func TestAssistantImageOnlyStartStillSends(t *testing.T) {
	f := cliTest(t)
	images := []proto.Image{{Mime: "image/png", Data: "aW1hZ2U="}}
	id, err := f.n.assistantSend(context.Background(), "", t.TempDir(), "claude", "", images, "default", "", cliExec())
	if err != nil {
		t.Fatal(err)
	}
	f.idle(t, id)
	inputs := emptyStartUserInputs(t, f.file("stdin.jsonl"))
	if len(inputs) != 1 || len(inputs[0].Message.Content) != 1 || inputs[0].Message.Content[0].Type != "image" {
		t.Fatalf("image-only input was dropped or duplicated: %+v", inputs)
	}
}

func TestAssistantEmptyStartSurvivesNodeRestart(t *testing.T) {
	f := cliTest(t)
	cwd := filepath.Join(f.n.home, ".persona", "assistant")
	if err := os.MkdirAll(cwd, 0o700); err != nil {
		t.Fatal(err)
	}
	raw, err := nodeCall(t, f.n, "assistant.send", map[string]any{
		"cwd": cwd, "launcher": "claude", "text": "", "permission_mode": "default", "model_fingerprint": "fp",
	})
	if err != nil {
		t.Fatal(err)
	}
	var created struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(raw, &created); err != nil || created.SessionID == "" {
		t.Fatalf("empty start: %s, error=%v", raw, err)
	}
	id := created.SessionID
	previous, _ := f.n.state.Get(id)
	wire, err := json.Marshal(previous)
	if err != nil {
		t.Fatal(err)
	}
	var stored managerstore.NodeSession
	if err := json.Unmarshal(wire, &stored); err != nil {
		t.Fatal(err)
	}
	wire, err = json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	var restored sessions.Record
	if err := json.Unmarshal(wire, &restored); err != nil {
		t.Fatal(err)
	}
	if left := stopAndWait([]*assistantProc{f.n.takeAssistant(id)}); left != 0 {
		t.Fatal("the first node's empty process did not stop")
	}
	next := codexTestNode(t)
	next.home, next.dir = f.n.home, t.TempDir()
	withFakeHub(t, next)
	next.state.Merge(map[string]sessions.Record{id: restored})
	t.Cleanup(func() {
		if p := next.takeAssistant(id); p != nil {
			stopAndWait([]*assistantProc{p})
		}
	})
	if !next.isAssistantSession(id) || next.transcriptPath(id) != "" {
		t.Fatal("the empty session must be recognized from its record before any transcript exists")
	}
	const message = "First message after node restart"
	if _, err := nodeCall(t, next, "session.send", map[string]any{"session_id": id, "text": message}); err != nil {
		t.Fatal(err)
	}
	f.n = next
	f.idle(t, id)
	inputs := emptyStartUserInputs(t, f.file("stdin.jsonl"))
	if len(inputs) != 1 || len(inputs[0].Message.Content) == 0 || inputs[0].Message.Content[len(inputs[0].Message.Content)-1].Text != message {
		t.Fatalf("restart did not preserve exactly one first message: %+v", inputs)
	}
}

func TestCodexPreparationRequiresTheSameDurableThread(t *testing.T) {
	for _, tc := range []struct {
		name, returned string
		exists, resume bool
	}{
		{"empty start", testThread, true, false},
		{"path assigned only", testThread, false, false},
		{"unrelated read", "other-thread", true, false},
		{"unrelated resume", "other-thread", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := codexTestNode(t)
			withFakeHub(t, n)
			p, c, app := newFakeCodex(t, n, t.TempDir())
			p.model.FirstInputDeferred = !tc.resume
			path := filepath.Join(p.cwd, "rollout-2026-11-01T01-27-25-"+testThread+".jsonl")
			if tc.exists {
				if err := os.WriteFile(path, []byte(`{"type":"session_meta","payload":{"id":"`+testThread+`"}}`+"\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			app.results["thread/start"] = map[string]any{"thread": map[string]string{"id": testThread, "path": path}}
			id, method := "", "thread/read"
			if tc.resume {
				id, method = testThread, "thread/resume"
			}
			app.results[method] = map[string]any{"thread": map[string]string{"id": tc.returned, "path": path}}
			err := c.start(t.Context(), id, p.cwd, tc.resume)
			if !tc.exists || tc.returned != testThread {
				if err == nil || p.id != "" || c.threadID != "" || len(app.sent("turn/start")) != 0 {
					t.Fatalf("unverified thread became ready: %q, %v", p.id, err)
				}
				return
			}
			var read struct {
				ThreadID     string
				IncludeTurns bool
			}
			requests := app.sent("thread/read")
			if err != nil || p.id != testThread || n.transcriptPath(testThread) != path || len(requests) != 1 ||
				json.Unmarshal(requests[0].Params, &read) != nil || read.ThreadID != testThread || !read.IncludeTurns || len(app.sent("turn/start")) != 0 {
				t.Fatalf("empty thread not prepared: %q, %+v, %v", p.id, read, err)
			}
		})
	}
}

func TestCodexMissingRolloutCannotStartAnotherThread(t *testing.T) {
	n := codexTestNode(t)
	probedLaunchers(t, map[string]string{"cx_test": "codex"})
	_, err := n.spawnAssistant(testThread, t.TempDir(), "cx_test", false)
	var refused *rpc.Error
	if !errors.As(err, &refused) || refused.Code != proto.CodeResumeUnknown || deliveredOf(refused) != deliveredNone || len(n.procs) != 0 {
		t.Fatalf("missing thread: %v", err)
	}
}

func TestCodexSegmentWaitsForMatchingNativeInput(t *testing.T) {
	n := codexTestNode(t)
	n.dir = t.TempDir()
	withFakeHub(t, n)
	probedLaunchers(t, map[string]string{"cx_test": "codex"})
	p, c, app := newFakeCodex(t, n, t.TempDir())
	p.id, c.threadID = testThread, testThread
	p.fingerprint = n.executionFingerprint(p.launcher, p.model)
	n.procs[testThread] = p
	n.state.Put(testThread, sessions.Record{Launcher: p.launcher, Cwd: p.cwd, OriginKnown: true})
	app.results["turn/start"] = map[string]any{"turn": map[string]string{"id": "turn", "status": "inProgress"}}
	app.results["turn/steer"] = map[string]string{"turnId": "turn"}
	for _, method := range []string{"turn/start", "turn/steer"} {
		client := "input-" + method
		params := map[string]any{"session_id": testThread, "client_msg_id": client, "reserve_dispatch": true}
		receipt := func() assistantwire.SegmentReceipt {
			t.Helper()
			raw, err := nodeCall(t, n, "assistant.segment.input", params)
			var result assistantwire.SegmentReceipt
			if err != nil || json.Unmarshal(raw, &result) != nil {
				t.Fatalf("receipt: %s %v", raw, err)
			}
			return result
		}
		grant := receipt()
		delete(params, "reserve_dispatch")
		params["dispatch_id"], params["text"] = grant.DispatchID, "continue"
		raw, err := nodeCall(t, n, "assistant.send", params)
		accepted, applied := assistantwire.SegmentInputResult(raw)
		if err != nil || !accepted || applied {
			t.Fatalf("%s admission: %s %v", method, raw, err)
		}
		var sent struct{ ThreadID, ClientUserMessageID string }
		calls := app.sent(method)
		if len(calls) != 1 || json.Unmarshal(calls[0].Params, &sent) != nil || sent.ThreadID != testThread || sent.ClientUserMessageID != client {
			t.Fatalf("%s wrong delivery identity: %+v", method, sent)
		}
		complete := func(thread, id string) {
			codexEvent(t, c, "item/completed", map[string]any{"threadId": thread, "turnId": "turn",
				"item": map[string]string{"id": "native", "type": "userMessage", "clientId": id}})
		}
		complete("other-thread", client)
		complete(testThread, "other-client")
		if r := receipt(); !r.Accepted || r.Applied {
			t.Fatalf("foreign event applied the input: %+v", r)
		}
		complete(testThread, client)
		if r := receipt(); !r.Applied || !r.Accepted {
			t.Fatalf("missing native receipt: %+v", r)
		}
		if _, err := nodeCall(t, n, "assistant.send", params); err != nil || len(app.sent(method)) != 1 {
			t.Fatalf("dispatch replay called %s again: %v", method, err)
		}
	}
}

func TestCodexSegmentApplicationCanPrecedeTheStartReply(t *testing.T) {
	for _, tc := range []struct {
		name          string
		applied, lost bool
	}{
		{"early completion", true, false},
		{"lost reply after application", true, true},
		{"lost reply without evidence", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const client = "original-client"
			n := codexTestNode(t)
			n.dir = t.TempDir()
			withFakeHub(t, n)
			probedLaunchers(t, map[string]string{"cx_test": "codex"})
			p := &assistantProc{id: testThread, agent: "codex", launcher: "cx_test", cwd: t.TempDir(), exited: make(chan struct{})}
			p.fingerprint = n.executionFingerprint(p.launcher, p.model)
			c := &codexConn{n: n, p: p, threadID: testThread}
			p.cx = c
			n.procs[testThread] = p
			n.state.Put(testThread, sessions.Record{Launcher: p.launcher, Cwd: p.cwd, OriginKnown: true})
			ended := make(chan struct{})
			starts := 0
			c.transport = n.codexClient().Bind(func(raw []byte) error {
				var msg codexMessage
				var args struct{ ThreadID, ClientUserMessageID string }
				if json.Unmarshal(raw, &msg) != nil || msg.Method != "turn/start" || json.Unmarshal(msg.Params, &args) != nil ||
					args.ThreadID != testThread || args.ClientUserMessageID != client {
					t.Fatalf("wrong native request: %s", raw)
				}
				starts++
				if tc.applied {
					codexEvent(t, c, "item/completed", map[string]any{"threadId": args.ThreadID, "turnId": "original-turn",
						"item": map[string]string{"type": "userMessage", "id": "native-input", "clientId": args.ClientUserMessageID}})
				}
				if tc.lost {
					close(ended)
				} else {
					c.receive(codexMessage{ID: msg.ID, Result: json.RawMessage(`{"turn":{"id":"original-turn","status":"inProgress"}}`)})
				}
				return nil
			}, ended, nil)
			params := map[string]any{"session_id": testThread, "client_msg_id": client, "reserve_dispatch": true}
			raw, err := nodeCall(t, n, "assistant.segment.input", params)
			var grant assistantwire.SegmentReceipt
			if err != nil || json.Unmarshal(raw, &grant) != nil || grant.DispatchID == "" {
				t.Fatalf("admission: %s %v", raw, err)
			}
			delete(params, "reserve_dispatch")
			params["dispatch_id"], params["text"] = grant.DispatchID, "continue"
			raw, err = nodeCall(t, n, "assistant.send", params)
			if (err != nil) != tc.lost || starts != 1 {
				t.Fatalf("start: %s, %v, attempts=%d", raw, err, starts)
			}
			// A replacement Node has only the original grant and its durable receipt.
			next, _ := testNode(t)
			next.dir = n.dir
			raw, err = nodeCall(t, next, "assistant.segment.input", params)
			var result assistantwire.SegmentReceipt
			if err != nil || json.Unmarshal(raw, &result) != nil || result.Applied != tc.applied ||
				result.Accepted != tc.applied || result.Refused || result.Undispatched {
				t.Fatalf("recovered receipt: %s %v", raw, err)
			}
			t.Logf("native starts=%d reply lost=%t recovered accepted=%t applied=%t", starts, tc.lost, result.Accepted, result.Applied)
		})
	}
}

func codexGrantFixture(t *testing.T, main bool) (*Node, *codexConn, *fakeAppServer, map[string]any) {
	t.Helper()
	n := codexTestNode(t)
	n.dir = t.TempDir()
	withFakeHub(t, n)
	probedLaunchers(t, map[string]string{"cx_test": "codex"})
	p, c, app := newFakeCodex(t, n, t.TempDir())
	p.id, c.threadID, p.model.IsMain = testThread, testThread, main
	p.fingerprint = n.executionFingerprint(p.launcher, p.model)
	n.procs[testThread] = p
	n.state.Put(testThread, sessions.Record{Launcher: p.launcher, Cwd: p.cwd, OriginKnown: true, IsMain: main})
	app.results["turn/start"] = map[string]any{"turn": map[string]string{"id": "turn", "status": "inProgress"}}
	params := map[string]any{"session_id": testThread, "client_msg_id": "original", "reserve_dispatch": true}
	params["require_native"] = true
	grant := codexGrantReceipt(t, n, params)
	if grant.SessionID != testThread || grant.DispatchID == "" {
		t.Fatalf("unbound grant: %+v", grant)
	}
	delete(params, "require_native")
	delete(params, "reserve_dispatch")
	params["dispatch_id"], params["is_main"] = grant.DispatchID, main
	params["text"] = "same opening words, original"
	return n, c, app, params
}

func codexGrantReceipt(t *testing.T, n *Node, params map[string]any) assistantwire.SegmentReceipt {
	t.Helper()
	raw, err := nodeCall(t, n, "assistant.segment.input", params)
	var receipt assistantwire.SegmentReceipt
	if err != nil || json.Unmarshal(raw, &receipt) != nil {
		t.Fatalf("receipt: %s %v", raw, err)
	}
	return receipt
}

func TestCodexGrantRejectsTextAndRequiresNativeApplication(t *testing.T) {
	for _, tc := range []struct {
		method string
		main   bool
		text   string
	}{
		{"session.send", false, "same opening words, original"},
		{"session.send", false, "same opening words, different"},
		{"assistant.send", true, "same opening words, original"},
	} {
		t.Run(tc.method+"/"+tc.text, func(t *testing.T) {
			n, c, app, params := codexGrantFixture(t, tc.main)
			raw, err := nodeCall(t, n, tc.method, params)
			if accepted, applied := assistantwire.SegmentInputResult(raw); err != nil || !accepted || applied {
				t.Fatalf("admission: %s %v", raw, err)
			}
			event := func(thread, client string) {
				codexEvent(t, c, "item/completed", map[string]any{"threadId": thread, "turnId": "turn",
					"item": map[string]string{"type": "userMessage", "id": "exact", "clientId": client}})
			}
			event(testThread, "")
			event(testThread, "foreign")
			event("foreign", "original")
			items := []proto.Item{{ID: "unrelated#0", Seq: 1, Kind: proto.KindText, Role: "user", Text: tc.text}}
			if matched := n.echoes.match(testThread, echoInTranscript, items); len(matched) != 0 {
				t.Errorf("text attached to a native-only input: %d matches", len(matched))
			}
			if receipt := codexGrantReceipt(t, n, params); !receipt.Accepted || receipt.Applied {
				t.Errorf("text settled input: %+v", receipt)
			}
			restored, _ := testNode(t)
			restored.dir = n.dir
			restored.restoreEchoes([]echoRecord{{SessionID: testThread, ClientMsgID: "original", Line: "unrelated", SentAt: time.Now()}})
			if r := codexGrantReceipt(t, restored, params); r.Applied {
				t.Error("restored presentation echo released a native grant")
			}
			event(testThread, "original")
			event(testThread, "original")
			if r := codexGrantReceipt(t, restored, params); !r.Applied || r.DispatchID != params["dispatch_id"] || r.SessionID != testThread || len(app.sent("turn/start")) != 1 {
				t.Errorf("missing bound native application: %+v", r)
			}
			if !tc.main {
				tagged := n.echoes.tag(testThread, echoInTranscript, []proto.Item{{ID: "unrelated#0"}, {ID: "exact#0"}})
				if tagged[0].ClientMsgID != "" || tagged[1].ClientMsgID != "original" {
					t.Errorf("wrong visible client binding: %+v", tagged)
				}
			}
		})
	}
}

func TestCodexGrantRetainsApplicationAfterJournalFailure(t *testing.T) {
	n, c, app, params := codexGrantFixture(t, true)
	if _, err := nodeCall(t, n, "assistant.send", params); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(n.dir, "segment-dispatch")
	if err := os.Rename(dir, dir+".held"); err != nil {
		t.Fatal(err)
	}
	codexEvent(t, c, "item/completed", map[string]any{"threadId": testThread, "turnId": "turn", "item": map[string]string{"type": "userMessage", "id": "item", "clientId": "original"}})
	if err := os.Rename(dir+".held", dir); err != nil {
		t.Fatal(err)
	}
	wrong := map[string]any{"session_id": testThread, "client_msg_id": "original", "dispatch_id": "unrelated"}
	if r := codexGrantReceipt(t, n, wrong); r.Applied || r.Accepted {
		t.Fatalf("unrelated grant: %+v", r)
	}
	if r := codexGrantReceipt(t, n, params); !r.Applied {
		t.Fatalf("lost native proof: %+v", r)
	}
	restored, _ := testNode(t)
	restored.dir = n.dir
	if r := codexGrantReceipt(t, restored, params); !r.Applied || len(app.sent("turn/start")) != 1 {
		t.Fatalf("receipt not durable: %+v", r)
	}
}

func TestCodexGrantDistinguishesSteerRefusalFromUncertainty(t *testing.T) {
	for _, tc := range []struct {
		message string
		refused bool
	}{
		{"cannot steer a compact turn", true},
		{"active turn uses a different output schema", true},
		{"transport ended before response", false},
	} {
		t.Run(tc.message, func(t *testing.T) {
			n, c, app, params := codexGrantFixture(t, true)
			c.turnID = "busy-turn"
			app.errors = map[string]string{"turn/steer": tc.message}
			_, err := nodeCall(t, n, "assistant.send", params)
			var re *rpc.Error
			definite := errors.As(err, &re) && deliveredOf(re) == deliveredNone && re.Code == assistantwire.CodeConversationBusy
			r := codexGrantReceipt(t, n, params)
			if err == nil || definite != tc.refused || r.Refused != tc.refused || r.Applied || r.Accepted || len(app.sent("turn/start")) != 0 || len(app.sent("turn/steer")) != 1 {
				t.Fatalf("steer outcome: %v definite=%v receipt=%+v", err, definite, r)
			}
		})
	}
}

func TestCodexCompletionBeforeReplyCannotResurrectTurn(t *testing.T) {
	for _, status := range []string{"completed", "interrupted"} {
		t.Run(status, func(t *testing.T) {
			n := codexTestNode(t)
			p := &assistantProc{id: testThread, agent: "codex", exited: make(chan struct{}), busy: true}
			c := &codexConn{n: n, p: p, threadID: testThread}
			p.cx = c
			var starts, steers, interrupts atomic.Int32
			tasks := make(chan struct{})
			c.transport = n.codexClient().Bind(func(raw []byte) error {
				var msg codexMessage
				if err := json.Unmarshal(raw, &msg); err != nil {
					return err
				}
				result := json.RawMessage(`{}`)
				switch msg.Method {
				case "turn/start":
					id := "next"
					if starts.Add(1) == 1 {
						id = "done"
						codexEvent(t, c, "turn/started", map[string]any{"threadId": testThread, "turn": map[string]string{"id": id}})
						codexEvent(t, c, "turn/completed", map[string]any{"threadId": testThread, "turn": map[string]string{"id": id, "status": status}})
					}
					result, _ = json.Marshal(map[string]any{"turn": map[string]string{"id": id}})
				case "turn/interrupt":
					interrupts.Add(1)
				case "turn/steer":
					steers.Add(1)
				case "thread/backgroundTerminals/list":
					close(tasks)
				}
				c.receive(codexMessage{ID: msg.ID, Result: result})
				return nil
			}, p.exited, nil)
			if err := c.deliver(t.Context(), "", "one", nil); err != nil {
				t.Fatal(err)
			}
			<-tasks
			if turn := c.turn(); turn != "" {
				t.Errorf("resurrected %q", turn)
			}
			if err := c.interrupt(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := c.deliver(t.Context(), "", "two", nil); err != nil {
				t.Fatal(err)
			}
			if starts.Load() != 2 || steers.Load() != 0 || interrupts.Load() != 0 || c.turn() != "next" {
				t.Fatalf("starts=%d steers=%d interrupts=%d active=%q", starts.Load(), steers.Load(), interrupts.Load(), c.turn())
			}
		})
	}
}

func TestAssistantEmptyCodexConversationWaitsForFirstMessage(t *testing.T) {
	n := codexTestNode(t)
	fh := withFakeHub(t, n)
	const launcher = "cx_empty_start"
	probeCache.Lock()
	probeCache.at[launcher], probeCache.got[launcher] = time.Now(), proto.LauncherDetail{Agent: "codex"}
	probeCache.Unlock()
	t.Cleanup(func() {
		probeCache.Lock()
		delete(probeCache.at, launcher)
		delete(probeCache.got, launcher)
		probeCache.Unlock()
	})
	cwd := t.TempDir()
	p, c, f := newFakeCodex(t, n, cwd)
	p.launcher = launcher
	p.fingerprint = n.executionFingerprint(launcher, modelExecution{})
	f.results["thread/start"] = map[string]any{"thread": map[string]any{"id": testThread}}
	f.results["turn/start"] = map[string]any{"turn": map[string]any{"id": "first-turn", "status": "inProgress"}}
	if err := c.start(context.Background(), "", cwd, false); err != nil {
		t.Fatal(err)
	}
	n.procs[testThread] = p
	n.state.Put(testThread, sessions.Record{Launcher: launcher, Cwd: cwd, AwaitingFirstMessage: true})
	var contextCalls atomic.Int32
	fh.mu.Lock()
	fh.onContext = func(context.Context) { contextCalls.Add(1) }
	fh.mu.Unlock()
	id, err := n.assistantSend(context.Background(), testThread, cwd, launcher, "", nil, "", "")
	if err != nil || id != testThread {
		t.Fatalf("start: id=%q, error=%v", id, err)
	}
	if turns := f.sent("turn/start"); len(turns) != 0 {
		t.Fatalf("empty creation started %d Codex turns: %s", len(turns), turns[0].Params)
	}
	if contextCalls.Load() != 0 {
		t.Fatal("empty creation requested context")
	}
	if st, _ := n.state.Get(id); !st.AwaitingFirstMessage {
		t.Fatal("empty Codex creation lost its pending first message")
	}
	const message = "The first real message"
	if _, err := n.assistantSend(context.Background(), id, cwd, launcher, message, nil, "", ""); err != nil {
		t.Fatal(err)
	}
	turns := f.sent("turn/start")
	if len(turns) != 1 || len(f.sent("turn/steer")) != 0 || contextCalls.Load() != 1 {
		t.Fatal("the first real message did not start exactly one turn")
	}
	var turn struct {
		Input []struct{ Text string } `json:"input"`
	}
	if err := json.Unmarshal(turns[0].Params, &turn); err != nil {
		t.Fatal(err)
	}
	if len(turn.Input) != 1 || turn.Input[0].Text != message {
		t.Fatalf("first Codex turn should carry only the message: %+v", turn.Input)
	}
	if st, _ := n.state.Get(id); st.AwaitingFirstMessage {
		t.Fatal("delivered Codex message left the conversation waiting for its first input")
	}
}

func TestAssistantEmptyRuntimeStartWaitsForFirstMessage(t *testing.T) {
	for _, restart := range []bool{false, true} {
		name := "same node"
		if restart {
			name = "after node restart"
		}
		t.Run(name, func(t *testing.T) {
			n, hub := runtimeNode(t)
			assistantHub(hub)
			host := dialRuntime(t, n, assistantRuntimeHello())
			const id = "session-empty-start"
			cwd := filepath.Join(n.home, ".persona", "assistant")
			host.mu.Lock()
			host.answer = func(method string, _ json.RawMessage) (any, error) {
				if method == "session.start" {
					return map[string]any{"session": proto.Session{SessionID: id, Cwd: cwd, Status: proto.StatusIdle}}, nil
				}
				return map[string]any{"ok": true}, nil
			}
			host.mu.Unlock()
			if _, err := nodeCall(t, n, "assistant.send", map[string]any{"launcher": "dsh", "cwd": cwd, "text": " \t\n"}); err != nil {
				t.Fatal(err)
			}
			if len(host.got("session.start")) != 1 || len(host.got("session.send")) != 0 {
				t.Fatal("empty runtime creation sent a model message")
			}
			if st, _ := n.state.Get(id); !st.AwaitingFirstMessage {
				t.Fatal("empty runtime creation lost its pending instructions")
			}
			if restart {
				// A new node loads the serialized record from the hub, with no in-memory context.
				previous, _ := n.state.Get(id)
				wire, err := json.Marshal(previous)
				if err != nil {
					t.Fatal(err)
				}
				var restored sessions.Record
				var stored managerstore.NodeSession
				if err := json.Unmarshal(wire, &stored); err != nil {
					t.Fatal(err)
				}
				wire, err = json.Marshal(stored)
				if err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(wire, &restored); err != nil {
					t.Fatal(err)
				}
				next, nextHub := runtimeNode(t)
				next.home = n.home
				next.state.Merge(map[string]sessions.Record{id: restored})
				assistantHub(nextHub)
				n, host = next, dialRuntime(t, next, assistantRuntimeHello())
			}
			var refuse atomic.Bool
			refuse.Store(true)
			host.mu.Lock()
			host.answer = func(method string, _ json.RawMessage) (any, error) {
				if method == "session.send" && refuse.Swap(false) {
					return nil, errors.New("fixture refused input")
				}
				return map[string]any{"ok": true}, nil
			}
			host.mu.Unlock()
			message := map[string]any{"session_id": id, "launcher": "dsh", "text": "The first runtime message"}
			if _, err := nodeCall(t, n, "assistant.send", message); err == nil {
				t.Fatal("the runtime's refusal was ignored")
			}
			if st, _ := n.state.Get(id); !st.AwaitingFirstMessage {
				t.Fatal("a refused first message consumed the runtime instructions")
			}
			if _, err := nodeCall(t, n, "assistant.send", message); err != nil {
				t.Fatal(err)
			}
			sends := host.got("session.send")
			if len(sends) != 2 {
				t.Fatalf("first runtime message: %d send attempts", len(sends))
			}
			var sent struct{ Text, Context string }
			if err := json.Unmarshal(sends[1], &sent); err != nil {
				t.Fatal(err)
			}
			if sent.Text != message["text"] || sent.Context != "" {
				t.Fatalf("first runtime message with no pending notices: %+v", sent)
			}
			if st, _ := n.state.Get(id); st.AwaitingFirstMessage {
				t.Fatal("delivered runtime message kept its pending instructions")
			}
			message["text"] = "The next message"
			if _, err := nodeCall(t, n, "assistant.send", message); err != nil {
				t.Fatal(err)
			}
			sends = host.got("session.send")
			if len(sends) != 3 || strings.Contains(string(sends[2]), "MEMORY.md") || strings.Contains(string(sends[2]), "gated-cli") {
				t.Fatal("unexpected runtime context after delivery of the first message")
			}
		})
	}
}
