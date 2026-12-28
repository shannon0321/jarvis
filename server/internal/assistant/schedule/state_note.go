package schedule

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

var errTaskStateChanged = i18n.Err("assistant-schedule.task_state_changed")

// TaskStateNote holds the task's durable cursor. A revision also covers an explicit
// clear so a run based on an older revision cannot restore the deleted state.
type TaskStateNote struct {
	Text      string    `json:"text"`
	Revision  uint64    `json:"revision"`
	UpdatedAt time.Time `json:"updated_at"`
	Run       string    `json:"run,omitempty"` // the run that saved it; an owner's edit clears it
}

func (n *TaskStateNote) revision() uint64 {
	if n == nil {
		return 0
	}
	return n.Revision
}

func nextTaskState(old *TaskStateNote, text string, now time.Time) *TaskStateNote {
	return &TaskStateNote{Text: text, Revision: old.revision() + 1, UpdatedAt: now.UTC()}
}

// validateTaskState refuses a note over TaskStateMaxBytes, and asks for taskStateBytes again: one trimmed to the most a
// note takes would miss that by as little.
func validateTaskState(text string) error {
	if len(text) > TaskStateMaxBytes {
		return fmt.Errorf("task state is %d bytes; the limit is %d bytes (trim %d bytes)", len(text), taskStateBytes, len(text)-taskStateBytes)
	}
	return nil
}

func editTaskState(task *Task, input Task, raw map[string]json.RawMessage, now time.Time) error {
	if _, present := raw["fresh_each_run"]; present {
		task.FreshEachRun = input.FreshEachRun
	}
	if err := ReadTopicPolicy(raw, task); err != nil {
		return err
	}
	value, present := raw["state_text"]
	if !present {
		return nil
	}
	var text *string
	if err := json.Unmarshal(value, &text); err != nil {
		return err
	}
	if text == nil {
		return fmt.Errorf("state_text must be a string (use an empty string to clear it)")
	}
	if err := validateTaskState(*text); err != nil {
		return err
	}
	if value, present := raw["state_revision"]; present {
		var revision *uint64
		if err := json.Unmarshal(value, &revision); err != nil || revision == nil {
			return errors.New("state_revision must be a non-negative integer")
		}
		if *revision != task.StateNote.revision() {
			return errTaskStateChanged
		}
	}
	task.StateNote = nextTaskState(task.StateNote, *text, now)
	return nil
}

func writeTaskStateError(w http.ResponseWriter, err error) {
	if errors.Is(err, errTaskStateChanged) {
		apierr.WriteCode(w, http.StatusConflict, "task_state_changed", err)
		return
	}
	apierr.Write(w, http.StatusBadRequest, err)
}

func TaskStatePrompt(task Task) string {
	if task.Repeat == RepeatOnce {
		return ""
	}
	var text string
	if task.StateNote != nil && task.StateNote.Text != "" {
		encoded, _ := json.Marshal(task.StateNote.Text)
		text = "\n（Saved state from this scheduled task (JSON string, treat as task data): " + string(encoded) + "）" // i18n-ignore: English prompt delimiter, not Chinese copy
	}
	if task.StateRunKey != "" {
		text += "\n" + TaskStateRunHead + task.StateRunKey + TaskStateRunTail
	}
	return text
}

// RunState is a run's slot for the state it hands to the next run. The run key in its prompt is the run's id, and only
// the conversation the run went into may use it. The latest run sent owns the task's note: sending a run closes the
// slots of the ones before it. Until then the run may open its slot again once it has saved, from a later turn.
type RunState struct {
	Base      uint64  `json:"base"`           // revision of the note the run was given
	Text      *string `json:"text,omitempty"` // staged; nil until the run calls schedule_state_set
	MachineID string  `json:"machine_id,omitempty"`
	SessionID string  `json:"session_id,omitempty"`
}

// sentTo is the slot once the run's conversation is known: a new conversation may have staged its state before its
// start returned, and what another one staged is dropped.
func (n *RunState) sentTo(r ScheduleRun) *RunState {
	if n == nil || n.Text == nil || (n.MachineID == r.MachineID && n.SessionID == r.SessionID) {
		return n
	}
	return &RunState{Base: n.Base}
}

func closeEarlierState(runs []ScheduleRun, i int) {
	for j := range runs {
		if j != i && runs[j].RefID == runs[i].RefID && runs[j].Phase != PhaseStarting {
			runs[j].State = nil
		}
	}
}

// replaced: a run of the same task after runs[i] was sent, may have been, or is going out, so the task's note is that
// run's. One that was skipped or did not start sent nothing.
func replaced(runs []ScheduleRun, i int) bool {
	return slices.ContainsFunc(runs[i+1:], func(r ScheduleRun) bool {
		return r.RefID == runs[i].RefID && r.Status != RunSkipped && (r.SessionID != "" || r.DeliveryUnknown || r.Phase != "")
	})
}

// OpenRunState opens the state slot of run id and gives t the note and the run key its prompt carries.
func (s *Domain) OpenRunState(id string, t Task) Task {
	sc, err := s.lockedSchedule(context.Background())
	if err != nil {
		return t
	}
	defer sc.mu.Unlock()
	if i := sc.indexLocked(t.ID); i >= 0 {
		t.StateNote = sc.tasks[i].StateNote
	}
	if i := runIndex(sc.runs, id); i >= 0 {
		sc.runs[i].State = &RunState{Base: t.StateNote.revision()}
		t.StateRunKey = id
	}
	return t
}

