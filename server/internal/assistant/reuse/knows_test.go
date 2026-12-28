package reuse

import (
	"slices"
	"testing"
	"time"
)

func TestRefsAreTheSpecificThingsATextNames(t *testing.T) {
	t.Parallel()
	for text, want := range map[string][]string{
		"Continue todo_0123456789abcdef in oc_0123456789abcdef0123.":           {"todo_0123456789abcdef", "oc_0123456789abcdef0123"},
		"See #2813, https://example.com/a/b/issues/2813 and pull/77":           {"#2813"},
		"!391 is https://example.com/g/p/-/merge_requests/391":                 {"!391"},
		"commit 0a1b2c3d4e and again 0a1b2c3d":                                 {"0a1b2c3d4e"},
		"alarm 442278051 on example.search.gateway at 11:36":                   {"442278051", "example.search.gateway"},
		"read https://docs.example.com/wiki/AbCdEf123456 first":                {"AbCdEf123456", "docs.example.com"},
		"step #1 of 3: fix 12 tests in foo.go before 2026, then run todo_get.": nil,
	} {
		if got := Refs(text); !slices.Equal(got, want) {
			t.Errorf("Refs(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestARefIsFoundInEveryFormOfItsName(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		ref, text string
		want      bool
	}{
		{"#2813", "see https://example.com/issues/2813", true},
		{"#281", "see #2813", false},
		{"!391", "merge_requests/391/diffs", true},
		{"0a1b2c3d4e5f", "at 0a1b2c3d", true}, // one commit, abbreviated to another length
		{"0a1b2c3d", "at 0a1b2c3d4e5f60718293", true},
		{"0a1b2c3d", "at f0a1b2c3d", false},
		{"442278051", "id=442278051.", true},
		{"442278051", "1442278051", false},
		{"example.search.gateway", "on Example.Search.Gateway.", true},
		{"example.search.gateway", "on example.search.gateway.canary", false},
	} {
		if got := needleOf(tc.ref).in(lower(tc.text)); got != tc.want {
			t.Errorf("%s in %q = %v", tc.ref, tc.text, got)
		}
	}
}

func lower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

var noon = time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)

func work(id, title, text string) Work { return Work{ID: id, Title: title, Text: text, ClosedAt: noon} }

func agent(session string, works ...Work) Agent {
	return Agent{Machine: "box", Session: session, Work: works}
}

func sessions(list []Match) (out []string) {
	for _, m := range list {
		out = append(out, m.Agent.Session)
	}
	return out
}

func TestKnowsFindsTheAgentOfTheSameSubject(t *testing.T) {
	t.Parallel()
	alarm := agent("aaaa1111-0", work("todo_00000000000000a1", "Remove the noisy alarm", "Alarm 442278051 fires every hour."))
	chat := agent("bbbb2222-0", work("todo_00000000000000b2", "Why the request was declined", "Read oc_0123456789abcdef0123."))
	parser := agent("cccc3333-0", work("todo_00000000000000c3", "Repair the upload parser", "Large files fail."),
		work("todo_00000000000000c2", "Sort the photos", "See example.photo.store."))
	all := []Agent{alarm, chat, parser}
	recent := slices.Values([]string{"unrelated", "Alarm 442278051 again"})
	for name, tc := range map[string]struct {
		task  Task
		want  []string
		named bool
		both  string
	}{
		"both name one thing":      {Task{Title: "Check the live gateway", Text: "Is 442278051 quiet?"}, []string{"aaaa1111-0"}, false, "442278051"},
		"an earlier to-do's thing": {Task{Title: "Move the pictures", Text: "From example.photo.store"}, []string{"cccc3333-0"}, false, "example.photo.store"},
		"it names the to-do":       {Task{Title: "Go on", Text: "After todo_00000000000000b2."}, []string{"bbbb2222-0"}, true, ""},
		"its links name the to-do": {Task{Title: "Go on", Links: []string{"todo_00000000000000c2"}}, []string{"cccc3333-0"}, true, ""},
		"it names the Agent":       {Task{Title: "Go on", Text: "Agent aaaa1111 did it"}, []string{"aaaa1111-0"}, true, ""},
		"nearly the same title":    {Task{Title: "Repair the upload parsers"}, []string{"cccc3333-0"}, false, ""},
		"another subject":          {Task{Title: "Write the release notes", Text: "For version 12."}, nil, false, ""},
	} {
		got := Knows(tc.task, all, recent)
		if !slices.Equal(sessions(got), tc.want) {
			t.Errorf("%s: %+v", name, got)
			continue
		}
		if len(got) > 0 && (got[0].Named != tc.named || tc.both != "" && !slices.Equal(got[0].Both, []string{tc.both})) {
			t.Errorf("%s: %+v", name, got[0])
		}
	}
	// A named to-do comes before a shared thing, and more shared things before fewer.
	both := agent("dddd4444-0", work("todo_00000000000000d4", "Tune the gateway", "442278051 on example.search.gateway"))
	if got := sessions(Knows(Task{Title: "Go on", Text: "todo_00000000000000b2: 442278051, example.search.gateway"},
		[]Agent{alarm, both, chat}, recent)); !slices.Equal(got, []string{"bbbb2222-0", "dddd4444-0", "aaaa1111-0"}) {
		t.Errorf("order: %q", got)
	}
}

func TestAThingThatManyToDosNameTellsNothing(t *testing.T) {
	t.Parallel()
	a := agent("aaaa1111-0", work("todo_00000000000000a1", "Remove the alarm", "example.search.gateway"))
	task := Task{Title: "Check the traffic", Text: "On example.search.gateway"}
	for count, want := range map[int]int{rareMost: 1, rareMost + 1: 0} {
		if got := Knows(task, []Agent{a}, slices.Values(slices.Repeat([]string{"about example.search.gateway"}, count))); len(got) != want {
			t.Errorf("named by %d to-dos: %+v", count, got)
		}
	}
}

func TestAVerifyTaskGoesToAReviewerNeverToTheAuthor(t *testing.T) {
	t.Parallel()
	author := agent("aaaa1111-0", work("todo_00000000000000a1", "Repair the parser", "!391"))
	review := work("todo_00000000000000b1", "Review of the parser, round 1", "!391, after todo_00000000000000a1")
	reviewer := agent("bbbb2222-0", review)
	both := agent("cccc3333-0", review, author.Work[0]) // it repaired a part of it as well
	next := Task{Title: "Review of the parser, round 2", Text: "Check the fixes of !391, todo_00000000000000a1",
		Checks: func(todo string) bool { return todo == review.ID }}
	recent := slices.Values([]string(nil))
	if got := sessions(Knows(next, []Agent{author, reviewer, both}, recent)); !slices.Equal(got, []string{"bbbb2222-0"}) {
		t.Fatalf("offered for the next round: %q", got)
	}
	if w, own := Authored(next, author, recent); !own || w.ID != "todo_00000000000000a1" {
		t.Fatalf("the author may verify its own work: %+v", w)
	}
	if _, own := Authored(next, reviewer, recent); own {
		t.Fatal("the reviewer of the last round was taken for the author")
	}
	byRequest := next
	byRequest.Text = "Check !391 once more" // no to-do is named: the merge request both name tells
	if w, own := Authored(byRequest, author, recent); !own || w.ID != "todo_00000000000000a1" {
		t.Fatalf("the author of the merge request may verify it: %+v", w)
	}
	next.Checks = nil // a review nobody marked: the author is shown with what it did, for the caller to see
	if got := sessions(Knows(next, []Agent{author, reviewer}, recent)); !slices.Contains(got, "aaaa1111-0") || !slices.Contains(got, "bbbb2222-0") {
		t.Fatalf("an unmarked review: %q", got)
	}
}

func TestEmptyWorkIDNeverPanicsOrMatchesBlankLinks(t *testing.T) {
	t.Parallel()
	a := Agent{Machine: "box", Session: "aaaa1111-0", Work: []Work{{ID: "", Title: "Unbound work", Text: "nothing specific", ClosedAt: time.Now()}}}
	task := Task{Title: "Something else", Text: "verify it", Links: []string{""}, Checks: func(string) bool { return false }}
	if got := Knows(task, []Agent{a}, slices.Values([]string(nil))); len(got) != 0 {
		t.Fatalf("empty work ID matched: %+v", got)
	}
	if w, own := Authored(task, a, slices.Values([]string(nil))); own {
		t.Fatalf("empty work ID counted as authored: %+v", w)
	}
}
