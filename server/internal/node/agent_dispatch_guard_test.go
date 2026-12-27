package node

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/node/folderaccess"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestAgentDirectoryGuardResolvesAliases(t *testing.T) {
	home := t.TempDir()
	state := filepath.Join(home, "custom-state")
	assistant := filepath.Join(state, "assistant")
	if err := os.MkdirAll(assistant, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(home, "project-alias")
	if err := os.Symlink(assistant, alias); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(assistant, "child")
	if err := os.MkdirAll(child, 0700); err != nil {
		t.Fatal(err)
	}
	childAlias := filepath.Join(home, "child-alias")
	if err := os.Symlink(child, childAlias); err != nil {
		t.Fatal(err)
	}
	n := &Node{home: home, dir: state}
	// Resolve symlinks before lexical cleaning: alias/.. names the target's parent.
	for _, cwd := range []string{assistant, alias, "~/.persona/assistant", "~/" + compat.StateDir + "/assistant", assistant + "/../assistant", childAlias + "/.."} {
		if err := n.guardAgentDirectory(context.Background(), cwd); rpcCode(err) != "agent_assistant_workspace" {
			t.Errorf("%s: expected workspace refusal, got %v", cwd, err)
		}
	}
	for _, cwd := range []string{home, filepath.Join(home, "project", "assistant"), assistant + "-project"} {
		if err := n.guardAgentDirectory(context.Background(), cwd); err != nil {
			t.Errorf("project %s: %v", cwd, err)
		}
	}
}

