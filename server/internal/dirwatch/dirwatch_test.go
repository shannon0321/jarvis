package dirwatch

import (
	"bytes"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/fsnotify/fsnotify"
)

// fileDescriptors counts the process's open descriptors of directories and files, the ones a kqueue watch holds (the
// listing's own one included, the same in every count). The watcher's kqueue and pipe, closed by its reader after
// Close returns, are neither.
func fileDescriptors(t *testing.T) int {
	t.Helper()
	dir := "/dev/fd"
	if runtime.GOOS == "linux" {
		dir = "/proc/self/fd"
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Skipf("no descriptor listing here: %v", err)
	}
	count := 0
	for _, entry := range entries {
		if info, err := os.Stat(filepath.Join(dir, entry.Name())); err == nil && (info.IsDir() || info.Mode().IsRegular()) {
			count++
		}
	}
	return count
}

// watchedTree is a directory with files and a subdirectory, as an agy conversation's brain directory is: kqueue
// opens one descriptor for each of them.
func watchedTree(t *testing.T) []string {
	t.Helper()
	base := t.TempDir()
	logs := filepath.Join(base, ".system_generated", "logs")
	if err := os.MkdirAll(logs, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{filepath.Join(base, "a.json"), filepath.Join(base, "b.json"), filepath.Join(logs, "transcript.jsonl")} {
		if err := os.WriteFile(name, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return []string{base, filepath.Dir(logs), logs}
}

// drain waits for the watcher's reader to stop.
func drain(events <-chan fsnotify.Event) {
	for range events {
	}
}

// A closed watcher holds no descriptor: not the directories it watched, nor the files and subdirectories in them,
// which fsnotify's kqueue backend opened one by one and left open when closed with its watches in place.
func TestCloseGivesBackEveryDescriptorOfTheWatches(t *testing.T) {
	dirs := watchedTree(t)
	before := fileDescriptors(t)
	w, err := New()
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range dirs {
		if err := w.Add(dir); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	drain(w.Events)
	if after := fileDescriptors(t); after != before {
		t.Fatalf("%d descriptors open after the watcher closed, %d before it started: the watches leaked", after, before)
	}
}

// A watch that ended on its own does not stop Close from releasing the others.
func TestCloseSkipsAWatchThatAlreadyEnded(t *testing.T) {
	dirs := watchedTree(t)
	before := fileDescriptors(t)
	w, err := New()
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range dirs {
		if err := w.Add(dir); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.w.Remove(dirs[2]); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	drain(w.Events)
	if after := fileDescriptors(t); after != before {
		t.Fatalf("%d descriptors open after the watcher closed, %d before it started", after, before)
	}
}

// Every fsnotify watcher in the server goes through this package, so none closes with its watches in place: a new
// harness that watches files gets Remove-before-Close by using it.
func TestOnlyThisPackageUsesFsnotify(t *testing.T) {
	root := filepath.Join("..", "..")
	var users []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if name := entry.Name(); path != root && (name == "testdata" || strings.HasPrefix(name, ".") || name == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || filepath.Base(filepath.Dir(path)) == "dirwatch" {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil || !bytes.Contains(data, []byte("github.com/fsnotify/fsnotify")) {
			return err
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, data, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, spec := range file.Imports {
			if p, _ := strconv.Unquote(spec.Path.Value); p == "github.com/fsnotify/fsnotify" {
				users = append(users, path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(users) > 0 {
		t.Fatalf("%v import fsnotify: watch through internal/dirwatch, whose Close removes the watches first", users)
	}
}
