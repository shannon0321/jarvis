package node

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
)

// An older hub still names a runtime (assistant.warm, assistant.send, session.send, a guest's start and a meeting's
// room): the node ignores it. Every conversation starts on the CLI command (claude -p through the launcher), a message
// on one already running goes to the same process, and nothing of another runtime is unpacked.
func TestAssistantIgnoresARuntimeFromAnOlderHub(t *testing.T) {
	for _, runtime := range []any{"agentsdk", "cli", "another", nil} {
		name, _ := json.Marshal(runtime)
		t.Run("runtime="+string(name), func(t *testing.T) {
			f := cliTest(t)
			cwd := t.TempDir()
			call := func(method string, params map[string]any) string {
				t.Helper()
				params["runtime"] = runtime
				raw, err := nodeCall(t, f.n, method, params)
				if err != nil {
					t.Fatalf("%s: %v", method, err)
				}
				var out struct {
					SessionID string `json:"session_id"`
				}
				_ = json.Unmarshal(raw, &out)
				return out.SessionID
			}
			onCLI := func(what string, p *assistantProc) {
				t.Helper()
				if p == nil || !slices.Contains(p.cmd.Args, "-ic") || !slices.Contains(p.cmd.Args, "--input-format") {
					t.Fatalf("%s does not run claude -p through the launcher: %+v", what, p)
				}
			}

			call("assistant.warm", map[string]any{"launcher": "claude", "cwd": cwd, "model_fingerprint": "fp"})
			f.n.mu.Lock()
			running := len(f.n.procs) + len(f.n.akeys)
			f.n.mu.Unlock()
			if running != 0 {
				t.Fatal("legacy warm call started a process")
			}

			id := call("assistant.send", map[string]any{"launcher": "claude", "cwd": cwd, "text": "hello", "model_fingerprint": "fp"})
			f.idle(t, id)
			first := f.proc(id)
			onCLI("a new conversation", first)
			if !strings.Contains(f.file("cli-argv"), "--session-id "+id) {
				t.Fatalf("claude args: %s", f.file("cli-argv"))
			}

			call("session.send", map[string]any{"session_id": id, "text": "again", "model_fingerprint": "fp"})
			f.idle(t, id)
			if f.proc(id) != first {
				t.Fatal("a runtime on session.send restarted the conversation")
			}
			if strings.Count(f.file("stdin.jsonl"), `"type":"user"`) != 2 {
				t.Fatalf("messages written: %s", f.file("stdin.jsonl"))
			}

			guest := call("assistant.send", map[string]any{"launcher": "claude", "cwd": t.TempDir(), "text": "hi",
				"guest": map[string]any{"tools": []string{"lark_agent_reply"}}})
			onCLI("a guest", f.proc(guest))
			if args := f.proc(guest).cmd.Args; !slices.Contains(args, "--strict-mcp-config") {
				t.Fatalf("the guest's args: %q", args)
			}

			rec := "0f8fad5b-d9cb-469f-a165-70867728950e"
			out, err := f.n.assistantGuestPrepare(json.RawMessage(`{"dir":".persona/guest-meeting/` + rec + `","rules_md":"# room","kind":"meeting"}`))
			if err != nil {
				t.Fatal(err)
			}
			roomDir, _ := out.(map[string]any)["cwd"].(string)
			room := "7d4a3c1e-1111-4222-8333-444455556666"
			if got := call("assistant.send", map[string]any{"launcher": "claude", "cwd": roomDir, "text": "the header",
				"new_session_id": room, "guest": map[string]any{"tools": []string{"meeting_lines"}, "kind": guestMeeting}}); got != room {
				t.Fatalf("the room started as %q, want %q", got, room)
			}
			onCLI("a meeting's room", f.proc(room))

			if _, err := os.Stat(filepath.Join(f.n.dir, "runtime-packages")); !os.IsNotExist(err) {
				t.Fatalf("a runtime package was unpacked: %v", err)
			}
			for _, sid := range []string{id, guest, room} {
				st, _ := f.n.state.Get(sid)
				if raw, _ := json.Marshal(st); strings.Contains(string(raw), `"runtime"`) {
					t.Fatalf("the state records a runtime: %s", raw)
				}
			}
		})
	}
}

