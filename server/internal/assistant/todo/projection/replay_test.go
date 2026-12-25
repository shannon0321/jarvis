package projection

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The task's step of spec/fixtures/waits/agy_schedule.json: a task whose only Agent waits for a timer of its own waits.
func TestAScheduledAgentMakesItsTaskWait(t *testing.T) {
	raw, err := os.ReadFile("../../../../../spec/fixtures/waits/agy_schedule.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Now     time.Time       `json:"now"`
		Todo    json.RawMessage `json:"todo"`
		Session proto.Session   `json:"session"`
		View    json.RawMessage `json:"view"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	list := viewList(t, viewInput{Now: doc.Now, Todo: doc.Todo, Sessions: []proto.Session{doc.Session}})
	sameJSON(t, "TodoSummary", View(relate(list)[0], doc.Now), doc.View)
}
