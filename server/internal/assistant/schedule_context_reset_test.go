package assistant

import (
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A recurring task leaves a conversation once it holds schedule.ContextResetTokens: the next run starts a new one that
// gets the saved state, and later runs go on in that one.
func TestAScheduledRunLeavesAFullConversationAndCarriesItsSavedState(t *testing.T) {
	for _, tc := range []struct {
		name   string
		source bool
	}{
		{name: "the task's own conversation"},
		{name: "the conversation it came from", source: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node := newFakeHub().withMachine()
			s := New(Options{Hub: node, Logf: testLogf(t)})
			task := schedule.Task{ID: "patrol", Title: "Patrol", Prompt: "Check for changes", Repeat: schedule.RepeatInterval,
				EveryMinutes: 15, Enabled: true, StateNote: &schedule.TaskStateNote{Text: "last message #812", Revision: 3}}
			if tc.source {
				task.MachineID, task.SessionID = "server", "origin"
				node.known["origin"] = true
				node.setSessions("server", proto.Session{SessionID: "origin", MachineID: "server", Assistant: true, Status: proto.StatusIdle})
			}
			setTasks(s, task)
			first, err := runNow(t, s, "patrol")
			if err != nil {
				t.Fatal(err)
			}
			if tc.source != (first.SessionID == "origin") {
				t.Fatalf("first run went into %s", first.SessionID)
			}
			holds := func(tokens int32) {
				node.setSessions("server", proto.Session{SessionID: first.SessionID, MachineID: "server", Assistant: true,
					Status: proto.StatusIdle, ContextTokens: tokens})
			}

			holds(schedule.ContextResetTokens - 1)
			again, err := runNow(t, s, "patrol")
			if err != nil || again.SessionID != first.SessionID {
				t.Fatalf("below the limit the run left %s for %s (%v)", first.SessionID, again.SessionID, err)
			}

			holds(schedule.ContextResetTokens)
			fresh, err := runNow(t, s, "patrol")
			if err != nil || fresh.SessionID == first.SessionID {
				t.Fatalf("at the limit the run stayed in %s (%v)", fresh.SessionID, err)
			}
			prompt, _ := node.lastSend(t)["text"].(string)
			for _, want := range []string{"last message #812", "schedule_state_set with run_key "} {
				if !strings.Contains(prompt, want) {
					t.Fatalf("the new conversation was not given %q:\n%s", want, prompt)
				}
			}
			tasks, runs := scheduleState(s)
			if got := runs[len(runs)-1]; got.Conversation != "new" || got.ConversationReason != "context_full" || got.SessionID != fresh.SessionID {
				t.Fatalf("run history: %+v", got)
			}
			if tasks[0].RunSessionID != fresh.SessionID || tasks[0].StateNote == nil || tasks[0].StateNote.Text != "last message #812" {
				t.Fatalf("saved task: run session %s, note %+v", tasks[0].RunSessionID, tasks[0].StateNote)
			}

			node.setSessions("server", proto.Session{SessionID: first.SessionID, MachineID: "server", Assistant: true,
				Status: proto.StatusIdle, ContextTokens: schedule.ContextResetTokens},
				proto.Session{SessionID: fresh.SessionID, MachineID: "server", Assistant: true, Status: proto.StatusIdle, ContextTokens: 20_000})
			next, err := runNow(t, s, "patrol")
			if err != nil || next.SessionID != fresh.SessionID {
				t.Fatalf("the next run did not go on in the new conversation: %s (%v)", next.SessionID, err)
			}
		})
	}
}

func TestAOneOffKeepsItsConversationHoweverFull(t *testing.T) {
	t.Parallel()
	for repeat, want := range map[string]bool{schedule.RepeatOnce: false, schedule.RepeatInterval: true, schedule.RepeatDaily: true, schedule.RepeatCron: true} {
		if got := (schedule.Task{Repeat: repeat}).Outgrew(schedule.ContextResetTokens); got != want {
			t.Errorf("%s: leaves a full conversation = %v, want %v", repeat, got, want)
		}
	}
}
