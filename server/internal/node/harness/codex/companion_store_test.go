package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// storeFixture is a companion between a node and app-servers it spawns, each of them handed to the test.
type storeFixture struct {
	driver *Runtime
	t      *testing.T
	ctx    context.Context
	node   *rpc.Peer
	events chan runtimeFixtureEvent
	spawns chan spawnedApp
	refuse func(Launch) error // set before the first call: a launch the spawner refuses
}

type spawnedApp struct {
	launch Launch
	app    *appFixture
}

func newStoreFixture(t *testing.T, cfg Config) *storeFixture {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	t.Cleanup(cancel)
	f := &storeFixture{t: t, ctx: ctx, events: make(chan runtimeFixtureEvent, 64), spawns: make(chan spawnedApp, 4)}
	cfg.Clock, cfg.TicketIssuer = clockFixture{}, ticketFixture{}
	cfg.PersonaExecutable = filepath.Join(string(filepath.Separator), "fixture", "personad")
	cfg.Spawner = spawnFixture(func(_ context.Context, launch Launch) (io.ReadWriteCloser, error) {
		if f.refuse != nil {
			if err := f.refuse(launch); err != nil {
				return nil, err
			}
		}
		stream, app := newAppFixture(t)
		f.spawns <- spawnedApp{launch, app}
		return stream, nil
	})
	r := NewRuntime(cfg)
	f.driver = r
	runtimeSide, nodeSide := net.Pipe()
	t.Cleanup(func() { _ = runtimeSide.Close(); _ = nodeSide.Close() })
	f.node = rpc.New("node", nodeSide)
	f.node.OnRequest = func(context.Context, string, json.RawMessage) (any, error) { return map[string]bool{"ok": true}, nil }
	f.node.OnEvent = func(method string, raw json.RawMessage) { f.events <- runtimeFixtureEvent{method, raw} }
	go func() { _ = f.node.Serve(ctx, nodeSide) }()
	go func() { _ = r.Serve(ctx, runtimeSide) }()
	return f
}

// listedRow is a row of a runtime.sessions push with the thread the node reads beside it.
type listedRow struct {
	proto.Session
	CodexThread string
}

// listed waits for a runtime.sessions push with a row matching, and returns that row.
func (f *storeFixture) listed(match func(listedRow) bool) listedRow {
	f.t.Helper()
	for {
		select {
		case e := <-f.events:
			if e.method != "runtime.sessions" {
				continue
			}
			var push struct {
				Sessions []json.RawMessage `json:"sessions"`
			}
			if err := json.Unmarshal(e.raw, &push); err != nil {
				f.t.Fatalf("runtime.sessions: %v", err)
			}
			for _, raw := range push.Sessions {
				var row listedRow
				var thread struct {
					CodexThread string `json:"codex_thread"`
				}
				if json.Unmarshal(raw, &row.Session) != nil || json.Unmarshal(raw, &thread) != nil {
					f.t.Fatalf("row: %s", raw)
				}
				if row.CodexThread = thread.CodexThread; match(row) {
					return row
				}
			}
		case <-f.ctx.Done():
			f.t.Fatal("timed out waiting for a listed session")
			return listedRow{}
		}
	}
}

// call runs a runtime call in the background: its app-servers answer meanwhile.
func (f *storeFixture) call(method string, params any) <-chan proto.Session {
	done := make(chan proto.Session, 1)
	go func() {
		var got struct{ Session proto.Session }
		if err := f.node.Call(f.ctx, method, params, &got); err != nil {
			f.t.Errorf("%s: %v", method, err)
		}
		done <- got.Session
	}()
	return done
}

func (f *storeFixture) spawned() spawnedApp {
	f.t.Helper()
	select {
	case s := <-f.spawns:
		s.app.answer(s.app.receive("initialize"), map[string]any{})
		s.app.receive("initialized")
		return s
	case <-f.ctx.Done():
		f.t.Fatal("no app-server was started")
		return spawnedApp{}
	}
}

func envOf(launch Launch, key string) string {
	for _, kv := range launch.Env {
		if v, ok := strings.CutPrefix(kv, key+"="); ok {
			return v
		}
	}
	return ""
}

func readState(t *testing.T, path string) []stored {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var list []stored
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	return list
}

const storedThread = "01a2316a-c5ce-7572-817f-1a7eefaada3f"