// A conversation an older node ran on the Agent SDK: the hub's state for it has the launcher and the profile that node
// chose (never a runtime), and its transcript was started by the SDK. It continues on the CLI: the selected Claude launcher resumes
// the same conversation id in the profile its state recorded, whether an older hub still names the SDK runtime or a
// current one names none; the state the node writes back has no runtime.
func TestAssistantResumesAConversationAnOlderNodeRanOnAnotherRuntime(t *testing.T) {
	for _, hub := range []string{"older hub", "current hub"} {
		t.Run(hub, func(t *testing.T) {
			f, real := resumeTest(t)
			n := f.n
			id := "a5500000-0000-4000-8000-000000000901"
			cwd := filepath.Join(n.dir, "assistant")
			profile := filepath.Join(n.dir, "profiles", "claude")
			writeRunTranscript(t, profile, cwd, id, "sdk-ts")
			// state.load's answer for the conversation, as the hub keeps it.
			load := []byte(`{"sessions":{"` + id + `":{"launcher":"claude","cwd":` + jsonString(t, cwd) + `,` +
				`"model_fingerprint":"fp-main","config_dir":` + jsonString(t, profile) + `,` +
				`"is_main":true,"started_at":"2026-11-01T00:00:00Z"}}}`)
			var res struct {
				Sessions map[string]sessions.Record `json:"sessions"`
			}
			if err := json.Unmarshal(load, &res); err != nil {
				t.Fatal(err)
			}
			n.state.Merge(res.Sessions)

			params := map[string]any{"session_id": id, "launcher": "claude", "cwd": cwd, "text": "hello", "model_fingerprint": "fp-main", "is_main": true}
			if hub == "older hub" {
				params["runtime"] = "agentsdk"
			} else {
				params["idle_compaction"] = map[string]any{"release_minutes": 45}
			}
			raw, err := nodeCall(t, n, "assistant.send", params)
			if err != nil {
				t.Fatalf("resume failed: %v (claude saw %q)", err, f.file("cli-profile"))
			}
			var out struct {
				SessionID string `json:"session_id"`
			}
			if json.Unmarshal(raw, &out) != nil || out.SessionID != id {
				t.Fatalf("answered %s, want the same conversation %s", raw, id)
			}
			p := f.proc(id)
			if p == nil {
				t.Fatal("no process")
			}
			f.idle(t, id)
			p.mu.Lock()
			short, long := p.releaseDue(p.lastActive.Add(21*time.Minute)), p.releaseDue(p.lastActive.Add(46*time.Minute))
			p.mu.Unlock()
			if short != (hub == "older hub") || !long {
				t.Fatalf("release policy for %s: 21m=%v 46m=%v", hub, short, long)
			}
			if i := slices.Index(p.cmd.Args, "--resume"); i < 0 || i+1 >= len(p.cmd.Args) || p.cmd.Args[i+1] != id ||
				!slices.Contains(p.cmd.Args, "-ic") || slices.Contains(p.cmd.Args, "--session-id") ||
				!slices.Contains(p.cmd.Args, "-p") || !strings.Contains(strings.Join(p.cmd.Args, " "), filepath.Join(real, "bin", "claude")) {
				t.Fatalf("not claude -p itself resuming %s: %q", id, p.cmd.Args)
			}
			if got := shellcmd.EnvValue(p.cmd.Environ(), "CLAUDE_CONFIG_DIR"); !sameScopePath(got, profile) {
				t.Fatalf("process profile %q, want %q", got, profile)
			}
			cliWait(t, "claude's profile", func() bool { return f.file("cli-profile") != "" })
			if got := strings.TrimSuffix(f.file("cli-profile"), "\n"); !sameScopePath(strings.TrimPrefix(got, "set:"), profile) {
				t.Fatalf("claude ran in profile %q, want %q", got, profile)
			}
			st, _ := n.state.Get(id)
			if !sameScopePath(st.ConfigDir, profile) || st.Launcher != "claude" {
				t.Fatalf("state %+v", st)
			}
			if b, _ := json.Marshal(st); strings.Contains(string(b), `"runtime"`) {
				t.Fatalf("the state written back records a runtime: %s", b)
			}
		})
	}
}