func TestSessionStartRefusesAssistantAliasBeforeLaunching(t *testing.T) {
	n, _, home := herdrNode(t)
	assistant := filepath.Join(n.dir, "assistant")
	if err := os.MkdirAll(assistant, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(home, "alias")
	if err := os.Symlink(assistant, alias); err != nil {
		t.Fatal(err)
	}
	_, err := request(t, n, "session.start", map[string]any{"cwd": alias, "prompt": "Inspect the source"})
	if rpcCode(err) != "agent_assistant_workspace" {
		t.Fatalf("got %v", err)
	}
}

func TestAgentStartRules(t *testing.T) {
	const sent = "Keep the task scope."
	n := &Node{dir: t.TempDir()}
	// Persona adds nothing of its own (#13642): no file, an empty one, a node without a data directory.
	if got := n.agentStartRules(sent); got != sent {
		t.Errorf("without agent-rules.md: %q", got)
	}
	if got := (&Node{}).agentStartRules(sent); got != sent {
		t.Errorf("without a data directory: %q", got)
	}
	path := filepath.Join(n.dir, agentRulesFile)
	if err := os.WriteFile(path, []byte(" \n\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := n.agentStartRules(sent); got != sent {
		t.Errorf("empty agent-rules.md: %q", got)
	}
	if err := os.WriteFile(path, []byte("\nRun the tests before you report.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	const header = "<persona-context kind=\"conversation-role\">\nRun the tests before you report.\n</persona-context>\n\n"
	if got := n.agentStartRules(sent); got != header+sent {
		t.Errorf("with agent-rules.md: %q", got)
	}
	if got := n.agentStartRules(""); got != header {
		t.Errorf("nothing sent, with agent-rules.md: %q", got)
	}
}

func TestAgentRulesOnFirstRuntimeSend(t *testing.T) {
	n, _ := runtimeNode(t)
	n.dir = t.TempDir()
	const rules = "Run the tests."
	const id = "deferred-agent"
	if err := os.WriteFile(filepath.Join(n.dir, agentRulesFile), []byte(rules), 0600); err != nil {
		t.Fatal(err)
	}
	rt := dialRuntime(t, n, dshHello())
	rt.answer = func(method string, params json.RawMessage) (any, error) {
		var call struct{ Text string }
		_ = json.Unmarshal(params, &call)
		if method == "session.start" {
			return map[string]any{"session": proto.Session{SessionID: id, Cwd: "/w/app", Status: proto.StatusIdle}}, nil
		}
		if strings.HasSuffix(call.Text, "Try later.") {
			return nil, errors.New("driver is not ready")
		}
		return map[string]any{"ok": true}, nil
	}
	raw, err := nodeCall(t, n, "session.start", map[string]any{"cwd": "/w/app", "launcher": "dsh"})
	if err != nil {
		t.Fatal(err)
	}
	var started struct{ Session proto.Session }
	if err := json.Unmarshal(raw, &started); err != nil || !started.Session.AwaitingFirstMessage {
		t.Fatalf("empty start lost its pending input: %s (%v)", raw, err)
	}
	send := func(text string) error {
		_, err := nodeCall(t, n, "session.send", map[string]any{"session_id": id, "text": text})
		return err
	}
	if err := send("/status"); err != nil {
		t.Fatal(err)
	}
	if err := send("Try later."); err == nil {
		t.Fatal("the refused send was accepted")
	}
	if !listed(t, n)[id].AwaitingFirstMessage {
		t.Fatal("a command or refused input looked like a completed turn")
	}
	if err := send("Inspect the source."); err != nil {
		t.Fatal(err)
	}
	if row, ok := listed(t, n)[id]; !ok || row.AwaitingFirstMessage {
		t.Fatal("accepted first input did not clear the waiting marker")
	}
	if err := send("Check the result."); err != nil {
		t.Fatal(err)
	}
	const header = "<persona-context kind=\"conversation-role\">\n" + rules + "\n</persona-context>\n\n"
	var texts []string
	for _, raw := range rt.got("session.send") {
		var call struct{ Text string }
		if err := json.Unmarshal(raw, &call); err != nil {
			t.Fatal(err)
		}
		texts = append(texts, call.Text)
	}
	if want := []string{"/status", header + "Try later.", header + "Inspect the source.", "Check the result."}; !slices.Equal(texts, want) {
		t.Fatalf("runtime messages = %q, want %q", texts, want)
	}
}

// A new session.start carries what its caller sent and nothing else unless the computer has agent-rules.md, whose text
// it adds once; a resume adds none (#13393, #13642). On every platform: no rule is built in for any.
func TestAgentRulesOnStartNotResume(t *testing.T) {
	const own = "Run builds on the build machine."
	start := func(t *testing.T, rules bool) string {
		shellHome := fakeCLIHome(t)
		if err := os.WriteFile(filepath.Join(shellHome, ".zshrc"), []byte("forward() { claude \"$@\"; }\n"), 0600); err != nil {
			t.Fatal(err)
		}
		n, f, home := herdrNode(t)
		if rules {
			if err := os.WriteFile(filepath.Join(n.dir, agentRulesFile), []byte(own+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		cwd := mkdir(t, filepath.Join(home, "proj"))
		f.reply("workspace.list", map[string]any{"workspaces": []any{map[string]any{"workspace_id": "w1", "label": "proj"}}})
		startHerdr(f, "w1:p2", "idle")
		f.reply("tab.create", map[string]any{"tab": map[string]any{"tab_id": "w1:t2"}, "root_pane": map[string]any{"pane_id": "w1:p2"}})
		f.screenSteps("w1:p2", isKeys(), screenFixture(t, "claude-2.1.312-empty-162.txt"))
		promptLands(t, f, home, cwd)
		_, err := request(t, n, "session.start", map[string]any{"session_id": startID, "cwd": cwd, "launcher": "forward", "prompt": "fix the build"})
		if err != nil {
			t.Fatal(err)
		}
		n.firstWait.Wait()
		for _, c := range f.calls() {
			if text, _ := c.Params["text"].(string); strings.HasSuffix(text, "fix the build") {
				return text
			}
		}
		t.Fatal("first message did not reach the pane")
		return ""
	}

	t.Run("start", func(t *testing.T) {
		if got := start(t, false); got != "fix the build" {
			t.Fatalf("first message=%q", got)
		}
	})

	t.Run("start with agent-rules.md", func(t *testing.T) {
		want := "<persona-context kind=\"conversation-role\">\n" + own + "\n</persona-context>\n\nfix the build"
		if got := start(t, true); got != want {
			t.Fatalf("first message=%q, want %q", got, want)
		}
	})

	t.Run("resume", func(t *testing.T) {
		useShellLauncherNames(t)
		n, f, home := herdrNode(t)
		if err := os.WriteFile(filepath.Join(n.dir, agentRulesFile), []byte(own), 0600); err != nil {
			t.Fatal(err)
		}
		n.starts.add(startID, &startRec{done: make(chan struct{}), session: proto.Session{SessionID: startID, Starting: true}})
		n.starts.finish(startID, errors.New("claude did not become ready"))
		cwd := mkdir(t, filepath.Join(home, "fresh"))
		f.reply("workspace.list", map[string]any{"workspaces": []any{}})
		f.reply("workspace.create", map[string]any{"workspace": map[string]any{"workspace_id": "w7"},
			"tab": map[string]any{"tab_id": "w7:t1"}, "root_pane": map[string]any{"pane_id": "w7:p1"}})
		startHerdr(f, "w7:p1", proto.StatusDone)
		f.setScreen("w7:p1", screenFixture(t, "claude-2.1.312-empty-162.txt"))
		if _, err := request(t, n, "session.start", map[string]any{"cwd": cwd, "launcher": "claude", "resume_session_id": startID}); err != nil {
			t.Fatal(err)
		}
		if err := n.starts.wait(t.Context(), startID); err != nil {
			t.Fatal(err)
		}
		want := call("pane.send_input", map[string]any{"pane_id": "w7:p1", "keys": []string{"Enter"},
			"text": startCmd("claude", "--session-id "+startID, personaDir(home))})
		if trace := f.trace(); !slices.Contains(trace, want) {
			t.Fatalf("no plain --session-id start in %v", trace)
		}
	})
}

// A track's directory is the assistant's (#13472): an Agent is not dispatched into it under any spelling of its path,
// a link or (on a disk that ignores case) another case; a project beside it is not refused.
func TestAgentDirectoryGuardRefusesTrackDirs(t *testing.T) {
	home := t.TempDir()
	state := filepath.Join(home, "custom-state")
	track := filepath.Join(state, "tracks", "qa-plain")
	if err := os.MkdirAll(track, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(home, "track-alias")
	if err := os.Symlink(track, alias); err != nil {
		t.Fatal(err)
	}
	n := &Node{home: home, dir: state}
	cwds := []string{track, alias}
	if _, err := os.Stat(filepath.Join(state, "TRACKS", "qa-plain")); err == nil {
		cwds = append(cwds, filepath.Join(state, "TRACKS", "qa-plain")) // a disk that ignores case
	}
	for _, cwd := range cwds {
		if err := n.guardAgentDirectory(context.Background(), cwd); rpcCode(err) != "agent_assistant_workspace" {
			t.Errorf("%s: expected workspace refusal, got %v", cwd, err)
		}
	}
	project := filepath.Join(home, "code", "qa-plain")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := n.guardAgentDirectory(context.Background(), project); err != nil {
		t.Errorf("a project: %v", err)
	}
}

// The incident of 12-25: after a node update a Mac's privacy dialog waited on its screen, every read of ~/Desktop hung,
// and task_plan, a start and a resume there each ran out their time without a word of why. Each is refused at once now,
// with nothing done, and once the folder answers it works again.
func TestAFolderTheComputerHoldsRefusesWhatWouldUseIt(t *testing.T) {
	n, _, host := echoLiteralRuntime(t)
	release := make(chan struct{})
	var reads atomic.Int32
	n.folders = folderaccess.New(func(string) error {
		reads.Add(1)
		<-release
		return nil
	}, 20*time.Millisecond)
	calls := map[string]map[string]any{
		"worktree.status":   {"cwd": "/w"},
		"workspace.resolve": {"path": "/w"},
		"session.start":     {"cwd": "/w", "prompt": "Inspect the source"},
		"session.send":      {"session_id": echoRuntimeSID, "text": "continue"},
	}
	var wg sync.WaitGroup
	for method, params := range calls {
		for range 4 {
			wg.Go(func() {
				_, err := nodeCall(t, n, method, params)
				var refused *rpc.Error
				var data struct {
					Delivered string `json:"delivered"`
				}
				if !errors.As(err, &refused) || refused.Code != "folder_unreadable" || json.Unmarshal(refused.Data, &data) != nil || data.Delivered != "none" {
					t.Errorf("%s: %v, want folder_unreadable with nothing delivered", method, err)
				}
			})
		}
	}
	wg.Wait()
	if got := reads.Load(); got != 1 {
		t.Errorf("%d reads of the held folder, want one", got)
	}
	if len(host.got("session.send")) != 0 {
		t.Error("the runtime was sent a message for a folder that is held")
	}
	close(release)
	waitFor(t, "the folder to answer again", func() bool { return n.folderReadable(context.Background(), "/w") == nil })
	if _, err := nodeCall(t, n, "session.send", calls["session.send"]); err != nil {
		t.Errorf("send into a folder that answers: %v", err)
	}
}
