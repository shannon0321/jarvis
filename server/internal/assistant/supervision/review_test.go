package supervision

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

func TestEndParkConsumesOnlyItsOwnDeadline(t *testing.T) {
	t.Parallel()
	parked := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	due, ended := parked.Add(24*time.Hour), parked.Add(time.Minute)
	for _, tc := range []struct {
		name    string
		next    *time.Time
		want    *time.Time
		consume bool
	}{
		{"original park deadline", &due, nil, true},
		{"independent check", new(due.Add(time.Hour)), new(due.Add(time.Hour)), true},
		{"fresh check at the same time", new(due), new(due), true},
		{"Supervisor Agent follow-up", &due, &due, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reviews := []TaskReview{{At: parked, Until: due, Verdict: "parked"}}
			next, note := tc.next, "Waiting"
			EndPark(reviews, parked, ended, &due, &next, &note, tc.consume)
			if !reviews[0].ParkEndedAt.Equal(ended) {
				t.Fatalf("park ended at %v, want %v", reviews[0].ParkEndedAt, ended)
			}
			if tc.want == nil {
				if next != nil || note != "" {
					t.Fatalf("previous deadline not consumed: %v, %q", next, note)
				}
			} else if next == nil || !next.Equal(*tc.want) || note != "Waiting" {
				t.Fatalf("new deadline changed: %v, %q", next, note)
			}
		})
	}
}

// The closeout entry lists each fresh_required criterion with what Main's acceptance must carry for it, beside the
// evidence the reviewer submitted, which names a criterion by its number: its text is said once.
func TestTheCloseoutEntryListsWhatFreshCriteriaNeed(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	r := TaskReview{At: at, Verdict: MainCloseout, Note: "Checked", Reviewer: "box/s1", Checks: []assistantwire.ReviewCheck{{Criterion: "Service is up", Met: true, Evidence: "HTTP 200"}}}
	fresh := []prompts.SuperviseFresh{{N: 1, Minutes: 7}, {N: 2}}
	e := CloseoutEntry(*NewCloseout("box/s1", 1, "", nil), "todo_1", "Deploy", "", r, []assistantwire.CriterionEvidence{{CriterionID: "Service is up",
		SubjectFingerprint: "deploy-7", Policy: "fresh_required"}}, fresh)
	if !reflect.DeepEqual(e.Fresh, fresh) || len(e.Evidence) != 1 || e.Evidence[0] != "#1 [fresh_required] deploy-7" {
		t.Fatalf("closeout entry: %+v", e)
	}
	msg := prompts.RenderSupervise(prompts.Supervise{Entries: []prompts.SuperviseEntry{e}})
	if strings.Count(msg, "Service is up") != 1 || !strings.Contains(msg, "1. [met] Service is up") {
		t.Errorf("a criterion is not said once, under its number:\n%s", msg)
	}
	for _, want := range []string{"fresh_required criteria, what your accept must carry:",
		"- criterion 1: nothing for 7 more minutes, which take the supervisor's probe over; after that, a new probe in verification",
		"- criterion 2: a new probe in verification", "adding what a listed fresh_required criterion needs"} {
		if !strings.Contains(msg, want) {
			t.Errorf("Main's message lacks %q:\n%s", want, msg)
		}
	}
}