func TestNativeForkKeepsTheSelectedTurnAndPersistsItsChild(t *testing.T) {
	for _, dialect := range []string{"codex"} {
		t.Run(dialect, func(t *testing.T) {
			t.Parallel()
			state := filepath.Join(t.TempDir(), "sessions.json")
			cfg := Config{Dialect: dialect, State: state}
			f := newStoreFixture(t, cfg)
			start := f.call("session.start", map[string]any{"cwd": "/work"})
			parent := f.spawned().app
			reply := nativeItem{ID: "opaque-reply", Type: "agentMessage", Text: "First reply"}
			turns := []nativeTurn{{ID: "turn-one", Status: "completed", Items: []nativeItem{reply}}, {ID: "turn-two", Status: "completed"}}
			parent.answer(parent.receive("thread/start"), map[string]any{"thread": nativeThread{ID: storedThread, Turns: turns}})
			source := <-start
			var history struct{ Items []proto.Item }
			if err := f.node.Call(f.ctx, "session.items", map[string]string{"session_id": source.SessionID}, &history); err != nil || len(history.Items) != 1 {
				t.Fatalf("source history: %+v, %v", history, err)
			}
			type receipt struct {
				ID      string `json:"session_id"`
				Session proto.Session
			}
			result := make(chan receipt, 1)
			go func() {
				var got receipt
				if err := f.node.Call(f.ctx, "session.fork", map[string]string{"session_id": source.SessionID, "at_item_id": history.Items[0].ID}, &got); err != nil {
					t.Errorf("fork: %v", err)
				}
				result <- got
			}()
			child := f.spawned().app
			request := child.receive("thread/fork")
			var p map[string]any
			_ = json.Unmarshal(request.Params, &p)
			if p["lastTurnId"] != "turn-one" || p["beforeTurnId"] != nil || p["threadId"] != storedThread ||
				p["ephemeral"] != false || p["deferGoalContinuation"] != true {
				t.Fatalf("native fork request: %s", request.Params)
			}
			const childThread = "01a2316a-c5ce-7572-817f-1a7eefaada40"
			child.answer(request, map[string]any{"thread": nativeThread{ID: childThread, Turns: turns[:1]}})
			got := <-result
			if got.ID == "" || got.ID != got.Session.SessionID || got.ID == source.SessionID || got.Session.SourceThreadID != childThread {
				t.Fatalf("fork receipt: %+v", got)
			}
			kept := readState(t, state)
			for id, thread := range map[string]string{source.SessionID: storedThread, got.ID: childThread} {
				if !slices.ContainsFunc(kept, func(row stored) bool { return row.Session == id && row.Thread == thread }) {
					t.Fatalf("missing durable mapping %s -> %s in %+v", id, thread, kept)
				}
			}
			restarted := newStoreFixture(t, cfg)
			delivered := make(chan error, 1)
			go func() {
				delivered <- restarted.node.Call(restarted.ctx, "session.send", map[string]string{
					"session_id": got.ID, "text": "Continue the branch", "client_msg_id": "fork-followup"}, nil)
			}()
			resumed := restarted.spawned().app
			request = resumed.receive("thread/resume")
			var thread struct{ ThreadID string }
			if err := json.Unmarshal(request.Params, &thread); err != nil || thread.ThreadID != childThread {
				t.Fatalf("native resume request: %s", request.Params)
			}
			resumed.answer(request, map[string]any{"thread": nativeThread{ID: childThread, Turns: turns[:1]}})
			request = resumed.receive("turn/start")
			if err := json.Unmarshal(request.Params, &thread); err != nil || thread.ThreadID != childThread ||
				!strings.Contains(string(request.Params), "Continue the branch") || !strings.Contains(string(request.Params), "fork-followup") {
				t.Fatalf("native child send request: %s", request.Params)
			}
			resumed.answer(request, map[string]any{"turn": nativeTurn{ID: "child-turn", Status: "inProgress"}})
			if err := <-delivered; err != nil {
				t.Fatal(err)
			}
		})
	}
}

