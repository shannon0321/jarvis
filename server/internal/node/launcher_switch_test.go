package node

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Switching a running Claude Code Agent to another launcher with the user's next message (launcher_switch.go, #5035).

// withLoginShellConfigDir makes the login shell answer dir as its $CLAUDE_CONFIG_DIR ("" for none; ok false: the
// shell did not answer), without running one.
func withLoginShellConfigDir(t *testing.T, dir string, ok bool) {
	t.Helper()
	old := loginShellConfigDir
	loginShellConfigDir = func(context.Context) (string, bool) { return dir, ok }
	t.Cleanup(func() { loginShellConfigDir = old })
}

// finishedTurn is a transcript whose last turn ended an hour ago: an idle agent with nothing in the background.
func finishedTurn(cwd string) []string {
	return []string{`{"type":"user","cwd":"` + cwd + `","message":{"role":"user","content":"hi"},"uuid":"u1"}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"hello"}]},"uuid":"a1","parentUuid":"u1"}`,
		`{"type":"system","subtype":"turn_duration","uuid":"d1","parentUuid":"a1","durationMs":1000}`}
}

func keepModelProbe(t *testing.T, n *Node, name, model string, err error) {
	t.Helper()
	args := []string{"--model", model}
	key := keptProbeKey(n.home, name, args)
	stamp, _ := shellStamp(n.home, name)
	profileProbes.Lock()
	profileProbes.got[key] = profileProbe{at: time.Now(), stamp: stamp, probe: Probe{Agent: "claude", Args: args}, err: err}
	profileProbes.Unlock()
	t.Cleanup(func() {
		profileProbes.Lock()
		delete(profileProbes.got, key)
		profileProbes.Unlock()
	})
}

// knownProbes keeps a start from running a login shell to look at launchers it does not know.
func knownProbes(t *testing.T, names ...string) {
	t.Helper()
	probeCache.Lock()
	for _, name := range names {
		probeCache.at[name], probeCache.got[name] = time.Now(), proto.LauncherDetail{Agent: "claude"}
	}
	probeCache.Unlock()
	t.Cleanup(func() {
		probeCache.Lock()
		for _, name := range names {
			delete(probeCache.at, name)
			delete(probeCache.got, name)
		}
		probeCache.Unlock()
	})
}

// switchNode is a node with Claude session sidA in herdr pane w1:p1 with status (Persona started it on plain claude in
// ~/proj, its transcript in ~/.claude: finishedTurn when transcript is nil), the managed launchers work (a gateway
// running Claude Code on its own model), bare (one that names no model), cx (Codex) and elsewhere (another Claude
// profile), no shell launchers, a login shell with no $CLAUDE_CONFIG_DIR and an empty input box on the pane. persisted
// collects what the record writes through.
func switchNode(t *testing.T, status string, transcript func(cwd string) []string) (n *Node, f *fakeHerdr, home, cwd string, persisted func() []sessions.Record) {
	t.Helper()
	return switchNodeWithRecord(t, status, transcript, true)
}

