package todo

import (
	"encoding/json"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

func TestTodoSnapshotKeepsAssignmentAndReviewIndependent(t *testing.T) {
	item := Todo{
		ID:            "todo_1",
		StageVerified: true,
		PlanPending:   true,
		ImageData:     map[string][]byte{"image": {1}},
		Agents: []TodoAgent{{
			Assignment: &todorecord.Assignment{Criteria: []string{"original"}},
		}},
		Supervision: &Supervision{Reviews: []todorecord.TaskReview{{
			Options: []todorecord.DecisionOption{{Label: "original"}},
		}}},
	}

	snapshot := Snapshot(&item)
	snapshot.Agents[0].Assignment.Criteria[0] = "edited"
	snapshot.Supervision.Reviews[0].Options[0].Label = "edited"
	if item.Agents[0].Assignment.Criteria[0] != "original" ||
		item.Supervision.Reviews[0].Options[0].Label != "original" {
		t.Fatal("editing the snapshot changed the live assignment or review")
	}

	raw, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]json.RawMessage
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"StageVerified", "PlanPending", "ImageData"} {
		if _, ok := decoded[key]; ok {
			t.Errorf("private field %s appeared on the wire", key)
		}
	}
}