// A session the companion started is the same session, on the same native thread, after the node restarts: listed
// under its id (not as a second, read-only conversation under the thread's), titled, and resumed in the mode, on the
// model and with the effort it ran with.
func TestCompanionSessionKeepsItsIdAndThreadAcrossARestart(t *testing.T) {
	t.Parallel()
	state := filepath.Join(t.TempDir(), "companions", "codex.json")
	cfg := Config{Dialect: "codex", State: state, Profiles: []Profile{{Name: "codex"}, {Name: "codex-relay"}}}
	first := newStoreFixture(t, cfg)
	const prompt = "<persona-context kind=\"conversation-role\">Work here.</persona-context>\n\nFix the duplicated agent rows"
	started := first.call("session.start", map[string]any{"launcher": "codex-relay", "cwd": "/work/workspace", "readonly": true,
		"model": "gpt-fixture", "effort": "high", "prompt": prompt})
	app := first.spawned()
	id := envOf(app.launch, "PERSONA_SESSION_ID")
	if !strings.HasPrefix(id, "codex-") {
		t.Fatalf("session id = %q", id)
	}
	app.app.answer(app.app.receive("thread/start"), map[string]any{"thread": map[string]any{"id": storedThread, "cwd": "/work/workspace"},
		"model": "gpt-fixture", "reasoningEffort": "high"})
	row := first.listed(func(r listedRow) bool { return r.SessionID == id })
	// Kept before anything listed it, with its thread: a restart now finds it.
	if list := readState(t, state); len(list) != 1 || list[0].Session != id || list[0].Thread != storedThread ||
		list[0].Launcher != "codex-relay" || list[0].Mode != proto.ModePlan || list[0].Model != "gpt-fixture" || list[0].Effort != "high" {
		t.Fatalf("state when first listed = %+v", list)
	}
	if row.CodexThread != storedThread || row.Title != "Fix the duplicated agent rows" || row.TitleSource != proto.TitleSourcePrompt {
		t.Fatalf("listed row = %+v (thread %q)", row.Session, row.CodexThread)
	}
	turn := app.app.receive("turn/start")
	app.app.answer(turn, map[string]any{"turn": map[string]string{"id": "turn-1"}})
	if s := <-started; s.SessionID != id {
		t.Fatalf("started %q, want %q", s.SessionID, id)
	}

	for _, resumeBy := range []string{id, storedThread} {
		t.Run("resumed by "+resumeBy, func(t *testing.T) {
			again := newStoreFixture(t, cfg)
			offline := again.listed(func(r listedRow) bool { return r.SessionID == id })
			if offline.Status != proto.StatusOffline || offline.CodexThread != storedThread || offline.Title != row.Title ||
				offline.TitleSource != proto.TitleSourcePrompt || offline.PermissionMode != proto.ModePlan || offline.Launcher != "codex-relay" {
				t.Fatalf("after the restart: %+v (thread %q)", offline.Session, offline.CodexThread)
			}
			resumed := again.call("session.start", map[string]any{"resume_session_id": resumeBy})
			app := again.spawned()
			if envOf(app.launch, "PERSONA_SESSION_ID") != id || app.launch.Profile != "codex-relay" {
				t.Fatalf("resumed as %q on %q", envOf(app.launch, "PERSONA_SESSION_ID"), app.launch.Profile)
			}
			resume := app.app.receive("thread/resume")
			var params map[string]any
			_ = json.Unmarshal(resume.Params, &params)
			if params["threadId"] != storedThread || params["model"] != "gpt-fixture" || params["sandbox"] != "read-only" {
				t.Fatalf("thread/resume = %s", resume.Params)
			}
			app.app.answer(resume, map[string]any{"thread": map[string]any{"id": storedThread, "preview": prompt}, "model": "gpt-fixture"})
			s := <-resumed
			if s.SessionID != id || s.SourceThreadID != storedThread || s.Title != row.Title || s.Effort != "high" || s.StartedAt() != row.StartedAt() {
				t.Fatalf("resumed row = %+v", s)
			}
		})
	}
}

