package node

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/claude/terminal"

	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestUltracodeVersionGate(t *testing.T) {
	for _, tc := range []struct {
		version   string
		supported bool
	}{
		{"", true}, {"unknown", true}, {"2.1.202", false}, {"2.1.203", false}, {"2.1.283", false},
		{"2.1.284", true}, {"2.1.318", true}, {"v2.1.318", true}, {"2.2.0", true}, {"3.0.0", true},
		{"2.1.284-beta.1", true}, {"2.1.284+build", true}, {"1.9.999", false},
	} {
		t.Run(tc.version, func(t *testing.T) {
			if got := ultracodeVersionNote(tc.version) == ""; got != tc.supported {
				t.Fatalf("supported=%v, want %v", got, tc.supported)
			}
		})
	}
	if got := parseClaudeVersion("2.1.318 (Claude Code)\n"); got != "2.1.318" {
		t.Fatal(got)
	}
}

func TestUltracodeStartUsesTheAdvertisedVersion(t *testing.T) {
	n, _ := testNode(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel() // use the cached version without probing a real terminal
	for _, tc := range []struct{ version, requires string }{
		{"2.1.283", "2.1.284"}, {"2.1.284", ""}, {"unknown", ""},
	} {
		n.claudeV.set(tc.version)
		info := n.info(ctx)
		start := info.UltracodeStart
		if info.ClaudeVersion != tc.version || start == nil || start.Agent != "claude" || start.Requires != tc.requires {
			t.Fatalf("version %q advertised %+v", info.ClaudeVersion, start)
		}
		if err := n.checkUltracodeStart(ctx, new(true), start.Agent); (err != nil) != (tc.requires != "") {
			t.Fatalf("version %q start: %v", tc.version, err)
		}
	}
}

func TestUltracodeStructuredStarts(t *testing.T) {
	n, _ := testNode(t)
	withShellLaunchers(t, "shell-example")
	n.setManaged([]proto.ManagedLauncher{{Name: "managed-example"}})
	listingDriver(t, n, "claude", nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	start := n.info(ctx).UltracodeStart
	for _, name := range []string{"claude", "shell-example", "managed-example"} {
		driver, _ := n.startRuntime(name)
		if driver == nil || driver.builtin != "claude" {
			t.Fatalf("%s did not resolve to the companion", name)
		}
		if start == nil || start.Agent != "" {
			t.Errorf("%s advertised a terminal switch for a companion: %+v", name, start)
		}
	}
}

func TestUltracodeOutcome(t *testing.T) {
	for _, tc := range []struct {
		name, output string
		on           bool
		value        *bool
		note         string
		rejected     bool
	}{
		{"on", "Ultracode on (this session only): dynamic workflows on every task. Effort stays high.", true, ultraBool(true), "", false},
		{"off", "Ultracode off. Effort stays max.", false, ultraBool(false), "", false},
		{"workflows", "Ultracode needs dynamic workflows enabled (see /config).", true, nil, "工作流", false},
		{"model", "Ultracode isn't available on Sonnet. Switch to Opus to use it.", true, nil, "Sonnet", true},
		{"invalid", "Invalid argument: ultracode on", true, nil, "未接受", false},
		{"usage", "Usage: /effort [auto|low|medium|high|xhigh|max] or /effort ultracode [on|off]", true, nil, "未接受", false},
		{"env", "Not applied: CLAUDE_CODE_EFFORT_LEVEL=high overrides effort this session, and max is session-only (nothing saved)", true, nil, "CLAUDE_CODE_EFFORT_LEVEL=high", false},
		{"env override", "CLAUDE_CODE_EFFORT_LEVEL=high overrides this session — clear it and max takes over", true, nil, "CLAUDE_CODE_EFFORT_LEVEL=high", false},
		{"opposite", "Ultracode off. Effort stays high.", true, ultraBool(false), "", false},
		{"unknown", "Working…", true, nil, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, note, rejected := ultracodeOutcome("❯ "+terminal.UltracodeCommand(tc.on)+"\n  ⎿ "+tc.output, tc.on)
			if (got == nil) != (tc.value == nil) || got != nil && *got != *tc.value || !strings.Contains(note, tc.note) || tc.note == "" && note != "" || rejected != tc.rejected {
				t.Fatalf("got %v %q %v", got, note, rejected)
			}
		})
	}
	for _, shown := range []string{"Ultracode on (this session only): dynamic workflows on every task. Effort stays high.", "❯ /effort ultracode on\nUltracode on (this session only): dynamic workflows on every task. Effort stays high.\n❯ /effort ultracode on"} {
		if got, note, _ := ultracodeOutcome(shown, true); got != nil || note != "" {
			t.Fatalf("accepted stale verdict: %v %q", got, note)
		}
	}
}

func ultraScreens(t *testing.T, f *fakeHerdr, pane string) {
	t.Helper()
	plain, ansi := screenFixture(t, "claude-2.1.312-empty-162.txt"), screenFixture(t, "claude-2.1.312-empty-162.ansi")
	f.setScreens(pane, plain, ansi)
	f.after(func(c herdrCall) {
		if c.Method != "agent.prompt" {
			return
		}
		cmd := str(c.Params["text"])
		if cmd == terminal.UltracodeCommand(true) {
			f.setScreens(pane, plain+"\n❯ "+cmd+"\n  ⎿ Ultracode on (this session only): dynamic workflows on every task. Effort stays high.\n", ansi)
		}
		if cmd == terminal.UltracodeCommand(false) {
			f.setScreens(pane, plain+"\n❯ "+cmd+"\n  ⎿ Ultracode off. Effort stays high.\n", ansi)
		}
	})
}

func requestUltra(t *testing.T, n *Node, on bool) error {
	t.Helper()
	_, err := request(t, n, "session.ultracode", map[string]any{"session_id": sidA, "ultracode": on})
	return err
}

func TestHerdrUltracodeQueuedDraftIsPreserved(t *testing.T) {
	n, f, _ := herdrNode(t)
	a := claudeAgent(sidA, proto.StatusBlocked, "w1:p1", "w1:t1", "w1", "/tmp/project", "")
	seedAgents(t, n, f, a)
	if err := requestUltra(t, n, true); err != nil {
		t.Fatal(err)
	}
	a["agent_status"] = proto.StatusDone
	seedAgents(t, n, f, a)
	f.setScreens("w1:p1", screenFixture(t, "claude-2.1.312-typed-162.txt"), screenFixture(t, "claude-2.1.312-typed-162.ansi"))
	if err := n.send(context.Background(), sidA, "next task", nil, sendOpts{}); err == nil {
		t.Fatal("draft was overwritten")
	}
	if got := f.trace("agent.prompt", "pane.send_keys", "pane.send_text"); len(got) != 0 {
		t.Fatal(got)
	}
	n.mu.Lock()
	pending := n.ultracodeLocked(sidA).pending
	n.mu.Unlock()
	if pending == nil || !*pending {
		t.Fatal("lost queued request")
	}
}

func TestHerdrUltracodeVersionUsesSessionInsteadOfDefault(t *testing.T) {
	n, f, home := herdrNode(t)
	cwd := mkdir(t, filepath.Join(home, "project"))
	path := writeTranscript(t, home, cwd, sidA, time.Now(), `{"type":"assistant","timestamp":"2026-01-01T00:00:00Z","version":"2.1.283","message":{"model":"opus","content":[{"type":"text","text":"Done"}]}}`)
	n.paths[sidA] = path
	n.claudeV.set("2.1.318")
	seedAgents(t, n, f, claudeAgent(sidA, proto.StatusDone, "w1:p1", "w1:t1", "w1", cwd, ""))
	if err := requestUltra(t, n, true); err == nil || !strings.Contains(err.Error(), "升级") {
		t.Fatal(err)
	}
	if got := f.trace("agent.prompt"); len(got) != 0 {
		t.Fatal(got)
	}
	s := byID(listSessions(t, n))[sidA]
	if !strings.Contains(s.UltracodeNote, "升级") || s.Capabilities == nil || s.Capabilities.Ultracode == nil || *s.Capabilities.Ultracode {
		t.Fatalf("old terminal: %+v, note %q", s.Capabilities, s.UltracodeNote)
	}
}

func TestStartUltracodeBeforeFirstPrompt(t *testing.T) {
	n, f, home := herdrNode(t)
	cwd := mkdir(t, filepath.Join(home, "project"))
	startPane(t, f, screenFixture(t, "claude-2.1.312-empty-162.txt"), screenFixture(t, "claude-2.1.312-empty-162.ansi"))
	plain, ansi := screenFixture(t, "claude-2.1.312-empty-162.txt"), screenFixture(t, "claude-2.1.312-empty-162.ansi")
	f.after(func(c herdrCall) {
		if c.Method != "agent.prompt" {
			return
		}
		text := str(c.Params["text"])
		if text == terminal.UltracodeCommand(true) {
			f.setScreens("w1:p2", plain+"\n❯ "+text+"\n  ⎿ Ultracode on (this session only): dynamic workflows on every task. Effort stays low.\n", ansi)
		} else {
			writeUserLine(t, home, cwd, startedID(f), text)
		}
	})
	_, err := request(t, n, "session.start", map[string]any{"cwd": cwd, "workspace_id": "w1", "prompt": "fix the build", "ultracode": true, "effort": "low"})
	if err != nil {
		t.Fatal(err)
	}
	n.firstWait.Wait()
	got := f.trace("agent.prompt")
	if len(got) != 2 || !strings.Contains(got[0], "/effort ultracode on") || !strings.Contains(got[1], "fix the build") {
		t.Fatalf("wrong start order: %v", got)
	}
	for _, c := range f.trace("pane.send_input") {
		if strings.Contains(c, "--effort ultracode") {
			t.Fatal(c)
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".claude", "settings.json")); !os.IsNotExist(err) {
		t.Fatalf("settings touched: %v", err)
	}
}

// These screens are synthetic, using the issue's verdicts and the installed
// CLI's static strings. No real Claude session or personal transcript is used.
func TestUltracodeScreenFixtures(t *testing.T) {
	for _, tc := range []struct {
		name  string
		on    bool
		value *bool
		note  string
	}{
		{"on", true, ultraBool(true), ""}, {"off", false, ultraBool(false), ""},
		{"workflows", true, nil, "工作流"}, {"model", true, nil, "Sonnet"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			value, note, _ := ultracodeOutcome(screenFixture(t, "claude-2.1.318-ultracode-"+tc.name+".txt"), tc.on)
			if (value == nil) != (tc.value == nil) || value != nil && *value != *tc.value || !strings.Contains(note, tc.note) {
				t.Fatalf("value=%v note=%q", value, note)
			}
		})
	}
}

