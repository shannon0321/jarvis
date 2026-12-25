package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/knowledgeindex"
)

// fakeGit is a repository kept in files, so that two processes see the same one: HEAD is a copy of
// each committed file under .git/committed, and .git/head names the commit. A commit's name holds
// the names of its ancestors, and .git/remote names the remote's.
type fakeGit struct {
	gitDir string
	mu     sync.Mutex
	calls  []string
	// before runs ahead of a command's effect; an error fails the command.
	before func(ctx context.Context, command string) error
}

func (f *fakeGit) run(ctx context.Context, wd string, args ...string) (string, error) {
	command := gitSubcommand(args)
	f.mu.Lock()
	f.calls = append(f.calls, command)
	before := f.before
	f.mu.Unlock()
	if before != nil {
		if err := before(ctx, command); err != nil {
			return "", err
		}
	}
	committed := filepath.Join(f.gitDir, "committed")
	switch command {
	case "rev-parse":
		switch args[len(args)-1] {
		case "--show-toplevel":
			return wd, nil
		case "--absolute-git-dir":
			return f.gitDir, nil
		case "FETCH_HEAD^{commit}":
			if data, err := os.ReadFile(filepath.Join(f.gitDir, "remote")); err == nil {
				return string(data), nil
			}
		}
		data, err := os.ReadFile(filepath.Join(f.gitDir, "head"))
		return string(data), err
	case "symbolic-ref":
		return "knowledge", nil
	case "commit":
		for _, name := range args[slices.Index(args, "--")+1:] {
			if err := copyFile(filepath.Join(wd, name), filepath.Join(committed, name)); err != nil {
				return "", err
			}
		}
		head, err := os.ReadFile(filepath.Join(f.gitDir, "head"))
		if err != nil {
			return "", err
		}
		return "", atomicFile(filepath.Join(f.gitDir, "head"), append(head, '+'))
	case "merge":
		target := args[len(args)-1]
		if target == "--abort" {
			return "", nil
		}
		head, err := os.ReadFile(filepath.Join(f.gitDir, "head"))
		if err != nil {
			return "", err
		}
		if !strings.Contains(target, string(head)) {
			target = string(head) + "|" + target
		}
		return "", atomicFile(filepath.Join(f.gitDir, "head"), []byte(target))
	case "merge-base":
		names := slices.Clone(args[len(args)-2:])
		for i, name := range names {
			if name == "HEAD" {
				data, err := os.ReadFile(filepath.Join(f.gitDir, "head"))
				if err != nil {
					return "", err
				}
				names[i] = string(data)
			}
		}
		if !strings.Contains(names[1], names[0]) {
			return "", errors.New("no ancestor")
		}
		return "", nil
	case "push":
		return "", copyFile(filepath.Join(f.gitDir, "head"), filepath.Join(f.gitDir, "remote"))
	case "ls-tree":
		name := args[len(args)-1]
		if _, err := os.Stat(filepath.Join(committed, name)); errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "100644 blob " + name + "\t" + name + "\x00", nil
	case "cat-file":
		data, err := os.ReadFile(filepath.Join(committed, args[len(args)-1]))
		return string(data), err
	case "remote":
		return remoteURL, nil
	case "status":
		return f.status(wd)
	case "add", "restore", "rm", "fetch":
		return "", nil
	}
	return "", errors.New("unexpected git command " + command)
}

// status names the files of the checkout that differ from their committed copies.
func (f *fakeGit) status(wd string) (string, error) {
	var out strings.Builder
	compare := func(from, against string) error {
		return filepath.WalkDir(from, func(path string, entry fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) || err == nil && path == f.gitDir {
				return fs.SkipDir
			}
			if err != nil || entry.IsDir() {
				return err
			}
			name := strings.TrimPrefix(path, from)
			here, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if there, err := os.ReadFile(filepath.Join(against, name)); err != nil || !slices.Equal(here, there) {
				out.WriteString(" M " + strings.TrimPrefix(name, "/") + "\n")
			}
			return nil
		})
	}
	committed := filepath.Join(f.gitDir, "committed")
	err := errors.Join(compare(wd, committed), compare(committed, wd))
	return out.String(), err
}

func (f *fakeGit) called(command string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == command {
			n++
		}
	}
	return n
}

func (f *fakeGit) on(before func(context.Context, string) error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.before, f.calls = before, nil
}

const remoteURL = "https://git.example.com/example/knowledge.git"

func copyFile(from, to string) error {
	data, err := os.ReadFile(from)
	if errors.Is(err, os.ErrNotExist) {
		return os.Remove(to)
	}
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0700); err != nil {
		return err
	}
	return atomicFile(to, data)
}

