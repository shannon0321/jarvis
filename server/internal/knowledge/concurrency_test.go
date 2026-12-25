package knowledge

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/knowledgeindex"
)

func TestPatchTokenizesOnlyThePageItChanges(t *testing.T) {
	t.Parallel()
	const fillers, sections = 300, 2
	files := map[string]string{targetPage: runbookPage("target", "Cobalt manometer", "Calibrate the cobalt manometer.")}
	for i := range fillers {
		slug := fmt.Sprintf("rack-%03d", i)
		files["knowledge/entities/runbooks/"+slug+".md"] = runbookPage(slug, "Rack "+strconv.Itoa(i), "Inspect the brass fitting.")
	}
	files[recallName(targetPage)] = savedCases(t, "cobalt manometer question", "zeppelin dirigible")
	s := newStore(t, "local", files)

	tokenized, verified := map[string]int{}, 0
	s.engine.observe = func(event, detail string) {
		switch event {
		case "tokenize":
			tokenized[detail]++
		case "verify":
			verified++
		}
	}
	result, err := s.patch(t.Context(), "Calibrate the", "Zero and calibrate the", "cobalt manometer \u538b\u529b\u8ba1", "cobalt manometer")
	if err != nil {
		t.Fatal(err)
	}
	// The saved questions keep every word they had, so only the patch's own are asked.
	if verified != 2 || len(result.Recall) != 2 || result.Lost != nil {
		t.Fatalf("questions verified=%d results=%+v lost=%q", verified, result.Recall, result.Lost)
	}
	// Only the edited page: as proposed, and as indexed after the commit.
	if want := map[string]int{targetPage: 2 * sections}; !maps.Equal(tokenized, want) {
		t.Fatalf("tokenized %v, want %v", tokenized, want)
	}
}

// snippets is the text of every hit a search returned.
func snippets(t *testing.T, ctx context.Context, e *Engine, query string) string {
	t.Helper()
	found, err := e.Search(ctx, query, SearchOptions{Top: 5, Full: true})
	if err != nil {
		t.Errorf("search: %v", err)
		return ""
	}
	out := ""
	if found.TopHit != nil {
		out = found.TopHit.Snippet
	}
	for _, hit := range found.RelatedHits {
		out += "\n" + hit.Snippet
	}
	return out
}