func switchNodeWithRecord(t *testing.T, status string, transcript func(cwd string) []string, recorded bool) (n *Node, f *fakeHerdr, home, cwd string, persisted func() []sessions.Record) {
	t.Helper()
	n, f, home = herdrNode(t)
	withLoginShellConfigDir(t, "", true)
	withShellLaunchers(t, "claude")
	cwd = mkdir(t, filepath.Join(home, "proj"))
	if transcript == nil {
		transcript = finishedTurn
	}
	writeTranscript(t, home, cwd, sidA, time.Now().Add(-time.Hour), transcript(cwd)...)
	var mu sync.Mutex
	var puts []sessions.Record
	n.state.SetPersistence(func(id string, v sessions.Record) {
		if id == sidA {
			mu.Lock()
			puts = append(puts, v)
			mu.Unlock()
		}
	})
	if recorded {
		n.state.Put(sidA, sessions.Record{Launcher: "claude", Cwd: cwd, StartedAt: time.Now().Add(-2 * time.Hour).UTC()})
	}
	knownProbes(t, "work", "bare", "elsewhere")
	n.setManaged([]proto.ManagedLauncher{
		{Name: "work", BaseURL: "https://gateway.example.com", Model: "glm-5"},
		{Name: "bare", BaseURL: "https://bare.example.com"},
		{Name: "cx", Agent: "codex", BaseURL: "https://codex.example.com"},
		{Name: "elsewhere", BaseURL: "https://gateway.example.com", Model: "glm-5", Env: "CLAUDE_CONFIG_DIR=" + filepath.Join(home, ".claude-work")},
	})
	f.reply("session.snapshot", snapshot(nil, nil, []any{claudeAgent(sidA, status, "w1:p1", "w1:t1", "w1", cwd, "")}, nil))
	f.reply("pane.process_info", map[string]any{"process_info": map[string]any{"foreground_processes": []any{
		map[string]any{"pid": 1, "name": "zsh", "argv0": "-zsh"}}}})
	f.setScreens("w1:p1", screenFixture(t, "claude-2.1.312-empty-162.txt"), screenFixture(t, "claude-2.1.312-empty-162.ansi"))
	listSessions(t, n)
	// Persona started it: the refresh gives herdr its resume command in the background, once (backfillResume).
	if recorded {
		waitCalls(t, f, "pane.report_agent_session", 1)
	}
	f.reset()
	return n, f, home, cwd, func() []sessions.Record {
		mu.Lock()
		defer mu.Unlock()
		return append([]sessions.Record(nil), puts...)
	}
}

// pick is POST …/modes with params for sidA.
func pick(t *testing.T, n *Node, params map[string]any) error {
	t.Helper()
	p := map[string]any{"session_id": sidA}
	for k, v := range params {
		p[k] = v
	}
	_, err := request(t, n, "session.modes", p)
	return err
}

// tell is the user's message from the chat (apply_switch) to sidA; others false is any other sender's.
func tell(t *testing.T, n *Node, text string, user bool) error {
	t.Helper()
	p := map[string]any{"session_id": sidA, "text": text}
	if user {
		p["apply_switch"] = true
	}
	_, err := request(t, n, "session.send", p)
	return err
}

// rowOf is session id's row in a fresh list.
func rowOf(t *testing.T, n *Node, id string) proto.Session {
	t.Helper()
	for _, s := range listSessions(t, n) {
		if s.SessionID == id {
			return s
		}
	}
	t.Fatalf("%s is not listed", id)
	return proto.Session{}
}

// typedStarts are the commands starts typed into pane, in order.
func typedStarts(f *fakeHerdr, pane string) []string {
	var out []string
	for _, c := range f.calls() {
		if c.Method == "pane.send_input" && str(c.Params["pane_id"]) == pane {
			out = append(out, str(c.Params["text"]))
		}
	}
	return out
}

// drove is what a test that expects the terminal untouched finds pressed or typed there.
func drove(f *fakeHerdr) []string {
	return f.trace("pane.send_keys", "pane.send_input", "pane.send_text", "agent.prompt")
}

// comesUpWhen makes the claude a start types into pane come up (agent.get names it) only for a typed command up says
// yes to, so a start of another launcher waits in vain.
func comesUpWhen(f *fakeHerdr, pane string, up func(typed string) bool) {
	var mu sync.Mutex
	ok := false
	f.after(func(c herdrCall) {
		if c.Method == "pane.send_input" && str(c.Params["pane_id"]) == pane {
			mu.Lock()
			ok = up(str(c.Params["text"]))
			mu.Unlock()
		}
	})
	f.handle("agent.get", func(map[string]any) any {
		mu.Lock()
		defer mu.Unlock()
		if !ok {
			return map[string]any{"agent": nil}
		}
		return map[string]any{"agent": map[string]any{"agent": "claude", "agent_status": proto.StatusIdle, "pane_id": pane,
			"tab_id": "w1:t1", "workspace_id": "w1"}}
	})
}

// quitsToShell makes the agent leave pane w1:p1 for its shell in dir after two Ctrl+C.
func quitsToShell(f *fakeHerdr, dir string) {
	quitsOn(f, "w1:p1", sidA, nil, shellPane("w1:p1", "w1:t1", "w1", dir, sidA))
}

