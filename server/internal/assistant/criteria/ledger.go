package criteria

import (
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// ApplyChecks is rows, the ledger of doneWhen, with a reading by by at at for each criterion a review actually checked.
// It derives no task verdict from their count; a check that names no current criterion stays in the review history only.
func ApplyChecks(doneWhen []string, rows []managerstore.TodoCriterion, checks []Check, at time.Time, by string) []managerstore.TodoCriterion {
	rows = managerstore.AlignTodoCriteria(doneWhen, rows)
	for _, check := range checks {
		for i, text := range doneWhen {
			if Same(check.Criterion, text) {
				rows[i] = managerstore.TodoCriterion{Criterion: text, State: metState(check.Met), Evidence: check.Evidence, At: &at, By: by}
				break
			}
		}
	}
	return rows
}

// ByAgent begins the By of a criterion its own worker reported: machine/session follows.
const ByAgent = "agent:"

// ApplyReports is rows, the ledger of doneWhen, with an agent's reports (CleanReports) recorded by by at at. A report
// names its criterion by the number the agent saw; the ledger keeps the text, so a later reordering cannot move it.
func ApplyReports(doneWhen []string, rows []managerstore.TodoCriterion, reports []Report, at time.Time, by string) []managerstore.TodoCriterion {
	rows = managerstore.AlignTodoCriteria(doneWhen, rows)
	for _, r := range reports {
		rows[r.Number-1] = managerstore.TodoCriterion{Criterion: doneWhen[r.Number-1], State: r.State, Evidence: r.Evidence, At: &at, By: by}
	}
	return rows
}

func metState(met bool) string {
	if met {
		return "met"
	}
	return "not_met"
}
