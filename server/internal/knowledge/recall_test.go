package knowledge

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A refused question says what to change: the words the page does not have, and up to three pages found first, once
// each, by path and never by their text.
func TestARefusedQuestionSaysWhatToChange(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		targetPage: runbookPage("target", "Cobalt manometer", "Read the amber dial."),
		"knowledge/entities/runbooks/landing.md": runbookPage("landing", "Parachute drill",
			"Bend the knees as the parachute lands.\n\n## Feet\nParachute landing on both feet."),
	}
	for _, n := range []string{"one", "two", "three", "four"} {
		files["knowledge/entities/runbooks/glider-"+n+".md"] = runbookPage("glider-"+n, "Glider "+n, "Tow the glider to the winch.")
	}
	s := newStore(t, "local", files)
	refused := func(question string) string {
		t.Helper()
		_, err := s.engine.Change(t.Context(), Change{Operation: "patch", Paths: []string{targetPage}, Message: "knowledge: dial",
			Edits: []BodyEdit{{Replace: "amber dial", With: "violet dial"}}, Verify: []string{question}, NoPublish: true})
		if err == nil || !strings.HasPrefix(err.Error(), fmt.Sprintf("question %q does not find the page", question)) ||
			strings.Contains(err.Error(), "knees") || strings.Contains(err.Error(), "winch") {
			t.Fatalf("%q: %v", question, err)
		}
		return err.Error()
	}
	const hint = " (patch one of those if it already says this))"
	got := refused("parachute landing")
	if !strings.Contains(got, "not on the page: parachute landing") ||
		!strings.HasSuffix(got, "found first: knowledge/entities/runbooks/landing.md"+hint) {
		t.Fatalf("a page with two sections that answer is named once: %s", got)
	}
	got = refused("glider tow")
	if !strings.Contains(got, "not on the page: glider tow") || strings.Count(got, "/glider-") != 3 {
		t.Fatalf("three of the pages found first: %s", got)
	}
}

// recallStore is a store large enough for the ranker to tell rare words from common ones.
func recallStore(t *testing.T, pages map[string]string) store {
	t.Helper()
	files := map[string]string{}
	for i := range 30 {
		slug := fmt.Sprintf("rack-%02d", i)
		files["knowledge/entities/runbooks/"+slug+".md"] = runbookPage(slug, fmt.Sprintf("Rack %d", i), "Inspect the brass fitting.")
	}
	for slug, page := range pages {
		files["knowledge/entities/runbooks/"+slug+".md"] = page
	}
	return newStore(t, "local", files)
}

// A page may stop answering a question for good: the fact changed. Its writer learns of it, and the
// question goes with the answer.
func TestAWriteDropsTheSavedQuestionsItStopsAnswering(t *testing.T) {
	t.Parallel()
	const (
		kept    = "how do I calibrate the manometer"
		still   = "cobalt manometer amber" // loses a word and is found by the others
		dropped = "amber zephyrite"
		never   = "zeppelin dirigible"
	)
	s := recallStore(t, map[string]string{"target": runbookPage("target", "Cobalt manometer", "Calibrate the manometer by its amber zephyrite dial.")})
	s.save(t, kept, still, dropped, never)
	var asked []string
	s.engine.observe = func(event, detail string) {
		if event == "verify" {
			asked = append(asked, detail)
		}
	}
	result, err := s.patch(t.Context(), "amber zephyrite dial", "violet quartz dial", "violet quartz")
	if err != nil || result.Commit == "" {
		t.Fatalf("patch: %+v %v", result, err)
	}
	if !slices.Equal(result.Lost, []string{dropped}) || !slices.Equal(asked, []string{"violet quartz", still, dropped}) {
		t.Fatalf("lost %q after asking %q", result.Lost, asked)
	}
	if got := s.questions(t); !slices.Equal(got, []string{kept, still, never, "violet quartz"}) {
		t.Fatalf("saved questions: %q", got)
	}

	// With its last question gone, the page keeps no fixture.
	s.save(t, "violet quartz")
	if result, err = s.patch(t.Context(), "violet quartz dial", "gauge"); err != nil || !slices.Equal(result.Lost, []string{"violet quartz"}) {
		t.Fatalf("patch: %+v %v", result, err)
	}
	if got := s.questions(t); got != nil {
		t.Fatalf("saved questions: %q", got)
	}
}

// save replaces the target page's saved questions with a commit.
func (s store) save(t *testing.T, questions ...string) {
	t.Helper()
	data := []byte(savedCases(t, questions...))
	for _, root := range []string{s.checkout, filepath.Join(s.git.gitDir, "committed")} {
		path := filepath.Join(root, recallName(targetPage))
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0700), os.WriteFile(path, data, 0600)); err != nil {
			t.Fatal(err)
		}
	}
}

func (s store) questions(t *testing.T) []string {
	t.Helper()
	root, err := os.OpenRoot(s.checkout)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	saved, _, err := loadRecall(root, recallName(targetPage))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, c := range saved.Cases {
		out = append(out, c.Query)
	}
	return out
}