// A real write is stopped inside git commit: the file is already changed, the write lock and the
// SQLite writer are held, and nothing is committed yet.
func TestReadsAndSearchesDoNotWaitForAWriterHoldingTheWriteLocks(t *testing.T) {
	t.Parallel()
	s := newStore(t, "local", map[string]string{targetPage: runbookPage("target", "Cobalt manometer", "Read the amber dial.")})
	ctx := t.Context()
	inside, release := make(chan struct{}), make(chan struct{})
	s.git.on(func(_ context.Context, command string) error {
		if command == "commit" {
			close(inside)
			<-release
		}
		return nil
	})
	done := make(chan error, 1)
	go func() {
		_, err := s.patch(ctx, "amber dial", "violet dial")
		done <- err
	}()
	select {
	case <-inside:
	case err := <-done:
		t.Fatalf("the write did not reach git commit: %v", err)
	}
	if free(t, s.lockFile("persona-knowledge.lock")) || s.indexWriterFree(t) {
		t.Fatal("the writer is not holding the locks this test is about")
	}
	if !strings.Contains(s.files(t)["/"+targetPage], "violet") {
		t.Fatal("the write has not changed the file yet")
	}

	// A reader that waited would still be waiting when its context ends: the writer is held.
	bounded, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var readers sync.WaitGroup
	for range 4 {
		readers.Go(func() {
			doc, err := s.engine.Document(bounded, targetPage, "Pressure")
			if err != nil || !strings.Contains(doc.Text, "amber") {
				t.Errorf("read: %q %v", doc.Text, err)
			}
			if got := snippets(t, bounded, s.engine, "cobalt manometer dial"); !strings.Contains(got, "amber") || strings.Contains(got, "violet") {
				t.Errorf("search: %q", got)
			}
			scanned, err := s.engine.Scan(bounded, "dial", "", Match{}, 5)
			if err != nil || len(scanned) != 1 || !strings.Contains(scanned[0].Text, "amber") {
				t.Errorf("scan: %+v %v", scanned, err)
			}
			rows, err := s.engine.List(bounded, Filter{})
			if err != nil || len(rows) != 1 {
				t.Errorf("list: %+v %v", rows, err)
			}
		})
	}
	readers.Wait()
	select {
	case err := <-done:
		t.Fatalf("the writer finished while it was meant to be held: %v", err)
	default:
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	doc, err := s.engine.Document(ctx, targetPage, "Pressure")
	got := snippets(t, ctx, s.engine, "cobalt manometer dial")
	if err != nil || !strings.Contains(doc.Text, "violet") || !strings.Contains(got, "violet") || strings.Contains(got, "amber") {
		t.Fatalf("after commit: %q %q %v", doc.Text, got, err)
	}
}

// A writer waiting behind readers must not be overtaken by new ones: they turn to HEAD.
func TestReadersMakeWayForAWaitingWriter(t *testing.T) {
	t.Parallel()
	s := newStore(t, "local", map[string]string{targetPage: runbookPage("target", "Cobalt manometer", "Read the amber dial.")})
	if err := os.WriteFile(filepath.Join(s.checkout, targetPage), []byte("# half written\n"), 0600); err != nil {
		t.Fatal(err)
	}
	release, held, err := tryLock(s.lockFile("persona-knowledge.pending.lock"), true)
	if err != nil || !held {
		t.Fatal("could not announce a writer ", err)
	}
	defer release()
	doc, err := s.engine.Document(t.Context(), targetPage, "Pressure")
	if err != nil || !strings.Contains(doc.Text, "amber") {
		t.Fatalf("read: %q %v", doc.Text, err)
	}
}

func TestCancellationLeavesNoPartialCommitAndNoLock(t *testing.T) {
	t.Parallel()
	files := map[string]string{targetPage: runbookPage("target", "Cobalt manometer", "Read the amber dial.")}
	var questions []string // each asks for the word the write takes
	for i := range 10 {
		questions = append(questions, fmt.Sprintf("amber cobalt manometer question %d", 100+i))
	}
	files[recallName(targetPage)] = savedCases(t, questions...)

	for _, point := range []string{"verifying", "staging"} {
		t.Run(point, func(t *testing.T) {
			t.Parallel()
			s := newStore(t, "local", files)
			before := s.files(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			verified := 0
			s.engine.observe = func(event, _ string) {
				if event == "verify" {
					if verified++; verified == 3 && point == "verifying" {
						cancel()
					}
				}
			}
			s.git.on(func(_ context.Context, command string) error {
				if command == "add" && point == "staging" {
					cancel() // the files are written and about to be committed
				}
				return nil
			})
			result, err := s.patch(ctx, "amber dial", "violet dial")
			if !errors.Is(err, context.Canceled) || result.Commit != "" {
				t.Fatalf("patch: %+v %v", result, err)
			}
			if point == "verifying" && (verified != 3 || s.git.called("add") != 0) {
				t.Fatalf("verification went on: %d questions", verified)
			}
			if point == "staging" && s.git.called("restore") != 1 {
				t.Fatal("staged files were not unstaged")
			}
			if s.git.called("commit") != 0 || !maps.Equal(before, s.files(t)) {
				t.Fatal("a cancelled write left something behind")
			}
			for _, lock := range []string{s.lockFile("persona-knowledge.lock"), s.lockFile("persona-knowledge.pending.lock"),
				s.lockFile("persona-knowledge.queue.lock"), filepath.Join(s.state, "store.lock")} {
				if !free(t, lock) {
					t.Fatalf("%s is still held", filepath.Base(lock))
				}
			}
			if !s.indexWriterFree(t) {
				t.Fatal("the index writer is still reserved")
			}
			doc, err := s.engine.Document(t.Context(), targetPage, "Pressure")
			if err != nil || !strings.Contains(doc.Text, "amber") {
				t.Fatalf("read: %q %v", doc.Text, err)
			}
			if result, err = s.patch(t.Context(), "amber dial", "violet dial"); err != nil || result.Commit == "" {
				t.Fatalf("the next write: %+v %v", result, err)
			}
		})
	}
}

func TestNetworkCallsRunOutsideTheWriteLocks(t *testing.T) {
	t.Parallel()
	s := newStore(t, "remote", map[string]string{targetPage: runbookPage("target", "Cobalt manometer", "Read the amber dial.")})
	// The remote is ahead, so this write also fast-forwards.
	s.setRemote(t, "commit-upstream")
	unlocked := map[string]bool{}
	s.git.on(func(_ context.Context, command string) error {
		switch command {
		case "fetch", "push":
			if !free(t, s.lockFile("persona-knowledge.lock")) || !s.indexWriterFree(t) {
				t.Errorf("%s ran holding a write lock", command)
			}
		case "merge", "commit":
			unlocked[command] = free(t, s.lockFile("persona-knowledge.lock"))
		}
		return nil
	})
	result, err := s.patch(t.Context(), "amber dial", "violet dial")
	if err != nil || !result.Published || result.Status != "published" {
		t.Fatalf("patch: %+v %v", result, err)
	}
	if s.git.called("fetch") != 1 || s.git.called("push") != 1 {
		t.Fatalf("network calls: %v", s.git.calls)
	}
	if !maps.Equal(unlocked, map[string]bool{"merge": false, "commit": false}) {
		t.Fatalf("local changes without the write lock: %v", unlocked)
	}
}

func failing(command, reason string) func(context.Context, string) error {
	return func(_ context.Context, called string) error {
		if called == command {
			return errors.New(reason)
		}
		return nil
	}
}

// A commit that could not be pushed is in the store all the same. It must not stop the next write,
// which sends it along.
func TestAFailedPushHoldsUpNoLaterWrite(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, remote, published string }{
		{"the remote stands still", "commit", "commit++"},
		{"the remote moved on", "commit-other", "commit+|commit-other+"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newStore(t, "remote", map[string]string{targetPage: runbookPage("target", "Cobalt manometer", "Read the amber dial.")})
			s.setRemote(t, "commit")
			s.git.on(failing("push", "git push failed (exit 128)"))
			result, err := s.patch(t.Context(), "amber dial", "violet dial")
			if err != nil || result.Commit == "" || result.Ref == "" || result.Published || !strings.HasPrefix(result.PublishError, "git push failed (exit 128)") {
				t.Fatalf("a write whose push failed: %+v %v", result, err)
			}
			s.git.on(nil)
			s.setRemote(t, tc.remote)
			// A write that is refused for its own sake leaves the commit due.
			if _, err = s.patch(t.Context(), "no such text", "x"); err == nil {
				t.Fatal("an edit of nothing went through")
			}
			if result, err = s.patch(t.Context(), "violet dial", "green dial"); err != nil || !result.Published || result.PublishError != "" {
				t.Fatalf("the next write: %+v %v", result, err)
			}
			if got := s.remote(t); got != tc.published {
				t.Fatalf("published %q, want %q", got, tc.published)
			}
			// That is settled: what the owner takes back from the remote now stays away.
			s.setRemote(t, "commit")
			if result, err = s.patch(t.Context(), "green dial", "blue dial"); err == nil || s.remote(t) != "commit" {
				t.Fatalf("published again what was taken back: %+v", result)
			}
		})
	}
}

