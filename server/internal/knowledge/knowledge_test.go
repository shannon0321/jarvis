package knowledge

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/knowledgeindex"
)

func TestSectionsIgnoreFencedHeadingsAndKeepSourceLines(t *testing.T) {
	t.Parallel()
	page, err := parsePage("knowledge/synthetic.md", "---\nentity_type: runbook\nsource: test\n---\n# Title\n## Recovery\n```sh\n# ignored\n```\n### Details\nbody\n")
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Sections) != 3 || page.Sections[1].Heading != "Recovery" || page.Sections[1].Start != 6 || page.Sections[2].End != 11 {
		t.Fatalf("sections = %+v", page.Sections)
	}
	text, err := readSection(page.Sections, "Recovery")
	if err != nil || !strings.Contains(text, "### Details") {
		t.Fatalf("section = %q, err = %v", text, err)
	}
}

func TestSearchUsesMixedLanguageStructuredEvidenceAndRelations(t *testing.T) {
	t.Parallel()
	runbook := testPage(t, "knowledge/recovery.md", `---
entity_type: runbook
domain: operations
aliases: [Balloon recovery, 气球恢复]
last_confirmed: "2026-01-01"
relations: [uses_tool|tool:pump]
---
# Balloon recovery

## 气球恢复
Inspect balloon pressure before recovery.

## Evidence
Synthetic test.
`)
	pump := testPage(t, "knowledge/pump.md", "---\nentity_type: tool\ndomain: equipment\n---\n# Manual pump\nCheck the balloon valve.\n")
	cache := testPage(t, "docs/feishu/documents/example.md", "# Source archive\nBalloon pressure recovery. 气球恢复。\n")
	now := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	ranker := prepareSearch([]Page{runbook, pump, cache})
	result := ranker.rank("Balloon recovery 气球恢复", SearchOptions{Top: 3}, now)
	if result.TopHit == nil || result.TopHit.Path != runbook.Path || result.TopHit.Confidence != "high" || !result.TopHit.Stale {
		t.Fatalf("top hit = %+v", result.TopHit)
	}
	if len(result.RelatedEntities) != 1 || result.RelatedEntities[0].Path != pump.Path || len(result.NextQueries) == 0 {
		t.Fatalf("related evidence = %+v", result.RelatedEntities)
	}
	result = ranker.rank("Manual pump", SearchOptions{Top: 3, Filter: Filter{Domains: []string{"equipment"}}}, now)
	if len(result.Scored) != 1 || result.Scored[0].Path != pump.Path {
		t.Fatalf("explicit domain escaped: %+v", result.Scored)
	}
}

func TestFailedRemoteRefreshCannotReturnLocalResults(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	branch := "knowledge"
	repoPath := filepath.Join(dir, "repo")
	gitDir := filepath.Join(repoPath, ".git")
	if err := os.MkdirAll(gitDir, 0700); err != nil {
		t.Fatal(err)
	}
	remote := "https://git.example.com/example/knowledge.git"
	fail := false
	var called []string
	git := func(_ context.Context, _ string, args ...string) (string, error) {
		called = append(called, args[0])
		switch args[0] {
		case "rev-parse":
			switch args[1] {
			case "--show-toplevel":
				return repoPath + "\n", nil
			case "--absolute-git-dir":
				return gitDir + "\n", nil
			default:
				return "remote-ref\n", nil
			}
		case "symbolic-ref":
			return branch + "\n", nil
		case "remote":
			return remote + "\n", nil
		case "fetch":
			if fail {
				return "", errors.New("unreachable")
			}
		}
		return "", nil
	}
	ctx := t.Context()
	if err := os.Mkdir(filepath.Join(repoPath, "knowledge"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoPath, "knowledge", "page.md"), []byte("# Balloon recovery\n"), 0600); err != nil {
		t.Fatal(err)
	}
	eng := New(Options{StateDir: filepath.Join(dir, "state"), Git: git})
	if err := eng.Configure(ctx, Store{Mode: "remote", Path: repoPath, URL: remote, Branch: branch}); err != nil {
		t.Fatal(err)
	}
	fail = true
	result, err := eng.Search(ctx, "balloon recovery", SearchOptions{Refresh: true, Top: 5})
	if err == nil || result.TopHit != nil || slices.Contains(called, "merge") {
		t.Fatalf("failed refresh produced results or merged: %v %+v %v", err, result.TopHit, called)
	}
	called = nil
	result, err = eng.Search(ctx, "balloon recovery", SearchOptions{Top: 5})
	if err != nil || result.TopHit == nil || slices.Contains(called, "fetch") {
		t.Fatalf("local read did not stay local: %v %+v %v", err, result.TopHit, called)
	}
}