func TestStoredSessionResumesOnSend(t *testing.T) {
	for _, dialect := range []string{"codex"} {
		t.Run(dialect, func(t *testing.T) {
			t.Parallel()
			const id, cwd, model, effort = "kept-session", "/work/project", "fixture-model", "high"
			launcher := dialect + "-relay"
			state := filepath.Join(t.TempDir(), "sessions.json")
			writeState(t, state, stored{Session: id, Thread: storedThread, Launcher: launcher, Cwd: cwd,
				Mode: proto.ModePlan, Model: model, Effort: effort, UpdatedAt: time.Unix(900, 0),
				Turns: &proto.TurnReceipts{Cursor: 7, Foreground: 7, Pending: []proto.TerminalTurn{{Cursor: 7, NativeID: "older"}}}})
			f := newStoreFixture(t, Config{Dialect: dialect, State: state, Profiles: []Profile{{Name: launcher}}})
			f.listed(func(r listedRow) bool {
				return r.SessionID == id && r.Status == proto.StatusOffline && r.CodexThread == storedThread
			})
			msg := map[string]string{"session_id": id, "text": "Continue the conversation", "client_msg_id": "follow-up"}
			delivered := make(chan error, 1)
			go func() { delivered <- f.node.Call(f.ctx, "session.send", msg, nil) }()
			var app spawnedApp
			select {
			case err := <-delivered:
				t.Fatalf("send returned before native resume: %v", err)
			case app = <-f.spawns:
			case <-f.ctx.Done():
				t.Fatal("send neither dispatched nor returned")
			}
			app.app.answer(app.app.receive("initialize"), map[string]any{})
			app.app.receive("initialized")
			if app.launch.Profile != launcher || app.launch.Cwd != cwd || envOf(app.launch, "PERSONA_SESSION_ID") != id {
				t.Fatalf("resume launch = %s in %s for %s", app.launch.Profile, app.launch.Cwd, envOf(app.launch, "PERSONA_SESSION_ID"))
			}
			resume := app.app.receive("thread/resume")
			var p struct {
				ThreadID string
				Cwd      string
				Model    string
				Sandbox  string
				Config   struct {
					Effort string `json:"model_reasoning_effort"`
				}
			}
			if err := json.Unmarshal(resume.Params, &p); err != nil || p.ThreadID != storedThread ||
				p.Cwd != cwd || p.Model != model || p.Config.Effort != effort || p.Sandbox != "read-only" {
				t.Fatalf("thread/resume = %s", resume.Params)
			}
			app.app.answer(resume, map[string]any{"thread": nativeThread{ID: storedThread}})
			turn := app.app.receive("turn/start")
			var input struct {
				ThreadID            string
				ClientUserMessageID string
				Input               []struct{ Text string }
			}
			if err := json.Unmarshal(turn.Params, &input); err != nil || input.ThreadID != storedThread ||
				input.ClientUserMessageID != msg["client_msg_id"] || len(input.Input) != 1 || input.Input[0].Text != msg["text"] {
				t.Fatalf("turn/start = %s", turn.Params)
			}
			app.app.answer(turn, map[string]any{"turn": nativeTurn{ID: "turn-one", Status: "inProgress"}})
			if err := <-delivered; err != nil {
				t.Fatal(err)
			}
			if err := f.node.Call(f.ctx, "session.send", msg, nil); err != nil {
				t.Fatalf("same client message must reuse the native receipt: %v", err)
			}
			got := f.listed(func(r listedRow) bool { return r.SessionID == id && r.Status == proto.StatusWorking })
			if log := got.TurnReceipts(); log == nil || log.Cursor != 7 || log.Foreground != 0 || len(log.Pending) != 1 {
				t.Fatalf("resume lost the previous receipt or inherited its foreground: %+v", log)
			}
			if got.CodexThread != storedThread || got.Launcher != launcher || got.PermissionMode != proto.ModePlan {
				t.Fatalf("resumed row = %+v, thread %s", got.Session, got.CodexThread)
			}
		})
	}
}

// A session the node lists from State has its conversation in its thread: the first read takes it from there, with an
// app-server that does not load the thread, page by page or whole where pages are unknown.
func TestStoredSessionReadsItsConversationFromItsThread(t *testing.T) {
	t.Parallel()
	const dialect = "codex"
	for _, pages := range []string{"paged", "whole"} {
		t.Run(pages, func(t *testing.T) {
			t.Parallel()
			state := filepath.Join(t.TempDir(), dialect+".json")
			writeState(t, state, stored{Session: "kept-session", Thread: storedThread, Launcher: dialect, Cwd: "/work",
				Title: "Fix titles", TitleSource: proto.TitleSourcePrompt, UpdatedAt: time.Unix(900, 0)})
			f := newStoreFixture(t, Config{Dialect: dialect, State: state})
			f.listed(func(r listedRow) bool { return r.SessionID == "kept-session" })
			read := make(chan []proto.Item, 1)
			go func() {
				var page struct{ Items []proto.Item }
				if err := f.node.Call(f.ctx, "session.items", map[string]any{"session_id": "kept-session"}, &page); err != nil {
					t.Errorf("session.items: %v", err)
				}
				read <- page.Items
			}()
			app := f.spawned()
			if envOf(app.launch, "PERSONA_SESSION_TOOL_TICKET") != "" {
				t.Fatalf("a read was given the session's tools: %v", app.launch.Env)
			}
			turns := []map[string]any{{"id": "turn-1", "status": "completed", "items": []map[string]any{
				{"id": "u1", "type": "userMessage", "content": []map[string]any{{"type": "text", "text": "Fix titles"}}},
				{"id": "a1", "type": "agentMessage", "text": "Titles fixed"},
			}}}
			list := app.app.receive("thread/turns/list")
			if pages == "whole" {
				app.app.write(map[string]any{"id": list.ID, "error": map[string]any{"code": -32601, "message": "Method not found"}})
				app.app.answer(app.app.receive("thread/read"), map[string]any{"thread": map[string]any{"id": storedThread, "turns": turns}})
			} else {
				app.app.answer(list, map[string]any{"data": turns})
			}
			items := <-read
			if !slices.ContainsFunc(items, func(it proto.Item) bool { return it.Role == "user" && it.Text == "Fix titles" }) ||
				!slices.ContainsFunc(items, func(it proto.Item) bool { return it.Role == "assistant" && it.Text == "Titles fixed" }) {
				t.Fatalf("items = %+v", items)
			}
		})
	}
}

