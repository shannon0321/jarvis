package schedule

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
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
	oversize, _ := json.Marshal(strings.Repeat("界", 2731)) // 8193 bytes
	if err := editTaskState(&task, Task{}, map[string]json.RawMessage{"state_text": oversize}, now); err == nil || !strings.Contains(err.Error(), "4096") {
		t.Fatalf("oversize note: %v", err)
	}
	if task.StateNote.Revision != 1 {
		t.Fatal("an oversize note changed the saved revision")
	}
}

// savedRun is a task's run that staged "cursor 7" and whose turn ended, so the state is saved.
func savedRun(l *lab, m *manager) ScheduleRun {
	l.tick(m)
	run := l.last(m)
	l.mustStage(m, run)
	l.node.set(run.SessionID, proto.StateIdle)
	l.pass(5 * time.Second)
	if got := l.note(m, "p"); got != "cursor 7" {
		l.Fatalf("the first state was not saved: %q", got)
	}
	return run
}

// A later turn of the run that saved the note (a report woke its conversation) may save it again, as it saved it first:
// once that turn ends well, never for another conversation, and never over the owner's edit.
func TestALaterTurnSavesTheStateAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		task := every30("p")
		task.At = task.At.Add(-time.Minute)
		l, m := newLab(t, task)
		run := savedRun(l, m)
		stage := func(args map[string]string) error {
			l.node.set(run.SessionID, proto.StateWorking)
			args["run_key"] = run.ID
			raw, _ := json.Marshal(args)
			_, err := m.ToolScheduleStateSet(t.Context(), "mac", run.SessionID, raw)
			return err
		}
		end := func(want string) {
			t.Helper()
			l.node.set(run.SessionID, proto.StateIdle)
			l.pass(5 * time.Second)
			if got := l.note(m, "p"); got != want {
				t.Fatalf("saved state %q, want %q", got, want)
			}
		}
		l.pass(4 * time.Minute)
		if err := stage(map[string]string{"text": "cursor 8"}); err != nil {
			t.Fatal(err)
		}
		if got := l.note(m, "p"); got != "cursor 7" {
			t.Fatalf("saved while the later turn was going: %q", got)
		}
		end("cursor 8")
		if err := l.stage(m, run, "another chat", "x"); err == nil || !strings.Contains(err.Error(), "current scheduled turn") {
			t.Fatalf("another conversation used the run's key: %v", err)
		}
		if err := stage(map[string]string{"state": "cursor 9"}); err != nil { // some models name the text so
			t.Fatal(err)
		}
		end("cursor 9")
		if err := stage(map[string]string{"text": "lost"}); err != nil {
			t.Fatal(err)
		}
		l.node.fail("API Error: 503")
		end("cursor 9")
		l.node.fail("")
		l.edit(m, func(t *Task) { t.StateNote = nextTaskState(t.StateNote, "the owner's", time.Now()) })
		if err := stage(map[string]string{"text": "cursor 10"}); err == nil || !strings.Contains(err.Error(), "do not retry") {
			t.Fatalf("a run wrote over the owner's edit: %v", err)
		}
		end("the owner's")
	})
}