// Picking another launcher keeps it as the session's pending switch, in the record (persisted) and on its row, and
// touches nothing in the terminal; a new pick replaces it, and the session's own launcher drops it.
func TestLauncherSwitchIsPendingUntilCancelled(t *testing.T) {
	n, f, _, _, persisted := switchNode(t, proto.StatusIdle, nil)
	if err := pick(t, n, map[string]any{"launcher": "work", "from": "claude", "model": "opus", "effort": "high"}); err != nil {
		t.Fatal(err)
	}
	if got := drove(f); len(got) != 0 {
		t.Fatalf("picking a launcher drove the terminal: %q", got)
	}
	row := rowOf(t, n, sidA)
	if ps := row.PendingSwitch; ps == nil || ps.Launcher != "work" || ps.Model != "opus" || ps.Effort != "high" || ps.At.IsZero() {
		t.Fatalf("row's pending switch = %+v", ps)
	}
	if row.Launcher != "claude" {
		t.Errorf("row's launcher = %q before the switch ran", row.Launcher)
	}
	if puts := persisted(); len(puts) == 0 || puts[len(puts)-1].PendingSwitch == nil || puts[len(puts)-1].PendingSwitch.Launcher != "work" {
		t.Fatalf("the switch was not kept with the record: %+v", puts)
	}
	if err := pick(t, n, map[string]any{"launcher": "work", "from": "claude"}); err != nil {
		t.Fatal(err)
	}
	if ps := n.pendingSwitch(sidA); ps == nil || ps.Model != "" || ps.Effort != "" {
		t.Fatalf("a new pick did not replace the old one: %+v", ps)
	}
	if err := pick(t, n, map[string]any{"launcher": "claude", "from": "claude"}); err != nil {
		t.Fatal(err)
	}
	if ps := n.pendingSwitch(sidA); ps != nil {
		t.Fatalf("its own launcher left the switch pending: %+v", ps)
	}
	if rowOf(t, n, sidA).PendingSwitch != nil {
		t.Error("the row still shows the cancelled switch")
	}
	if puts := persisted(); puts[len(puts)-1].PendingSwitch != nil {
		t.Errorf("the cancel was not written through: %+v", puts[len(puts)-1])
	}
	if got := drove(f); len(got) != 0 {
		t.Fatalf("cancelling drove the terminal: %q", got)
	}
}

// A pick or a cancel made against a launcher the session no longer runs on (from) is stale: nothing is recorded. A
// permission mode that does not go through takes the switch it came with back.
func TestLauncherSwitchPickPreconditions(t *testing.T) {
	n, _, _, _, _ := switchNode(t, proto.StatusIdle, nil)
	for _, params := range []map[string]any{
		{"launcher": "work", "from": "elsewhere"},
		{"launcher": "claude", "from": "work"},
	} {
		err := pick(t, n, params)
		if code, _ := refusalOf(t, err); code != proto.CodeSwitchStale {
			t.Errorf("%v: %v", params, err)
		}
	}
	if ps := n.pendingSwitch(sidA); ps != nil {
		t.Fatalf("a stale pick was recorded: %+v", ps)
	}
	// while a switch is carried out (the session listed as starting), a pick or a cancel is refused at once, not held
	// for the minutes it takes
	n.switches().begin(sidA, proto.Session{SessionID: sidA, Starting: true})
	if code, _ := refusalOf(t, pick(t, n, map[string]any{"launcher": "claude", "from": "claude"})); code != proto.CodeSwitchStale {
		t.Errorf("a cancel during a switch: %q", code)
	}
	n.switches().end(sidA)
	// nor while the message carrying it out still runs its checks, before the session is listed as starting
	done := n.markSwitching(sidA)
	if code, _ := refusalOf(t, pick(t, n, map[string]any{"launcher": "work", "from": "claude"})); code != proto.CodeSwitchStale {
		t.Errorf("a pick during a switch's checks: %q", code)
	}
	done()
	if err := pick(t, n, map[string]any{"launcher": "work", "from": "claude", "model": "opus"}); err != nil {
		t.Fatal(err)
	}
	err := pick(t, n, map[string]any{"launcher": "work", "from": "claude", "model": "sonnet", "permission_mode": "sideways"})
	if err == nil || !strings.Contains(err.Error(), "sideways") {
		t.Fatalf("a bad permission mode: %v", err)
	}
	if ps := n.pendingSwitch(sidA); ps == nil || ps.Launcher != "work" || ps.Model != "opus" {
		t.Fatalf("the switch before the failed request is not back: %+v", ps)
	}
}