// A rename names the native thread (thread/name/set), whether or not an app-server runs it, and is the user's title.
func TestRenameNamesTheNativeThread(t *testing.T) {
	t.Parallel()
	state := filepath.Join(t.TempDir(), "codex.json")
	writeState(t, state, stored{Session: "kept-session", Thread: storedThread, Launcher: "codex", Cwd: "/work",
		Title: "Fix titles", TitleSource: proto.TitleSourcePrompt, UpdatedAt: time.Unix(900, 0)})
	f := newStoreFixture(t, Config{Dialect: "codex", State: state})
	f.listed(func(r listedRow) bool { return r.SessionID == "kept-session" })
	done := make(chan error, 1)
	go func() {
		done <- f.node.Call(f.ctx, "session.rename", map[string]any{"session_id": "kept-session", "title": " Agent  identity "}, nil)
	}()
	app := f.spawned()
	set := app.app.receive("thread/name/set")
	if !strings.Contains(string(set.Params), `"threadId":"`+storedThread+`"`) || !strings.Contains(string(set.Params), `"name":"Agent identity"`) {
		t.Fatalf("thread/name/set = %s", set.Params)
	}
	app.app.answer(set, map[string]any{})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	row := f.listed(func(r listedRow) bool { return r.SessionID == "kept-session" && r.Title == "Agent identity" })
	if !row.TitleManual || row.TitleSource != proto.TitleSourceManual {
		t.Fatalf("renamed row = %+v", row.Session)
	}
	if list := readState(t, state); len(list) != 1 || list[0].Title != "Agent identity" || !list[0].TitleManual {
		t.Fatalf("state = %+v", list)
	}
}

// A chat outlives its folder, such as the worktree of a finished task: its history, its name and its archive are in its
// thread, so none of them needs the folder. The spawner refuses a folder that is gone, as the real one does.
func TestAStoredSessionIsReadNamedAndArchivedAfterItsFolderIsGone(t *testing.T) {
	t.Parallel()
	const id = "kept-session"
	gone := filepath.Join(t.TempDir(), "removed-worktree")
	turns := map[string]any{"data": []map[string]any{{"id": "turn-1", "status": "completed", "items": []map[string]any{
		{"id": "u1", "type": "userMessage", "content": []map[string]any{{"type": "text", "text": "Fix titles"}}},
	}}}}
	for _, tc := range []struct {
		method, native string
		params, reply  map[string]any
	}{
		{"session.items", "thread/turns/list", nil, turns},
		{"session.watch", "thread/turns/list", nil, turns},
		{"session.rename", "thread/name/set", map[string]any{"title": "Agent identity"}, nil},
		{"session.archive", "thread/archive", nil, nil},
		{"session.unarchive", "thread/unarchive", nil, nil},
	} {
		t.Run(tc.method, func(t *testing.T) {
			t.Parallel()
			state := filepath.Join(t.TempDir(), "codex.json")
			writeState(t, state, stored{Session: id, Thread: storedThread, Launcher: "codex", Cwd: gone,
				Archived: tc.method == "session.unarchive", UpdatedAt: time.Unix(900, 0)})
			f := newStoreFixture(t, Config{Dialect: "codex", State: state})
			f.refuse = func(launch Launch) error { return harness.CheckWorkdir(launch.Cwd) }
			f.listed(func(r listedRow) bool { return r.SessionID == id && r.Cwd == gone })
			params := map[string]any{"session_id": id}
			maps.Copy(params, tc.params)
			var page struct{ Items []proto.Item }
			done := make(chan error, 1)
			go func() { done <- f.node.Call(f.ctx, tc.method, params, &page) }()
			select {
			case err := <-done:
				t.Fatalf("%s: %v", tc.method, err)
			case app := <-f.spawns:
				app.app.answer(app.app.receive("initialize"), map[string]any{})
				app.app.receive("initialized")
				request := app.app.receive(tc.native)
				if !strings.Contains(string(request.Params), `"threadId":"`+storedThread+`"`) {
					t.Fatalf("%s = %s", tc.native, request.Params)
				}
				app.app.answer(request, tc.reply)
			}
			if err := <-done; err != nil {
				t.Fatalf("%s: %v", tc.method, err)
			}
			kept := readState(t, state)[0]
			switch tc.method {
			case "session.items":
				if len(page.Items) != 1 || page.Items[0].Text != "Fix titles" {
					t.Fatalf("items = %+v", page.Items)
				}
			case "session.rename":
				if kept.Title != "Agent identity" || !kept.TitleManual {
					t.Fatalf("kept title = %q, manual %t", kept.Title, kept.TitleManual)
				}
			case "session.archive", "session.unarchive":
				if kept.Archived != (tc.method == "session.archive") {
					t.Fatalf("kept archived = %t", kept.Archived)
				}
			}
			if kept.Cwd != gone {
				t.Fatalf("the chat's own folder became %q", kept.Cwd)
			}
		})
	}
}

