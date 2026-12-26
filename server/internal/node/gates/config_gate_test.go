package gates

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
)

// A file tool that would write one of Persona's hook, role or launcher files is held for the owner, through links too;
// reading them, writing elsewhere and a repository's own .persona are not.
func TestWritingAGuardedFileWaitsForTheOwner(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	state := filepath.Join(home, ".persona")
	repo := filepath.Join(home, "repo")
	scripts := filepath.Join(home, "scripts")
	for _, dir := range []string{filepath.Join(state, "assistant"), filepath.Join(state, "hooks"), filepath.Join(repo, ".persona", "hooks"), scripts} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{
		filepath.Join(home, compat.StateDir):       state,
		filepath.Join(repo, "new-hook.json"):       filepath.Join(state, "hooks", "new.json"), // not there yet
		filepath.Join(repo, "relative-link.json"):  filepath.Join("..", ".persona", "roles", "r.json"),
		filepath.Join(repo, "elsewhere-link.json"): filepath.Join(repo, "plain.json"),
		filepath.Join(repo, "linkdir"):             filepath.Join(state, "hooks", "newdir"), // a folder not there yet
		filepath.Join(repo, "reldir"):              filepath.Join("..", ".persona", "roles", "newdir"),
		filepath.Join(repo, "new-tool.sh"):         filepath.Join(scripts, "new.sh"),
		filepath.Join(scripts, "link.sh"):          filepath.Join(repo, "plain.sh"),
	} {
		if err := os.Symlink(target, link); err != nil {
			t.Skip("no symlinks here:", err)
		}
	}
	var guarded []string
	for _, name := range []string{"hooks", "roles", "app-server-launchers.json", "launcher-environment.json"} {
		guarded = append(guarded, filepath.Join(state, name))
	}
	g := New(Dependencies{Guarded: guarded, Home: home})
	for _, tc := range []struct {
		name, kind, key, path string
		held                  bool
	}{
		{"Write", "write", "file_path", filepath.Join(state, "hooks", "x.json"), true},
		{"Write", "write", "file_path", filepath.Join(state, "roles", "x.json"), true},
		{"Edit", "edit", "file_path", "~/.persona/roles/reviewer.json", true},
		{"MultiEdit", "edit", "file_path", "../hooks/a.json", true},
		{"NotebookEdit", "edit", "notebook_path", filepath.Join(home, compat.StateDir, "roles", "a.ipynb"), true},
		{"Write", "write", "file_path", filepath.Join(state, "app-server-launchers.json"), true},
		{"Edit", "edit", "file_path", filepath.Join(home, compat.StateDir, "launcher-environment.json"), true},
		{"Write", "write", "file_path", filepath.Join(repo, "new-hook.json"), true},
		{"Write", "write", "file_path", filepath.Join(repo, "relative-link.json"), true},
		{"Write", "write", "file_path", filepath.Join(repo, "linkdir", "x.json"), true},
		{"Write", "write", "file_path", filepath.Join(repo, "reldir", "sub", "x.json"), true},
		{"write_file", "write", "path", filepath.Join(state, "hooks", "x.json"), true},
		{"Write", "write", "file_path", filepath.Join(repo, "elsewhere-link.json"), false},
		{"Write", "write", "file_path", filepath.Join(state, "hooks.json"), false},
		{"Write", "write", "path", "~/scripts/nested/tool.sh", true},
		{"Write", "write", "path", filepath.Join(repo, "new-tool.sh"), true},
		{"Edit", "edit", "file_path", "~/scripts/link.sh", true},
		{"Read", "read", "path", "~/scripts/tool.sh", false},
		{"Edit", "edit", "file_path", "~/scripts-backup/tool.sh", false},
		{"Write", "write", "file_path", filepath.Join(state, "app-server-launchers.json.bak"), false},
		{"Write", "write", "file_path", filepath.Join(repo, ".persona", "hooks.json"), false},
		{"Write", "write", "file_path", filepath.Join(repo, ".persona", "hooks", "a.json"), false},
		{"Read", "read", "file_path", filepath.Join(state, "hooks", "x.json"), false},
		{"Bash", "execute", "command", "echo '{}' > ~/.persona/hooks/x.json", false}, // outside this gate
	} {
		raw, _ := json.Marshal(map[string]string{tc.key: tc.path})
		payload, _ := json.Marshal(hookwire.ToolPayload{ToolName: tc.name, ToolKind: tc.kind, ToolInput: raw})
		got, err := g.Config(context.Background(), hookwire.Invocation{Event: hookwire.PreToolCall,
			Session: hookwire.SessionContext{Cwd: filepath.Join(state, "assistant")}, Payload: payload})
		if err != nil || (got.Action == hookwire.AskOwner) != tc.held || tc.held && got.Reason == "" {
			t.Errorf("%s %s: %s %q, %v", tc.name, tc.path, got.Action, got.Reason, err)
		}
	}
	// A Mac's volume and Windows take either case for the same folder.
	payload, _ := json.Marshal(hookwire.ToolPayload{ToolName: "Write", ToolKind: "write",
		ToolInput: json.RawMessage(`{"file_path":"~/.persona/Hooks/x.json"}`)})
	for _, system := range []string{"darwin", "windows"} {
		folded := New(Dependencies{OS: system, Guarded: guarded, Home: home})
		if got, _ := folded.Config(context.Background(), hookwire.Invocation{Payload: payload}); got.Action != hookwire.AskOwner {
			t.Errorf("another case on %s: %s", system, got.Action)
		}
	}
}