// A session Persona did not start gets no record for a switch (a record means Persona started it): one whose launcher
// its process's environment names waits in memory and shows on its row; one whose launcher cannot be told is refused,
// since it could not be brought back on it.
func TestLauncherSwitchOfAnUnrecordedSession(t *testing.T) {
	n, _, _, _, _ := switchNodeWithRecord(t, proto.StatusIdle, nil, false)
	err := pick(t, n, map[string]any{"launcher": "work"})
	if code, _ := refusalOf(t, err); code != proto.CodeSwitchUnsupported {
		t.Fatalf("a launcher nothing names: %v", err)
	}

	inferredAs(t, n, "gw")
	if err := pick(t, n, map[string]any{"launcher": "work", "from": "gw"}); err != nil {
		t.Fatal(err)
	}
	if _, recorded := n.state.Get(sidA); recorded {
		t.Fatal("a switch made a record for a session Persona did not start")
	}
	if ps := rowOf(t, n, sidA).PendingSwitch; ps == nil || ps.Launcher != "work" {
		t.Fatalf("row's pending switch = %+v", ps)
	}
	if err := pick(t, n, map[string]any{"launcher": "gw", "from": "gw"}); err != nil {
		t.Fatal(err)
	}
	if n.pendingSwitch(sidA) != nil {
		t.Error("its own launcher left the switch pending")
	}
}

// inferredAs makes sidA's claude one whose environment names launcher name (inferLauncher): a shell launcher of a
// gateway that is a managed provider too, so its checks run no shell.
func inferredAs(t *testing.T, n *Node, name string) {
	t.Helper()
	const url = "https://own.example.com"
	launcherCache.Lock()
	oldAt, oldList := launcherCache.at, launcherCache.list
	launcherCache.at, launcherCache.list = time.Now(), []proto.Launcher{{Name: name, BaseURL: url}}
	launcherCache.Unlock()
	t.Cleanup(func() {
		launcherCache.Lock()
		launcherCache.at, launcherCache.list = oldAt, oldList
		launcherCache.Unlock()
	})
	knownProbes(t, name)
	n.managed.mu.Lock()
	n.managed.byID[name] = proto.ManagedLauncher{Name: name, BaseURL: url, Model: "own-model"}
	n.managed.mu.Unlock()
	n.cdirs = &claudeDirs{byPID: map[int]string{}, bySession: map[string]procEnv{sidA: {BaseURL: url}}, scanned: time.Now(),
		scan: func() map[int]procEnv { return nil }}
}

