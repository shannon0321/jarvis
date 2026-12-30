package criteria

import (
	"slices"
	"strings"
	"testing"
)

func TestReplacement(t *testing.T) {
	current := []string{"a", "b", "c"}
	got, err := Replacement(current, []string{"b", "c", "d", " a ", "a"})
	if err != nil || strings.Join(got, ",") != "b,c,d,a" {
		t.Fatalf("replacement: %v, %v", got, err)
	}
	for _, bad := range [][]string{nil, {" "}, {"1", "2", "3", "4", "5", "6", "7"}, {"kept", " "}} {
		if _, err := Replacement(current, bad); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
}

func TestResolveAndComplete(t *testing.T) {
	list := []string{"build", "test"}
	checks, byNumber, err := ResolveChecks(list, []Check{{Number: 2, Met: true, Evidence: "ok"}, {Number: 1, Criterion: "build", Met: true, Evidence: "ok"}})
	if err != nil || !byNumber || checks[0].Criterion != "test" || checks[1].Number != 0 || Complete(list, checks) != nil {
		t.Fatalf("%+v %v %v", checks, byNumber, err)
	}
	for _, bad := range []Check{{Number: 3}, {Number: 1, Criterion: "test"}, {Number: -1}} {
		if _, _, err := ResolveChecks(list, []Check{bad}); err == nil {
			t.Fatalf("resolved %+v", bad)
		}
	}
	if err := Complete(list, checks[:1]); err == nil {
		t.Fatal("a criterion without a check")
	}
}

func TestCriteriaKeepDistinctLongResults(t *testing.T) {
	prefix := strings.Repeat("check this. ", 450)
	list := []string{prefix + "pass", prefix + "fail"}
	if got := Clean(list); !slices.Equal(got, list) {
		t.Fatalf("long results lost their identity: %v", got)
	}
	if _, err := Resolve(list, 1, list[1]); err == nil {
		t.Fatal("different results with a common prefix matched")
	}
	if got := Numbered([]string{"a", "b"}); got != "1. a\n2. b" {
		t.Fatalf("%q", got)
	}
}

func TestWordsListsCriteriaOrSaysHowToSetThem(t *testing.T) {
	list := []string{"Inspect logs", "Cite root cause"}
	if got := Words(nil, nil); !strings.Contains(got, "not set") {
		t.Fatalf("Words empty = %q", got)
	}
	if got := Words(nil, list); !strings.Contains(got, "1. Inspect logs") {
		t.Fatalf("Words fallback = %q", got)
	}
}

// A hand-off's receipt counts the criteria it was given and never repeats them; an empty list says how to set one.
func TestCountNamesHowManyCriteriaNotTheirText(t *testing.T) {
	for list, want := range map[string]string{"": notSet, "only": "1 criterion", "a\x00b\x00c": "3 criteria"} {
		var items []string
		if list != "" {
			items = strings.Split(list, "\x00")
		}
		if got := Count(items); got != want {
			t.Fatalf("Count(%q) = %q, want %q", items, got, want)
		}
	}
}

// A review's receipt tallies the brief: how many were met and the numbers of the rest, numbered without the dropped
// ones, never a criterion's text.
func TestTallyGivesNumbersNotCriteria(t *testing.T) {
	if got := Tally([]string{"met", "met", "met"}, 0); got != " Against its brief: 3 of 3 met." {
		t.Fatalf("all met: %q", got)
	}
	got := Tally([]string{"met", "dropped", "not_met", "unchecked", "met", "not_met"}, 2)
	if want := " Against its brief: 2 of 5 met, NOT met #2 #5, not checked #3, 1 dropped by scope changes. Also done: 2 recorded."; got != want {
		t.Fatalf("mixed: %q, want %q", got, want)
	}
}

func TestAssignmentLimitsKeepStoredClipsReadable(t *testing.T) {
	t.Parallel()
	for _, size := range []int{300, 301, 4096, 4097} {
		value := strings.Repeat("界", size-1) + "…"
		if next, err := Replacement([]string{value}, []string{value}); err != nil || next[0] != value {
			t.Fatal(err)
		}
	}
}

func TestAReportKeepsItsEvidenceWhole(t *testing.T) {
	proof := strings.Repeat("界", 894) + " ocelot"
	got, err := CleanReports([]Report{{Number: 1, State: "met", Evidence: " " + proof + "\n"}}, []string{"build"})
	if err != nil || got[0].Evidence != proof {
		t.Fatalf("evidence: %v, %+v", err, got)
	}
}
