package node

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/compat"
)

func TestAssistantPrepareSyncKeepsTrackSpaceLocal(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("instruction sync unavailable on this platform")
	}
	t.Setenv("PERSONA_SKILLS_DIR", t.TempDir())
	t.Setenv("PERSONA_PLUGIN_SKILLS_DIR", t.TempDir())
	n, _ := testNode(t)
	n.home = t.TempDir()
	n.dir, n.bin, n.logger = filepath.Join(n.home, compat.StateDir), "/opt/example/personad", log.New(io.Discard, "", 0)
	if err := os.MkdirAll(n.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	req := map[string]any{
		"dir": ".persona/tracks/qa-local", "rules_md": "# Legacy track",
		"space": map[string]string{"slug": "qa-local", "initial_space_md": "Initial local rules"},
		"instruction_sync": assistantwire.InstructionSync{
			SystemMD: "# Track rules", Rendered: assistantwire.NotesVersion{Text: "Personal note", Revision: 1},
		},
	}
	prepare := func() (string, *assistantwire.InstructionResult) {
		t.Helper()
		raw, _ := json.Marshal(req)
		out, err := n.handle(t.Context(), "assistant.prepare", raw)
		if err != nil {
			t.Fatal(err)
		}
		fields := out.(map[string]any)
		return fields["cwd"].(string), fields["instruction_sync"].(*assistantwire.InstructionResult)
	}
	dir, out := prepare()
	if out.Conflict != nil || out.Edit != nil {
		t.Fatalf("initial track prepare: %#v", out)
	}
	local := "These rules only apply on this computer"
	if err := os.WriteFile(filepath.Join(dir, "SPACE.md"), []byte(local), 0o600); err != nil {
		t.Fatal(err)
	}
	_, out = prepare()
	if out.Conflict != nil || out.Edit != nil {
		t.Fatalf("SPACE.md was treated as a notes edit: %#v", out)
	}
	b, err := os.ReadFile(filepath.Join(dir, "AGENTS.md"))
	if err != nil || !strings.Contains(string(b), local+"\n\n## About the user") ||
		!strings.HasSuffix(string(b), "Personal note\n<!-- persona:user-notes:end -->\n") {
		t.Fatalf("track document was not composed in order: %q, %v", b, err)
	}
}

