package node

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Resuming a Codex thread nothing runs (codex_resume.go).

// codexHistoryNode is a herdr node whose ~/.codex has one rollout, of a Codex CLI started outside Persona in cwd and
// since closed: listed as a Codex history row.
func codexHistoryNode(t *testing.T) (*Node, *fakeHerdr, string) {
	t.Helper()
	n, f, home := herdrNode(t)
	cwd := mkdir(t, filepath.Join(home, "proj"))
	day := time.Now()
	dir := mkdir(t, filepath.Join(home, ".codex", "sessions", day.Format("2006"), day.Format("01"), day.Format("02")))
	meta, _ := json.Marshal(map[string]any{"timestamp": day.UTC().Format(time.RFC3339Nano), "type": "session_meta",
		"payload": map[string]any{"id": startThread, "cwd": cwd, "originator": "codex-tui", "source": "cli"}})
	if err := os.WriteFile(filepath.Join(dir, "rollout-2026-11-02T10-00-00-"+startThread+".jsonl"), append(meta, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	n.codices = newCodexRegistry()
	n.codices.scan = func() []codexProcess { return nil }
	n.codices.checked = func() ([]codexProcess, bool) { return nil, true }
	n.configureCodex(proto.CodexConfig{}) // ~/.codex is the legacy home: its thread ids are the session ids
	return n, f, cwd
}

// resumeFile answers the tab the resume opens: it records what codex-start was given and lists the Codex in its pane.
func resumeFile(f *fakeHerdr, cwd string) func() codexStartFile {
	f.reply("workspace.list", map[string]any{"workspaces": []any{map[string]any{"workspace_id": "w1", "label": "proj"}}})
	f.reply("session.snapshot", snapshot(nil, nil, nil, nil))
	f.reply("tab.create", map[string]any{"tab": map[string]any{"tab_id": "w1:t2"}, "root_pane": map[string]any{"pane_id": "w1:p2"}})
	var mu sync.Mutex
	var file codexStartFile
	f.after(func(c herdrCall) {
		if c.Method != "pane.send_input" {
			return
		}
		if m := startFileRE.FindStringSubmatch(str(c.Params["text"])); m != nil {
			b, _ := os.ReadFile(m[1])
			mu.Lock()
			_ = json.Unmarshal(b, &file)
			mu.Unlock()
			f.reply("session.snapshot", snapshot(nil, nil, []any{agentOf("codex", "", proto.StatusWorking, "w1:p2", "w1:t2", "w1", cwd, "")}, nil))
		}
	})
	return func() codexStartFile { mu.Lock(); defer mu.Unlock(); return file }
}

func TestCodexResumeKeepsExplicitFullAccess(t *testing.T) {
	withCodexWaits(t)
	withCodexLaunchers(t, map[string][]string{"codex": {"codex"}})
	n, f, cwd := codexHistoryNode(t)
	listSessions(t, n)
	read := resumeFile(f, cwd)
	n.state.Put(startThread, sessions.Record{Launcher: "codex", Cwd: cwd})
	if err := n.resumeCodexThread(t.Context(), startThread, "codex", "", nil, proto.ModeBypass); err != nil {
		t.Fatal(err)
	}
	st, _ := n.state.Get(startThread)
	if st.AppMode != proto.ModeBypass || !slices.Contains(read().Argv, "--dangerously-bypass-approvals-and-sandbox") {
		t.Fatalf("resumed in %q, args %v", st.AppMode, read().Argv)
	}
}

func TestCodexResumesTheSameThreadWithTheRequestedSettings(t *testing.T) {
	withCodexWaits(t)
	withCodexLaunchers(t, map[string][]string{"codex": {"codex"}})
	n, f, cwd := codexHistoryNode(t)
	listSessions(t, n)
	read := resumeFile(f, cwd)
	n.state.Put(startThread, sessions.Record{Launcher: "codex", Cwd: cwd, StopCause: proto.StopTaskCompleted})
	if _, err := request(t, n, "session.start", map[string]any{
		"resume_session_id": startThread, "resume_automatic": true, "agent_send_settings": true,
		"model": "example-sol", "effort": "xhigh", "prompt": "Check the sample.",
	}); err != nil {
		t.Fatal(err)
	}
	got := read()
	for _, arg := range []string{"resume", startThread, "example-sol", "model_reasoning_effort=xhigh"} {
		if !slices.Contains(got.Argv, arg) {
			t.Fatalf("missing %q in %v", arg, got.Argv)
		}
	}
	if got.Prompt != "Check the sample." {
		t.Fatalf("prompt: %q", got.Prompt)
	}
	if st, _ := n.state.Get(startThread); st.Model != "example-sol" || st.ModelEffort != "xhigh" {
		t.Fatalf("resume settings were not kept: %s / %s", st.Model, st.ModelEffort)
	}
}

func TestHerdrCodexChangesSettingsWithTheSameConversation(t *testing.T) {
	for _, status := range []string{proto.StatusIdle, proto.StatusWorking} {
		t.Run(status, func(t *testing.T) {
			withCodexWaits(t)
			withCodexLaunchers(t, map[string][]string{"codex": {"codex", "-c", "model_reasoning_effort=high"}})
			n, f, cwd := codexHistoryNode(t)
			n.shellSettled = true
			listSessions(t, n)
			read := resumeFile(f, cwd)
			alive := func(status string) {
				f.reply("session.snapshot", snapshot(nil, nil, []any{agentOf("codex", "", status, "w1:p2", "w1:t2", "w1", cwd, "")}, nil))
			}
			n.state.Put(startThread, sessions.Record{Launcher: "codex", Cwd: cwd, Pane: "w1:p2", Model: "example-astra",
				ModelEffort: "high", AppMode: proto.ModeBypass})
			n.bindPane("w1:p2", startThread)
			alive(status)
			f.setScreen("w1:p2", cxReady)
			keys := 0
			f.after(func(c herdrCall) {
				if c.Method == "pane.send_keys" {
					keys++
					if keys == 2 {
						f.reply("session.snapshot", snapshot(nil, nil, nil, nil))
					}
				}
			})
			if err := n.refreshHosts(context.Background()); err != nil {
				t.Fatal(err)
			}
			reply, err := request(t, n, "session.send", map[string]any{"session_id": startThread, "agent_send_settings": true,
				"text": "Check the sample.", "model": "example-sol", "effort": "xhigh"})
			if err != nil {
				t.Fatal(err)
			}
			if status == proto.StatusWorking {
				if reply["queued"] != true || len(read().Argv) != 0 || len(f.trace("pane.send_keys")) != 0 {
					t.Fatalf("changed a running turn: %v, %v", reply, read())
				}
				alive(proto.StatusIdle)
				if err := n.refreshHosts(context.Background()); err != nil {
					t.Fatal(err)
				}
				waitFor(t, "queued settings were applied", func() bool { return !n.cx.modelSends.waiting(startThread) })
			}
			got := read()
			for _, arg := range []string{"resume", startThread, "example-sol", "model_reasoning_effort=xhigh", "--dangerously-bypass-approvals-and-sandbox"} {
				if !slices.Contains(got.Argv, arg) {
					t.Fatalf("missing %q in %v", arg, got.Argv)
				}
			}
			if got.Prompt != "Check the sample." || len(f.trace("tab.create")) != 0 {
				t.Fatalf("the send left the original pane or lost its prompt: %v", got)
			}
			st, _ := n.state.Get(startThread)
			if st.Model != "example-sol" || st.ModelEffort != "xhigh" || st.Pane != "w1:p2" {
				t.Fatalf("changed session state: %+v", st)
			}
			appendLines(t, n.codexPath(startThread), `{"timestamp":"`+time.Now().UTC().Format(time.RFC3339Nano)+
				`","type":"turn_context","payload":{"model":"example-sol","effort":"xhigh","approval_policy":"never","sandbox_policy":{"type":"danger-full-access"}}}`)
			if row := paneRow(t, n, startThread); row.Model != "example-sol" || row.Effort != "xhigh" || row.Capabilities.Sandbox != "danger-full-access" {
				t.Fatalf("readback: model=%q effort=%q sandbox=%v", row.Model, row.Effort, row.Capabilities)
			}
		})
	}
}

// A Codex history row nothing has open is a stopped agent (#4754): read-only, with its terminal page offered for
// Resume, and a message to it is refused with nothing opened. While a process holds its rollout it stays view only, as
// before.
func TestCodexHistoryIsReadOnlyWhenStopped(t *testing.T) {
	n, f, _ := codexHistoryNode(t)
	s, ok := byID(listSessions(t, n))[startThread]
	if !ok || s.SourceKind != "codex_history" || s.Capabilities == nil || s.Capabilities.Send || !s.Capabilities.Terminal ||
		s.ReadOnlyReason != stoppedReason {
		t.Fatalf("history row = %+v (%+v)", s, s.Capabilities)
	}

	n.codices.mu.Lock()
	n.codices.liveRollouts = map[string]string{startThread: codexHolderCLI}
	n.codices.mu.Unlock()
	if s := byID(listSessions(t, n))[startThread]; s.Capabilities.Send || s.ReadOnlyReason == stoppedReason {
		t.Errorf("held open by a Codex CLI: %+v", s)
	}
	_, err := request(t, n, "session.send", map[string]any{"session_id": startThread, "text": "go on", "launcher": "claude"})
	if code, _ := refusalOf(t, err); code != "codex_read_only" {
		t.Errorf("held open: %v", err)
	}
	n.codices.mu.Lock()
	n.codices.liveRollouts = nil
	n.codices.mu.Unlock()

	f.reset()
	_, err = request(t, n, "session.send", map[string]any{"session_id": startThread, "text": "go on", "launcher": "claude"})
	if code, _ := refusalOf(t, err); code != agentStopped {
		t.Fatalf("a message to a stopped Codex: %v", err)
	}
	if got := f.trace("tab.create", "pane.send_input"); len(got) != 0 {
		t.Errorf("resumed it: %q", got)
	}
	n.state.Put(startThread, sessions.Record{Launcher: "codex", Cwd: s.Cwd, StopCause: proto.StopTaskCompleted})
	_, err = request(t, n, "session.send", map[string]any{
		"session_id": startThread, "text": "Check the sample.", "agent_send_settings": true, "model": "example-sol",
	})
	if code, _ := refusalOf(t, err); code != agentStopped {
		t.Fatalf("a stale send with a model pick must report the stop: %v", err)
	}
}

// A Codex App thread (originator "Codex Desktop") is not resumed in a terminal: the App owns it.
func TestCodexDesktopThreadIsNotResumedInATerminal(t *testing.T) {
	n, _, home := herdrNode(t)
	cwd := mkdir(t, filepath.Join(home, "proj"))
	day := time.Now()
	dir := mkdir(t, filepath.Join(home, ".codex", "sessions", day.Format("2006"), day.Format("01"), day.Format("02")))
	meta, _ := json.Marshal(map[string]any{"timestamp": day.UTC().Format(time.RFC3339Nano), "type": "session_meta",
		"payload": map[string]any{"id": startThread, "cwd": cwd, "originator": "Codex Desktop", "source": "vscode"}})
	if err := os.WriteFile(filepath.Join(dir, "rollout-2026-11-02T10-00-00-"+startThread+".jsonl"), append(meta, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	n.codices = newCodexRegistry()
	n.codices.scan = func() []codexProcess { return nil }
	n.configureCodex(proto.CodexConfig{})
	if s := byID(listSessions(t, n))[startThread]; s.Capabilities == nil || s.Capabilities.Send {
		t.Errorf("a Codex App thread is sendable: %+v", s)
	}
	_, err := request(t, n, "session.start", map[string]any{"resume_session_id": startThread})
	if code, _ := refusalOf(t, err); code != "codex_read_only" {
		t.Errorf("resume of a Codex App thread: %v", err)
	}
}

// The holders the list shows are up to 30 seconds old: a resume (the user's Resume) checks the processes again first, and a Codex opened
// on the computer since keeps it from starting a second writer.
func TestCodexResumeChecksHoldersAgain(t *testing.T) {
	n, f, _ := codexHistoryNode(t)
	listSessions(t, n)
	path := n.codexPath(startThread)
	n.codices.mu.Lock()
	n.codices.checked = func() ([]codexProcess, bool) { return []codexProcess{{pid: os.Getpid()}}, true }
	n.codices.mu.Unlock()
	f.reset()
	// This test process holds the rollout open: it is "a Codex" that has it open now.
	h, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	_, err = request(t, n, "session.start", map[string]any{"resume_session_id": startThread})
	if code, _ := refusalOf(t, err); code != codexResumeRefused {
		t.Fatalf("resumed a thread held open right now: %v", err)
	}
	if got := f.trace("tab.create"); len(got) != 0 {
		t.Errorf("opened a tab: %q", got)
	}
}

// A thread started outside Persona is not resumed through a launcher on another app-server or another Codex home.
func TestCodexResumeLauncherStaysInTheHome(t *testing.T) {
	withCodexLaunchers(t, map[string][]string{"cx": {"codex", "-m", "gpt-6"}, "rem": {"codex", "--remote", "ws://127.0.0.1:1"},
		"home": {"CODEX_HOME=/elsewhere", "codex"}})
	n, _, _ := codexHistoryNode(t)
	ctx := t.Context()
	for launcher, want := range map[string]string{"": "codex", "claude": "codex", "cx": "cx", "rem": "codex", "home": "codex", "nope": "codex"} {
		if got := n.codexResumeLauncher(ctx, launcher); got != want {
			t.Errorf("%q: %q, want %q", launcher, got, want)
		}
	}
}

// Processes that could not be listed (ps timed out, /proc unreadable) are not "no Codex holds it": nothing resumes.
func TestCodexResumeRefusedWhenProcessesCannotBeListed(t *testing.T) {
	n, f, _ := codexHistoryNode(t)
	listSessions(t, n)
	n.codices.mu.Lock()
	n.codices.checked = func() ([]codexProcess, bool) { return nil, false }
	n.codices.mu.Unlock()
	f.reset()
	_, err := request(t, n, "session.start", map[string]any{"resume_session_id": startThread})
	if code, _ := refusalOf(t, err); code != codexResumeRefused {
		t.Fatalf("resumed without knowing who holds it: %v", err)
	}
	if got := f.trace("tab.create"); len(got) != 0 {
		t.Errorf("opened a tab: %q", got)
	}
}
