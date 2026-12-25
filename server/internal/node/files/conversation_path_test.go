package files

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// brainStore is a Config.ConversationPath like the node's (agyruntime.BrainPath): a conversation's brain named under
// home's Antigravity folder lives in store, except the conversation "native", whose store is that folder itself.
func brainStore(home, store string) func(string) (string, string, bool) {
	brain := filepath.Join(home, ".gemini", "antigravity-cli", "brain")
	return func(p string) (string, string, bool) {
		rel, err := filepath.Rel(brain, p)
		if err != nil || !filepath.IsLocal(rel) || rel == "." {
			return "", "", false
		}
		id, rest, _ := strings.Cut(filepath.ToSlash(rel), "/")
		if id == "native" {
			return "", "", false
		}
		root := filepath.Join(store, "brain", id)
		return filepath.Join(root, filepath.FromSlash(rest)), root, true
	}
}

// An Antigravity session names its artifacts under the isolated home it runs on (~/.gemini/antigravity-cli/brain/<id>/),
// which the node keeps in its own store: such a path, as ~/… or under the node's home, is read, listed, stat'ed and
// downloaded from that conversation's folder, and only from there: a link out of it, to another conversation's folder
// or anywhere else, is refused even when it dangles. Every other path, the same name of a conversation whose store is
// the home's own folder included, resolves against the node's home as before.
func TestAConversationsOwnProfilePathResolvesToItsFolderOnly(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	home, store := filepath.Join(base, "home"), filepath.Join(base, "node", "agy-language-server", "history")
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	symlink := func(target, link string) {
		t.Helper()
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("symlinks: %v", err)
		}
	}
	a, b := filepath.Join(store, "brain", "conv-a"), filepath.Join(store, "brain", "conv-b")
	write(filepath.Join(a, "task.md"), "plan of a")
	write(filepath.Join(b, "secret.md"), "plan of b")
	write(filepath.Join(base, "outside.md"), "not a conversation's")
	write(filepath.Join(home, "notes", "task.md"), "the home's own")
	write(filepath.Join(home, ".gemini", "antigravity-cli", "brain", "native", "task.md"), "a native conversation's")
	symlink(filepath.Join("..", "conv-b", "secret.md"), filepath.Join(a, "to-b"))
	symlink(filepath.Join(base, "outside.md"), filepath.Join(a, "out"))
	symlink(filepath.Join(base, "missing.md"), filepath.Join(a, "dangling"))
	config := testConfig(home)
	config.RealPath, config.StatPath, config.OffLimits = nil, nil, nil // the node's own path guard
	config.ConversationPath = brainStore(home, store)
	n := New(config)
	named := func(rest string) string { return "~/.gemini/antigravity-cli/brain/" + rest }

	for _, asked := range []string{named("conv-a/task.md"), filepath.Join(home, ".gemini", "antigravity-cli", "brain", "conv-a", "task.md")} {
		fc, err := n.Read(asked, "", 0, false)
		if err != nil || fc.Text != "plan of a" || fc.Path != filepath.Join(a, "task.md") {
			t.Fatalf("%s: %+v, %v", asked, fc, err)
		}
	}
	if fc, err := n.Read(named("conv-a"), "", 0, false); err != nil || !fc.IsDir || len(fc.Entries) != 4 {
		t.Fatalf("the conversation's folder: %+v, %v", fc, err)
	}
	for asked, want := range map[string]string{"~/notes/task.md": "the home's own", named("native/task.md"): "a native conversation's"} {
		if fc, err := n.Read(asked, "", 0, false); err != nil || fc.Text != want {
			t.Fatalf("%s resolves against the home: %+v, %v", asked, fc, err)
		}
	}
	if path, f, _, err := n.OpenRegular(named("conv-a/task.md"), ""); err != nil || path != filepath.Join(a, "task.md") {
		t.Fatalf("download: %q %v", path, err)
	} else {
		f.Close()
	}

	for _, rest := range []string{"conv-a/to-b", "conv-a/out", "conv-a/dangling"} {
		if _, err := n.Read(named(rest), "", 0, false); !errors.Is(err, ErrLeavesConversation) {
			t.Errorf("read %s: %v", rest, err)
		}
		if _, f, _, err := n.OpenRegular(named(rest), ""); !errors.Is(err, ErrLeavesConversation) {
			if f != nil {
				f.Close()
			}
			t.Errorf("download %s: %v", rest, err)
		}
	}
	// A name that climbs out of the brain folder is no conversation's: it is the home's, where nothing is.
	if _, err := n.Read(named("conv-a/../../../../outside.md"), "", 0, false); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("climbing out: %v", err)
	}

	got := n.Stat([]string{named("conv-a/task.md"), named("conv-a/to-b"), named("conv-a/out"), named("conv-a/nope.md"), "~/notes/task.md"}, "")
	want := []string{"file", "missing", "missing", "missing", "file"}
	for i, s := range got {
		if s.Kind != want[i] {
			t.Errorf("stat %q: %s, want %s", s.Path, s.Kind, want[i])
		}
	}
	if s := n.Stat([]string{named("conv-a/task.md"), named("conv-a/to-b")}, "", true); s[0].Kind != "file" || s[1].Kind != "missing" {
		t.Errorf("stat with detail: %+v", s)
	}
}
