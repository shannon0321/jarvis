package node

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func switchRuntimeFixture(t *testing.T, n *Node, engine string, handle func(string, map[string]any) (any, error)) *runtimeConn {
	t.Helper()
	node, runtime := net.Pipe()
	t.Cleanup(func() {
		_ = node.Close()
		_ = runtime.Close()
	})
	client, server := rpc.New("node", node), rpc.New(engine, runtime)
	h := n.runtimes.add(client)
	h.builtin = engine
	h.hello.Runtime, h.hello.Agent, h.hello.Launcher = engine, engine, engine
	h.hello.Caps.Start, h.hello.Caps.Close, h.hello.Caps.Send = true, true, true
	h.hello.Caps.ToolPreparation.ResumeExisting = true
	if _, err := n.runtimes.hello(h, h.hello, nil); err != nil {
		t.Fatal(err)
	}
	server.OnRequest = func(_ context.Context, method string, raw json.RawMessage) (any, error) {
		var request map[string]any
		if err := json.Unmarshal(raw, &request); err != nil {
			return nil, err
		}
		return handle(method, request)
	}
	go func() { _ = client.Serve(t.Context(), node) }()
	go func() { _ = server.Serve(t.Context(), runtime) }()
	return h
}

func TestRuntimeLauncherSwitchResumesTheSameConversation(t *testing.T) {
	for _, fail := range []bool{false, true} {
		name := "switch"
		if fail {
			name = "restore"
		}
		t.Run(name, func(t *testing.T) {
			n, _ := testNode(t)
			n.runtimes = newRuntimeRegistry()
			n.runtimeHost = &RuntimeHost{reg: n.runtimes, autoCompanions: true}
			id := identity.NewUUID()
			row := proto.Session{SessionID: id, Agent: "codex", Launcher: "codex", Cwd: t.TempDir(),
				StartedByPersona: true, Status: proto.StatusIdle, Capabilities: &proto.SessionCapabilities{
					Harness: &proto.HarnessCapabilities{LauncherSwitchPolicy: proto.LauncherSwitchPolicyResume, EngineHandoffTarget: "claude"},
				}}
			calls := make(chan string, 3)
			h := switchRuntimeFixture(t, n, row.Agent, func(method string, request map[string]any) (any, error) {
				switch method {
				case "session.close":
					if request["session_id"] != id || request["only_idle"] != true {
						t.Errorf("close request = %v", request)
					}
					calls <- method
					return nil, nil
				case "session.resume":
					launcher, _ := request["launcher"].(string)
					calls <- launcher
					if request["resume_session_id"] != id || request["prompt"] != "" {
						t.Errorf("resume request = %v", request)
					}
					if fail && launcher == "codex-relay" {
						return nil, &rpc.Error{Code: "provider_unavailable"}
					}
					resumed := row
					resumed.Launcher = launcher
					return map[string]any{"session": resumed}, nil
				default:
					return nil, &rpc.Error{Code: "unsupported"}
				}
			})
			n.setManaged([]proto.ManagedLauncher{{Name: "codex-relay", Agent: "codex", BaseURL: "https://example.com/v1"}})
			n.runtimes.setSessions(h, []proto.Session{row})
			n.state.Put(id, runtimeSwitchState(row))
			n.putPendingSwitch(id, &proto.PendingSwitch{Launcher: "codex-relay", At: time.Now()})
			target, destination, message, err := n.runtimeSwitch(t.Context(), h, row, "continue", runtimeCallParams{}.checkDestination)
			nextCall := func() string {
				t.Helper()
				select {
				case call := <-calls:
					return call
				default:
					t.Fatalf("missing runtime operation: %v", err)
					return ""
				}
			}
			if first, second := nextCall(), nextCall(); first != "session.close" || second != "codex-relay" {
				t.Fatalf("switch operations = %q, %q", first, second)
			}
			if fail {
				if rpcCode(err) != proto.CodeSwitchFailed {
					t.Fatalf("failed switch = %v", err)
				}
				if got := nextCall(); got != "codex" {
					t.Fatalf("restore launcher = %q", got)
				}
			} else if err != nil || target != h || destination != id || message != "continue" {
				t.Fatalf("switch result = %p, %q, %q, %v", target, destination, message, err)
			}
			if pending := n.pendingSwitch(id); pending != nil {
				t.Fatalf("fulfilled or refused switch remained pending: %+v", pending)
			}
		})
	}
}

func TestIdleStoppedRuntimeSwitchSendsFirstMessageToNewEngine(t *testing.T) {
	n, cwd := testNode(t)
	n.runtimes = newRuntimeRegistry()
	n.runtimeHost = &RuntimeHost{reg: n.runtimes, autoCompanions: true}
	n.setManaged([]proto.ManagedLauncher{{Name: "claude-relay", Agent: "claude", BaseURL: "https://example.com/v1"}})
	row := proto.Session{SessionID: identity.NewUUID(), Agent: "codex", Launcher: "codex", Cwd: cwd,
		StartedByPersona: true, Status: proto.StatusOffline, Capabilities: &proto.SessionCapabilities{
			StopCause: proto.StopIdle,
			Harness:   &proto.HarnessCapabilities{LauncherSwitchPolicy: proto.LauncherSwitchPolicyResume, EngineHandoffTarget: "claude"},
		}}
	type delivery struct {
		engine string
		input  map[string]any
	}
	deliveries := make(chan delivery, 2)
	source := switchRuntimeFixture(t, n, "codex", func(method string, input map[string]any) (any, error) {
		switch method {
		case "session.items":
			return map[string]any{"items": []proto.Item{}}, nil
		case "session.close":
			return nil, nil
		case "session.send":
			deliveries <- delivery{"codex", input}
			return nil, nil
		}
		return nil, &rpc.Error{Code: "unsupported"}
	})
	switchRuntimeFixture(t, n, "claude", func(method string, input map[string]any) (any, error) {
		switch method {
		case "session.start":
			return map[string]any{"session": proto.Session{SessionID: str(input["session_id"]), Agent: "claude",
				Launcher: str(input["launcher"]), Cwd: cwd, StartedByPersona: true, Status: proto.StatusIdle}}, nil
		case "session.send":
			deliveries <- delivery{"claude", input}
			return nil, nil
		}
		return nil, &rpc.Error{Code: "unsupported"}
	})
	n.runtimes.setSessions(source, []proto.Session{row})
	if _, err := request(t, n, "session.modes", map[string]any{"session_id": row.SessionID, "launcher": "claude-relay", "from": "codex"}); err != nil {
		t.Fatal(err)
	}
	const message = "Continue with the selected engine."
	result, err := request(t, n, "session.send", map[string]any{"session_id": row.SessionID, "text": message, "apply_switch": true})
	if err != nil || len(deliveries) != 1 {
		t.Fatalf("first wake sent %d messages: %v", len(deliveries), err)
	}
	got := <-deliveries
	if got.engine != "claude" || got.input["session_id"] != result["session_id"] || got.input["session_id"] == row.SessionID ||
		!strings.HasSuffix(str(got.input["text"]), message) {
		t.Fatalf("first wake reached %s with %v, response %v", got.engine, got.input, result)
	}
}

