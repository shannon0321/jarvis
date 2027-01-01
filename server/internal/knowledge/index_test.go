package knowledge

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func TestKnowledgeReadAndSearchIgnoreWriterFlockAndKeepWarmIndex(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	repoDir := filepath.Join(dir, "repo")
	gitDir := filepath.Join(repoDir, ".git")
	for _, path := range []string{gitDir, filepath.Join(repoDir, "knowledge")} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	raw := "# Balloon\n## Pressure\n~~~~sh\n# not a heading\n~~~\n## still inside\n~~~~\n```\n# also fenced\n```\n## Evidence\nsample\n"
	if err := os.WriteFile(filepath.Join(repoDir, "knowledge", "balloon.md"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	eng := New(Options{StateDir: dir, Git: func(_ context.Context, wd string, args ...string) (string, error) {
		switch args[0] {
		case "symbolic-ref":
			return "knowledge", nil
		case "ls-tree": // HEAD holds what the checkout does; the path stands in for the blob ID.
			return "100644 blob " + args[4] + "\t" + args[4] + "\x00", nil
		case "cat-file":
			data, err := os.ReadFile(filepath.Join(wd, args[2]))
			return string(data), err
		}
		if args[1] == "--absolute-git-dir" {
			return gitDir, nil
		}
		return wd, nil
	}})
	ctx := t.Context()
	if err := eng.Configure(ctx, Store{Path: repoDir, Mode: "local"}); err != nil {
		t.Fatal(err)
	}
	status, err := eng.Status(ctx)
	if err != nil || status.Chunks != 2 {
		t.Fatalf("chunks=%d err=%v", status.Chunks, err)
	}
	file := eng.indexFile()
	before, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	release, held, err := tryLock(filepath.Join(gitDir, "persona-knowledge.lock"), true)
	if err != nil || !held {
		t.Fatal("could not hold the write lock ", err)
	}
	defer release()
	text, err := eng.Read(ctx, "knowledge/balloon.md", "Pressure", false, false)
	if err != nil || !strings.Contains(text, "still inside") {
		t.Fatalf("read: %q %v", text, err)
	}
	res, err := eng.Search(ctx, "balloon pressure", SearchOptions{Top: 5})
	if err != nil || res.TopHit == nil {
		t.Fatalf("search: %v", err)
	}
	after, err := os.Stat(file)
	if err != nil || !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("warm search rewrote the database")
	}
	if _, err := os.Stat(filepath.Join(dir, "index.json")); !os.IsNotExist(err) {
		t.Fatal("JSON cache created")
	}
}

func TestKnowledgeTwoEnginesSeeOnlyCompleteGenerations(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	checkout := filepath.Join(state, "repo")
	for _, dir := range []string{"knowledge", ".git"} {
		if err := os.MkdirAll(filepath.Join(checkout, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	opts := Options{StateDir: state, Git: func(_ context.Context, wd string, args ...string) (string, error) {
		if args[0] == "symbolic-ref" {
			return "knowledge", nil
		}
		if args[1] == "--absolute-git-dir" {
			return filepath.Join(wd, ".git"), nil
		}
		return wd, nil
	}}
	a, b := New(opts), New(opts)
	ctx := t.Context()
	if err := a.Configure(ctx, Store{Mode: "local", Path: checkout}); err != nil {
		t.Fatal(err)
	}
	const left = "knowledge/a.md"
	const right = "knowledge/b.md"
	put := func(page, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(checkout, page), []byte("# "+value+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put(left, "initial")
	put(right, "initial")
	observe := func(e *Engine, word string) error {
		return e.view(ctx, func(r repo) error {
			corpus, err := e.indexed(ctx, r)
			if err != nil {
				return err
			}
			if len(corpus.pages) != 2 {
				return fmt.Errorf("missing pages for %s", word)
			}
			for _, p := range corpus.pages {
				if p.Metadata.Title != word || p.Sections[0].Fields[fieldTitle].Words[word] == 0 {
					return fmt.Errorf("mixed generations of pages and tokens for %s", word)
				}
			}
			return nil
		})
	}
	for _, e := range []*Engine{a, b} {
		if err := observe(e, "initial"); err != nil {
			t.Fatal(err)
		}
	}
	abort := errors.New("abort generation")
	for _, rollback := range []bool{true, false} {
		want := "updated"
		if rollback {
			want = "initial"
		}
		err := a.local(ctx, a.open, func(context.Context, repo) error {
			put(left, "updated")
			// Half the change is on disk. b does not wait, and sees none of it.
			if err := observe(b, "initial"); err != nil {
				return err
			}
			put(right, "updated")
			if err := observe(b, "initial"); err != nil {
				return err
			}
			if rollback {
				put(left, "initial")
				put(right, "initial")
				return abort
			}
			return nil
		})
		if rollback && !errors.Is(err, abort) || !rollback && err != nil {
			t.Fatalf("write: %v", err)
		}
		if err := observe(a, want); err != nil {
			t.Fatal(err)
		}
		if err := observe(b, want); err != nil {
			t.Fatal(err)
		}
		a, b = b, a
	}
}

func TestConcurrentLookupsShareOneGenerationAndFollowAnotherWritersCommit(t *testing.T) {
	t.Parallel()
	s := newStore(t, "local", map[string]string{
		targetPage:                             runbookPage("target", "Cobalt manometer", "Read the amber dial."),
		"knowledge/entities/runbooks/spare.md": runbookPage("spare", "Spare manometer", "Read the brass dial."),
	})
	ctx := t.Context()
	const query = "manometer dial"
	opts := SearchOptions{Top: 3}
	want, err := s.engine.Search(ctx, query, opts)
	if err != nil || len(want.Scored) < 2 {
		t.Fatalf("seed search: %+v, %v", want, err)
	}
	sections := []string{"", "Pressure", "Evidence"}
	docs := make([]Document, len(sections))
	for i, section := range sections {
		docs[i], err = s.engine.Document(ctx, targetPage, section)
		if err != nil {
			t.Fatal(err)
		}
	}
	reader := testEngine(s.state, s.git)
	var group sync.WaitGroup
	start := make(chan struct{})
	for i := range 12 {
		group.Go(func() {
			<-start
			got, err := reader.Search(ctx, query, opts)
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("search: %+v, %v", got, err)
			}
			j := i % len(sections)
			doc, err := reader.Document(ctx, "runbook:target", sections[j])
			if err != nil || doc != docs[j] {
				t.Errorf("read %q: %+v, %v", sections[j], doc, err)
			}
		})
	}
	close(start)
	group.Wait()
	if _, err := s.patch(ctx, "amber dial", "violet dial"); err != nil {
		t.Fatal(err)
	}
	if got := snippets(t, ctx, reader, query); !strings.Contains(got, "violet") || strings.Contains(got, "amber") {
		t.Errorf("after another writer's commit: %q", got)
	}
	if _, err := reader.Document(ctx, docs[0].Ref, ""); !errors.Is(err, ErrRevision) {
		t.Errorf("stale reference: %v", err)
	}
}

func TestEntityReadChecksNamesAgainstTheChangedCheckout(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	page := func(repo string) string {
		return "---\nentity_type: runbook\nrelations: [related_to|repo:" + repo + "]\nlast_confirmed: \"2026-01-01\"\n---\n" +
			"# Dial\n\n## Pressure\nUse `adjustDial` in `pkg/dial.go` for " + repo + ".\n"
	}
	s := newStore(t, "local", map[string]string{
		targetPage:                          page("alpha"),
		"knowledge/entities/repos/alpha.md": "---\nentity_type: repo\n---\n# Alpha\n",
		"knowledge/entities/repos/beta.md":  "---\nentity_type: repo\n---\n# Beta\n",
	})
	root := t.TempDir()
	code := func(name string) *fakeCodeRepo {
		return &fakeCodeRepo{
			dir:  makeFakeCodeCheckout(t, root, name, "https://git.example.com/example/"+name+".git"),
			head: "abcdef1",
			commits: map[string]map[string]string{
				"abcdef1": {"pkg/dial.go": "func adjustDial() {}"},
				"abcdef2": {"pkg/dial.go": "func setDial() {}"},
			},
			dates: map[string]string{"2026-01-01": "abcdef1"},
		}
	}
	alpha, beta := code("alpha"), code("beta")
	beta.head = "abcdef2"
	installFakeCodeRepos(t, s, []string{root}, alpha, beta)

	// Resolve the entity from the committed index during a write. Let the
	// writer finish just as the reader asks Git for the page at HEAD.
	release, held, err := tryLock(s.lockFile("persona-knowledge.lock"), true)
	if err != nil || !held {
		t.Fatal("could not hold the write lock ", err)
	}
	release = sync.OnceFunc(release)
	defer release()
	s.git.on(func(ctx context.Context, command string) error {
		if command != "ls-tree" {
			return nil
		}
		if err := atomicFile(filepath.Join(s.checkout, targetPage), []byte(page("beta"))); err != nil {
			return err
		}
		_, err := s.git.run(ctx, s.checkout, "commit", "--", targetPage)
		release()
		return err
	})
	doc, err := s.engine.Document(ctx, "runbook:target", "Pressure")
	if err != nil || !strings.Contains(doc.Text, "for beta.") {
		t.Fatalf("changed page: %q, %v", doc.Text, err)
	}
	direct, err := s.engine.Document(ctx, targetPage, "Pressure")
	if err != nil || !direct.NeedsUpdate || !strings.Contains(direct.Check, "No longer in beta") || !strings.Contains(direct.Check, "adjustDial") {
		t.Fatalf("path read: %+v, %v", direct, err)
	}
	if doc != direct {
		t.Errorf("entity check=%q needsUpdate=%t, path check=%q needsUpdate=%t", doc.Check, doc.NeedsUpdate, direct.Check, direct.NeedsUpdate)
	}
	beta.head = "abcdef1"
	fresh, err := s.engine.Document(ctx, doc.Ref, "Pressure")
	if err != nil || fresh.NeedsUpdate || !strings.Contains(fresh.Check, "beta@abcdef1") {
		t.Errorf("code checkout changed: %+v, %v", fresh, err)
	}
}