// A thread's own name is its title, of no known provenance: Persona's naming leaves it. Its first message titles a thread
// with none, as the node titles a thread's history.
func TestThreadNameAndFirstMessageTitleTheSession(t *testing.T) {
	t.Parallel()
	var s companionSession
	if !s.promptTitleLocked("Repair the session list\n\nwith care") || s.row.Title != "Repair the session list with care" ||
		s.row.TitleSource != proto.TitleSourcePrompt {
		t.Fatalf("prompt title = %q (%v)", s.row.Title, s.row.TitleSource)
	}
	if !s.nameLocked("Session list repair") || s.row.Title != "Session list repair" || s.row.TitleSource != proto.TitleSourceUnknown {
		t.Fatalf("named = %q (%v)", s.row.Title, s.row.TitleSource)
	}
	s.row.TitleSource, s.row.TitleManual = proto.TitleSourceManual, true
	if s.nameLocked("Session list repair") || !s.row.TitleManual {
		t.Fatal("the name a rename set came back and lost its provenance")
	}
	if s.promptTitleLocked("Another message") {
		t.Fatal("a later message retitled a named session")
	}
}

func TestRunnerInventoryPreservesTheCompleteOrderedFrame(t *testing.T) {
	t.Parallel()
	r := NewRuntime(Config{Clock: clockFixture{}})
	r.Live(t.Context())
	var got bytes.Buffer
	r.attach(rpc.New("fixture", &got))
	check := func(changed *companion, rows []listedSession) {
		t.Helper()
		r.mu.Lock()
		r.publishChangedLocked(changed)
		r.unlockAndSend()
		want, err := json.Marshal(map[string]any{"event": "runtime.sessions", "params": map[string]any{"sessions": rows}})
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got.Bytes(), append(want, '\n')) {
			t.Fatalf("inventory = %s, want %s", got.Bytes(), want)
		}
		got.Reset()
	}
	check(nil, []listedSession{})
	a := &companionSession{ready: true, row: proto.Session{SessionID: "a", SourceThreadID: `"},"other":"<&`}}
	b := &companionSession{ready: true, row: proto.Session{SessionID: "b", Title: "line\n\u2028", IsSubagent: true}}
	r.sessions["b"], r.sessions["a"] = b, a
	r.sessions["starting"] = &companionSession{}
	a.process, b.process = &companion{}, &companion{}
	check(nil, []listedSession{a.listed(), b.listed()})
	a.row.Title = "changed"
	check(a.process, []listedSession{a.listed(), b.listed()})
	delete(r.sessions, "a")
	check(nil, []listedSession{b.listed()})
}