// Switching a running terminal Agent between Claude Code and Codex with the user's next message (engine_switch.go,
// #5054), against a fake herdr as launcher_switch_test.go does. The handoff's text is engine_handoff.go's: these tests
// look at the block it is carried in and at the user's words after it, not at its wording.

// switchedThread is the Codex thread a switch to Codex starts.
const switchedThread = "01a19a00-0000-7000-8000-000000005054"

// tellTo is the user's message from the chat (apply_switch) to session id.
func tellTo(t *testing.T, n *Node, id, text string) error {
	t.Helper()
	_, err := request(t, n, "session.send", map[string]any{"session_id": id, "text": text, "apply_switch": true})
	return err
}

// writeThread writes Codex thread id's rollout in ~/.codex: its session_meta in cwd, and first as its first message
// when not empty.
func writeThread(t *testing.T, home, id, cwd, first string) {
	t.Helper()
	day := time.Now()
	dir := mkdir(t, filepath.Join(home, ".codex", "sessions", day.Format("2006"), day.Format("01"), day.Format("02")))
	now := time.Now().UTC().Format(time.RFC3339Nano)
	meta, _ := json.Marshal(map[string]any{"timestamp": now, "type": "session_meta", "payload": map[string]any{"id": id, "cwd": cwd,
		"originator": "codex-tui", "source": "cli"}})
	lines := string(meta) + "\n"
	if first != "" {
		user, _ := json.Marshal(map[string]any{"timestamp": now, "type": "event_msg", "payload": map[string]any{"type": "item_completed",
			"item": map[string]any{"type": "UserMessage", "id": "u1", "content": []any{map[string]any{"type": "text", "text": first}}}}})
		lines += string(user) + "\n"
	}
	if err := os.WriteFile(filepath.Join(dir, "rollout-2026-11-12T10-00-00-"+id+".jsonl"), []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
}

// claudeComesUp lists the claude a start types into pane w1:p1 as the session it starts (--session-id or --resume),
// its empty input box on the screen, when up says yes to the typed command.
func claudeComesUp(t *testing.T, f *fakeHerdr, cwd string, up func(typed string) bool) {
	t.Helper()
	plain, ansi := screenFixture(t, "claude-2.1.312-empty-162.txt"), screenFixture(t, "claude-2.1.312-empty-162.ansi")
	comesUpWhen(f, "w1:p1", up)
	f.after(func(c herdrCall) {
		if c.Method != "pane.send_input" || str(c.Params["pane_id"]) != "w1:p1" {
			return
		}
		typed := str(c.Params["text"])
		if !up(typed) {
			return
		}
		id := ""
		if m := sessionIDArg.FindStringSubmatch(typed); m != nil {
			id = m[1]
		} else if i := strings.Index(typed, "--resume "); i >= 0 {
			id = strings.Fields(typed[i+len("--resume "):])[0]
		}
		if id != "" {
			f.setScreens("w1:p1", plain, ansi)
			f.reply("session.snapshot", snapshot(nil, nil, []any{claudeAgent(id, proto.StatusIdle, "w1:p1", "w1:t1", "w1", cwd, "")}, nil))
		}
	})
}

// promptsTo are the texts the fake herdr was asked to prompt pane w1:p1 with.
func promptsTo(f *fakeHerdr) []string {
	var out []string
	for _, c := range f.calls() {
		if c.Method == "agent.prompt" && str(c.Params["target"]) == "w1:p1" {
			out = append(out, str(c.Params["text"]))
		}
	}
	return out
}

// longTurn is finishedTurn with a reply long enough for the transcript to be listed once nothing runs it (an offline
// row: a transcript under 2 KB is a probe's, scanOffline).
func longTurn(cwd string) []string {
	return []string{`{"type":"user","cwd":"` + cwd + `","message":{"role":"user","content":"hi"},"uuid":"u1"}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"` + strings.Repeat("hello ", 500) + `"}]},"uuid":"a1","parentUuid":"u1"}`,
		`{"type":"system","subtype":"turn_duration","uuid":"d1","parentUuid":"a1","durationMs":1000}`}
}

// codexSwitchNode is switchNode after a switch to Codex: Claude Code session sidA (its transcript in ~/proj, its
// record on plain claude) is the conversation's earlier stretch, until an hour ago, and Codex thread sidB runs in pane
// w1:p1 now, Persona's on plain codex, its record naming sidA's stretch. The pane's screen is blank.
func codexSwitchNode(t *testing.T) (n *Node, f *fakeHerdr, home, cwd string, until time.Time) {
	t.Helper()
	n, f, home, cwd, _ = switchNode(t, proto.StatusIdle, longTurn)
	until = time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	n.state.Put(sidB, sessions.Record{Launcher: "codex", Cwd: cwd, StartedAt: until,
		EngineHistory: []proto.EngineLeg{{SessionID: sidA, Agent: "claude", Until: until}}})
	// the Codex stretch's own words: what a switch back hands over (engineHandoff reads them)
	writeRollout(t, home, sidB, cwd, until, until.Add(time.Minute),
		`{"timestamp":"`+until.Add(10*time.Second).Format(time.RFC3339)+`","type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","id":"u1","content":[{"type":"text","text":"make it faster"}]}}}`,
		`{"timestamp":"`+until.Add(20*time.Second).Format(time.RFC3339)+`","type":"event_msg","payload":{"type":"item_completed","item":{"type":"AgentMessage","id":"m1","content":[{"type":"text","text":"Cached the lookup."}]}}}`)
	f.reply("session.snapshot", snapshot(nil, nil, []any{agentOf("codex", sidB, proto.StatusIdle, "w1:p1", "w1:t1", "w1", cwd, "")}, nil))
	f.setScreens("w1:p1", "", "")
	listSessions(t, n)
	f.reset()
	return n, f, home, cwd, until
}

// Picking a launcher of the other engine keeps the switch pending, naming that engine, on the record and the row,
// with nothing done in the terminal; the session's own launcher drops it.
func TestEngineSwitchIsPendingUntilCancelled(t *testing.T) {
	n, f, _, _, persisted := switchNode(t, proto.StatusIdle, nil)
	if err := pick(t, n, map[string]any{"launcher": "cx", "from": "claude", "model": "gpt-6", "effort": "high"}); err != nil {
		t.Fatal(err)
	}
	if got := drove(f); len(got) != 0 {
		t.Fatalf("picking drove the terminal: %q", got)
	}
	ps := rowOf(t, n, sidA).PendingSwitch
	if ps == nil || ps.Launcher != "cx" || ps.Agent != "codex" || ps.Model != "gpt-6" || ps.Effort != "high" || ps.At.IsZero() {
		t.Fatalf("row's pending switch = %+v", ps)
	}
	if puts := persisted(); len(puts) == 0 || puts[len(puts)-1].PendingSwitch == nil || puts[len(puts)-1].PendingSwitch.Agent != "codex" {
		t.Fatalf("the switch was not kept with the record: %+v", puts)
	}
	if err := pick(t, n, map[string]any{"launcher": "claude", "from": "claude"}); err != nil {
		t.Fatal(err)
	}
	if ps := n.pendingSwitch(sidA); ps != nil {
		t.Fatalf("its own launcher left the switch pending: %+v", ps)
	}
	if got := drove(f); len(got) != 0 {
		t.Fatalf("cancelling drove the terminal: %q", got)
	}
}

// What a switch to the other engine is refused for when it is picked, with nothing kept and nothing typed.
func TestEngineSwitchRefusals(t *testing.T) {
	for _, tc := range []struct {
		name       string
		setup      func(t *testing.T, n *Node, f *fakeHerdr, cwd string)
		params     map[string]any
		code       string
		unrecorded bool
	}{
		{"launcher not on this computer", nil, map[string]any{"launcher": "nowhere"}, proto.CodeSwitchLauncherMissing, false},
		{"an assistant conversation", func(t *testing.T, n *Node, f *fakeHerdr, cwd string) {
			n.mu.Lock()
			n.procs[sidA] = &assistantProc{}
			n.mu.Unlock()
		}, map[string]any{"launcher": "cx"}, proto.CodeSwitchUnsupported, false},
		{"a runtime's session", func(t *testing.T, n *Node, f *fakeHerdr, cwd string) {
			if n.runtimes == nil {
				n.runtimes = newRuntimeRegistry()
			}
			n.runtimes.mu.Lock()
			if n.runtimes.known == nil {
				n.runtimes.known = map[string]knownSession{}
			}
			n.runtimes.known[sidA] = knownSession{runtime: "rt", label: "Runtime", at: time.Now()}
			n.runtimes.mu.Unlock()
		}, map[string]any{"launcher": "cx"}, proto.CodeSwitchUnsupported, false},
		{"a session Persona cannot tell the launcher of", nil, map[string]any{"launcher": "cx"}, proto.CodeSwitchUnsupported, true},
		{"a model the Codex launcher would not run", nil, map[string]any{"launcher": "cx", "model": "-rf"}, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n, f, _, cwd, _ := switchNodeWithRecord(t, proto.StatusIdle, nil, !tc.unrecorded)
			if tc.setup != nil {
				tc.setup(t, n, f, cwd)
			}
			f.reset()
			err := pick(t, n, tc.params)
			if tc.code == "" {
				if err == nil || !strings.Contains(err.Error(), "invalid model") {
					t.Fatalf("refused with %v", err)
				}
			} else if code, data := refusalOf(t, err); code != tc.code || data["delivered"] != deliveredNone {
				t.Fatalf("refused with %q (%v), want %q", code, err, tc.code)
			}
			if ps := n.pendingSwitch(sidA); ps != nil {
				t.Errorf("a refused switch was kept: %+v", ps)
			}
			if got := drove(f); len(got) != 0 {
				t.Errorf("a refused switch drove the terminal: %q", got)
			}
		})
	}
}

