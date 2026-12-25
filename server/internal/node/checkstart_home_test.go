package node

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// A bare "~" is the machine's home, like "~/x" is x under it; the hub may not know the home yet and leave it to us.
func TestCheckStartExpandsHome(t *testing.T) {
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	abs := t.TempDir()
	n := &Node{home: home}
	for in, want := range map[string]string{
		"~":     home,
		"~/":    home,
		"~/src": filepath.Join(home, "src"),
		abs:     abs,
		"":      home,
	} {
		got, launcher, err := n.checkStart(in, "", "", "", "", "")
		if err != nil {
			t.Fatalf("checkStart(%q): %v", in, err)
		}
		if got != want || launcher != "claude" {
			t.Errorf("checkStart(%q) = %q %q, want %q claude", in, got, launcher, want)
		}
	}
	if _, _, err := n.checkStart("~/missing", "", "", "", "", ""); err == nil || rpcCode(err) != proto.CodeNoFolder {
		t.Errorf("checkStart(missing) = %v, want CodeNoFolder", err)
	}
	if _, _, err := n.checkStart("~/missing", "", startID, "", "", ""); err == nil || rpcCode(err) != proto.CodeWorkdirGone {
		t.Errorf("checkStart(resume missing) = %v, want CodeWorkdirGone", err)
	}
}

// A rejected directory has no pane, persistent owner record or inventory row, including for the Web asynchronous route.
func TestMissingDirectoryStartLeavesNoSession(t *testing.T) {
	for name, async := range map[string]bool{"sync": false, "async": true} {
		t.Run(name, func(t *testing.T) {
			n, host, home := herdrNode(t)
			missing := filepath.Join(home, "missing-project")
			out, err := request(t, n, "session.start", map[string]any{
				"session_id": startID, "cwd": missing, "async": async,
			})
			if err == nil || rpcCode(err) != proto.CodeNoFolder || out["session"] != nil {
				t.Fatalf("start: %v, %v (code=%q)", out, err, rpcCode(err))
			}
			if _, recorded := n.state.Get(startID); recorded || n.starts.get(startID) != nil {
				t.Fatal("refused session recorded as started")
			}
			if len(host.trace("tab.create", "workspace.create")) != 0 {
				t.Fatal("refused start created a terminal")
			}
			if rows := listSessions(t, n); len(rows) != 0 {
				t.Fatalf("inventory after refused start: %+v", rows)
			}
		})
	}
}

func TestStartCreateDirGuardrailsOnNode(t *testing.T) {
	n, _, home := herdrNode(t)
	projects := filepath.Join(home, "projects")
	worktreeRepo := filepath.Join(home, ".herdr", "worktrees", "repo")
	for _, dir := range []string{projects, worktreeRepo} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// Single-level creation succeeds when create_dir=true and parent exists.
	created := filepath.Join(projects, "fresh-project")
	got, _, err := n.checkStartWith(context.Background(), created, "", "", "", "", "", true, false)
	if err != nil || got != created {
		t.Fatalf("create_dir single-level: got %q, err %v", got, err)
	}
	if st, statErr := os.Stat(created); statErr != nil || !st.IsDir() {
		t.Fatalf("expected created dir: %v %v", st, statErr)
	}

	// Missing parent is rejected without recursive mkdir.
	missingParent := filepath.Join(projects, "nope", "child")
	if _, _, err := n.checkStartWith(context.Background(), missingParent, "", "", "", "", "", true, false); rpcCode(err) != proto.CodeNoFolder {
		t.Fatalf("missing parent: got %v, want CodeNoFolder", err)
	}
	if _, statErr := os.Stat(filepath.Dir(missingParent)); !os.IsNotExist(statErr) {
		t.Fatalf("parent directory must not be created")
	}

	// Worktree directory is rejected even when parent exists and create_dir=true.
	removedWT := filepath.Join(worktreeRepo, "task-gone")
	if _, _, err := n.checkStartWith(context.Background(), removedWT, "", "", "", "", "", true, false); rpcCode(err) != proto.CodeNoFolder {
		t.Fatalf("worktree create_dir: got %v, want CodeNoFolder", err)
	}
	if _, statErr := os.Stat(removedWT); !os.IsNotExist(statErr) {
		t.Fatalf("worktree directory must not be created")
	}

	// Resume never creates a directory even when create_dir=true.
	resumeGone := filepath.Join(projects, "resume-gone")
	if _, _, err := n.checkStartWith(context.Background(), resumeGone, "", startID, "", "", "", true, true); rpcCode(err) != proto.CodeWorkdirGone {
		t.Fatalf("resume create_dir: got %v, want CodeWorkdirGone", err)
	}
	if _, statErr := os.Stat(resumeGone); !os.IsNotExist(statErr) {
		t.Fatalf("resume must not create directory")
	}
}

func TestWorktreeStatusAndCodexResumeMissingDirCodes(t *testing.T) {
	n, _, home := herdrNode(t)
	existing := filepath.Join(home, "plain-dir")
	if err := os.Mkdir(existing, 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := n.handle(context.Background(), methodWorktreeStatus, []byte(`{"cwd":"`+existing+`"}`))
	if err != nil {
		t.Fatalf("worktree.status existing: %v", err)
	}
	if st, ok := raw.(proto.WorktreeStatus); !ok || st.Worktree {
		t.Fatalf("worktree.status existing = %#v, want Worktree=false", raw)
	}
	missing := filepath.Join(home, "no-such-dir")
	if _, err := n.handle(context.Background(), methodWorktreeStatus, []byte(`{"cwd":"`+missing+`"}`)); rpcCode(err) != proto.CodeNoFolder {
		t.Fatalf("worktree.status missing = %v, want CodeNoFolder", err)
	}
	err = n.resumeOtherWith(context.Background(), startID, sessions.Record{Cwd: missing, Launcher: "codex"}, "hi", nil)
	var re *rpc.Error
	if !errors.As(err, &re) || re.Code != proto.CodeWorkdirGone {
		t.Fatalf("resumeOtherWith missing = %v, want CodeWorkdirGone", err)
	}
}