func TestAssistantPrepareWritesSharedRulesAndRemovesLegacyGemini(t *testing.T) {
	t.Setenv("PERSONA_SKILLS_DIR", t.TempDir())
	t.Setenv("PERSONA_PLUGIN_SKILLS_DIR", t.TempDir())
	n, _ := testNode(t)
	n.dir, n.bin, n.logger = t.TempDir(), "/opt/example/personad", log.New(io.Discard, "", 0)
	prepare := func(params map[string]any) (cwd string) {
		t.Helper()
		params["dir"] = ".persona/assistant"
		raw, _ := json.Marshal(params)
		out, err := n.handle(t.Context(), "assistant.prepare", raw)
		if err != nil {
			t.Fatal(err)
		}
		return out.(map[string]any)["cwd"].(string)
	}
	params := map[string]any{
		"rules_md":             strings.Repeat("One standing rule.\n", 2_000),
		"agents_md":            "legacy variant",
		"agents_work_guide_md": "other legacy variant",
		"agents_md_split":      24_000,
	}
	cwd := prepare(params)
	stale := filepath.Join(cwd, "GEMINI.md")
	if err := os.WriteFile(stale, []byte("old overflow"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := prepare(params); got != cwd {
		t.Fatalf("prepared directory moved to %q", got)
	}
	for name, want := range map[string]string{"AGENTS.md": params["rules_md"].(string), "CLAUDE.md": "@AGENTS.md\n"} {
		b, err := os.ReadFile(filepath.Join(cwd, name))
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != want {
			t.Errorf("%s contains %d bytes, want the requested %d bytes", name, len(b), len(want))
		}
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("legacy GEMINI.md was not removed: %v", err)
	}
}

// Both prepare methods read the rules as rules_md and fall back to the legacy claude_md when it is empty: a new manager
// sends both with the same text, a manager from before rules_md sends claude_md alone.
func TestAssistantPrepareReadsRulesMDThenLegacyClaudeMD(t *testing.T) {
	t.Setenv("PERSONA_SKILLS_DIR", t.TempDir())
	t.Setenv("PERSONA_PLUGIN_SKILLS_DIR", t.TempDir())
	n, _ := testNode(t)
	n.dir, n.bin, n.logger = t.TempDir(), "/opt/example/personad", log.New(io.Discard, "", 0)
	for method, dir := range map[string]string{"assistant.prepare": ".persona/assistant", "assistant.guest_prepare": ".persona/guest"} {
		for _, tt := range []struct {
			name   string
			params map[string]string
			want   string
		}{
			{"rules_md alone", map[string]string{"rules_md": "# rules alone"}, "# rules alone"},
			{"claude_md alone, from an older manager", map[string]string{"claude_md": "# legacy alone"}, "# legacy alone"},
			{"an empty rules_md beside claude_md", map[string]string{"rules_md": "", "claude_md": "# legacy beside"}, "# legacy beside"},
			{"both, as a new manager sends them", map[string]string{"rules_md": "# both", "claude_md": "# both"}, "# both"},
			{"both differing", map[string]string{"rules_md": "# rules first", "claude_md": "# legacy second"}, "# rules first"},
		} {
			tt.params["dir"] = dir
			raw, _ := json.Marshal(tt.params)
			out, err := n.handle(t.Context(), method, raw)
			if err != nil {
				t.Fatalf("%s, %s: %v", method, tt.name, err)
			}
			cwd := out.(map[string]any)["cwd"].(string)
			for name, want := range map[string]string{"AGENTS.md": tt.want, "CLAUDE.md": "@AGENTS.md\n"} {
				if b, err := os.ReadFile(filepath.Join(cwd, name)); err != nil || string(b) != want {
					t.Errorf("%s, %s: %s is %q (%v), want %q", method, tt.name, name, b, err, want)
				}
			}
		}
	}
}

// Antigravity reads AGENTS.md again at every turn, also while the manager prepares another conversation's message in
// the same directory: the file is replaced whole when it changes, and left alone when it does not.
func TestAssistantPrepareReplacesInstructionsWhole(t *testing.T) {
	t.Setenv("PERSONA_SKILLS_DIR", t.TempDir())
	t.Setenv("PERSONA_PLUGIN_SKILLS_DIR", t.TempDir())
	n, _ := testNode(t)
	n.dir, n.bin, n.logger = t.TempDir(), "/opt/example/personad", log.New(io.Discard, "", 0)
	prepare := func(agents string) os.FileInfo {
		t.Helper()
		raw, _ := json.Marshal(map[string]string{"dir": ".persona/assistant", "rules_md": agents})
		out, err := n.handle(t.Context(), "assistant.prepare", raw)
		if err != nil {
			t.Fatal(err)
		}
		st, err := os.Stat(filepath.Join(out.(map[string]any)["cwd"].(string), "AGENTS.md"))
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	first := prepare("v1")
	if again := prepare("v1"); !os.SameFile(first, again) {
		t.Fatal("the same instructions were written again")
	}
	if changed := prepare("v2"); os.SameFile(first, changed) {
		t.Fatal("changed instructions were written into the file a reader may have open, not replaced")
	}
}

func TestClaudeInstructionsStaleWhenSharedRulesChange(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("CLAUDE.md", "@AGENTS.md\n")
	write("AGENTS.md", "shared rules")
	claude := &assistantProc{agent: "claude", cwd: dir, instructions: instructionsDigest(dir, "claude")}
	codex := &assistantProc{agent: "codex", cwd: dir, instructions: instructionsDigest(dir, "codex")}
	if claude.instructions == "" || claude.instructions == codex.instructions {
		t.Fatalf("digests: %q, %q", claude.instructions, codex.instructions)
	}
	write("AGENTS.md", "new shared rules")
	if !claude.instructionsStale() || codex.instructionsStale() {
		t.Fatal("a changed AGENTS.md must mark Claude's cached instructions stale")
	}
	claude.instructions = instructionsDigest(dir, "claude")
	write("CLAUDE.md", "for Claude, changed")
	if !claude.instructionsStale() {
		t.Fatal("Claude kept the process that read the old CLAUDE.md")
	}
	if instructionsDigest(t.TempDir(), "claude") != "" {
		t.Fatal("a directory without instructions has a digest")
	}
}

// rulesReader is a claude that keeps, per conversation, the instruction files Claude Code 2.1.358 gives its model: the
// working directory's with the project setting source, an added directory's whatever the sources, each path once.
const rulesReader = `case " $* " in *" stream-json "*) ;; *) exit ;; esac
for a in "$@"; do
	case $flag in
	--setting-sources) sources=$a ;;
	--add-dir) added=$a ;;
	--session-id | --resume) id=$a ;;
	esac
	flag=$a
done
case ,${sources-user,project,local}, in *,project,*) own=$(pwd -P) ;; esac
[ "$CLAUDE_CODE_ADDITIONAL_DIRECTORIES_CLAUDE_MD" = 1 ] && [ "$added" != "$own" ] || added=
for dir in $own $added; do
	[ "$(cat "$dir/CLAUDE.md")" = @AGENTS.md ] && cat "$dir/AGENTS.md"
done >"$HOME/read-$id"
read line
echo '{"type":"system","subtype":"init"}'
sleep 30
`

// The standing rules, About me among them, reach a main chat on every runtime and launcher: at its start, when it goes
// on after they changed, and in the new session a rollover starts. A launcher that keeps only the user's setting sources
// left every Claude chat without them.
func TestEveryRuntimeReadsTheStandingRules(t *testing.T) {
	const before, after = "rules\nabout me, first\n", "rules\nabout me, changed\n"
	write := func(t *testing.T, dir, rules string) {
		t.Helper()
		if err := writeAssistantRules(dir, rules); err != nil {
			t.Fatal(err)
		}
	}

	for _, launcher := range []string{"claude", "user-settings-only"} {
		t.Run("Claude on "+launcher, func(t *testing.T) {
			fakeClaudeHomeBash(t, rulesReader)
			home := os.Getenv("HOME")
			wrapper := "#!/bin/sh\nexec claude --setting-sources user \"$@\"\n"
			if err := os.WriteFile(filepath.Join(home, "bin", "user-settings-only"), []byte(wrapper), 0o700); err != nil {
				t.Fatal(err)
			}
			probedLaunchers(t, map[string]string{launcher: "claude"})
			n := codexTestNode(t)
			withFakeHub(t, n)
			dir := t.TempDir()
			cwd := filepath.Join(t.TempDir(), "linked") // a home reached through a symlink
			if err := os.Symlink(dir, cwd); err != nil {
				t.Fatal(err)
			}
			read := func(session, id string) string {
				t.Helper()
				ctx := context.Background()
				if session == "" {
					ctx = withNewID(ctx, id)
				}
				if _, err := n.assistantSend(ctx, session, cwd, launcher, "hello", nil, "", ""); err != nil {
					t.Fatal(err)
				}
				n.stopAssistant(id)
				got, err := os.ReadFile(filepath.Join(home, "read-"+id))
				if err != nil {
					t.Fatal(err)
				}
				return string(got)
			}
			const first, next = "0f8fad5b-d9cb-469f-a165-70867728950e", "7d4a3c1e-1111-4222-8333-444455556666"
			write(t, dir, before)
			if got := read("", first); got != before {
				t.Fatalf("a new chat read %q", got)
			}
			transcript := filepath.Join(home, first+".jsonl")
			if err := os.WriteFile(transcript, []byte(`{"type":"user","message":{"role":"user","content":"hello"}}`+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			n.setPath(first, transcript)
			write(t, dir, after)
			if got := read(first, first); got != after {
				t.Fatalf("the chat went on with %q", got)
			}
			if got := read("", next); got != after {
				t.Fatalf("the session after it read %q", got)
			}
		})
	}

	// Codex and the runtimes read AGENTS.md in the directory they are started in, whatever launches them.
	reads := func(t *testing.T, params json.RawMessage, want string) {
		t.Helper()
		var start struct {
			Cwd    string         `json:"cwd"`
			Config map[string]any `json:"config"`
		}
		if err := json.Unmarshal(params, &start); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(start.Cwd, "AGENTS.md"))
		if _, limited := start.Config["project_doc_max_bytes"]; err != nil || string(got) != want || limited {
			t.Fatalf("started with %s, which reads %q (%v)", params, got, err)
		}
	}
	t.Run("Codex", func(t *testing.T) {
		n, cwd := codexTestNode(t), t.TempDir()
		withFakeHub(t, n)
		for _, tc := range []struct{ method, rules string }{{"thread/start", before}, {"thread/resume", after}, {"thread/start", after}} {
			write(t, cwd, tc.rules)
			_, c, server := newFakeCodex(t, n, cwd)
			server.results[tc.method] = map[string]any{"thread": map[string]any{"id": testThread}}
			if err := c.start(context.Background(), testThread, cwd, tc.method == "thread/resume"); err != nil {
				t.Fatal(err)
			}
			reads(t, server.sent(tc.method)[0].Params, tc.rules)
		}
	})
	t.Run("Antigravity", func(t *testing.T) {
		n, hub := runtimeNode(t)
		assistantHub(hub)
		hello := assistantRuntimeHello()
		hello["runtime"], hello["launcher"] = "agy", "agy"
		host := dialRuntime(t, n, hello)
		cwd := filepath.Join(n.home, ".persona", "assistant")
		if err := os.MkdirAll(cwd, 0o700); err != nil {
			t.Fatal(err)
		}
		for i, rules := range []string{before, after} {
			write(t, cwd, rules)
			host.answer = func(method string, _ json.RawMessage) (any, error) {
				if method == "session.start" {
					return map[string]any{"session": map[string]any{"session_id": "agy-" + string(rune('a'+i)), "cwd": cwd, "status": "idle"}}, nil
				}
				return map[string]bool{"ok": true}, nil
			}
			if _, err := nodeCall(t, n, "assistant.send", map[string]any{"launcher": "agy", "cwd": cwd, "text": "hello"}); err != nil {
				t.Fatal(err)
			}
			reads(t, host.got("session.start")[i], rules)
		}
	})
}
