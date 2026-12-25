package node

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/files"
)

func hasGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestListDirMarksIgnored(t *testing.T) {
	hasGit(t)
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("build/\n*.log\n"), 0o600))
	must(os.Mkdir(filepath.Join(dir, "build"), 0o700))
	must(os.Mkdir(filepath.Join(dir, "src"), 0o700))
	must(os.WriteFile(filepath.Join(dir, "a.log"), nil, 0o600))
	must(os.WriteFile(filepath.Join(dir, "b.go"), nil, 0o600))

	n := &Node{home: dir}
	res, err := n.fileService().List(dir, "")
	must(err)
	ignored := map[string]bool{}
	for _, e := range res["entries"].([]files.DirEntry) {
		ignored[e.Name] = e.Ignored
	}
	want := map[string]bool{"build": true, "a.log": true, "src": false, "b.go": false, ".gitignore": false}
	for name, w := range want {
		if got, ok := ignored[name]; !ok || got != w {
			t.Errorf("%s: ignored=%v (listed %v), want %v", name, got, ok, w)
		}
	}

	// Outside a repository nothing is marked.
	plain := t.TempDir()
	must(os.WriteFile(filepath.Join(plain, "a.log"), nil, 0o600))
	res, err = (&Node{home: plain}).fileService().List(plain, "")
	must(err)
	for _, e := range res["entries"].([]files.DirEntry) {
		if e.Ignored {
			t.Errorf("%s marked ignored outside a repository", e.Name)
		}
	}
}

// A name git would read as pathspec magic (":!x", ":(glob)y") used to stop check-ignore with a fatal error at that
// name; it sorts before letters, so a.log and every other name after it lost its Ignored mark.
func TestListDirMarksIgnoredBesideMagicNames(t *testing.T) {
	hasGit(t)
	reviewGitEnv(t)
	list := func(odd []string) map[string]bool {
		t.Helper()
		dir := t.TempDir()
		gitIn(t, dir, "init", "-q")
		contents := map[string]string{".gitignore": "*.log\n", "a.log": "", "keep.txt": ""}
		for _, name := range odd {
			contents[name] = ""
		}
		for name, body := range contents {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		res, err := (&Node{home: dir}).fileService().List(dir, "")
		if err != nil {
			t.Fatal(err)
		}
		ignored := map[string]bool{}
		for _, e := range res["entries"].([]files.DirEntry) {
			if e.Name != ".git" {
				ignored[e.Name] = e.Ignored
			}
		}
		if len(ignored) != len(contents) {
			t.Fatalf("listed %v, want the %d files written", ignored, len(contents))
		}
		return ignored
	}
	want := map[string]bool{".gitignore": false, "a.log": true, "keep.txt": false}
	check := func(got map[string]bool, odd []string) {
		t.Helper()
		for name, w := range want {
			if got[name] != w {
				t.Errorf("with %q: %s ignored=%v, want %v", odd, name, got[name], w)
			}
		}
		for _, name := range odd {
			if got[name] {
				t.Errorf("with %q: %s marked ignored", odd, name)
			}
		}
	}
	check(list(nil), nil)
	if runtime.GOOS == "windows" { // ':' cannot be part of a file name there
		return
	}
	odd := []string{":!odd.txt", ":(glob)y", ":^x"}
	check(list(odd), odd)
}

// The RPC the hub calls: the JSON of fs.watch becomes the watched set, and an empty one releases it.
func TestFsWatchRPC(t *testing.T) {
	n, dir := testNode(t)
	changes := make(chan files.WatchChange, 8)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	n.fileService().StartWatch(ctx, func(ch files.WatchChange) { changes <- ch })
	defer n.fileService().CloseWatch()

	params, _ := json.Marshal(map[string]any{"dirs": []map[string]string{{"path": dir, "cwd": dir}}, "git": []string{}})
	if _, err := n.handle(ctx, "fs.watch", params); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case c := <-changes:
		if len(c.Dirs) != 1 || c.Dirs[0] != dir {
			t.Fatalf("event = %+v", c)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no fs.changed after edit")
	}
	if _, err := n.handle(ctx, "fs.watch", json.RawMessage(`{"dirs":[],"git":[]}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := n.handle(ctx, "fs.watch", json.RawMessage(`not json`)); err == nil {
		t.Fatal("a malformed call was accepted")
	}
}