// A Codex session picking another Codex launcher stays refused (one engine's launchers switch within Claude Code
// only, #5035); picking a Claude Code launcher is a switch to it.
func TestEngineSwitchOfACodexSession(t *testing.T) {
	n, _, _, _, _ := codexSwitchNode(t)
	err := pickFor(t, n, sidB, map[string]any{"launcher": "cx", "from": "codex"})
	if code, _ := refusalOf(t, err); code != proto.CodeSwitchUnsupported {
		t.Fatalf("another Codex launcher: %v", err)
	}
	if err := pickFor(t, n, sidB, map[string]any{"launcher": "claude", "from": "codex"}); err != nil {
		t.Fatal(err)
	}
	if ps := n.pendingSwitch(sidB); ps == nil || ps.Agent != "claude" || ps.Launcher != "claude" {
		t.Fatalf("pending switch = %+v", ps)
	}
}

// pickFor is POST …/modes with params for session id.
func pickFor(t *testing.T, n *Node, id string, params map[string]any) error {
	t.Helper()
	p := map[string]any{"session_id": id}
	for k, v := range params {
		p[k] = v
	}
	_, err := request(t, n, "session.modes", p)
	return err
}

// The list leaves out every session named in another listed row's history, never the row itself, and of two records
// that still name each other the one switched away from last wins; the row shows its first stretch's title unless its
// own is manual.
func TestJoinStretches(t *testing.T) {
	t1 := time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Hour)
	off := proto.StatusOffline
	list := []proto.Session{{SessionID: sidA, Title: "first", Status: off}, {SessionID: sidB, Title: "codex", Status: off},
		{SessionID: sidC, Title: "other", Status: off}}
	chains := map[string][]proto.EngineLeg{
		sidA: {{SessionID: sidA, Agent: "claude", Until: t1}, {SessionID: sidB, Agent: "codex", Until: t2}},
		sidB: {{SessionID: sidA, Agent: "claude", Until: t1}}, // written before the switch back, not cleared since
	}
	hidden := joinStretches(list, chains)
	if !hidden[sidB] || hidden[sidA] || hidden[sidC] {
		t.Fatalf("hidden = %v", hidden)
	}
	if list[0].Title != "first" {
		t.Errorf("the conversation's own first stretch changed its title: %q", list[0].Title)
	}
	list = []proto.Session{{SessionID: sidA, Title: "first", Status: off}, {SessionID: sidB, Title: "codex", Status: off},
		{SessionID: sidC, Title: "mine", TitleManual: true}}
	chains = map[string][]proto.EngineLeg{sidB: {{SessionID: sidA, Agent: "claude", Until: t1}},
		sidC: {{SessionID: sidA, Agent: "claude", Until: t1}}}
	joinStretches(list, chains)
	if list[1].Title != "first" || list[2].Title != "mine" {
		t.Errorf("titles = %q, %q", list[1].Title, list[2].Title)
	}
	// Only a parked row goes (idle, done, offline, cut off, with no pane): not one that runs (a pane, a claude process,
	// working, unknown) or waits for the user (blocked); the row of a switch moving on (starting, a switch to the other
	// engine pending) does.
	switching := &proto.PendingSwitch{Launcher: "cx", Agent: "codex"}
	for _, tc := range []struct {
		name string
		row  proto.Session
		hide bool
	}{
		{"offline", proto.Session{Status: off}, true},
		{"interrupted", proto.Session{Status: proto.StatusInterrupted}, true},
		// the Codex thread an app-server keeps loaded after a switch to Claude Code: a message to it would fork the conversation
		{"loaded on an app-server", proto.Session{Status: proto.StatusDone, SourceKind: "codex_app_server",
			Capabilities: &proto.SessionCapabilities{Read: true, Send: true}}, true},
		{"idle with no pane", proto.Session{Status: proto.StatusIdle}, true},
		{"in a pane", proto.Session{Status: proto.StatusIdle, PaneID: "w1:p2"}, false},
		{"offline, but a pane's", proto.Session{Status: off, PaneID: "w1:p2"}, false},
		{"a claude in another terminal", proto.Session{Status: proto.StatusIdle, SourceKind: proto.SourceClaudeTerminal}, false},
		{"working elsewhere", proto.Session{Status: proto.StatusWorking}, false},
		{"blocked", proto.Session{Status: proto.StatusBlocked}, false},
		{"unknown", proto.Session{Status: proto.StatusUnknown}, false},
		{"quit as the conversation left it", proto.Session{Status: off, UpdatedAt: t1.Add(10 * time.Second)}, true},
		// resumed outside Persona's panes (an external Codex CLI, the Codex App) after the conversation moved on
		{"used since the conversation left it", proto.Session{Status: proto.StatusDone, SourceKind: "codex_history",
			UpdatedAt: t1.Add(10 * time.Minute)}, false},
		{"switching on", proto.Session{Status: proto.StatusIdle, Starting: true, PendingSwitch: switching}, true},
		{"starting", proto.Session{Status: proto.StatusIdle, Starting: true}, false},
	} {
		tc.row.SessionID = sidA
		list := []proto.Session{tc.row, {SessionID: sidB, Status: proto.StatusIdle, PaneID: "w1:p1"}}
		hidden := joinStretches(list, map[string][]proto.EngineLeg{sidB: {{SessionID: sidA, Agent: "claude", Until: t1}}})
		if hidden[sidA] != tc.hide || hidden[sidB] {
			t.Errorf("%s: hidden = %v", tc.name, hidden)
		}
	}
}

