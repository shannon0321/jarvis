package agy

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The node's step of spec/fixtures/waits/agy_schedule.json: the schedule call of the transcript is the timer on the row, which
// the manager, the task's view and the page go by (AGENTS/fixtures/waits.md).
func TestTheScheduleCallIsTheRowsTimer(t *testing.T) {
	raw, err := os.ReadFile("../../../../../spec/fixtures/waits/agy_schedule.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Transcript []string      `json:"transcript"`
		Session    proto.Session `json:"session"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	ref := Ref{t.TempDir(), agyTestID}
	agyTestFile(t, ref.Root, ref.Conversation, strings.Join(doc.Transcript, "\n")+"\n")
	var row proto.Session
	readFixture(t, New(Dependencies{Clock: testClock{}}), ref).Apply(&row, true)
	if len(row.Facets.Timers) != 1 || !reflect.DeepEqual(row.Facets.Timers[0].Timer, doc.Session.Facets.Timers[0].Timer) || row.Facets.Timers[0].Status != proto.TaskStatusScheduled {
		t.Errorf("timers: %+v", row.Facets.Timers)
	}
	if !reflect.DeepEqual(row.Loop, doc.Session.Loop) {
		t.Errorf("loop: %+v, want %+v", row.Loop, doc.Session.Loop)
	}
}