// What a switch is refused for when it is picked, with nothing kept and nothing typed.
func TestLauncherSwitchRefusals(t *testing.T) {
	for _, tc := range []struct {
		name   string
		setup  func(t *testing.T, n *Node, f *fakeHerdr, home, cwd string)
		params map[string]any
		code   string
	}{
		{"launcher not on this computer", nil, map[string]any{"launcher": "nowhere"}, proto.CodeSwitchLauncherMissing},
		// a Codex launcher is a switch to the other engine (engine_switch.go, #5054); a compatible CLI's is not
		{"launcher of another agent", func(t *testing.T, n *Node, f *fakeHerdr, home, cwd string) {
			withShellLaunchers(t, "claude", agyAgent)
		}, map[string]any{"launcher": agyAgent}, proto.CodeSwitchOtherAgent},
		{"another config directory", nil, map[string]any{"launcher": "elsewhere"}, proto.CodeSwitchConfigDir},
		{"the shell's own config directory is another", func(t *testing.T, n *Node, f *fakeHerdr, home, cwd string) {
			withLoginShellConfigDir(t, filepath.Join(home, ".claude-team"), true)
		}, map[string]any{"launcher": "work"}, proto.CodeSwitchConfigDir},
		{"no default model to be seen", nil, map[string]any{"launcher": "bare"}, proto.CodeSwitchPickModel},
		{"a locked model", func(t *testing.T, n *Node, f *fakeHerdr, home, cwd string) {
			withShellLaunchers(t, "fixed")
			knownProbes(t, "fixed")
			keepModelProbe(t, n, "fixed", "opus", fmt.Errorf("fixed passes its own --model"))
		}, map[string]any{"launcher": "fixed", "model": "opus"}, proto.CodeSwitchModelLocked},
		{"a Codex agent", func(t *testing.T, n *Node, f *fakeHerdr, home, cwd string) {
			f.reply("session.snapshot", snapshot(nil, nil, []any{agentOf("codex", sidA, proto.StatusIdle, "w1:p1", "w1:t1", "w1", cwd, "")}, nil))
			listSessions(t, n)
		}, map[string]any{"launcher": "work"}, proto.CodeSwitchUnsupported},
		{"an assistant conversation", func(t *testing.T, n *Node, f *fakeHerdr, home, cwd string) {
			n.mu.Lock()
			n.procs[sidA] = &assistantProc{}
			n.mu.Unlock()
		}, map[string]any{"launcher": "work"}, proto.CodeSwitchUnsupported},
		{"a folder that is not the conversation's", func(t *testing.T, n *Node, f *fakeHerdr, home, cwd string) {
			// the transcript is in ~/proj's project folder, and nothing names ~/proj
			other := mkdir(t, filepath.Join(home, "other"))
			n.state.Put(sidA, sessions.Record{Launcher: "claude", Cwd: other})
			f.reply("session.snapshot", snapshot(nil, nil, []any{claudeAgent(sidA, proto.StatusIdle, "w1:p1", "w1:t1", "w1", other, "")}, nil))
			listSessions(t, n)
		}, map[string]any{"launcher": "work"}, proto.CodeSwitchUnsupported},
		{"not running", func(t *testing.T, n *Node, f *fakeHerdr, home, cwd string) {
			f.reply("session.snapshot", snapshot(nil, nil, nil, nil))
			listSessions(t, n)
		}, map[string]any{"launcher": "work"}, proto.CodeModesNotRunning},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transcript := finishedTurn
			if strings.Contains(tc.name, "folder") { // its lines name another folder than the one it is filed under
				transcript = func(cwd string) []string { return finishedTurn(filepath.Join(filepath.Dir(cwd), "other")) }
			}
			n, f, home, cwd, _ := switchNode(t, proto.StatusIdle, transcript)
			if tc.setup != nil {
				tc.setup(t, n, f, home, cwd)
			}
			f.reset()
			err := pick(t, n, tc.params)
			if code, data := refusalOf(t, err); code != tc.code || data["delivered"] != deliveredNone {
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

// A launcher whose config directory cannot be told (the login shell did not answer) is let through: a resume that
// finds no conversation fails the start, and the switch rolls back. So is a profile whose directory shares the
// conversation (projects/ through a symlink).
func TestLauncherSwitchConfigDirsLetThrough(t *testing.T) {
	n, _, home, _, _ := switchNode(t, proto.StatusIdle, nil)
	withLoginShellConfigDir(t, "", false)
	if dir, known := n.launcherClaudeDir(t.Context(), "work"); known {
		t.Errorf("a login shell that did not answer told %q", dir)
	}
	if err := pick(t, n, map[string]any{"launcher": "work"}); err != nil {
		t.Fatalf("a directory that cannot be told: %v", err)
	}
	withLoginShellConfigDir(t, "", true)
	if err := os.MkdirAll(filepath.Join(home, ".claude-work"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, ".claude", "projects"), filepath.Join(home, ".claude-work", "projects")); err != nil {
		t.Fatal(err)
	}
	if err := pick(t, n, map[string]any{"launcher": "elsewhere"}); err != nil {
		t.Fatal(err)
	}
	if ps := n.pendingSwitch(sidA); ps == nil || ps.Launcher != "elsewhere" {
		t.Fatalf("pending switch = %+v", ps)
	}
}

// A check that fails when the message comes (the launcher went meanwhile) drops the switch and refuses the message
// with nothing typed, as a refusal of the switch the client keeps the words for.
func TestLauncherSwitchRefusedWhenTheMessageComes(t *testing.T) {
	n, f, _, _, _ := switchNode(t, proto.StatusIdle, nil)
	n.state.SetPendingSwitch(sidA, &proto.PendingSwitch{Launcher: "gone", At: time.Now()})
	err := tell(t, n, "hello", true)
	if code, data := refusalOf(t, err); code != proto.CodeSwitchLauncherMissing || data["delivered"] != deliveredNone {
		t.Fatalf("refused with %q (%v)", code, err)
	}
	if got := drove(f); len(got) != 0 {
		t.Errorf("drove the terminal: %q", got)
	}
	if n.pendingSwitch(sidA) != nil {
		t.Error("a refused switch still waits, for every message after")
	}
}

// The last look before the first Ctrl+C: a draft that came into the box while the checks ran refuses the message as
// any draft does, with nothing pressed, and the switch waits.
func TestLauncherSwitchLooksAgainBeforeTheQuit(t *testing.T) {
	n, f, _, _, _ := switchNode(t, proto.StatusIdle, nil)
	n.state.SetPendingSwitch(sidA, &proto.PendingSwitch{Launcher: "work", Model: "opus", At: time.Now()})
	f.reset()
	empty, typed := screenFixture(t, "claude-2.1.312-empty-162.ansi"), screenFixture(t, "claude-2.1.312-typed-162.ansi")
	var mu sync.Mutex
	reads := 0
	f.after(func(c herdrCall) {
		if c.Method == "pane.read" && c.Params["format"] == "ansi" {
			mu.Lock()
			if reads++; reads == 1 { // the send's own look found the box empty; someone typed at the computer since
				f.setScreens("w1:p1", screenFixture(t, "claude-2.1.312-typed-162.txt"), typed)
			}
			mu.Unlock()
		}
	})
	f.setScreens("w1:p1", screenFixture(t, "claude-2.1.312-empty-162.txt"), empty)
	err := tell(t, n, "hello", true)
	if code, _ := refusalOf(t, err); code != "input_draft" {
		t.Fatalf("refused with %q (%v)", code, err)
	}
	if got := drove(f); len(got) != 0 {
		t.Errorf("drove the terminal: %q", got)
	}
	if ps := n.pendingSwitch(sidA); ps == nil {
		t.Error("the switch no longer waits")
	}
}

// From the first Ctrl+C on the switch runs on its own clock: a caller that goes away then (a hub redeploy ends the
// connection) does not leave the agent quit and not started again.
func TestLauncherSwitchOutlivesItsCaller(t *testing.T) {
	n, f, _, cwd, _ := switchNode(t, proto.StatusIdle, nil)
	n.state.SetPendingSwitch(sidA, &proto.PendingSwitch{Launcher: "work", Model: "opus", At: time.Now()})
	f.reset()
	quitsToShell(f, cwd)
	comesUpWhen(f, "w1:p1", func(string) bool { return true })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.after(func(c herdrCall) {
		if c.Method == "pane.send_keys" {
			cancel()
		}
	})
	b, _ := json.Marshal(map[string]any{"session_id": sidA, "text": "hello", "apply_switch": true})
	_, _ = n.handle(ctx, "session.send", b)
	if starts := typedStarts(f, "w1:p1"); len(starts) != 1 || !strings.Contains(starts[0], " launch work ") {
		t.Fatalf("typed %q", starts)
	}
	if st, _ := n.state.Get(sidA); st.Launcher != "work" {
		t.Errorf("record = %+v", st)
	}
}

// The session's own launcher with a model drops a switch that waits and switches the model as without a launcher
// (model_switch.go): an id that is no model is refused there, as always.
func TestLauncherSwitchOwnLauncherWithAModelGoesOn(t *testing.T) {
	n, f, _, _, _ := switchNode(t, proto.StatusIdle, nil)
	n.state.SetPendingSwitch(sidA, &proto.PendingSwitch{Launcher: "work", At: time.Now()})
	err := pick(t, n, map[string]any{"launcher": "claude", "model": "-rf"})
	if err == nil || !strings.Contains(err.Error(), "invalid model") {
		t.Fatalf("own launcher with a model: %v", err)
	}
	if n.pendingSwitch(sidA) != nil {
		t.Error("the switch still waits")
	}
	if got := drove(f); len(got) != 0 {
		t.Errorf("drove the terminal: %q", got)
	}
}

// The user's Resume of a stopped agent whose switch waits brings it back on the launcher it ran on, the switch still
// waiting for the next message.
func TestResumeKeepsAPendingSwitch(t *testing.T) {
	n, _, _ := keptAgent(t)
	n.claudeStart, n.claudeReady = 200*time.Millisecond, 200*time.Millisecond // the fake shell never runs claude
	n.state.SetPendingSwitch(sidA, &proto.PendingSwitch{Launcher: "work", Model: "opus", At: time.Now()})
	_, _ = request(t, n, "session.start", map[string]any{"resume_session_id": sidA})
	st, _ := n.state.Get(sidA)
	if st.Launcher != "claude" || st.PendingSwitch == nil || st.PendingSwitch.Launcher != "work" {
		t.Fatalf("record after the resume = %+v", st)
	}
}

// The probe tells a launcher that unsets $CLAUDE_CONFIG_DIR (env -u): it runs claude with ~/.claude.
func TestProbeTellsUnsetVariables(t *testing.T) {
	out := probeMarker + " base A=1\x00CLAUDE_CONFIG_DIR=/p\x00\n" + probeMarker + " agent claude\n" + probeMarker + " env A=1\x00\n"
	p, ok := parseProbe(out)
	if !ok || len(p.Unset) != 1 || p.Unset[0] != "CLAUDE_CONFIG_DIR" {
		t.Fatalf("probe = %+v", p)
	}
}

// The command a switch types into a shell elsewhere changes to the conversation's folder first, with the shell's own
// way of running one command after another: nu and elvish have no &&.
func TestCdThen(t *testing.T) {
	for _, tc := range []struct{ shell, want string }{
		{"-zsh", "cd '/w x' && claude"},
		{"fish", "cd '/w x' && claude"},
		{"/usr/bin/nu", "cd '/w x'; claude"},
		{"elvish", "cd '/w x'; claude"},
	} {
		if got := cdThen("/w x", "claude", tc.shell); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.shell, got, tc.want)
		}
	}
}

// A stop or archive while a switch is carried out is refused at once, not after the minutes the message carrying it
// out holds the session's typing lock (stopping the agent it starts then would leave the switch for nothing).
func TestStopRefusedAtOnceDuringASwitch(t *testing.T) {
	n, _, _, _, _ := switchNode(t, proto.StatusIdle, nil)
	unlock := n.typing.lock(sidA) // the message carrying the switch out
	defer unlock()
	done := n.markSwitching(sidA)
	defer done()
	refused := make(chan error, 1)
	go func() {
		_, err := request(t, n, "session.stop", map[string]any{"session_id": sidA})
		refused <- err
	}()
	select {
	case err := <-refused:
		if code, _ := refusalOf(t, err); code != notRetirable {
			t.Fatalf("refused with %q (%v)", code, err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the stop waited for the switch")
	}
}

// A switch picked over a day ago is not shown as waiting: the next message drops it.
func TestAnOldSwitchIsNotShownAsWaiting(t *testing.T) {
	n, _, _, _, _ := switchNode(t, proto.StatusIdle, nil)
	n.state.SetPendingSwitch(sidA, &proto.PendingSwitch{Launcher: "work", At: time.Now().Add(-25 * time.Hour)})
	if ps := rowOf(t, n, sidA).PendingSwitch; ps != nil {
		t.Errorf("row shows %+v", ps)
	}
	n.state.SetPendingSwitch(sidA, &proto.PendingSwitch{Launcher: "work", At: time.Now()})
	if ps := rowOf(t, n, sidA).PendingSwitch; ps == nil {
		t.Error("a fresh switch is not shown")
	}
}

// While a launcher switch of a session is carried out on the last connection's Node of a resident node (whose typing
// lock this Node does not hold), what would type into its pane or press its keys is refused with nothing done: a
// model, mode or effort change, a rewind, keys and an interrupt, a close.
func TestTypingRefusedWhileASwitchRunsElsewhere(t *testing.T) {
	n, f, _, _, _ := switchNode(t, proto.StatusIdle, nil)
	other := &switchShare{} // the resident node's, shared with the Node the switch runs on
	n.share.Store(other)
	other.begin(sidA, proto.Session{SessionID: sidA, Starting: true})
	f.reset()
	for _, c := range []struct {
		method string
		params map[string]any
	}{
		{"session.modes", map[string]any{"model": "opus"}},
		{"session.modes", map[string]any{"permission_mode": "plan"}},
		{"session.modes", map[string]any{"effort": "high"}},
		{"session.rewind", map[string]any{"prompt": "hi", "occurrence": 1, "restore": RestoreConversation}},
		{"session.keys", map[string]any{"keys": []string{"enter"}}},
		{"session.interrupt", nil},
		{"session.close", nil},
	} {
		p := map[string]any{"session_id": sidA}
		for k, v := range c.params {
			p[k] = v
		}
		_, err := request(t, n, c.method, p)
		if code, _ := refusalOf(t, err); code != proto.CodeSwitchUnderWay {
			t.Errorf("%s %v: %q (%v)", c.method, c.params, code, err)
		}
	}
	if got := drove(f); len(got) != 0 {
		t.Errorf("typed or pressed during the switch: %q", got)
	}
	other.end(sidA)
}

// The records a switch on the last connection's Node writes reach the Node that serves now in the order they were
// written: one written while an earlier one is being given to it goes after it, not before (the earlier one would
// win). And a Node that cannot write either (its connection gone too) leaves them for the next one, without looping.
func TestSwitchShareGivesRecordsInOrder(t *testing.T) {
	old, _ := testNode(t)
	share := old.switches()
	share.begin(sidA, proto.Session{SessionID: sidA, Starting: true})
	older := sessions.Record{Launcher: "work", Cwd: "/w", PendingSwitch: &proto.PendingSwitch{Launcher: "work"}}
	newer := sessions.Record{Launcher: "claude", Cwd: "/w"}
	share.keep(old, sidA, older) // held: no Node takes them yet

	next, _ := testNode(t)
	next.share.Store(share)
	var during string
	next.state.SetPersistence(func(id string, v sessions.Record) {
		if v.Launcher == "work" { // while the older one is given, the switch writes again
			share.keep(old, sidA, newer)
			cur, _ := next.state.Get(sidA)
			during = cur.Launcher
		}
	})
	share.receive(next)
	if during != "work" {
		t.Errorf("the newer record went in while the older one was being given (now %q)", during)
	}
	if st, _ := next.state.Get(sidA); st.Launcher != "claude" || st.PendingSwitch != nil {
		t.Fatalf("the serving Node has %+v", st)
	}

	// A Node whose own writes fail takes no more: the record waits for the next one.
	gone, _ := testNode(t)
	gone.share.Store(share)
	gone.state.SetPersistence(func(id string, v sessions.Record) { share.keep(gone, id, v) })
	done := make(chan struct{})
	go func() {
		defer close(done)
		share.receive(gone)
		share.keep(old, sidA, older)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("giving records to a Node that cannot write them never ends")
	}
	last, _ := testNode(t)
	last.share.Store(share)
	share.receive(last)
	if st, _ := last.state.Get(sidA); st.Launcher != "work" {
		t.Errorf("the next Node did not get the record: %+v", st)
	}
	share.end(sidA)
}

// Two marks of one session (two messages taking a switch up at once, or a pick and a message) end one at a time: the
// session is still taken up until the last one ends.
func TestSwitchMarksCount(t *testing.T) {
	s := &switchShare{}
	first, second := s.mark(sidA), s.mark(sidA)
	first()
	if !s.busy(sidA) {
		t.Error("the first mark's end cleared the second")
	}
	second()
	if s.busy(sidA) {
		t.Error("still marked after both ended")
	}
}