// codex-start runs the words in the file's directory (Dir), whatever the directory it is started in, and says so in
// PWD.
func TestCodexStartRunsInItsDirectory(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	dir, tmp := t.TempDir(), t.TempDir()
	want, _ := filepath.EvalSymlinks(dir)
	file, out := filepath.Join(tmp, "start.json"), filepath.Join(tmp, "out")
	b, _ := json.Marshal(codexStartFile{Argv: []string{"OUT=" + out, sh, "-c", `printf '%s|%s' "$(pwd -P)" "$PWD" > "$OUT"`}, Dir: dir})
	if err := os.WriteFile(file, b, 0o600); err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal([]string{file})
	cmd := exec.Command(os.Args[0], "-test.run=^TestCodexStartHelper$")
	cmd.Dir = tmp
	cmd.Env = append(os.Environ(), "PWD="+tmp, "PERSONA_CODEX_START_HELPER=1", "PERSONA_CODEX_START_ARGS="+string(args))
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if real, pwd, _ := strings.Cut(string(got), "|"); real != want || pwd != dir {
		t.Fatalf("ran in %q (PWD %q), want %q (%q)", real, pwd, want, dir)
	}
}

// A switch to the other engine whose connection went away hands on the record of the session it started too (its
// last stretch names the switch's session), as it does its own session's; any other record is not a switch's.
func TestSwitchShareKeepsTheRecordOfTheSessionAnEngineSwitchStarts(t *testing.T) {
	old, _ := testNode(t)
	share := old.switches()
	share.begin(sidA, proto.Session{SessionID: sidA, Starting: true})
	defer share.end(sidA)
	started := sessions.Record{Launcher: "cx", Cwd: "/w", EngineHistory: []proto.EngineLeg{{SessionID: sidA, Agent: "claude", Until: time.Now()}}}
	if !share.writes(switchedThread, started) {
		t.Fatal("the started session's record is not taken for the switch's")
	}
	if share.writes(sidC, sessions.Record{Launcher: "claude", Cwd: "/w"}) {
		t.Error("another session's record is taken for the switch's")
	}
	share.keep(old, switchedThread, started)
	next, _ := testNode(t)
	next.share.Store(share)
	share.receive(next)
	if st, ok := next.state.Get(switchedThread); !ok || len(st.EngineHistory) != 1 || st.EngineHistory[0].SessionID != sidA {
		t.Fatalf("the next Node has %+v (%v)", st, ok)
	}
}

