package agentguard

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// SendTask is agent_send's task: new work handed to an agent that runs already becomes a supervised task of the main
// conversation, as agent_send with a task makes one, so it is tracked like a task_plan task instead of only said.
type SendTask struct {
	CheckIn  string   `json:"check_in"`
	Title    string   `json:"title"`
	DoneWhen []string `json:"done_when"`

	// TodoID: a to-do its supervisor Agent runs: the Agent joins it as a worker of that supervisor instead of becoming
	// a task of the caller's (attachWorker, task_leader.go).
	TodoID string `json:"todo_id"`
	// ReplaceLeader names the previously interrupted leader whose to-do this Agent takes over.
	ReplaceLeader string `json:"replace_leader"`
	// PartOf names a related task. The tool resolves its parent before assignment.
	PartOf string `json:"part_of"`
	// Supervisor true gives a new task's request, else the task, a supervisor Agent; with todo_id it asserts that the to-do
	// has one. false says nothing: the task goes by its request.
	Supervisor *bool `json:"supervisor"`
}

// GivenTask is agent_send's task as sent, nil for a reply (#3386): left out, null, or an object of only title,
// done_when and check_in that says nothing (SendTask.none), which runtimes that fill in every field of a tool's
// schema send for a reply. Anything else stays a task, as before: another type, a field of the wrong type or a key the
// task has not (a misspelled title) must not turn a hand-off into an untracked reply.
func GivenTask(raw json.RawMessage) *SendTask {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var t SendTask
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&t); err == nil && t.none() {
		return nil
	}
	return &t
}

// none: task has only blank fields (no title, no non-blank done_when, no check_in); any real value in one
// of them makes it a hand-off.
func (t SendTask) none() bool {
	return strings.TrimSpace(t.Title) == "" && !slices.ContainsFunc(t.DoneWhen, func(s string) bool { return strings.TrimSpace(s) != "" }) &&
		strings.TrimSpace(t.TodoID) == "" && strings.TrimSpace(t.PartOf) == "" && strings.TrimSpace(t.ReplaceLeader) == "" && t.CheckIn == "" && t.Supervisor == nil
}

// Agreed is what the open to-do an Agent already works on holds that agent_send's task could name again
// (SendTask.Repeats).
type Agreed struct {
	TodoID string
	// Titles: the to-do's title and, for one of several members, the Agent's own part.
	Titles []string
	PartOf string
	// DoneWhen: the criteria the Agent answers for, as stored: its part's, else the to-do's.
	DoneWhen []string
	// Supervisor: a supervisor Agent reviews the to-do, or was chosen to.
	Supervisor bool
	// Ledger: the to-do has a supervision ledger, the only place a check_in can move.
	Ledger bool
}

// Repeats reports whether t, sent to an Agent whose open to-do is cur, names that same to-do by todo_id and changes
// nothing agreed for it. agent_send is then idempotent: its text goes as a plain message, and a check_in moves the
// to-do's next check. storedTitle and storedDoneWhen are t's title and done_when as a new to-do would store them.
//
// A field left out (blank) or equal to what cur holds is no change, so no conflict:
//   - title: on one line, as given or as stored, equal to one of cur.Titles;
//   - done_when: as stored, equal to cur.DoneWhen in the same order (the order numbers the criteria);
//   - part_of: equal to cur.PartOf; supervisor: false, or true with cur.Supervisor;
//   - check_in: never a change of the contract, but it needs cur's ledger to move.
//
// replace_leader is always a change: it hands a to-do to an Agent that is not on it yet.
//
// false with a nil error: t names no to-do or another one, a new assignment the caller checks as before. An error: t
// names cur but would change what was agreed; it says what to use instead.
func (t SendTask) Repeats(cur Agreed, storedTitle string, storedDoneWhen []string) (bool, error) {
	if id := strings.TrimSpace(t.TodoID); id == "" || id != cur.TodoID {
		return false, nil
	}
	if strings.TrimSpace(t.ReplaceLeader) != "" {
		return false, errors.New("task.replace_leader hands a to-do to an Agent that is not on it yet; omit it to message this one")
	}
	if p := strings.TrimSpace(t.PartOf); p != "" && p != cur.PartOf {
		return false, fmt.Errorf("task.part_of %q is not its request (%s); move it with todo_update (id and part_of), or omit task.part_of",
			p, cmp.Or(cur.PartOf, "it has none"))
	}
	if t.Supervisor != nil && *t.Supervisor && !cur.Supervisor {
		return false, NoSupervisorAgent(cur.TodoID)
	}
	if title := textfmt.OneLine(t.Title); title != "" && !slices.ContainsFunc(cur.Titles, func(have string) bool {
		have = textfmt.OneLine(have)
		return have == title || have == textfmt.OneLine(storedTitle)
	}) {
		return false, fmt.Errorf("task.title %q is not its title; rename it with todo_update (id and title), or omit task.title", title)
	}
	if len(storedDoneWhen) > 0 && !slices.Equal(storedDoneWhen, cur.DoneWhen) {
		return false, errors.New("task.done_when differs from its criteria; change them with todo_update (id, done_when and why), or omit task.done_when")
	}
	if strings.TrimSpace(t.CheckIn) != "" && !cur.Ledger {
		return false, errors.New("it has no supervision, so task.check_in has no check to move; omit it")
	}
	return true, nil
}

// NoSupervisorAgent refuses a send whose task says that open to-do id has a supervisor Agent when it has none.
func NoSupervisorAgent(id string) error {
	return proto.RefuseWork(proto.WorkErrorSupervision, fmt.Errorf("task.supervisor: to-do %s has no supervisor Agent. Give it one with todo_update (id, supervisor: \"agent\"), or omit task.supervisor", id))
}