func TestCorpusReconcilesDeletedAndModifiedSections(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	eng := New(Options{StateDir: dir})
	repoDir := filepath.Join(dir, "repo")
	knowledgeDir := filepath.Join(repoDir, "knowledge")
	if err := os.MkdirAll(knowledgeDir, 0700); err != nil {
		t.Fatal(err)
	}
	item := repo{Store: Store{Path: repoDir}, engine: eng, lock: filepath.Join(dir, "write.lock"),
		git: func(context.Context, string, ...string) (string, error) { return "?? knowledge/page.md\n", nil }}
	read := func() ([]Page, error) { return eng.corpus(t.Context(), item) }
	persist := func() {
		t.Helper()
		idx, err := knowledgeindex.Open(t.Context(), eng.indexFile())
		if err != nil {
			t.Fatal(err)
		}
		defer idx.Close()
		if err := idx.Snapshot(t.Context(), func(tx *knowledgeindex.Tx) error { return reindex(t.Context(), item, tx) }); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(knowledgeDir, "page.md")
	for _, text := range []string{"# Old section\n", "# New section\n"} {
		if err := os.WriteFile(file, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			got, err := read()
			if err != nil || len(got) != 1 || got[0].Sections[0].Text != strings.TrimSpace(text) || len(got[0].Sections[0].Fields) != 6 {
				t.Fatalf("index = %+v, err = %v", got, err)
			}
			persist()
		}
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	got, err := read()
	if err != nil || len(got) != 0 {
		t.Fatalf("removed document remained indexed: %+v, %v", got, err)
	}
}

func TestMutationRejectsMissingRecallAndPreservesUntouchedMetadata(t *testing.T) {
	t.Parallel()
	old := "---\ncustom: [example, data]\n---\n# Balloon\n\n## Valve\nReplace the old valve.\n\n## Evidence\nSynthetic test.\n"
	p, err := parsePage("knowledge/balloon.md", old)
	if err != nil {
		t.Fatal(err)
	}
	change := Change{Operation: "patch", Paths: []string{p.Path}, Edits: []BodyEdit{{Replace: "old valve", With: "new valve"}}, Verify: []string{"missing term"}}
	got, err := editPage(p, change, time.Time{})
	expected := strings.Replace(old, "old valve", "new valve", 1)
	if err != nil || string(got) != expected {
		t.Fatalf("edit = %q, err = %v", got, err)
	}
	corpus := newSnapshot("", []Page{p.Page})
	overlay, err := verifyChanges(t.Context(), corpus, map[string]update{p.Path: {before: []byte(old), after: got}}, change, "", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := askQuestions(t.Context(), corpus, overlay, change, nil, "", time.Time{}); err == nil {
		t.Fatal("unmatched recall query passed transaction validation")
	}
}

// A header is written by many hands. A write changes the fields it is about and no byte of another.
func TestAWriteLeavesTheOtherFieldsOfAHeaderAlone(t *testing.T) {
	t.Parallel()
	const header = `# kept by hand
title: "Balloon"   # the short one
version: 1.10
reviewed: 2025-12-30
last_confirmed: 2026-01-01
summary: >-
  balloon
  rescue

# what it is found by
topics:
- pump
# and
- valve
aliases: [Zeppelin, 'Airship']
empty:`
	set := func(meta map[string]any, key string, value any) map[string]any {
		out := maps.Clone(meta)
		if out[key] = value; value == nil {
			delete(out, key)
		}
		return out
	}
	meta, err := pageMetadata(header)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, old, want string
		meta            map[string]any
	}{
		{"nothing", "", "", meta},
		{"a date", "last_confirmed: 2026-01-01", `last_confirmed: "2026-01-02"`, set(meta, "last_confirmed", "2026-01-02")},
		{"a folded text", "summary: >-\n  balloon\n  rescue", "summary: pump", set(meta, "summary", "pump")},
		{"a list with a comment in it", "topics:\n- pump\n# and\n- valve", "topics:\n    - pump\n    - dial", set(meta, "topics", []string{"pump", "dial"})},
		{"the same list in another type", "", "", set(meta, "aliases", []string{"Zeppelin", "Airship"})},
		{"a field less", "version: 1.10\n", "", set(meta, "version", nil)},
		{"a new field", "empty:", "empty:\nproject: balloons", set(meta, "project", "balloons")},
		{"the last field", "empty:", "empty: false", set(meta, "empty", false)},
	} {
		got, err := updateHeader(header, tc.meta)
		if want := strings.Replace(header, tc.old, tc.want, 1); err != nil || got != want {
			t.Errorf("%s: %v\n%s\nwant\n%s", tc.name, err, got, want)
		}
	}
	// What has no lines of its own is written anew, and says the same.
	for _, odd := range []string{"{title: Balloon, version: 2}", "base: &b [pump]\ntopics: *b\ntitle: Balloon", ""} {
		meta, err := pageMetadata(odd)
		if err != nil {
			t.Fatal(err)
		}
		got, err := updateHeader(odd, set(meta, "title", "Airship"))
		after, parseErr := pageMetadata(got)
		if err != nil || parseErr != nil || !reflect.DeepEqual(after, set(meta, "title", "Airship")) {
			t.Errorf("%q became %q: %v %v", odd, got, err, parseErr)
		}
	}
}

func TestAppendAddsToASectionThePageHas(t *testing.T) {
	t.Parallel()
	const page = "# Balloon\n\nIntro.\n\n## Valve\nInspect it.\n\n### Steps\n1. Open.\n\n## Limits\n| n | what |\n|---|---|\n| 1 | low |\n\n## Evidence\n- 2026-01-01 test Checked.\n"
	for _, tc := range []struct{ name, heading, text, want string }{
		{"a list goes on", "Evidence", "- 2026-01-02 test Again.\n", strings.TrimSuffix(page, "\n") + "\n- 2026-01-02 test Again.\n"},
		{"a numbered list goes on", "Steps", "2. Close.", strings.Replace(page, "1. Open.", "1. Open.\n2. Close.", 1)},
		{"text starts a paragraph", "Evidence", "It held.", page + "\nIt held.\n"},
		{"a table goes on", "Limits", "| 2 | high |", strings.Replace(page, "| 1 | low |", "| 1 | low |\n| 2 | high |", 1)},
		{"a row under a list starts anew", "Steps", "| 2 | high |", strings.Replace(page, "1. Open.\n", "1. Open.\n\n| 2 | high |\n", 1)},
		{"ahead of the subsections", "Valve", "Then clean it.", strings.Replace(page, "Inspect it.\n", "Inspect it.\n\nThen clean it.\n", 1)},
		{"below the title", "Balloon", "More.", strings.Replace(page, "Intro.\n", "Intro.\n\nMore.\n", 1)},
		{"a new section goes ahead of the evidence", "Storage", "Keep dry.", strings.Replace(page, "## Evidence", "## Storage\n\nKeep dry.\n\n## Evidence", 1)},
	} {
		got, err := applyBodyEdits(page, []BodyEdit{{AddSection: tc.heading, Body: tc.text}})
		if err != nil || got != tc.want {
			t.Errorf("%s: %v\n%s\nwant\n%s", tc.name, err, got, tc.want)
		}
	}
	if _, err := applyBodyEdits(page+"\n## Valve\nTwice.\n", []BodyEdit{{AddSection: "Valve", Body: "Which?"}}); err == nil {
		t.Error("text went under one of two sections of the same name")
	}
}

// A scan leaves a page out when its file has no match. That must not change what it finds.
func TestScanFindsTheSameWithAndWithoutLookingFirst(t *testing.T) {
	t.Parallel()
	const key = "AKIAABCDEFGHIJKLMNOP"
	s := newStore(t, "local", map[string]string{targetPage: runbookPage("target", "Cobalt manometer", "Read the amber dial with "+key+" here."),
		"knowledge/entities/runbooks/other.md": runbookPage("other", "Brass fitting", "Inspect it.")})
	for _, tc := range []struct {
		pattern string
		opts    GrepOptions
		want    int
	}{
		{"AMBER", GrepOptions{}, 1}, {"AMBER", GrepOptions{CaseSensitive: true}, 0},
		{"^## Pressure", GrepOptions{Regex: true}, 2}, {"dial.*here\\.$", GrepOptions{Regex: true}, 1},
		{key, GrepOptions{}, 0}, {"[REDACTED", GrepOptions{}, 1}, {"redacted_aws", GrepOptions{}, 1}, {"with [RED", GrepOptions{}, 1}, {"KEY] here", GrepOptions{}, 1},
	} {
		tc.opts.Limit = 10
		if got, err := s.engine.Grep(t.Context(), tc.pattern, tc.opts); err != nil || len(got) != tc.want {
			t.Errorf("%q %+v: %+v %v, want %d", tc.pattern, tc.opts, got, err, tc.want)
		}
	}
}

func TestAPageAtItsLimitNamesWhatIsLarge(t *testing.T) {
	t.Parallel()
	page := "---\ntitle: Balloon\n---\n# Balloon\n\n## Old readings\n" + strings.Repeat("a", pageLimit) + "\n\n## Valve\nInspect it.\n"
	err := validatePageSizes(map[string]update{"knowledge/balloon.md": {after: []byte(page)}})
	want := fmt.Sprintf("the page would have %d bytes, %d over its limit", len(page), len(page)-pageLimit)
	if err == nil || !strings.HasPrefix(err.Error(), want) || !strings.Contains(err.Error(), fmt.Sprintf(`: "Old readings" (%d bytes) | "Valve" (`, pageLimit+len("## Old readings\n\n"))) {
		t.Fatalf("error = %v", err)
	}
}

func TestLegacyOversizePageMustShrink(t *testing.T) {
	t.Parallel()
	const name = "knowledge/balloon.md"
	before := []byte(strings.Repeat("a", pageLimit+3))
	for _, after := range [][]byte{before[:len(before)-1], before} {
		err := validatePageSizes(map[string]update{name: {before: before, after: after}})
		if len(after) < len(before) {
			if err != nil {
				t.Fatalf("legacy page shrink rejected: %v", err)
			}
			continue
		}
		if err == nil || !strings.HasPrefix(err.Error(), fmt.Sprintf("the page would have %d bytes, 1 over its limit", len(before))) {
			t.Fatalf("legacy page limit = %v", err)
		}
	}
}

func TestFormerVisibilityDoesNotAffectSearchAndMigratesOut(t *testing.T) {
	t.Parallel()
	const authored = "knowledge/balloon.md"
	const cached = "docs/feishu/documents/balloon.md"
	const body = "# Balloon recovery\n\nThe example field is named visibility: in this document.\n"
	s := newStore(t, "local", map[string]string{
		authored: "---\nvisibility: private\ndomain: equipment\n---\n" + body,
		cached:   "---\nvisibility: restricted\ntoken: synthetic-doc\n---\n# Chamber specifications\n",
	})
	search, err := s.engine.Search(t.Context(), "Balloon recovery", SearchOptions{Top: 1, Explain: true})
	if err != nil || len(search.Exact) != 1 || search.Exact[0].Path != authored || search.TopHit == nil || search.TopHit.Path != authored {
		t.Fatalf("old metadata affected ranking: exact=%v top=%v err=%v", search.Exact, search.TopHit, err)
	}
	opts := TransactionOptions{Message: "knowledge: normalize document metadata"}
	result, err := s.engine.Migrate(t.Context(), opts)
	if err != nil || result.Commit == "" || !slices.Equal(result.Paths, []string{cached, authored}) {
		t.Fatalf("migration: %+v, %v", result, err)
	}
	for _, name := range []string{authored, cached} {
		page, err := s.engine.Read(t.Context(), name, "", true, false)
		if err != nil || strings.Contains(page, "\nvisibility:") {
			t.Fatalf("%s: legacy frontmatter remains, err=%v", name, err)
		}
		if name == authored && !strings.HasSuffix(page, body) {
			t.Fatal("migration changed the Markdown body")
		}
	}
	result, err = s.engine.Migrate(t.Context(), opts)
	if err != nil || result.Commit != "" || len(result.Paths) != 0 {
		t.Fatalf("migration repeated a write: %+v, %v", result, err)
	}
}

func TestRemotePinRejectsCredentialURLsAndDifferentPushDestinations(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"https://owner:password@git.example.com/example.git", "ext::git anything", "http://git.example.com/repo", "https://git.example.com/repo?key=value"} {
		if allowedURL(value) {
			t.Fatalf("unsafe remote accepted: %q", value)
		}
	}
	for _, value := range []string{"https://git.example.com/example.git", "ssh://git@git.example.com/example.git", "git@git.example.com:example.git"} {
		if !allowedURL(value) {
			t.Fatalf("valid remote rejected: %q", value)
		}
	}
	remote := "https://git.example.com/example.git"
	cmd := func(_ context.Context, _ string, args ...string) (string, error) {
		if slices.Contains(args, "--push") {
			return "https://git.example.com/unexpected.git\n", nil
		}
		return remote + "\n", nil
	}
	r := repo{Store: Store{Remote: "origin", URL: remote}, git: cmd}
	if err := r.checkRemote(t.Context()); err == nil {
		t.Fatal("different push destination accepted")
	}
}

func testPage(t *testing.T, name, text string) Page {
	t.Helper()
	p, err := parsePage(name, text)
	if err != nil {
		t.Fatal(err)
	}
	return p.Page
}