// Only the companion's own sessions name their thread: a spawned thread's row is its parent's subagent.
func TestListedRowsNameTheirThread(t *testing.T) {
	t.Parallel()
	own := companionSession{row: proto.Session{SessionID: "codex-1", SourceThreadID: `"},"other":"<&`, StartedByPersona: true}}
	own.row.SetAliases([]string{"alias"})
	raw, err := json.Marshal(own.listed())
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	var thread string
	if err := json.Unmarshal(fields["codex_thread"], &thread); err != nil || thread != own.row.SourceThreadID {
		t.Fatalf("thread = %q (%v)", thread, err)
	}
	delete(fields, "codex_thread")
	row, err := json.Marshal(own.snapshot())
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]json.RawMessage
	if err := json.Unmarshal(row, &want); err != nil || !reflect.DeepEqual(fields, want) {
		t.Fatalf("listed row = %s, session = %s (%v)", raw, row, err)
	}
	child := companionSession{row: proto.Session{SessionID: "codex-1@child", SourceThreadID: "child", IsSubagent: true}}
	raw, err = json.Marshal(child.listed())
	wantChild, childErr := json.Marshal(child.snapshot())
	if err != nil || childErr != nil || !bytes.Equal(raw, wantChild) {
		t.Fatalf("a subagent's row = %s (%v)", raw, err)
	}
}

// A session not used for longer than the node lists sessions not running is not listed again, and leaves State.
func TestStateDropsSessionsTooOldToList(t *testing.T) {
	t.Parallel()
	state := filepath.Join(t.TempDir(), "codex.json")
	writeState(t, state,
		stored{Session: "recent", Thread: storedThread, Launcher: "codex", UpdatedAt: time.Unix(900, 0)},
		stored{Session: "old", Thread: "01a2316a-0000-7000-8000-000000000000", Launcher: "codex", UpdatedAt: time.Unix(1000, 0).Add(-storedFor - time.Second)})
	r := NewRuntime(Config{Dialect: "codex", State: state, Clock: clockFixture{}})
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sessions["recent"] == nil || r.sessions["old"] != nil {
		t.Fatalf("loaded recent %v, old %v", r.sessions["recent"] != nil, r.sessions["old"] != nil)
	}
	if err := r.saveLocked(); err != nil {
		t.Fatal(err)
	}
	if list := readState(t, state); len(list) != 1 || list[0].Session != "recent" {
		t.Fatalf("state = %+v", list)
	}
}