// Only a later run that was sent, or may have been, takes the note from the run that wrote it. A run skipped because
// that one was still working, or one that never started, sent nothing.
func TestOnlyASentRunTakesTheSavedStateOver(t *testing.T) {
	for _, tc := range []struct {
		name    string
		later   func(l *lab, m *manager, run, next ScheduleRun)
		refused bool
	}{
		{"skipped while the run's chat was busy", func(_ *lab, m *manager, run, next ScheduleRun) {
			next.MachineID, next.SessionID = run.MachineID, run.SessionID
			_ = m.SkipRun(next, ErrTaskBusy)
		}, false},
		{"that did not start", func(_ *lab, m *manager, _, next ScheduleRun) {
			next.Phase, next.Status, next.Error = "", RunFailed, "offline"
			m.RecordRun(next)
		}, false},
		{"going out", func(_ *lab, m *manager, _, next ScheduleRun) {
			m.state.mu.Lock()
			defer m.state.mu.Unlock()
			m.state.runs = putRun(m.state.runs, next)
		}, true},
		{"sent", func(l *lab, m *manager, _, _ ScheduleRun) {
			l.pass(31 * time.Minute)
			l.tick(m)
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				task := every30("p")
				task.At = task.At.Add(-time.Minute)
				l, m := newLab(t, task)
				run := savedRun(l, m)
				tc.later(l, m, run, m.newRun(l.task(m, "p"), time.Now(), time.Now(), false, false))
				if l.last(m).ID == run.ID {
					t.Fatal("no later run")
				}
				err := l.stage(m, run, run.SessionID, "cursor 8")
				if tc.refused {
					if err == nil || !strings.Contains(err.Error(), "no longer accepting") {
						t.Fatalf("a replaced run took state: %v", err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				l.node.set(run.SessionID, proto.StateIdle)
				l.pass(5 * time.Second)
				if got := l.note(m, "p"); got != "cursor 8" {
					t.Fatalf("saved state %q", got)
				}
			})
		})
	}
}

// onScheduleChange runs fn when a change of the schedule is announced, which is after it is saved and the lock let go.
type onScheduleChange struct {
	Notifications
	fn func()
}

func (n onScheduleChange) ScheduleChanged(ctx context.Context) {
	n.Notifications.ScheduleChanged(ctx)
	n.fn()
}

// The watcher's save closes the slot. What a later turn stages before that watcher is gone is the next watcher's to
// save: the first one must not close the slot on its way out.
func TestAStateStagedAsTheFirstWatcherLeavesIsKept(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		task := every30("p")
		task.At = task.At.Add(-time.Minute)
		l, m := newLab(t, task)
		var run ScheduleRun
		var armed atomic.Bool
		m.deps.Notifications = onScheduleChange{m, func() {
			if armed.Load() && l.note(m, "p") == "cursor 7" && armed.CompareAndSwap(true, false) {
				if err := l.stage(m, run, run.SessionID, "cursor 8"); err != nil {
					t.Error(err)
				}
			}
		}}
		l.tick(m)
		run = l.last(m)
		l.mustStage(m, run)
		armed.Store(true)
		l.node.set(run.SessionID, proto.StateIdle)
		l.pass(10 * time.Second)
		if armed.Load() {
			t.Fatal("the save was not announced")
		}
		if got := l.note(m, "p"); got != "cursor 8" {
			t.Fatalf("saved state %q: what was staged as the watcher left is gone", got)
		}
	})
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

// A model cannot count bytes: asked for 4,096 it writes a few percent more. Such a note is saved, and the notes the tool
// does refuse are asked for 4,096 again, so the next try has the same room to miss by.
func TestANoteALittleLongerThanAskedIsSaved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, m := newLab(t, every30("p"))
		l.tick(m)
		run := l.last(m)
		for _, size := range []int{4097, 4820, 8192} {
			if err := l.stage(m, run, run.SessionID, strings.Repeat("x", size)); err != nil {
				t.Errorf("a note of %d bytes: %v", size, err)
			}
		}
		err := l.stage(m, run, run.SessionID, strings.Repeat("x", 8193))
		if want := "task state is 8193 bytes; the limit is 4096 bytes (trim 4097 bytes)"; err == nil || err.Error() != want {
			t.Errorf("a note of twice the size asked for: got %v, want %s", err, want)
		}
		l.node.set(run.SessionID, proto.StateIdle)
		l.pass(5 * time.Second)
		if got := len(l.note(m, "p")); got != 8192 {
			t.Fatalf("saved %d bytes of the last accepted note", got)
		}
	})
	if !strings.Contains(TaskStateRunTail, "up to 4096 bytes") || !strings.Contains(prompts.Tool("schedule_state_set").Description, "up to 4096 UTF-8 bytes") {
		t.Fatal("a run is no longer asked for 4,096 bytes")
	}
}
