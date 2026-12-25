package assistantrt

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestClaudeTaskInventoryRequiresAnExplicitEmptyList(t *testing.T) {
	var inventory TaskInventory
	tasks, err := DecodeClaudeTasks(json.RawMessage(`[{"description":"monitor"}]`))
	if err != nil {
		t.Fatal(err)
	}
	inventory.Report(tasks)
	before, revision := inventory.Evidence()
	if !before || !inventory.HasTasks() {
		t.Fatal("the reported monitor did not count as active work")
	}
	for _, raw := range []string{`null`, `[null]`, `{"tasks":[]}`, `[`} {
		if _, err := DecodeClaudeTasks(json.RawMessage(raw)); err == nil {
			t.Fatalf("%q gave complete inventory evidence", raw)
		}
		inventory.Invalidate()
		if inventory.ConfirmedEmpty() || !slices.Equal(inventory.Tasks(), []string{"monitor"}) {
			t.Fatalf("%q cleared active work", raw)
		}
	}
	tasks, err = DecodeClaudeTasks(json.RawMessage(`[]`))
	if err != nil {
		t.Fatal(err)
	}
	inventory.Report(tasks)
	_, now := inventory.Evidence()
	if !inventory.ConfirmedEmpty() || now <= revision {
		t.Fatal("a new explicit empty inventory did not permit restart")
	}
}
