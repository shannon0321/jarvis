package signalrule

import (
	"strings"
	"testing"
	"time"
)

func TestSentUp(t *testing.T) {
	for _, tc := range []struct {
		kind, report string
		want         bool
	}{
		{"review", "completion", true}, {"decide", "", true}, {"escalated", "", true},
		{"review", "", false}, {"report", "done", false}, {"stalled", "", false}, {"ask", "", false},
	} {
		if got := SentUp(tc.kind, tc.report); got != tc.want {
			t.Errorf("SentUp(%q, %q) = %v", tc.kind, tc.report, got)
		}
	}
}

func TestExtension(t *testing.T) {
	for _, tc := range []struct {
		expect, done int
		progressed   bool
		want         int
		ok           bool
	}{
		{60, 0, true, 90, true}, {90, 1, true, 135, true}, {10, 0, true, 20, true}, {16, 0, true, 26, true},
		{135, 2, true, 135, false}, {60, 0, false, 60, false}, {0, 0, true, 0, false},
	} {
		if got, ok := Extension(tc.expect, tc.done, tc.progressed); got != tc.want || ok != tc.ok {
			t.Errorf("Extension(%d, %d, %v) = %d, %v", tc.expect, tc.done, tc.progressed, got, ok)
		}
	}
	if ProgressWindow(20) != 10*time.Minute || ProgressWindow(120) != 30*time.Minute {
		t.Error("the progress window is the larger of ten minutes and a quarter of the estimate")
	}
}

func TestRepeats(t *testing.T) {
	for _, tc := range []struct {
		text, said string
		want       bool
	}{
		{"All done.\n  PR merged", "All done. PR merged", true}, {"All done. PR merged, thanks", "PR merged", false}, {"All done. PR merged, thanks", "All done. PR merged, thank", true},
		{"The long final message with details of the whole change", "Done.", false}, {"PR merged", "All done. PR merged, thanks", true},
		{"", "x", false}, {"x", "", false}, {"one thing", "another", false},
	} {
		if got := Repeats(tc.text, tc.said); got != tc.want {
			t.Errorf("Repeats(%q, %q) = %v", tc.text, tc.said, got)
		}
	}
}

func TestSameWork(t *testing.T) {
	if refs := IssueRefs("fix #12 and #2813, see https://github.com/o/r/pull/3001"); strings.Join(refs, ",") != "#2813,#3001" {
		t.Fatalf("refs = %q", refs)
	}
	if !DirsOverlap("/code/app/", "/code/app/web") || DirsOverlap("/code/app", "/code/apple") || DirsOverlap("", "/x") {
		t.Error("directories overlap when one holds the other")
	}
	if TitleSimilarity("fix login crash", "fix login crash on ipad") < 0.7 || TitleSimilarity("fix login crash", "write docs") > 0.4 {
		t.Error("similar titles score high, others low")
	}
}

func TestScaledAndReworkKinds(t *testing.T) {
	if got := Scaled(20*time.Minute, 10); got != 20*time.Minute {
		t.Errorf("floor: %v", got)
	}
	if got := Scaled(20*time.Minute, 90); got != 135*time.Minute {
		t.Errorf("one and a half times the estimate: %v", got)
	}
	at := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name     string
		owner    bool
		previous time.Time
		met      []time.Time
		want     string
	}{
		{"the owner's turn", true, at, nil, "external_input"},
		{"a criterion met since the previous rework", false, at, []time.Time{at.Add(-time.Hour), at.Add(time.Minute)}, "substantive_new"},
		{"nothing met since", false, at, []time.Time{at.Add(-time.Hour)}, "repeated_error"},
		{"the first rework", false, time.Time{}, []time.Time{at}, "repeated_error"},
	} {
		if got := ReworkKind(c.owner, c.previous, c.met); got != c.want {
			t.Errorf("%s: ReworkKind = %q, want %q", c.name, got, c.want)
		}
	}
	for kind, want := range map[string]bool{"": true, "external_input": false, "substantive_new": false, "repeated_error": true, "low_roi_edge": true} {
		if got := StalledReworkKind(kind); got != want {
			t.Errorf("StalledReworkKind(%q) = %v", kind, got)
		}
	}
}

func TestIdleWaitsForFreshInventoryAfterReconnect(t *testing.T) {
	t.Parallel()
	now := time.Unix(5000, 0).UTC()
	connected := now.Add(-time.Minute)
	if got := IdleRecheck(connected, now, 2*time.Minute); !got.Equal(now.Add(time.Minute)) {
		t.Fatalf("expected bounded inventory recheck, got %s", got)
	}
	if got := IdleRecheck(connected, now.Add(time.Minute), 2*time.Minute); !got.IsZero() {
		t.Fatalf("stable connection delayed the stop: %s", got)
	}
	if got := IdleRecheck(time.Time{}, now, 2*time.Minute); !got.IsZero() {
		t.Fatalf("missing connection evidence delayed the stop: %s", got)
	}
}

// ProgressWindow is how recent real progress must be for a due estimate of expect minutes to be extended.
func ProgressWindow(expect int) time.Duration {
	return max(10*time.Minute, time.Duration(expect)*time.Minute/4)
}