func hitsFor(t *testing.T, s store, query string) []Hit {
	t.Helper()
	found, err := s.engine.Search(t.Context(), query, SearchOptions{Top: 5})
	if err != nil {
		t.Fatal(err)
	}
	if found.TopHit == nil {
		return nil
	}
	hits := append([]Hit{*found.TopHit}, found.RelatedHits...)
	for _, hit := range hits {
		if hit.Heading == "" {
			continue
		}
		if _, err := s.engine.Document(t.Context(), hit.Path, hit.Heading); err != nil {
			t.Errorf("%q found section %q of %s, which cannot be read: %v", query, hit.Heading, hit.Path, err)
		}
	}
	return hits
}

func TestSearchFindsThePageThatAnswers(t *testing.T) {
	t.Parallel()
	s := recallStore(t, map[string]string{
		"alloy":  runbookPage("alloy", "Alloy notes", "Zephyrite seals need a dry bench."),
		"meter":  runbookPage("meter", "Meter notes", "\u66f4\u6362\u8868\u76d8\u524d\u5148\u5378\u538b\u3002"), // "release the pressure before replacing the dial"
		"checks": runbookPage("checks", "CI checks", "The gate opens when every check passes."),
		"hinge":  runbookPage("hinge", "Gate hinge", "Oil the gate every spring."),
		"bucket": runbookPage("bucket", "Archive", "Old logs move to the S3 bucket at night."),
		"pail":   runbookPage("pail", "Bucket list", "A bucket by the door."),
		"cpp":    runbookPage("cpp", "Compilers", "Pass C++ sources through the wrapper."),
		"visit":  runbookPage("visit", "Visitors", "They should knock when nobody is there."),
	})
	for _, tc := range []struct{ name, query, want string }{
		{"one rare word of a body", "zephyrite", "alloy"},
		{"a whole English question", "what should they do when the zephyrite seals are not there", "alloy"},
		{"a question's punctuation is no term", "\u66f4\u6362?\uff1f", "meter"},
		{"a two-letter name", "CI gate", "checks"},
		{"a letter and a digit", "S3 bucket", "bucket"},
		{"a name that ends in signs", "c++", "cpp"},
	} {
		hits := hitsFor(t, s, tc.query)
		if len(hits) == 0 || !strings.HasSuffix(hits[0].Path, "/"+tc.want+".md") {
			t.Errorf("%s: %q found %+v, want %s first", tc.name, tc.query, hits, tc.want)
		}
	}
	if hits := hitsFor(t, s, "xylophone quartet"); len(hits) != 0 {
		t.Errorf("unknown words found %+v", hits)
	}
	if hits := hitsFor(t, s, "what should they do when there"); len(hits) != 0 {
		t.Errorf("words that only ask found %+v", hits)
	}
}

// A name can be a word that asks, and an old question can be all such words. Neither may hold up a page.
func TestAQuestionWithoutTellingWordsHoldsUpNothing(t *testing.T) {
	t.Parallel()
	s := recallStore(t, map[string]string{"will": runbookPage("will", "Will", "He keeps the crane."), "target": runbookPage("target", "Cobalt manometer", "Read the amber dial.")})
	if hits := hitsFor(t, s, "who is Will"); len(hits) == 0 || !strings.HasSuffix(hits[0].Path, "/will.md") {
		t.Errorf("a person by name: %+v", hits)
	}
	s.save(t, "what is it", "amber dial")
	result, err := s.patch(t.Context(), "Read the amber dial", "Watch the amber dial")
	if err != nil || result.Lost != nil {
		t.Fatalf("patch: %+v %v", result, err)
	}
	if got := s.questions(t); !slices.Equal(got, []string{"what is it", "amber dial"}) {
		t.Fatalf("saved questions: %q", got)
	}
	if _, err := s.engine.Change(t.Context(), Change{Operation: "remove", Paths: []string{targetPage}, Message: "knowledge: remove the manometer"}); err != nil {
		t.Fatal(err)
	}
}

func TestSearchPointsAtTheSectionAndShowsTheMatch(t *testing.T) {
	t.Parallel()
	filler := strings.Repeat("Walk along the brass rail and note each reading.\n\n", 120)
	long := func(slug, title, match string) string {
		return strings.Replace(runbookPage(slug, title, "See below."), "## Evidence", "## Rollback\n"+filler+match+"\n\n## Evidence", 1)
	}
	s := recallStore(t, map[string]string{
		"harbor": long("harbor", "Harbor crane", "Lower the zephyrite boom first."),
		"quarry": long("quarry", "Quarry crane", "Park the zephyrite sled last."),
	})
	hits := hitsFor(t, s, "zephyrite crane rollback")
	if len(hits) < 2 {
		t.Fatalf("hits = %+v", hits)
	}
	for _, hit := range hits[:2] {
		if hit.Heading != "Rollback" || !strings.Contains(hit.Snippet, "zephyrite") {
			t.Errorf("%s: section %q, snippet %q", hit.Path, hit.Heading, hit.Snippet)
		}
	}
	// A page named by its title answers with a section that says something.
	hits = hitsFor(t, s, "Rack 7")
	if len(hits) == 0 || !strings.HasSuffix(hits[0].Path, "rack-07.md") || hits[0].Heading == "" || strings.HasPrefix(hits[0].Snippet, "#") {
		t.Errorf("a titled page: %+v", hits)
	}
}
