package agentguard

import (
	"strings"
	"testing"
)

// A task naming the Agent's own to-do again is a repeat while each field is left out or holds what the to-do holds;
// another to-do or none is no repeat (a new assignment), and a field that would change the to-do is refused by name.
func TestSendTaskRepeatsOnlyItsOwnTodoUnchanged(t *testing.T) {
	t.Parallel()
	yes, no := true, false
	cur := Agreed{TodoID: "todo_1", Titles: []string{"Fix the login page", "Login form part"}, PartOf: "todo_r",
		DoneWhen: []string{"PR merged", "screenshot posted"}, Ledger: true}
	for _, c := range []struct {
		name        string
		task        SendTask
		storedTitle string
		stored      []string
		repeat      bool
		err         string
	}{
		{name: "no todo_id", task: SendTask{Title: "Fix the login page"}},
		{name: "another to-do", task: SendTask{TodoID: "todo_2"}},
		{name: "only todo_id", task: SendTask{TodoID: " todo_1 "}, repeat: true},
		{name: "same fields", task: SendTask{TodoID: "todo_1", Title: "Fix the  login\npage", DoneWhen: []string{"PR merged", "screenshot posted"},
			PartOf: "todo_r", Supervisor: &no, CheckIn: "30m"}, stored: []string{"PR merged", "screenshot posted"}, repeat: true},
		{name: "member part title", task: SendTask{TodoID: "todo_1", Title: "Login form part"}, repeat: true},
		{name: "title as stored", task: SendTask{TodoID: "todo_1", Title: "ultrathink Fix the login page"}, storedTitle: "Fix the login page", repeat: true},
		{name: "title", task: SendTask{TodoID: "todo_1", Title: "Rewrite the app"}, err: "task.title"},
		{name: "done_when", task: SendTask{TodoID: "todo_1", DoneWhen: []string{"PR merged"}}, stored: []string{"PR merged"}, err: "task.done_when"},
		{name: "done_when order", task: SendTask{TodoID: "todo_1"}, stored: []string{"screenshot posted", "PR merged"}, err: "task.done_when"},
		{name: "part_of", task: SendTask{TodoID: "todo_1", PartOf: "todo_x"}, err: "task.part_of"},
		{name: "replace_leader", task: SendTask{TodoID: "todo_1", ReplaceLeader: "box/agent001"}, err: "task.replace_leader"},
		{name: "supervisor", task: SendTask{TodoID: "todo_1", Supervisor: &yes}, err: "task.supervisor"},
	} {
		repeat, err := c.task.Repeats(cur, c.storedTitle, c.stored)
		if repeat != c.repeat || (err == nil) != (c.err == "") || err != nil && !strings.Contains(err.Error(), c.err) {
			t.Errorf("%s: repeat %v, err %v; want %v, %q", c.name, repeat, err, c.repeat, c.err)
		}
	}
	if repeat, err := (SendTask{TodoID: "todo_1", CheckIn: "30m"}).Repeats(Agreed{TodoID: "todo_1"}, "", nil); repeat || err == nil ||
		!strings.Contains(err.Error(), "check_in") {
		t.Errorf("check_in without a ledger: %v %v", repeat, err)
	}
}
