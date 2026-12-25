package schedule

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestTaskStateNoteEdit(t *testing.T) {
	now := time.Now().UTC()
	task := Task{Repeat: RepeatDaily}
	if err := editTaskState(&task, Task{FreshEachRun: true}, map[string]json.RawMessage{
		"fresh_each_run": json.RawMessage("true"),
		"state_text":     json.RawMessage(`"last issue #12"`),
	}, now); err != nil {
		t.Fatal(err)
	}
	if !task.FreshEachRun || task.StateNote.Text != "last issue #12" || task.StateNote.Revision != 1 || !task.StateNote.UpdatedAt.Equal(now) {
		t.Fatalf("unexpected task state: %+v", task.StateNote)
	}
	if err := editTaskState(&task, Task{}, nil, now); err != nil || !task.FreshEachRun || task.StateNote.Revision != 1 {
		t.Fatal("an older client cleared a continuity setting")
	}
	oversize, _ := json.Marshal(strings.Repeat("界", 1366))
	if err := editTaskState(&task, Task{}, map[string]json.RawMessage{"state_text": oversize}, now); err == nil || !strings.Contains(err.Error(), "4096") {
		t.Fatalf("oversize note: %v", err)
	}
	if task.StateNote.Revision != 1 {
		t.Fatal("an oversize note changed the saved revision")
	}
}

type fixedClock struct {
	at time.Time
}

func (c fixedClock) Now() time.Time                     { return c.at }
func (fixedClock) After(time.Duration) <-chan time.Time { panic("unexpected timer") }
func (fixedClock) NewTimer(time.Duration) Timer         { panic("unexpected timer") }

func TestSparseTaskEditPreservesOmissionsAndNeverWritesTheRequestOrSavedState(t *testing.T) {
	t.Parallel()
	old := Task{Title: "saved", Prompt: "body", SessionID: "session", Enabled: true, At: time.Unix(1, 0).UTC(),
		Time: "12:00", Weekdays: []int{1, 2}, StateNote: &TaskStateNote{Revision: 2}}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(`{"TITLE":"draft","enabled":false,"at":null,"session_id":null,"weekdays":[4],"until":"30m","STATE_NOTE":{"revision":99},"fresh_each_run":true}`), &raw); err != nil {
		t.Fatal(err)
	}
	in, err := decodeTaskEdit(raw, old)
	if err != nil || in.Title != "draft" || in.Enabled || !in.At.IsZero() || in.SessionID != "" || in.Time != old.Time || in.Prompt != old.Prompt ||
		!in.FreshEachRun || in.StateNote != nil || len(in.Weekdays) != 1 || in.Weekdays[0] != 4 {
		t.Fatalf("draft %+v, %v", in, err)
	}
	if old.Weekdays[0] != 1 || old.StateNote.Revision != 2 || len(raw) != 8 || string(raw["until"]) != `"30m"` {
		t.Fatal("decoding changed the request or saved state")
	}
	raw["every_minutes"] = json.RawMessage(`"five"`)
	if _, err := decodeTaskEdit(raw, old); err == nil {
		t.Fatal("invalid interval accepted")
	}
}