// The model a launcher names for itself goes into the handoff block for the apps to show: the list's placeholder for a
// launcher that names none is not a model, so the block names none then.
func TestLauncherDefaultModelSkipsThePlaceholder(t *testing.T) {
	n, _ := testNode(t)
	launcherCache.Lock()
	oldAt, oldList := launcherCache.at, launcherCache.list
	launcherCache.at = time.Now()
	launcherCache.list = []proto.Launcher{{Name: "codex", Model: "默认", Agent: "codex"}, {Name: "cx", Model: "gpt-6", Agent: "codex"}} // i18n-ignore: the node's own placeholder
	launcherCache.Unlock()
	t.Cleanup(func() {
		launcherCache.Lock()
		launcherCache.at, launcherCache.list = oldAt, oldList
		launcherCache.Unlock()
	})
	if got := n.launcherDefaultModel("codex"); got != "" {
		t.Errorf("the placeholder came back as a model: %q", got)
	}
	if got := n.launcherDefaultModel("cx"); got != "gpt-6" {
		t.Errorf("cx's own model = %q, want gpt-6", got)
	}
	if got := n.launcherDefaultModel("missing"); got != "" {
		t.Errorf("a launcher not in the list named %q", got)
	}
}

// The same for a claude the switch's first prompt was typed to without herdr saying it went (another error than one of
// nothing typed): the earlier session it resumed is not given up for a fresh one with the message again; it takes the
// conversation, as far as the records go.
func TestEngineSwitchStopsWhenTheFirstPromptIsUnconfirmed(t *testing.T) {
	n, f, _, cwd, _ := codexSwitchNode(t)
	n.claudeStart, n.claudeReady = 2*time.Second, 2*time.Second
	n.state.SetPendingSwitch(sidB, &proto.PendingSwitch{Launcher: "claude", Agent: "claude", At: time.Now()})
	quitsOn(f, "w1:p1", sidB, nil, shellPane("w1:p1", "w1:t1", "w1", cwd, sidB))
	claudeComesUp(t, f, cwd, func(string) bool { return true })
	f.handle("agent.prompt", func(map[string]any) any { return herdrFail{Code: "server_error", Message: "the connection went away"} })
	err := tellTo(t, n, sidB, "and now?")
	if code, data := refusalOf(t, err); code != "" || data["delivered"] != deliveredUnknown {
		t.Fatalf("answered %q %v (%v), want delivered unknown", code, data, err)
	}
	if starts := typedStarts(f, "w1:p1"); len(starts) != 1 || !strings.Contains(starts[0], "--resume "+sidA) {
		t.Fatalf("typed %q", starts)
	}
	if prompts := promptsTo(f); len(prompts) != 1 || strings.Count(prompts[0], "and now?") != 1 {
		t.Fatalf("unconfirmed first input: %q", prompts)
	}
	if st, _ := n.state.Get(sidA); len(st.EngineHistory) != 2 || st.EngineHistory[1].SessionID != sidB || st.PendingSwitch != nil {
		t.Errorf("the resumed session's record = %+v", st)
	}
	if st, _ := n.state.Get(sidB); st.EngineHistory != nil || st.PendingSwitch != nil {
		t.Errorf("the Codex thread's record = %+v", st)
	}
}

// A switch does not resume an earlier session the user's Resume is starting right now: a fresh session takes the
// conversation, and the Resume's start is the only one of that session.
func TestEngineSwitchLeavesAnEarlierSessionBeingResumed(t *testing.T) {
	n, f, _, cwd, _ := codexSwitchNode(t)
	n.state.SetPendingSwitch(sidB, &proto.PendingSwitch{Launcher: "claude", Agent: "claude", At: time.Now()})
	quitsOn(f, "w1:p1", sidB, nil, shellPane("w1:p1", "w1:t1", "w1", cwd, sidB))
	claudeComesUp(t, f, cwd, func(string) bool { return true })
	done, ok := n.switches().resuming(sidA) // a Resume of it, between its wait and its start
	if !ok {
		t.Fatal("no Resume could be registered")
	}
	defer done()
	if err := tellTo(t, n, sidB, "and now?"); err != nil {
		t.Fatalf("send: %v", err)
	}
	starts := typedStarts(f, "w1:p1")
	if len(starts) != 1 || !sessionIDArg.MatchString(starts[0]) || strings.Contains(starts[0], "--resume") {
		t.Fatalf("typed %q", starts)
	}
	if got := promptsTo(f); len(got) == 0 || !strings.Contains(got[0], `from="codex" to="claude"`) || strings.Contains(got[0], `resumed="1"`) {
		t.Fatalf("prompts %q", got)
	}
}

// An earlier stretch of a conversation that runs again (resumed by hand in another terminal) is listed as its own row,
// next to the conversation's.
func TestEngineSwitchListsAnEarlierSessionThatRunsAgain(t *testing.T) {
	n, f, _, cwd, _ := codexSwitchNode(t)
	if _, listed := byID(listSessions(t, n))[sidA]; listed {
		t.Fatal("the earlier stretch is listed while it is parked")
	}
	f.reply("session.snapshot", snapshot(nil, nil, []any{agentOf("codex", sidB, proto.StatusIdle, "w1:p1", "w1:t1", "w1", cwd, ""),
		claudeAgent(sidA, proto.StatusIdle, "w1:p2", "w1:t2", "w1", cwd, "")}, nil))
	list := byID(listSessions(t, n))
	if _, listed := list[sidA]; !listed {
		t.Fatal("the earlier stretch, running again, is not listed")
	}
	if _, listed := list[sidB]; !listed {
		t.Fatal("the conversation's row is gone")
	}
}

