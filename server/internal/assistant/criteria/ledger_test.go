package criteria

import (
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

func TestTheLedgerKeepsReadingsByCriterionText(t *testing.T) {
	t.Parallel()
	list := []string{"build", "test"}
	at := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	rows := ApplyChecks(list, nil, []Check{{Criterion: " test ", Met: false, Evidence: "red"}, {Criterion: "lint", Met: true}}, at, "supervisor:conv1")
	if len(rows) != 2 || rows[0].State != "pending" || rows[1] != (managerstore.TodoCriterion{Criterion: "test", State: "not_met", Evidence: "red", At: rows[1].At, By: "supervisor:conv1"}) ||
		!rows[1].At.Equal(at) {
		t.Fatalf("checks: %+v", rows)
	}
	rows = ApplyReports([]string{"test", "build"}, rows, []Report{{Number: 2, State: "met", Evidence: "ok"}}, at, "agent:box/s1")
	if rows[0].Criterion != "test" || rows[0].State != "not_met" || rows[1].Criterion != "build" || rows[1].State != "met" || rows[1].By != "agent:box/s1" {
		t.Fatalf("reports after a reorder: %+v", rows)
	}
}