// Only a push that failed makes a commit go out later. One kept back, or taken back from the
// remote, is for a person to publish.
func TestAWritePublishesNoCommitThatWasKeptBack(t *testing.T) {
	t.Parallel()
	open := func(t *testing.T) store {
		s := newStore(t, "remote", map[string]string{targetPage: runbookPage("target", "Cobalt manometer", "Read the amber dial.")})
		s.setRemote(t, "commit")
		return s
	}
	refused := func(t *testing.T, s store, old, remote string) {
		t.Helper()
		before := s.files(t)
		result, err := s.patch(t.Context(), old, "never dial")
		if err == nil || !strings.Contains(err.Error(), "knowledge repo push") || result.Commit != "" || s.remote(t) != remote || !maps.Equal(before, s.files(t)) {
			t.Fatalf("remote %q after %+v %v", s.remote(t), result, err)
		}
	}
	keep := func(t *testing.T, s store) {
		t.Helper()
		if _, err := s.engine.Change(t.Context(), Change{Operation: "patch", Paths: []string{targetPage}, Message: "knowledge: keep it here",
			Edits: []BodyEdit{{Replace: "amber dial", With: "violet dial"}}, NoPublish: true}); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("kept back by its writer", func(t *testing.T) {
		t.Parallel()
		s := open(t)
		keep(t, s)
		refused(t, s, "violet dial", "commit")
		refused(t, s, "violet dial", "commit") // for as long as it takes
		if err := s.engine.Sync(t.Context(), true); err != nil || s.remote(t) != "commit+" {
			t.Fatalf("published by hand: %q %v", s.remote(t), err)
		}
		if result, err := s.patch(t.Context(), "violet dial", "green dial"); err != nil || !result.Published {
			t.Fatalf("the next write: %+v %v", result, err)
		}
	})
	t.Run("kept back on top of one that is due", func(t *testing.T) {
		t.Parallel()
		s := open(t)
		s.git.on(failing("push", "git push failed (exit 128)"))
		if _, err := s.patch(t.Context(), "Read the", "Watch the"); err != nil {
			t.Fatal(err)
		}
		s.git.on(nil)
		keep(t, s)
		refused(t, s, "violet dial", "commit")
	})
	t.Run("taken back from the remote", func(t *testing.T) {
		t.Parallel()
		s := open(t)
		if result, err := s.patch(t.Context(), "amber dial", "violet dial"); err != nil || !result.Published {
			t.Fatalf("patch: %+v %v", result, err)
		}
		s.setRemote(t, "commit-instead")
		refused(t, s, "violet dial", "commit-instead")
		refused(t, s, "violet dial", "commit-instead")
	})
	t.Run("the remote was rewritten below one that is due", func(t *testing.T) {
		t.Parallel()
		s := open(t)
		s.git.on(failing("push", "git push failed (exit 128)"))
		if _, err := s.patch(t.Context(), "amber dial", "violet dial"); err != nil {
			t.Fatal(err)
		}
		s.git.on(nil)
		s.setRemote(t, "comm")
		refused(t, s, "violet dial", "comm")
	})
	t.Run("a store that keeps to itself", func(t *testing.T) {
		t.Parallel()
		s := newStore(t, "remote", map[string]string{targetPage: runbookPage("target", "Cobalt manometer", "Read the amber dial."),
			"profile.md": "---\nknowledge_publish: local\n---\n# Profile\n"})
		s.setRemote(t, "commit")
		for i, dial := range []string{"amber dial", "violet dial", "green dial"} {
			if result, err := s.patch(t.Context(), dial, []string{"violet dial", "green dial", "blue dial"}[i]); err != nil || result.Published || result.PublishError != "" {
				t.Fatalf("write %d: %+v %v", i, result, err)
			}
			s.setRemote(t, "commit-other")
		}
		if s.git.called("push") != 0 {
			t.Fatal("pushed")
		}
	})
}

func TestAConflictWithTheRemoteLeavesTheCheckoutAlone(t *testing.T) {
	t.Parallel()
	s := newStore(t, "remote", map[string]string{targetPage: runbookPage("target", "Cobalt manometer", "Read the amber dial.")})
	s.setRemote(t, "commit")
	s.git.on(failing("push", "git push failed (exit 1)"))
	if _, err := s.patch(t.Context(), "amber dial", "violet dial"); err != nil {
		t.Fatal(err)
	}
	s.setRemote(t, "commit-other")
	conflict := true
	s.git.on(func(_ context.Context, command string) error {
		if command == "merge" && conflict {
			conflict = false // and not for the abort
			return errors.New("git merge failed (exit 1)")
		}
		return nil
	})
	before := s.files(t)
	result, err := s.patch(t.Context(), "violet dial", "green dial")
	if err == nil || !strings.Contains(err.Error(), "by hand: git merge failed (exit 1)") || result.Status != "rejected" {
		t.Fatalf("patch: %+v %v", result, err)
	}
	if s.git.called("merge") != 2 || s.git.called("commit") != 0 || !maps.Equal(before, s.files(t)) {
		t.Fatalf("the checkout was not left alone: %v", s.git.calls)
	}
	if result, err = s.patch(t.Context(), "violet dial", "green dial"); err != nil || !result.Published {
		t.Fatalf("once it fits: %+v %v", result, err)
	}
}

// The index is derived. When it cannot follow a commit, readers see that it lags, and the commit is
// published all the same.
func TestAnIndexThatLagsHoldsUpNothing(t *testing.T) {
	t.Parallel()
	s := newStore(t, "remote", map[string]string{targetPage: runbookPage("target", "Cobalt manometer", "Read the amber dial.")})
	s.setRemote(t, "commit")
	broken := filepath.Join(s.checkout, registryRoot, "domains", "broken.json")
	s.git.on(func(_ context.Context, command string) error {
		if command == "commit" {
			return errors.Join(os.MkdirAll(filepath.Dir(broken), 0700), os.WriteFile(broken, []byte("{"), 0600))
		}
		return nil
	})
	if result, err := s.patch(t.Context(), "amber dial", "violet dial"); err != nil || !result.Published {
		t.Fatalf("patch: %+v %v", result, err)
	}
	s.git.on(nil)
	if err := os.Remove(broken); err != nil {
		t.Fatal(err)
	}
	if got := snippets(t, t.Context(), s.engine, "cobalt manometer dial"); !strings.Contains(got, "violet") {
		t.Fatalf("search: %q", got)
	}
	if result, err := s.patch(t.Context(), "violet dial", "green dial"); err != nil || !result.Published {
		t.Fatalf("the next write: %+v %v", result, err)
	}
}

func TestAWriteWaitingPastItsAllowanceReportsBusy(t *testing.T) {
	t.Parallel()
	s := newStore(t, "local", map[string]string{targetPage: runbookPage("target", "Cobalt manometer", "Read the amber dial.")})
	before := s.files(t)
	s.engine.patience = 20 * time.Millisecond
	other := func(name string) func() {
		release, held, err := tryLock(s.lockFile(name), true)
		if err != nil || !held {
			t.Fatal("could not hold ", name, err)
		}
		return release
	}
	for _, holder := range []struct {
		name string
		hold func() func()
	}{
		{"another process's write", func() func() { return other("persona-knowledge.queue.lock") }},
		{"a checkout change", func() func() { return other("persona-knowledge.lock") }},
		{"a write in this process", func() func() {
			if !s.engine.access.TryAcquire(1) {
				t.Fatal("queue taken")
			}
			return func() { s.engine.access.Release(1) }
		}},
	} {
		release := holder.hold()
		doc := revision(Store{Mode: "local", Path: s.checkout, Branch: "knowledge"}, targetPage, []byte(before["/"+targetPage]))
		_, err := s.engine.Patch(t.Context(), doc, PagePatch{Edits: []BodyEdit{{Replace: "amber", With: "violet"}}}, "test/fixture")
		release()
		if !errors.Is(err, ErrBusy) || !strings.HasPrefix(err.Error(), "knowledge_busy:") {
			t.Fatalf("behind %s: %v", holder.name, err)
		}
	}
	if !maps.Equal(before, s.files(t)) || s.git.called("commit") != 0 {
		t.Fatal("a busy write changed something")
	}
}

// indexedFields is every indexed page's search fields.
func indexedFields(t *testing.T, e *Engine) map[string]string {
	t.Helper()
	idx, err := knowledgeindex.OpenReader(t.Context(), e.indexFile())
	if err != nil || idx == nil {
		t.Fatal("no index ", err)
	}
	defer idx.Close()
	out := map[string]string{}
	if err := idx.View(t.Context(), func(tx *knowledgeindex.Tx) error {
		return tx.Pages(t.Context(), func(data []byte) error {
			var page Page
			if err := json.Unmarshal(data, &page); err != nil {
				return err
			}
			fields, err := json.Marshal(page.Sections)
			out[page.Path] = string(fields)
			return err
		})
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestANewVocabularyTermRetokenizesOnlyThePagesThatUseIt(t *testing.T) {
	t.Parallel()
	const valve = "\u84dd\u8272\u9600\u95e8\u4e95" // "blue valve pit"
	escaped := strings.Trim(strconv.QuoteToASCII(valve), `"`)
	files := map[string]string{
		"knowledge/entities/runbooks/a.md": runbookPage("a", "Alpha", "Open the "+valve+" first."),
		"knowledge/entities/runbooks/b.md": runbookPage("b", "Beta", "The fluxcapacitors are warm."),
		"knowledge/entities/runbooks/c.md": runbookPage("c", "Gamma", "Nothing special here."),
		"knowledge/entities/runbooks/d.md": strings.Replace(runbookPage("d", "Delta", "Nothing here."), "valve check", escaped, 1), // as some YAML writers put it
	}
	s := newStore(t, "local", files)
	old := indexedFields(t, s.engine)
	tokenized := map[string]bool{}
	var mu sync.Mutex // pages are tokenized side by side
	s.engine.observe = func(event, detail string) {
		mu.Lock()
		defer mu.Unlock()
		if event == "tokenize" {
			tokenized[filepath.Base(detail)] = true
		}
	}
	terms := filepath.Join(s.checkout, registryRoot, "tokenizer_terms.txt")
	if err := os.WriteFile(terms, []byte(valve+"\nfluxcapacitor\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.engine.Configure(t.Context(), Store{Mode: "local", Path: s.checkout, Branch: "knowledge"}); err != nil {
		t.Fatal(err)
	}
	if want := map[string]bool{"a.md": true, "b.md": true, "d.md": true}; !maps.Equal(tokenized, want) {
		t.Fatalf("retokenized %v, want %v", tokenized, want)
	}
	updated := indexedFields(t, s.engine)
	if updated["knowledge/entities/runbooks/a.md"] == old["knowledge/entities/runbooks/a.md"] {
		t.Fatal("the new term did not change the page that uses it")
	}

	// What was kept is what an index built from nothing holds.
	fresh := testEngine(t.TempDir(), s.git)
	if err := fresh.Configure(t.Context(), Store{Mode: "local", Path: s.checkout, Branch: "knowledge"}); err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(updated, indexedFields(t, fresh)) {
		t.Fatal("the incremental index differs from a rebuilt one")
	}

	// The next pass has nothing to do: kept pages were restamped, not left to be checked again.
	clear(tokenized)
	idx, err := knowledgeindex.Open(t.Context(), s.engine.indexFile())
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()
	if err := idx.Snapshot(t.Context(), func(tx *knowledgeindex.Tx) error {
		stamps, err := tx.Stamps(t.Context())
		if err != nil {
			return err
		}
		r := repo{Store: Store{Mode: "local", Path: s.checkout, Branch: "knowledge"}, engine: s.engine}
		current, err := scanCheckout(t.Context(), r)
		if err != nil {
			return err
		}
		for name, stamp := range stamps {
			if stamp != current.stamp(name, current.lex) {
				t.Errorf("%s was not restamped", name)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A checkout at the commit the index was built from is not read again; one with anything on top is.
func TestOnlyAChangedCheckoutIsScanned(t *testing.T) {
	t.Parallel()
	s := newStore(t, "local", map[string]string{targetPage: runbookPage("target", "Cobalt manometer", "Read the amber dial.")})
	scans := 0
	s.engine.observe = func(event, _ string) {
		if event == "scan" {
			scans++
		}
	}
	search := func(want string, scanned int) {
		t.Helper()
		scans = 0
		// Another process has no snapshot of its own yet.
		other := testEngine(s.state, s.git)
		other.observe = s.engine.observe
		for _, e := range []*Engine{s.engine, other} {
			if got := snippets(t, t.Context(), e, "cobalt manometer dial"); !strings.Contains(got, want) {
				t.Fatalf("search: %q, want %q", got, want)
			}
		}
		if scans != scanned {
			t.Fatalf("%d scans for %s, want %d", scans, want, scanned)
		}
	}
	search("amber", 0)
	file := filepath.Join(s.checkout, targetPage)
	if err := os.WriteFile(file, []byte(runbookPage("target", "Cobalt manometer", "Read the green dial.")), 0600); err != nil {
		t.Fatal(err)
	}
	search("green", 2) // edited by hand, not committed
	if err := os.WriteFile(file, []byte(runbookPage("target", "Cobalt manometer", "Read the amber dial.")), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.patch(t.Context(), "amber dial", "violet dial"); err != nil {
		t.Fatal(err)
	}
	search("violet", 0)
}

// Pages stored under other rules are stale however unchanged their files are.
// A host of an older build reads the same checkout. Its index is not ours to use or to overwrite.
func TestTheIndexOfAnOlderBuildIsLeftAlone(t *testing.T) {
	t.Parallel()
	s := newStore(t, "local", map[string]string{targetPage: runbookPage("target", "Cobalt manometer", "Read the amber dial.")})
	older := filepath.Join(s.engine.state, "projection.db")
	if err := os.WriteFile(older, []byte("under other rules"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.patch(t.Context(), "amber dial", "violet dial"); err != nil {
		t.Fatal(err)
	}
	if got := snippets(t, t.Context(), s.engine, "cobalt manometer dial"); !strings.Contains(got, "violet") {
		t.Fatalf("search: %q", got)
	}
	if left, err := os.ReadFile(older); err != nil || string(left) != "under other rules" {
		t.Fatalf("the older build's index: %q %v", left, err)
	}
}

func TestWorkUnderTheIndexWriterIsNotCountedAsWaiting(t *testing.T) {
	t.Parallel()
	idx, err := knowledgeindex.Open(t.Context(), filepath.Join(t.TempDir(), "projection.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()
	waits := waiter{left: time.Hour}
	var entered time.Duration
	if err := waits.snapshot(t.Context(), idx, func(tx *knowledgeindex.Tx) error {
		entered = waits.left
		_, err := tx.Stamps(t.Context())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if entered == time.Hour || waits.left != entered {
		t.Fatalf("allowance %s on entry, %s after the work", entered, waits.left)
	}
}

func TestEveryGitCommandIsBounded(t *testing.T) {
	t.Parallel()
	for command, want := range map[string]time.Duration{
		"status": gitLocalTimeout, "-c core.editor=true rebase --continue": gitLocalTimeout,
		"fetch --no-tags": gitNetworkTimeout, "push": gitNetworkTimeout, "clone --no-tags": gitCloneTimeout,
	} {
		args := strings.Fields(command)
		if got := gitTimeout(args); got != want {
			t.Errorf("%s: %s, want %s", command, got, want)
		}
		if cmd := gitCommand(t.Context(), t.TempDir(), args); cmd.WaitDelay != gitWaitDelay || cmd.Cancel == nil {
			t.Errorf("%s: no wait delay or cancellation", command)
		}
	}
	// Past its budget a write is at most in one call that must finish: a merge, a rollback or naming
	// the commit it made.
	if writeBudget+max(rollbackBudget, gitLocalTimeout)+gitWaitDelay >= 3*time.Minute || lockBudget >= writeBudget {
		t.Fatal("a write can outlast the caller's 180 s")
	}
}

// The next two tests are one scenario in two processes: a Manager (this one) and a CLI (the test
// binary again), with their own SQLite connections and file locks on one store. Only two processes
// show what WAL and the file locks do between them.
const cliState = "PERSONA_KNOWLEDGE_TEST_CLI_STATE"

var generationLine = regexp.MustCompile(`Generation (\d+)`)

// generation is the target page as knowledge_read and the search corpus have it.
func generation(ctx context.Context, e *Engine) (string, error) {
	doc, err := e.Document(ctx, targetPage, "Pressure")
	if err != nil {
		return "", err
	}
	read := generationLine.FindStringSubmatch(doc.Text)
	found, err := e.Search(ctx, "cobalt manometer generation", SearchOptions{Top: 5, Full: true})
	if err != nil {
		return "", err
	}
	searched := ""
	for _, hit := range found.Scored {
		if m := generationLine.FindStringSubmatch(hit.Snippet); m != nil {
			searched = m[1]
		}
	}
	if read == nil || read[1] != searched {
		return "", fmt.Errorf("read %q and search %q disagree", doc.Text, searched)
	}
	return searched, nil
}

// appendMarks adds n marks to the page's log, one write each, reading again when another got in first.
func appendMarks(ctx context.Context, e *Engine, prefix string, n int) error {
	for i := range n {
		for {
			doc, err := e.Document(ctx, targetPage, "")
			if err != nil {
				return err
			}
			mark := fmt.Sprintf("%s-%d", prefix, i)
			_, err = e.Patch(ctx, doc.Ref, PagePatch{Edits: []BodyEdit{{Replace: "end of log", With: mark + "\nend of log"}}}, "test/"+prefix)
			if errors.Is(err, ErrRevision) {
				continue
			}
			if err != nil {
				return fmt.Errorf("%s: %w", mark, err)
			}
			break
		}
	}
	return nil
}

func TestKnowledgeCLIProcess(t *testing.T) {
	state := os.Getenv(cliState)
	if state == "" {
		t.Skip("the second process of TestManagerAndCLIProcessesShareOneStore")
	}
	git := &fakeGit{gitDir: filepath.Join(state, "repo", ".git")}
	e := testEngine(state, git)
	ctx := t.Context()
	input := bufio.NewScanner(os.Stdin)
	say := func(format string, args ...any) { fmt.Printf("cli: "+format+"\n", args...) }
	for input.Scan() {
		verb, argument, _ := strings.Cut(input.Text(), " ")
		switch verb {
		case "read":
			got, err := generation(ctx, e)
			say("%s %v", got, err)
		case "write": // stop inside git commit until told to go on
			git.on(func(_ context.Context, command string) error {
				if command == "commit" {
					say("committing")
					input.Scan()
				}
				return nil
			})
			doc, err := e.Document(ctx, targetPage, "")
			if err == nil {
				_, err = e.Patch(ctx, doc.Ref, PagePatch{Edits: []BodyEdit{{Replace: "Generation 1", With: "Generation " + argument}}}, "test/cli")
			}
			git.on(nil)
			say("written %v", err)
		case "append":
			done := make(chan error, 1)
			go func() { done <- appendMarks(ctx, e, "cli", 5) }()
			var readErr error
			for range 10 {
				if _, err := generation(ctx, e); err != nil {
					readErr = err
				}
			}
			say("appended %v", errors.Join(<-done, readErr))
		case "exit":
			return
		}
	}
}

func TestManagerAndCLIProcessesShareOneStore(t *testing.T) {
	t.Parallel()
	body := "Generation 0 of the dial.\n\n## Log\nstart of log\nend of log"
	s := newStore(t, "local", map[string]string{targetPage: runbookPage("target", "Cobalt manometer", body)})
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()

	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestKnowledgeCLIProcess$")
	child.Env = append(os.Environ(), cliState+"="+s.state)
	child.WaitDelay = 5 * time.Second
	var stderr strings.Builder
	child.Stderr = &stderr
	stdin, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = io.WriteString(stdin, "exit\n")
		_ = stdin.Close()
		_, _ = io.Copy(io.Discard, stdout)
		if err := child.Wait(); err != nil {
			t.Errorf("CLI process: %v\n%s", err, stderr.String())
		}
	}()
	lines := bufio.NewScanner(stdout)
	var transcript []string
	hear := func() string {
		for lines.Scan() {
			transcript = append(transcript, lines.Text())
			// Log lines of the child share the pipe.
			if _, said, ok := strings.Cut(lines.Text(), "cli: "); ok {
				return said
			}
		}
		t.Errorf("the CLI process ended early: %s\n%s", strings.Join(transcript, "\n"), stderr.String())
		return ""
	}
	tell := func(command, want string) {
		if _, err := io.WriteString(stdin, command+"\n"); err != nil {
			t.Error(err)
		}
		if want == "" {
			return
		}
		if got := hear(); got != want {
			t.Errorf("CLI %q answered %q, want %q", command, got, want)
		}
	}

	// The CLI reads while the Manager is in the middle of a commit.
	s.git.on(func(_ context.Context, command string) error {
		if command == "commit" {
			tell("read", "0 <nil>")
		}
		return nil
	})
	if _, err := s.patch(ctx, "Generation 0", "Generation 1"); err != nil {
		t.Fatal(err)
	}
	s.git.on(nil)
	tell("read", "1 <nil>")

	// The Manager reads while the CLI is in the middle of one.
	tell("write 2", "committing")
	if got, err := generation(ctx, s.engine); err != nil || got != "1" {
		t.Errorf("Manager during the CLI's commit: %q %v", got, err)
	}
	tell("release", "written <nil>")
	if got, err := generation(ctx, s.engine); err != nil || got != "2" {
		t.Errorf("Manager after the CLI's commit: %q %v", got, err)
	}

	// Both write and read at once.
	tell("append", "")
	done := make(chan error, 1)
	go func() { done <- appendMarks(ctx, s.engine, "manager", 5) }()
	for range 10 {
		if _, err := generation(ctx, s.engine); err != nil {
			t.Error(err)
		}
	}
	if err := <-done; err != nil {
		t.Error(err)
	}
	if got := hear(); got != "appended <nil>" {
		t.Errorf("CLI appends: %q", got)
	}

	page := s.files(t)["/"+targetPage]
	for _, writer := range []string{"cli", "manager"} {
		for i := range 5 {
			if strings.Count(page, fmt.Sprintf("\n%s-%d\n", writer, i)) != 1 {
				t.Errorf("lost or repeated write %s-%d", writer, i)
			}
		}
	}
	head, err := os.ReadFile(filepath.Join(s.git.gitDir, "committed", targetPage))
	if err != nil || string(head) != page {
		t.Errorf("HEAD differs from the checkout: %v", err)
	}
	indexed := indexedFields(t, s.engine)[targetPage]
	if !slices.ContainsFunc([]string{"cli-4", "manager-4"}, func(mark string) bool { return strings.Contains(indexed, mark) }) {
		t.Error("the index is behind the checkout")
	}
}