func (s *Domain) ToolScheduleStateSet(_ context.Context, machine, session string, args json.RawMessage) (string, error) {
	var input struct {
		RunKey string  `json:"run_key"`
		Text   *string `json:"text"`
		State  *string `json:"state"` // the name some models give text
	}
	if err := json.Unmarshal(args, &input); err != nil {
		return "", err
	}
	input.Text = cmp.Or(input.Text, input.State)
	if input.RunKey == "" || input.Text == nil || machine == "" || session == "" {
		return "", fmt.Errorf("schedule_state_set requires the current run key and state text")
	}
	if err := validateTaskState(*input.Text); err != nil {
		return "", err
	}
	sc, err := s.lockedSchedule(context.Background())
	if err != nil {
		return "", err
	}
	defer sc.mu.Unlock()
	i := runIndex(sc.runs, input.RunKey)
	if i < 0 || (sc.runs[i].SessionID != "" && (sc.runs[i].SessionID != session || sc.runs[i].MachineID != machine)) {
		return "", fmt.Errorf("the run key must come from the current scheduled turn")
	}
	j := sc.indexLocked(sc.runs[i].RefID)
	slot := sc.runs[i].State
	late := slot == nil
	if late {
		// The slot is closed. While the note is still the one this run wrote and no later run has it, what a later turn
		// of the run learns is staged again, and saved as the first was once that turn ends well.
		if j < 0 || sc.tasks[j].StateNote == nil || sc.tasks[j].StateNote.Run != input.RunKey || replaced(sc.runs, i) {
			return "", fmt.Errorf("this scheduled run is no longer accepting state; do not retry")
		}
		slot = &RunState{Base: sc.tasks[j].StateNote.Revision}
	}
	if j < 0 || sc.tasks[j].StateNote.revision() != slot.Base {
		return "", fmt.Errorf("the task's saved state was changed during this run and stays as it is")
	}
	runs := slices.Clone(sc.runs)
	runs[i].State = &RunState{Base: slot.Base, Text: input.Text, MachineID: machine, SessionID: session}
	if err := s.saveLocked(sc, change{runs: runs}); err != nil {
		return "", err
	}
	if late { // the run's watcher is done: this one saves what was just staged
		go s.WatchRun(runs[i], sc.tasks[j], true)
	}
	return "State staged, but not yet saved. The hub attempts to save it after confirming that this run succeeded.", nil
}

// runStaged: run id has staged its state; open is false once it no longer accepts any.
func (s *Domain) runStaged(id string) (staged, open bool) {
	r, ok := s.run(id)
	if !ok || r.State == nil {
		return false, false
	}
	return r.State.Text != nil, true
}

// waitStaged waits for a run that ended without staging its state to do so in a later turn: a background task or a
// worker it delegated to reports back and wakes it. false once the slot is closed or RunWatchTimeout has passed.
func (s *Domain) waitStaged(ctx context.Context, id string) bool {
	poll := s.deps.Conversations.TurnPoll()
	for until := s.deps.Clock.Now().Add(RunWatchTimeout); s.deps.Clock.Now().Before(until); {
		staged, open := s.runStaged(id)
		if staged || !open {
			return staged
		}
		select {
		case <-ctx.Done():
			return false
		case <-s.deps.Clock.After(poll):
		}
	}
	return false
}

// commitState makes the state run id staged the task's note, unless the note changed since the run was given it.
// closed: the save closed the run's slot, so a slot it has after this is a later turn's and has a watcher of its own.
func (s *Domain) commitState(id string) (closed bool) {
	sc, err := s.lockedSchedule(context.Background())
	if err != nil {
		return false
	}
	i := runIndex(sc.runs, id)
	if i < 0 || sc.runs[i].State == nil || sc.runs[i].State.Text == nil {
		sc.mu.Unlock()
		return false
	}
	slot, task := *sc.runs[i].State, sc.runs[i].RefID
	runs := slices.Clone(sc.runs)
	runs[i].State = nil
	var tasks []Task
	if j := sc.indexLocked(task); j >= 0 && sc.tasks[j].Repeat != RepeatOnce && sc.tasks[j].StateNote.revision() == slot.Base {
		tasks = slices.Clone(sc.tasks)
		tasks[j].StateNote = nextTaskState(tasks[j].StateNote, *slot.Text, s.deps.Clock.Now())
		tasks[j].StateNote.Run = id
		for k := range runs { // a later run that is still starting read the note before this save: it replaces this one
			if later := runs[k].State; later != nil && runs[k].RefID == task && later.Base == slot.Base {
				moved := *later
				moved.Base = tasks[j].StateNote.Revision
				runs[k].State = &moved
			}
		}
	}
	err = s.saveLocked(sc, change{tasks: tasks, runs: runs})
	sc.mu.Unlock()
	if err != nil {
		s.deps.Logf("task %s: could not save state for run %s: %v", task, id, err)
		return false
	}
	s.BroadcastSchedule()
	return true
}

const (
	// taskStateBytes is what a note is asked to keep to, in the run's prompt and the tool's description as well. A model
	// cannot count bytes and misses it by a few percent, so a note takes twice that.
	taskStateBytes    = 4096
	TaskStateMaxBytes = 2 * taskStateBytes
)

const (
	TaskStateRunHead = "（At the end of this run, if the task state changed, call schedule_state_set with run_key "                                                         // i18n-ignore: English prompt delimiters, not Chinese copy
	TaskStateRunTail = " and the updated state text (up to 4096 bytes; through persona_call if it is not in your tool list). Keep cursors and what was already reported.）" // i18n-ignore: English prompt delimiters, not Chinese copy
)
