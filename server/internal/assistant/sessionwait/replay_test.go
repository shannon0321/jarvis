package sessionwait

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The manager's step of spec/fixtures/waits/agy_schedule.json: the row the node sends, at rest, waits for its timer.
func TestTheScheduledRowWaitsForItsTimer(t *testing.T) {
	raw, err := os.ReadFile("../../../../spec/fixtures/waits/agy_schedule.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Now     time.Time     `json:"now"`
		Session proto.Session `json:"session"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	want := doc.Session.Wait
	row := doc.Session
	row.Wait = nil
	if got := Of(&row, doc.Now); !reflect.DeepEqual(got, want) {
		t.Errorf("the row waits for %+v, want %+v", got, want)
	}
	if !HasOneShotTimer(&row, doc.Now) {
		t.Error("the scheduled delay must hold completion until its only run")
	}
}