// store is a mounted knowledge store over a fakeGit.
type store struct {
	engine   *Engine
	git      *fakeGit
	state    string
	checkout string
}

func testEngine(state string, git *fakeGit) *Engine {
	return New(Options{StateDir: state, Git: git.run, Now: func() time.Time { return time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC) }})
}

// newStore commits files, with a registry record for every entity page, and mounts the checkout.
func newStore(t *testing.T, mode string, files map[string]string) store {
	t.Helper()
	state := t.TempDir()
	s := store{state: state, checkout: filepath.Join(state, "repo")}
	s.git = &fakeGit{gitDir: filepath.Join(s.checkout, ".git")}
	all := map[string]string{}
	for name, text := range files {
		all[name] = text
		if !pagePath(name) {
			continue
		}
		page, err := parsePage(name, text)
		if err != nil {
			t.Fatal(err)
		}
		record, entity, _, err := projectRegistry(page)
		if err != nil {
			t.Fatal(err)
		}
		if record != "" {
			data, err := encodeRegistry(entity, true)
			if err != nil {
				t.Fatal(err)
			}
			all[record] = string(data)
		}
	}
	for name, text := range all {
		for _, root := range []string{s.checkout, filepath.Join(s.git.gitDir, "committed")} {
			path := filepath.Join(root, name)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(text), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.MkdirAll(s.git.gitDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.git.gitDir, "head"), []byte("commit"), 0600); err != nil {
		t.Fatal(err)
	}
	s.engine = testEngine(state, s.git)
	config := Store{Mode: mode, Path: s.checkout, Branch: "knowledge"}
	if mode == "remote" {
		config.URL = remoteURL
	}
	if err := s.engine.Configure(t.Context(), config); err != nil {
		t.Fatal(err)
	}
	return s
}

// setRemote moves the remote to a commit, and remote is the one it is at.
func (s store) setRemote(t *testing.T, commit string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(s.git.gitDir, "remote"), []byte(commit), 0600); err != nil {
		t.Fatal(err)
	}
}

func (s store) remote(t *testing.T) string {
	t.Helper()
	commit, err := os.ReadFile(filepath.Join(s.git.gitDir, "remote"))
	if err != nil {
		t.Fatal(err)
	}
	return string(commit)
}

func (s store) lockFile(name string) string { return filepath.Join(s.git.gitDir, name) }

// free reports whether no one holds the file lock.
func free(t *testing.T, path string) bool {
	t.Helper()
	release, held, err := tryLock(path, true)
	if err != nil {
		t.Fatal(err)
	}
	if held {
		release()
	}
	return held
}

// indexWriterFree reports whether another connection can reserve the SQLite writer at once.
func (s store) indexWriterFree(t *testing.T) bool {
	t.Helper()
	ctx := context.Background()
	idx, err := knowledgeindex.Open(ctx, s.engine.indexFile())
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()
	err = idx.Snapshot(ctx, func(*knowledgeindex.Tx) error { return nil })
	if err != nil && !knowledgeindex.IsBusy(err) {
		t.Fatal(err)
	}
	return err == nil
}

// files is every file of the checkout outside .git.
func (s store) files(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(s.checkout, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == ".git" {
				return fs.SkipDir
			}
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out[strings.TrimPrefix(path, s.checkout)] = string(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

const targetPage = "knowledge/entities/runbooks/target.md"

// runbookPage is a valid authored page. Its summary is the bilingual "valve check".
func runbookPage(slug, title, body string) string {
	return "---\nentity_type: runbook\nentity_id: runbook:" + slug + "\ntitle: " + title +
		"\ndomain: operations\nsummary: \"\u9600\u95e8\u68c0\u67e5 valve check\"\nlast_confirmed: \"2026-01-01\"\nsource: [test]\n---\n" +
		"# " + title + "\n\n## Pressure\n" + body + "\n\n## Evidence\n2026-01-01 test Checked.\n"
}

// savedCases is the recall fixture of the target page.
func savedCases(t *testing.T, questions ...string) string {
	t.Helper()
	var saved recallFile
	for _, question := range questions {
		saved.Cases = append(saved.Cases, createRecallCase(targetPage, question))
	}
	data, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// patch replaces old with new in the target page, at its current revision.
func (s store) patch(ctx context.Context, old, replacement string, verify ...string) (ChangeResult, error) {
	doc, err := s.engine.Document(ctx, targetPage, "")
	if err != nil {
		return ChangeResult{}, err
	}
	return s.engine.Patch(ctx, doc.Ref, PagePatch{Edits: []BodyEdit{{Replace: old, With: replacement}}, Verify: verify}, "test/fixture")
}
