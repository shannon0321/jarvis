package node

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The model menu advertises Codex's native levels for a custom launcher. Both a first message's explicit effort and
// an effort from Model Settings must reach turn/start unchanged; the launcher's spelling must not make it Claude.
func TestCodexAssistantAliasDeliversNativeEffort(t *testing.T) {
	for _, tc := range []struct {
		name, explicit, configured string
	}{
		{"explicit ultra", "ultra", "ultra"},
		{"explicit minimal", "minimal", "minimal"},
		{"configured ultra", "", "ultra"},
		{"configured minimal", "", "minimal"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := codexTestNode(t)
			probedLaunchers(t, map[string]string{"cx_test": "codex"})
			withFakeHub(t, n)
			cwd := t.TempDir()
			p, c, f := newFakeCodex(t, n, cwd)
			f.results["thread/start"] = map[string]any{"thread": map[string]any{"id": testThread}, "model": "example"}
			f.results["turn/start"] = map[string]any{"turn": map[string]any{"id": "turn-1", "status": "inProgress"}}
			if err := c.start(context.Background(), "", cwd, false); err != nil {
				t.Fatal(err)
			}
			execution := modelExecution{Effort: tc.configured, UseEffort: true, Fingerprint: "configured-effort"}
			p.model = execution
			p.cmd = &exec.Cmd{}
			p.fingerprint = n.executionFingerprint("cx_test", p.model)
			n.procs[testThread] = p
			n.state.Put(testThread, sessions.Record{Launcher: "cx_test", Cwd: cwd, ModelEffort: execution.Effort, ModelFingerprint: execution.Fingerprint})
			id, err := n.assistantSend(context.Background(), testThread, cwd, "cx_test", "hello", nil, proto.ModeBypass, tc.explicit,
				execution)
			if err != nil || id != testThread {
				t.Fatalf("start: id %q err %v", id, err)
			}
			turns := f.sent("turn/start")
			if len(turns) != 1 {
				t.Fatalf("turn/start calls: %d", len(turns))
			}
			var turn map[string]any
			if err := json.Unmarshal(turns[0].Params, &turn); err != nil {
				t.Fatal(err)
			}
			if turn["effort"] != tc.configured {
				t.Fatalf("native effort = %v, want %q", turn["effort"], tc.configured)
			}

			if err := f.push(map[string]any{"method": "turn/completed", "params": map[string]any{
				"threadId": testThread, "turn": map[string]any{"id": "turn-1", "status": "completed"},
			}}); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "first turn completed", func() bool {
				p.mu.Lock()
				defer p.mu.Unlock()
				return !p.busy && c.turn() == ""
			})
			// A follow-up inherits both the custom launcher and effort from the saved conversation.
			if id, err := n.assistantSend(context.Background(), testThread, cwd, "", "Continue", nil, "", ""); err != nil || id != testThread {
				t.Fatalf("follow-up: id %q err %v", id, err)
			}
			turns = f.sent("turn/start")
			if len(turns) != 2 {
				t.Fatalf("follow-up turn/start calls: %d", len(turns))
			}
			if err := json.Unmarshal(turns[1].Params, &turn); err != nil {
				t.Fatal(err)
			}
			if turn["effort"] != tc.configured || len(f.sent("thread/start")) != 1 {
				t.Fatalf("follow-up lost the native effort or restarted the thread: %v", turn)
			}
		})
	}
}

func TestAssistantAliasEffortValidationKeepsAgentBoundaries(t *testing.T) {
	n := codexTestNode(t)
	probedLaunchers(t, map[string]string{"coding-gateway": "codex", "chat-gateway": "claude"})
	for _, tc := range []struct {
		launcher, mode, effort, errorText string
	}{
		{"coding-gateway", "", "ultra", ""},
		{"coding-gateway", "", "minimal", ""},
		{"chat-gateway", "", "ultra", "unknown effort level"},
		{"chat-gateway", "", "minimal", "unknown effort level"},
		{"coding-gateway", "", "made-up", "unknown effort level"},
		{"coding-gateway", "made-up", "ultra", "unknown permission mode"},
		{"chat-gateway", "plan", "max", ""},
	} {
		err := n.validAssistantModes(context.Background(), tc.launcher, tc.mode, tc.effort)
		if tc.errorText == "" && err != nil || tc.errorText != "" && (err == nil || !strings.Contains(err.Error(), tc.errorText)) {
			t.Errorf("%s/%s/%s: %v, want %q", tc.launcher, tc.mode, tc.effort, err, tc.errorText)
		}
	}
}

func TestCodexAssistantColdSpawnPinsNativeCLIAndAcceptsUltra(t *testing.T) {
	const plainThread = "00000000-0000-4000-8000-000000000001"
	fakeCodexHome(t, plainThread)
	home := os.Getenv("HOME")
	for _, rc := range []string{".bashrc", ".zshrc"} {
		writeFile(t, filepath.Join(home, rc), "provider() { PERSONA_FAKE_CODEX_THREAD="+testThread+" command codex \"$@\"; }\nalias codex=provider\n")
	}
	n := codexTestNode(t)
	probedLaunchers(t, map[string]string{"codex": "codex"})
	withFakeHub(t, n)
	cwd := t.TempDir()
	execution := modelExecution{Effort: "ultra", UseEffort: true, Fingerprint: "configured-effort", Speed: "fast"}
	id, err := n.assistantSend(t.Context(), "", cwd, "codex", "", nil, proto.ModeBypass, "ultra", execution)
	if err != nil {
		t.Fatal(err)
	}
	n.mu.Lock()
	p := n.procs[id]
	n.mu.Unlock()
	if p == nil {
		t.Fatal("no new process")
	}
	t.Cleanup(p.stop)
	var row proto.Session
	p.cx.speedRow(&row)
	if row.ServiceTier != "priority" {
		t.Fatalf("Assistant thread speed: %q", row.ServiceTier)
	}
	if p.agent != "codex" || p.model.Effort != "ultra" || p.id != plainThread {
		t.Fatalf("native process: agent=%q effort=%q id=%q", p.agent, p.model.Effort, p.id)
	}
}

func TestAssistantSpawnsKeepModelAndAgentValidation(t *testing.T) {
	n := codexTestNode(t)
	if _, err := n.spawnCodexWithMode("", t.TempDir(), "coding-gateway", false, "", modelExecution{Model: "not a model", Effort: "ultra"}); err == nil || err.Error() != "invalid model" {
		t.Fatalf("invalid Codex model: %v", err)
	}
	// A call already dispatched to Claude must not acquire Codex-only levels from the command's spelling.
	if _, err := n.spawnClaude("", t.TempDir(), "codex", false, modelExecution{Effort: "ultra"}); err == nil || !strings.Contains(err.Error(), "unknown effort level") {
		t.Fatalf("Claude spawn accepted Codex-only effort: %v", err)
	}
}
