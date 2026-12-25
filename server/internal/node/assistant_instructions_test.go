package node

import (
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