// writeRunTranscript writes assistant conversation id's transcript in profile: a user line and an answer that a
// Claude Code started through entrypoint wrote.
func writeRunTranscript(t *testing.T, profile, cwd, id, entrypoint string) {
	t.Helper()
	ep := jsonString(t, entrypoint)
	writeFile(t, filepath.Join(profile, "projects", "-assistant", id+".jsonl"),
		`{"type":"user","cwd":`+jsonString(t, cwd)+`,"entrypoint":`+ep+`,"message":{"role":"user","content":"earlier"}}`+"\n"+
			`{"type":"assistant","entrypoint":`+ep+`,"message":{"role":"assistant","content":[{"type":"text","text":"ok"}]}}`+"\n")
}

func TestAssistantRespectsLauncherProfileOnHistoricalSessions(t *testing.T) {
	for _, started := range []string{"sdk-ts", "sdk-cli"} {
		t.Run(started, func(t *testing.T) {
			f, _ := resumeTest(t)
			n := f.n
			own := filepath.Join(n.home, ".claude-work")
			writeFile(t, filepath.Join(n.home, ".zshrc"), `alias claude='CLAUDE_CONFIG_DIR=`+shellQuote(own)+` claude'`+"\n")
			id := "a5500000-0000-4000-8000-000000000902"
			cwd := filepath.Join(n.dir, "assistant")
			profile := filepath.Join(n.dir, "profiles", "claude")
			writeRunTranscript(t, profile, cwd, id, started)
			putSessionState(t, n, id, map[string]any{"launcher": "claude", "cwd": cwd, "config_dir": profile})
			_, err := nodeCall(t, n, "assistant.send", map[string]any{"session_id": id, "launcher": "claude", "cwd": cwd, "text": "hello", "model_fingerprint": "fp-main"})
			if err == nil || !strings.Contains(err.Error(), "conflicts with the launcher's own profile") || f.proc(id) != nil {
				t.Fatalf("resume = %v, expected profile conflict before spawning", err)
			}
		})
	}
}

// A CLI conversation's execution fingerprint is the one a node before #9799 computed for it (golden), so a node update
// does not restart the conversations it runs; a runtime of "cli" counted as none there.
func TestCLIExecutionFingerprintIsUnchanged(t *testing.T) {
	n, _ := testNode(t)
	for _, c := range []struct {
		m    modelExecution
		want string
	}{
		{modelExecution{}, "5544069c813ca3c85cbaad795109f79164da3209f4af64a29c0def96499ce994"},
		{modelExecution{Model: "claude-opus-4-1", Effort: "high", UseEffort: true, Fingerprint: "binding-1", IsMain: true,
			FollowsSetting: true, MainCompactWindow: 400000},
			"a0bc5e4367987151eefe138e517e68f065c04e4db3ba45221c58cfb53c92a29d"},
		// what an older node computed for {Model, Fingerprint, Runtime: "cli"}
		{modelExecution{Model: "claude-opus-4-1", Fingerprint: "binding-1"}, "5c300fcdd50cbc8adced417983961abdc858273c17bee69eb73debdff7fccc65"},
	} {
		if got := n.executionFingerprint("claude", c.m); got != c.want {
			raw, _ := json.Marshal(c.m)
			t.Errorf("%s: fingerprint %s, want %s", raw, got, c.want)
		}
	}
}