func TestHerdrUltracodeAppliesQueuedRequestOnExplicitSend(t *testing.T) {
	n, f, _ := herdrNode(t)
	a := claudeAgent(sidA, proto.StatusWorking, "w1:p1", "w1:t1", "w1", "/tmp/project", "")
	seedAgents(t, n, f, a)
	ultraScreens(t, f, "w1:p1")
	if err := requestUltra(t, n, true); err != nil {
		t.Fatal(err)
	}
	a["agent_status"] = proto.StatusDone
	seedAgents(t, n, f, a)
	if s := byID(listSessions(t, n))[sidA]; !s.UltracodePending {
		t.Fatal("listing sessions consumed the pending setting")
	}
	if got := f.trace("agent.prompt", "pane.send_keys", "pane.send_text"); len(got) != 0 {
		t.Fatalf("listing sessions typed into the pane: %v", got)
	}
	if err := n.send(t.Context(), sidA, "Continue", nil, sendOpts{}); err != nil {
		t.Fatal(err)
	}
	if s := byID(listSessions(t, n))[sidA]; s.Ultracode == nil || !*s.Ultracode || s.UltracodePending {
		t.Fatalf("explicit send did not apply the queued setting: %+v", s)
	}
}

func TestUltracodeRefusesAssistantAndOtherAgents(t *testing.T) {
	n, f, home := herdrNode(t)
	n.state.Put(sidA, sessions.Record{Cwd: filepath.Join(home, ".persona", "assistant")})
	if err := requestUltra(t, n, true); err == nil {
		t.Fatal("assistant accepted ultracode")
	}
	seedAgents(t, n, f, agentOf("codex", sidA, proto.StatusIdle, "w1:p1", "w1:t1", "w1", "/tmp/project", ""))
	if err := requestUltra(t, n, true); err == nil {
		t.Fatal("Codex accepted ultracode")
	}
	if got := f.trace("agent.prompt"); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestUltracodeOwnStartupDoesNotSwallowExternalResume(t *testing.T) {
	n, _, _ := herdrNode(t)
	n.beginUltracodeProcess(sidA, false, true, time.Now().Add(-time.Second))
	n.mu.Lock()
	u := n.ultracodeLocked(sidA)
	u.Value, u.At = ultraBool(true), time.Now()
	n.mu.Unlock()
	n.ultracodeHook(sockRequest{}, hookInput{SessionID: sidA, HookEventName: "SessionStart", Source: "resume"})
	n.mu.Lock()
	defer n.mu.Unlock()
	u = n.ultracodeLocked(sidA)
	if u.Value == nil || *u.Value || u.LostAt == nil {
		t.Fatalf("external resume skipped: %+v", u)
	}
}

func TestUltracodeIgnoresVerdictFromPreviousProcess(t *testing.T) {
	n, f, _ := herdrNode(t)
	seedAgents(t, n, f, claudeAgent(sidA, proto.StatusIdle, "w1:p1", "w1:t1", "w1", "/tmp/project", ""))
	plain, ansi := screenFixture(t, "claude-2.1.312-empty-162.txt"), screenFixture(t, "claude-2.1.312-empty-162.ansi")
	f.setScreens("w1:p1", plain, ansi)
	f.after(func(c herdrCall) {
		if c.Method == "agent.prompt" {
			n.beginUltracodeProcess(sidA, true, false, time.Now())
			f.setScreens("w1:p1", plain+"\n❯ /effort ultracode on\n  ⎿ Ultracode on (this session only): dynamic workflows on every task. Effort stays high.\n", ansi)
		}
	})
	if err := requestUltra(t, n, true); err == nil {
		t.Fatal("previous process verdict accepted")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	u := n.ultracodeLocked(sidA)
	if u.Value == nil || *u.Value || u.note != "" {
		t.Fatalf("new process polluted: %+v", u)
	}
}