// codex-start's notes (the agent sandbox not wrapping the start) are never read as it failing: the Codex after them
// has the message.
func TestCodexStartNotesAreNoFailure(t *testing.T) {
	var b strings.Builder
	codexStartNotef(&b, "agent sandbox: %s not wrapped (%s): %s", "codex-start", "off", "why")
	if strings.Contains(b.String(), codexStartError) {
		t.Fatalf("a note reads as codex-start failing: %q", b.String())
	}
}

// codex-start claims its file by renaming it away before it reads it, and a node that withdrew it first leaves it
// nothing: exactly one of them has the message.
func TestCodexStartClaimsItsFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "start.json")
	if err := os.WriteFile(file, []byte(`{"argv":["codex"],"prompt":"hi"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := claimCodexStartFile(file)
	if err != nil || !strings.Contains(string(b), `"hi"`) {
		t.Fatalf("claimed %q, %v", b, err)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("left %v", left)
	}
	if os.Rename(file, file+".withdrawn") == nil {
		t.Error("the node could still withdraw a claimed file")
	}
	if err := os.WriteFile(file, []byte(`{"argv":["codex"],"prompt":"hi"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(file, file+".withdrawn"); err != nil { // the node withdraws it first
		t.Fatal(err)
	}
	if b, err := claimCodexStartFile(file); err == nil {
		t.Fatalf("codex-start claimed a withdrawn file: %q", b)
	}
}

// The handoff a held-back first message left is not put in front of a message once the session got one since (typed
// at the computer, or sent before without its arrival confirmed): it would come twice, or after the conversation went on.
func TestEngineSwitchDropsAHandoffTheSessionWentOnWithout(t *testing.T) {
	n, f, home, cwd := guideNode(t, true)
	at := time.Now().Add(-time.Minute).UTC()
	n.state.Put(sidA, sessions.Record{Launcher: "claude", Cwd: cwd, StartedAt: at,
		PendingHandoff: &sessions.PendingHandoff{Text: "what happened", From: "codex", To: "claude", At: at}})
	appendTranscript(t, home, cwd, sidA, promptLine(cwd, "typed at the computer", 0))
	guidePane(t, f, home, cwd, func(int) string { return "" }, 1)
	if _, err := request(t, n, "session.send", map[string]any{"session_id": sidA, "text": "go on"}); err != nil {
		t.Fatalf("send: %v", err)
	}
	if got := promptsTo(f); len(got) != 1 || got[0] != "go on" {
		t.Fatalf("typed %q", got)
	}
	if st, _ := n.state.Get(sidA); st.PendingHandoff != nil {
		t.Errorf("the handoff still waits: %+v", st.PendingHandoff)
	}
}

// The handoff is cleared only once the message it went with is known to be in: one whose arrival is not confirmed (a
// dialog took it) keeps it, and the next message carries it only while the transcript shows nothing
// since (here it then shows the earlier one: the handoff is dropped, not put in front twice).
func TestEngineSwitchKeepsTheHandoffUntilTheMessageIsIn(t *testing.T) {
	n, f, home, cwd := guideNode(t, false)
	at := time.Now().Add(-time.Minute).UTC()
	h := &sessions.PendingHandoff{Text: "what happened", From: "codex", To: "claude", At: at}
	n.state.Put(sidA, sessions.Record{Launcher: "claude", Cwd: cwd, StartedAt: at, PendingHandoff: h})
	teach := screenFixture(t, "claude-2.1.318-teach-auto-mode-184.txt")
	guidePane(t, f, home, cwd, func(int) string { return teach })
	_, err := request(t, n, "session.send", map[string]any{"session_id": sidA, "text": "go on"})
	if _, data := refusalOf(t, err); data["delivered"] != deliveredUnknown {
		t.Fatalf("answered %v", err)
	}
	if st, _ := n.state.Get(sidA); st.PendingHandoff == nil {
		t.Fatal("the handoff was cleared with a message not known to be in")
	}
	got := promptsTo(f)
	if len(got) == 0 || !strings.HasPrefix(got[0], `<persona-context kind="engine-switch"`) {
		t.Fatalf("typed %q", got)
	}
	// It went in after all: the next message does not carry the handoff again.
	appendTranscript(t, home, cwd, sidA, promptLine(cwd, "go on", 0))
	f.reset()
	empty, emptyANSI := screenFixture(t, "claude-2.1.312-empty-162.txt"), screenFixture(t, "claude-2.1.312-empty-162.ansi")
	f.setScreens("w1:p1", empty, emptyANSI)
	_, _ = request(t, n, "session.send", map[string]any{"session_id": sidA, "text": "and then?"})
	if got := promptsTo(f); len(got) == 0 || got[0] != "and then?" {
		t.Fatalf("typed %q", got)
	}
}

// codex-start tries a claim again that another program holds up for a moment (a scanner on Windows), and gives up on a
// file that is gone.
func TestCodexStartClaimWaitsForABusyFile(t *testing.T) {
	busy := errors.New("the file is in use")
	oldRename, oldRetry := claimRename, claimRetryable
	t.Cleanup(func() { claimRename, claimRetryable = oldRename, oldRetry })
	tries := 0
	claimRename = func(from, to string) error {
		if tries++; tries < 3 {
			return busy
		}
		return os.Rename(from, to)
	}
	claimRetryable = func(err error) bool { return errors.Is(err, busy) }
	file := filepath.Join(t.TempDir(), "start.json")
	if err := os.WriteFile(file, []byte(`{"prompt":"hi"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := claimCodexStartFile(file); err != nil || !strings.Contains(string(b), "hi") || tries != 3 {
		t.Fatalf("claimed %q, %v after %d tries", b, err, tries)
	}
	if _, err := claimCodexStartFile(file); err == nil {
		t.Fatal("claimed a file that is gone")
	}
}

// The user's Resume of an id that is no session's waits for nothing, even with a switch's flight under that name.
func TestResumeTurnOfAnInvalidID(t *testing.T) {
	n, _ := testNode(t)
	n.switches().begin("not a session", proto.Session{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		n.resumeTurn(context.Background(), "not a session")()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the Resume of an invalid id did not return")
	}
}

// A late Codex thread leaves the session switched away from as it is when the user took that one up again meanwhile
// (a switch picked for it since).
func TestTookUpAgain(t *testing.T) {
	n, _, _, _, _ := switchNode(t, proto.StatusIdle, nil)
	left := time.Now().Add(-time.Minute)
	n.state.SetPendingSwitch(sidA, &proto.PendingSwitch{Launcher: "cx", Agent: "codex", At: time.Now()})
	if !n.tookUpAgain(sidA, left) {
		t.Error("a session that runs, with a switch picked since, counts as not taken up")
	}
	n.mu.Lock()
	delete(n.agents, sidA)
	n.mu.Unlock()
	if !n.tookUpAgain(sidA, left) {
		t.Error("a switch picked since does not count")
	}
	n.state.SetPendingSwitch(sidA, &proto.PendingSwitch{Launcher: "cx", Agent: "codex", At: left.Add(-time.Hour)})
	if n.tookUpAgain(sidA, left) {
		t.Error("a switch picked before the session was left counts")
	}
}

// An earlier session resumed elsewhere after the switch was planned (here while a message to it holds its typing lock)
// is looked at again as soon as the switch holds it, before the first Ctrl+C: a fresh session takes the conversation at
// once, without waiting for that lock.
func TestEngineSwitchLooksAgainBeforeTheQuit(t *testing.T) {
	n, f, _, cwd, _ := codexSwitchNode(t)
	unlock := n.typing.lock(sidA) // a message to it going in
	t.Cleanup(unlock)
	n.state.SetPendingSwitch(sidB, &proto.PendingSwitch{Launcher: "claude", Agent: "claude", At: time.Now()})
	// The last look before the quit reads the pane a second time: by then sidA runs in another pane.
	var mu sync.Mutex
	reads := 0
	f.after(func(c herdrCall) {
		if c.Method != "pane.read" || str(c.Params["pane_id"]) != "w1:p1" {
			return
		}
		mu.Lock()
		reads++
		second := reads == 2
		mu.Unlock()
		if second {
			f.reply("session.snapshot", snapshot(nil, nil, []any{agentOf("codex", sidB, proto.StatusIdle, "w1:p1", "w1:t1", "w1", cwd, ""),
				claudeAgent(sidA, proto.StatusIdle, "w1:p2", "w1:t2", "w1", cwd, "")}, nil))
		}
	})
	quitsOn(f, "w1:p1", sidB, nil, shellPane("w1:p1", "w1:t1", "w1", cwd, sidB))
	claudeComesUp(t, f, cwd, func(string) bool { return true })
	sent := make(chan error, 1)
	go func() { sent <- tellTo(t, n, sidB, "and now?") }()
	select {
	case err := <-sent:
		if err != nil {
			t.Fatalf("send: %v", err)
		}
	case <-time.After(40 * time.Second):
		t.Fatal("the switch waited for the earlier session's typing lock")
	}
	if starts := typedStarts(f, "w1:p1"); len(starts) != 1 || !sessionIDArg.MatchString(starts[0]) {
		t.Fatalf("typed %q", starts)
	}
}

// The panel consumes the same descriptors and emits these session.modes requests.
func TestTerminalSwitchReplay(t *testing.T) {
	var replay struct {
		Cases []struct {
			Name   string
			Sample proto.HarnessCapabilities
			Pick   map[string]any
			Input  string
		}
	}
	b, err := os.ReadFile("../../../spec/fixtures/harness-caps/terminal-switch.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &replay); err != nil {
		t.Fatal(err)
	}
	for _, step := range replay.Cases {
		t.Run(step.Name, func(t *testing.T) {
			var n *Node
			var f *fakeHerdr
			var cwd string
			var id, parked string
			files := make(chan codexStartFile, 2)
			if step.Name == "claude" {
				var home string
				n, f, home, cwd, _ = switchNode(t, proto.StatusIdle, nil)
				id, parked = sidA, switchedThread
				n.codices = newCodexRegistry()
				n.codices.scan = func() []codexProcess { return nil }
				n.codices.checked = func() ([]codexProcess, bool) { return nil, true }
				n.configureCodex(proto.CodexConfig{})
				writeThread(t, home, parked, cwd, "Original request")
				n.state.SetEngineHistory(id, []proto.EngineLeg{{SessionID: parked, Agent: "codex", Until: time.Now().UTC()}})
				f.after(func(c herdrCall) {
					if c.Method != "pane.send_input" {
						return
					}
					if match := startFileRE.FindStringSubmatch(str(c.Params["text"])); match != nil {
						raw, err := os.ReadFile(match[1])
						if err != nil {
							t.Error(err)
						}
						var file codexStartFile
						if err := json.Unmarshal(raw, &file); err != nil {
							t.Error(err)
						}
						files <- file
						f.setScreens("w1:p1", cxReady, cxReady)
						f.reply("session.snapshot", snapshot(nil, nil, []any{agentOf("codex", parked, proto.StatusIdle, "w1:p1", "w1:t1", "w1", cwd, "")}, nil))
					}
				})
			} else {
				n, f, _, cwd, _ = codexSwitchNode(t)
				id, parked = sidB, sidA
				claudeComesUp(t, f, cwd, func(string) bool { return true })
			}
			row := rowOf(t, n, id)
			h := row.Capabilities.Harness
			if h.LauncherSwitchPolicy != step.Sample.LauncherSwitchPolicy || h.EngineHandoffTarget != step.Sample.EngineHandoffTarget ||
				h.ModelSwitchPolicy != step.Sample.ModelSwitchPolicy || h.SendWhileBusy != step.Sample.SendWhileBusy {
				t.Errorf("row switch capabilities = %+v", h)
			}
			if err := pickFor(t, n, id, step.Pick); err != nil {
				t.Fatal(err)
			}
			if ps := rowOf(t, n, id).PendingSwitch; ps == nil || ps.Agent != step.Sample.EngineHandoffTarget || len(drove(f)) != 0 {
				t.Fatalf("staged %+v, terminal %v", ps, drove(f))
			}
			quitsOn(f, "w1:p1", id, nil, shellPane("w1:p1", "w1:t1", "w1", cwd, id))
			if err := tellTo(t, n, id, step.Input); err != nil {
				t.Fatal(err)
			}
			messages := promptsTo(f)
			for len(files) > 0 {
				file := <-files
				args := strings.Join(file.Argv, " ")
				if !strings.Contains(args, "resume "+parked) || !strings.Contains(args, "model_reasoning_effort="+str(step.Pick["effort"])) {
					t.Errorf("resume args %q", file.Argv)
				}
				messages = append(messages, file.Prompt)
			}
			if len(messages) != 1 || strings.Count(messages[0], step.Input) != 1 || !strings.HasSuffix(messages[0], step.Input) || !strings.Contains(messages[0], `resumed="1"`) {
				t.Fatalf("delivered %q", messages)
			}
			st, _ := n.state.Get(parked)
			if legs := st.EngineHistory; len(legs) != 2 || legs[0].SessionID != parked || legs[1].SessionID != id || !legs[0].Until.Before(legs[1].Until) || n.pendingSwitch(id) != nil {
				t.Fatalf("history after switch = %+v", legs)
			}
		})
	}
}

func TestTerminalSwitchRechecksTheLauncherBeforeQuit(t *testing.T) {
	n, f, _, _, _ := switchNode(t, proto.StatusIdle, nil)
	if err := pick(t, n, map[string]any{"launcher": "cx", "effort": "ultra"}); err != nil {
		t.Fatal(err)
	}
	if err := pick(t, n, map[string]any{"launcher": "cx", "effort": "imaginary"}); rpcCode(err) != "invalid_argument" {
		t.Fatalf("unsupported start effort: %v", err)
	}
	if ps := n.pendingSwitch(sidA); ps == nil || ps.Effort != "ultra" {
		t.Fatalf("lost prior pick: %+v", ps)
	}
	n.setManaged([]proto.ManagedLauncher{{Name: "cx", Agent: agyAgent, BaseURL: "https://example.com"}})
	err := tell(t, n, "Keep this draft.", true)
	if code, data := refusalOf(t, err); code != proto.CodeSwitchOtherAgent || data["delivered"] != deliveredNone || n.pendingSwitch(sidA) != nil || len(drove(f)) != 0 {
		t.Fatalf("changed launcher: %v, %v, typed %v", err, data, drove(f))
	}
}

func TestTerminalSwitchFailedStartRestoresWithoutInput(t *testing.T) {
	n, f, _, cwd, _ := switchNode(t, proto.StatusIdle, nil)
	if err := pick(t, n, map[string]any{"launcher": "cx", "from": "claude"}); err != nil {
		t.Fatal(err)
	}
	quitsToShell(f, cwd)
	claudeComesUp(t, f, cwd, func(cmd string) bool { return strings.Contains(cmd, "--resume") })
	err := tell(t, n, "Keep this draft.", true)
	if code, data := refusalOf(t, err); code != proto.CodeSwitchFailed || data["delivered"] != deliveredNone {
		t.Fatalf("rollback receipt: %v, %v", err, data)
	}
	starts := typedStarts(f, "w1:p1")
	if len(starts) != 1 || !strings.Contains(starts[0], "--resume "+sidA) || len(promptsTo(f)) != 0 || n.pendingSwitch(sidA) != nil {
		t.Fatalf("rollback: %q prompts %v", starts, promptsTo(f))
	}
}

func TestTerminalSwitchLateThreadKeepsNewerPick(t *testing.T) {
	n, f, home, cwd, _ := switchNode(t, proto.StatusIdle, nil)
	pick := proto.PendingSwitch{Launcher: "cx", Agent: "codex", Effort: "high"}
	plan, err := n.planEngineSwitch(t.Context(), sidA, pick)
	if err != nil {
		t.Fatal(err)
	}
	left := time.Now()
	c := &engineCarry{id: sidA, plan: plan, ps: pick, legs: []proto.EngineLeg{{SessionID: sidA, Agent: "claude", Until: left}}}
	n.mu.Lock()
	delete(n.agents, sidA)
	n.mu.Unlock()
	n.state.SetPendingSwitch(sidA, &proto.PendingSwitch{Launcher: "work", At: left.Add(time.Second)})
	f.reply("pane.process_info", map[string]any{"process_info": map[string]any{"foreground_processes": []any{map[string]any{"pid": 1, "name": "codex", "argv0": "codex"}}}})
	const prompt = "Finish the sample."
	writeThread(t, home, switchedThread, cwd, prompt)
	old := lateCodexWait
	lateCodexWait = time.Second
	t.Cleanup(func() { lateCodexWait = old })
	_, err = n.unconfirmedSwitch(t.Context(), c, "", prompt, unconfirmedStart(context.DeadlineExceeded))
	if _, data := refusalOf(t, err); data["delivered"] != deliveredUnknown {
		t.Fatalf("uncertain receipt %v", data)
	}
	n.firstWait.Wait()
	st, _ := n.state.Get(switchedThread)
	ps := n.pendingSwitch(sidA)
	if len(st.EngineHistory) != 1 || st.EngineHistory[0].SessionID != sidA || st.ModelEffort != "high" || ps == nil || ps.Launcher != "work" || len(drove(f)) != 0 {
		t.Fatalf("late thread: history %+v, newer pick %+v, typed %v", st.EngineHistory, ps, drove(f))
	}
}
