package acceptance

import (
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

func TestAnOpenDecisionTellsEachCallerWhatToDo(t *testing.T) {
	t.Parallel()
	asker := OpenDecision("todo_1", "Ship on Friday?", true).Error()
	for _, want := range []string{"task todo_1", `your question ("Ship on Friday?") is open`, "wait for it, then review again", "kind progress"} {
		if !strings.Contains(asker, want) {
			t.Errorf("the supervisor's refusal %q lacks %q", asker, want)
		}
	}
	main := OpenDecision("todo_1", "Ship on Friday?", false).Error()
	for _, want := range []string{"task todo_1 has an open decision", "supervisor Agent asked", "accepting does not answer that", "agent_send to the supervisor", "then accept again"} {
		if !strings.Contains(main, want) {
			t.Errorf("Main's refusal %q lacks %q", main, want)
		}
	}
	if strings.Contains(main, "your question") || strings.Contains(asker, "agent_send to the supervisor") {
		t.Fatalf("a refusal addresses the other caller:\n%s\n%s", asker, main)
	}
}

func TestTheHubRecordsItsResultsOncePerReviewRound(t *testing.T) {
	t.Parallel()
	list := []string{"page is up", "docs"}
	checks := []Check{{Criterion: "page is up", Kind: KindHTTP, Arg: "https://x.test/a"}}
	since := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	if !Due(list, checks, nil, &since, "hub") || Due(list, nil, nil, &since, "hub") {
		t.Fatal("due without a result of this round, and never without checks")
	}
	rows := Record(list, nil, []Criterion{{Criterion: "page is up", State: Cannot, Evidence: "http: unreachable", At: since.Add(time.Minute)}}, "hub")
	if rows[0].State != NotMet || rows[0].By != "hub" || rows[0].Evidence != "http: unreachable" || rows[1].State != "pending" {
		t.Fatalf("a check that could not be made must not be met: %+v", rows)
	}
	if Due(list, checks, rows, &since, "hub") {
		t.Fatal("still due after this round's result")
	}
	later := since.Add(time.Hour)
	if !Due(list, checks, rows, &later, "hub") || !Due(list, checks, []managerstore.TodoCriterion{{Criterion: "page is up", State: Met, At: &later, By: "supervisor:x"}}, &since, "hub") {
		t.Fatal("a new round, or another reviewer's reading, leaves the hub's checks due")
	}
}
