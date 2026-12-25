package criteria

import (
	"strings"
	"testing"
)

func TestReplacement(t *testing.T) {
	current := []string{"a", "b", "c"}
	got, err := Replacement(current, []string{"b", "c", "d", " a ", "a"})
	if err != nil || strings.Join(got, ",") != "b,c,d,a" {
		t.Fatalf("replacement: %v, %v", got, err)
	}
	for _, bad := range [][]string{nil, {" "}, {"1", "2", "3", "4", "5", "6", "7"}, {strings.Repeat("x", Max+1)}} {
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

func TestTooLongAndFit(t *testing.T) {
	// The bound is against oversized input: a long criterion well past a display's width is kept whole.
	if err := TooLong("done_when", []string{strings.Repeat("字", 301), strings.Repeat("字", Max)}); err != nil {
		t.Fatal(err)
	}
	if err := TooLong("done_when", []string{"ok", strings.Repeat("字", Max+1)}); err == nil || !strings.Contains(err.Error(), "done_when[2]: at most 4096 characters (actual=4097 limit=4096 unit=runes written=false)") ||
		!strings.Contains(err.Error(), "criterion 2 is 4097 characters long. Keep only the checkable result in the criterion and move the detail into the assignment") {
		t.Fatalf("%v", err)
	}
	legacy := strings.Repeat("y", 200) + "…"
	if err := TooLong("done_when", []string{legacy}); err != nil {
		t.Fatalf("a stored criterion of the older clipped shape was refused: %v", err)
	}
	long := strings.Repeat("字", Max+30)
	if err := TooLongNew("done_when", []string{"new", long}, []string{long}); err != nil {
		t.Fatalf("an item already in the current list, unchanged, was refused: %v", err)
	}
	if err := TooLongNew("done_when", []string{long + "!"}, []string{long}); err == nil {
		t.Fatal("a changed over-long item must be refused")
	}
	if err := TooLong("done_when", []string{strings.Repeat("y", Max+1)}); err == nil {
		t.Fatal("a new over-long criterion without the clip mark must be refused")
	}
	if err := TooLong("done_when", []string{strings.Repeat("y", Max+1) + "…"}); err == nil {
		t.Fatal("Max+2 characters must be refused")
	}
	if Fit(legacy) != legacy || len([]rune(Fit(strings.Repeat("y", Max+100)))) != Max+1 {
		t.Fatal("Fit")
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
	for _, size := range []int{Max - 1, Max, Max + 1} {
		value := strings.Repeat("界", size-1) + "…"
		err := ValidateAssignment("task.done_when", []string{value})
		if (err != nil) != (size > Max) {
			t.Errorf("%d runes: %v", size, err)
		}
		if err := TooLongNew("done_when", []string{value}, []string{value}); err != nil {
			t.Fatal(err)
		}
	}
}