func writeState(t *testing.T, path string, list ...stored) {
	t.Helper()
	raw, err := json.Marshal(list)
	if err == nil {
		err = os.WriteFile(path, raw, 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// Reading a transferred thread reconstructs its positions without announcing
// every old input as a new turn to the host.
func TestAdoptedTailReadDoesNotStartPastTurns(t *testing.T) {
	f := newStoreFixture(t, Config{Dialect: "codex"})
	const id = "moved-session"
	record, _ := json.Marshal(stored{Session: id, Thread: storedThread, Launcher: "codex"})
	if err := f.driver.Adopt(id, record); err != nil {
		t.Fatal(err)
	}
	f.listed(func(row listedRow) bool { return row.SessionID == id })
	var page struct {
		Items []proto.Item
		To    int `json:"to_seq"`
	}
	done := make(chan error, 1)
	go func() {
		done <- f.node.Call(f.ctx, "session.items", map[string]any{"session_id": id, "limit": 1, "lazy_images": true}, &page)
	}()
	app := f.spawned().app
	app.answer(app.receive("thread/turns/list"), json.RawMessage(`{"data":[
		{"id":"old","items":[{"id":"q","type":"userMessage","content":[{"type":"text","text":"request"}]},
		{"id":"a","type":"agentMessage","text":"answer"}]}]}`))
	if err := <-done; err != nil || len(page.Items) != 1 || page.To != 2 || page.Items[0].ID != "a" || page.Items[0].Seq != 2 || page.Items[0].Text != "answer" {
		t.Fatalf("tail = %+v, %v", page, err)
	}
	// A subsequent notification fences the events from the read on the same connection.
	f.driver.notify("test.barrier", nil)
	for {
		select {
		case e := <-f.events:
			if e.method == proto.EventTurnStarted {
				t.Fatal("reading the tail published a historical turn start")
			}
			if e.method == "test.barrier" {
				return
			}
		case <-f.ctx.Done():
			t.Fatal(f.ctx.Err())
		}
	}
}

func TestResumeSnapshotCannotReopenACompletedTurn(t *testing.T) {
	f := newStoreFixture(t, Config{Dialect: "codex", Profiles: []Profile{{Name: "codex"}}})
	started := f.call("session.resume", map[string]any{"session_id": storedThread, "launcher": "codex"})
	app := f.spawned().app
	resume := app.receive("thread/resume")
	app.event("turn/completed", map[string]any{"threadId": storedThread, "turn": nativeTurn{ID: "done", Status: "completed"}})
	app.answer(resume, map[string]any{"thread": nativeThread{ID: storedThread, Status: "active", Turns: []nativeTurn{{ID: "done", Status: "inProgress"}}}})
	if row := <-started; row.Status == proto.StatusWorking {
		t.Fatal("resume snapshot reopened the completed turn")
	}
}

func TestUnattendedReadOnlyThreadAndTurn(t *testing.T) {
	t.Parallel()
	cfg := Config{Dialect: "codex", State: filepath.Join(t.TempDir(), "state.json"), Profiles: []Profile{{Name: "codex"}}}
	start := map[string]string{"launcher": "codex", "permission_mode": harnesspolicy.ModeReadOnly}
	for _, method := range []string{"thread/start", "thread/resume"} {
		f := newStoreFixture(t, cfg)
		if method == "thread/resume" {
			var refusal *rpc.Error
			err := f.node.Call(f.ctx, "session.resume", map[string]string{"session_id": start["resume_session_id"], "permission_mode": proto.ModeDefault}, nil)
			if !errors.As(err, &refusal) || refusal.Code != proto.CodeModesUnsupported {
				t.Fatalf("resume changed permission: %v", err)
			}
		}
		result := f.call("session.start", start)
		spawn := f.spawned()
		args := spawn.launch.Args
		approval := slices.Index(args, `mcp_servers.persona.default_tools_approval_mode="approve"`)
		if approval < 1 || args[approval-1] != "-c" || approval >= slices.Index(args, "app-server") {
			t.Errorf("%s: Persona MCP would require approval under never", method)
		}
		app := spawn.app
		req := app.receive(method)
		var thread struct{ ApprovalPolicy, Sandbox string }
		if err := json.Unmarshal(req.Params, &thread); err != nil || thread.ApprovalPolicy != "never" || thread.Sandbox != "read-only" {
			t.Errorf("%s: %s (%v)", method, req.Params, err)
		}
		app.answer(req, map[string]any{"thread": map[string]string{"id": storedThread}, "approvalPolicy": "never", "sandbox": map[string]string{"type": "readOnly"}})
		row := <-result
		if row.PermissionMode != harnesspolicy.ModeReadOnly || row.Capabilities.Harness.LauncherSwitchPolicy != "" || *row.Capabilities.Harness.LivePermissionSwitch {
			t.Fatalf("unattended capabilities: %+v", row.Capabilities.Harness)
		}
		var refusal *rpc.Error
		err := f.node.Call(f.ctx, "session.modes", map[string]string{"session_id": row.SessionID, "permission_mode": proto.ModeBypass}, nil)
		if !errors.As(err, &refusal) || refusal.Code != proto.CodeModesUnsupported {
			t.Fatalf("mode change on restricted session: %v", err)
		}
		start = map[string]string{"resume_session_id": row.SessionID}
		done := f.call("session.send", map[string]string{"session_id": row.SessionID, "text": "Inspect SKILL.md"})
		turn := app.receive("turn/start")
		var in struct {
			ApprovalPolicy string
			SandboxPolicy  struct {
				Type          string
				NetworkAccess bool
			}
		}
		if err := json.Unmarshal(turn.Params, &in); err != nil || in.ApprovalPolicy != "never" || in.SandboxPolicy.Type != "readOnly" || in.SandboxPolicy.NetworkAccess {
			t.Errorf("turn/start: %s (%v)", turn.Params, err)
		}
		app.answer(turn, map[string]any{"turn": map[string]string{"id": "turn-1"}})
		<-done
	}
}

func TestUnattendedReadOnlyRequiresNativeConfirmation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	node, app := companionOnFixture(t, ctx, "codex")
	go func() {
		app.answer(app.receive("initialize"), map[string]any{})
		app.receive("initialized")
		app.answer(app.receive("thread/start"), map[string]any{"thread": map[string]string{"id": storedThread}, "approvalPolicy": "never", "sandbox": map[string]string{"type": "workspaceWrite"}})
	}()
	err := node.Call(ctx, "session.start", map[string]string{"launcher": "codex", "permission_mode": harnesspolicy.ModeReadOnly}, nil)
	var refusal *rpc.Error
	if !errors.As(err, &refusal) || refusal.Code != "readonly_unsupported" {
		t.Fatalf("writable thread response: %v", err)
	}
}
