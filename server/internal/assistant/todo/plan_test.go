package todo

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

func TestPlanInputPreservesOmittedFieldsAndClearsNull(t *testing.T) {
	t.Parallel()
	var input PlanInput
	if err := json.Unmarshal([]byte(`{"due_at":null,"priority":" High "}`), &input); err != nil {
		t.Fatal(err)
	}
	var edit managerstore.TodoEdit
	if err := input.Apply(&edit); err != nil {
		t.Fatal(err)
	}
	if !edit.SetDue || edit.DueAt != nil || edit.DueDate != nil || edit.SetRemind || edit.Priority == nil || *edit.Priority != managerstore.PriorityHigh {
		t.Fatalf("edit = %+v", edit)
	}
}

func TestPlanInputUsesCalendarDatesAndUTCReminders(t *testing.T) {
	t.Parallel()
	var input PlanInput
	if err := json.Unmarshal([]byte(`{"due_date":"2026-01-02","remind_at":"2026-01-02T15:00:00-05:00"}`), &input); err != nil {
		t.Fatal(err)
	}
	var edit managerstore.TodoEdit
	if err := input.Apply(&edit); err != nil {
		t.Fatal(err)
	}
	if !edit.SetDue || edit.DueAt != nil || edit.DueDate == nil || edit.DueDate.Format(DueDateLayout) != "2026-01-02" ||
		!edit.SetRemind || edit.RemindAt == nil || edit.RemindAt.Format(time.RFC3339) != "2026-01-02T20:00:00Z" {
		t.Fatalf("edit = %+v", edit)
	}
	input.DueAt = json.RawMessage(`"2026-01-02T15:00:00Z"`)
	if err := input.Apply(&edit); err == nil {
		t.Fatal("accepted simultaneous due_at and due_date")
	}
}
