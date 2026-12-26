package assistant

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestTaskStateFreshRunStartsNewConversationWithSavedNote(t *testing.T) {
	node := newFakeHub().withMachine()
	s := New(Options{Hub: node, Logf: testLogf(t)})
	setTasks(s, schedule.Task{
		ID: "patrol", Title: "Patrol", Prompt: "Check for changes", Repeat: schedule.RepeatInterval,
		EveryMinutes: 30, Enabled: true, FreshEachRun: true,
		StateNote: &schedule.TaskStateNote{Text: "last issue #12", Revision: 1},
	})
	first, err := runNow(t, s, "patrol")
	if err != nil {
		t.Fatal(err)
	}
	second, err := runNow(t, s, "patrol")
	if err != nil {
		t.Fatal(err)
	}
	send := node.lastSend(t)
	if send["session_id"] != nil && send["session_id"] != "" || first.SessionID == second.SessionID {
		t.Fatalf("fresh run reused %q: %+v", first.SessionID, send)
	}
	if prompt := send["text"].(string); !strings.Contains(prompt, "last issue #12") || !strings.Contains(prompt, "schedule_state_set") {
		t.Fatalf("fresh run did not receive its note and write instructions: %q", prompt)
	}
}

func TestTaskStateSurvivesRestartAndSkippedRun(t *testing.T) {
	s, _, store := scheduleStorageFixture(t)
	body := `{"title":"Daily","prompt":"Example","repeat":"daily","time":"09:00","enabled":true,"fresh_each_run":true,"state_text":"last issue #12"}`
	if response := scheduleRequest(s, "PUT", "tasks/daily", body); response.Code != 200 {
		t.Fatalf("saving note: %d %s", response.Code, response.Body)
	}
	s.sched.RecordRun(schedule.ScheduleRun{RefID: "daily", Status: schedule.RunSkipped})
	s.sched.RecordRun(schedule.ScheduleRun{RefID: "daily", Status: schedule.RunFailed, SessionID: "failed"})
	assertScheduleStored(t, s, store)
	restarted := newServiceOn(t, newFakeHub(), store)
	task, ok := taskByID(restarted, "daily")
	if !ok || !task.FreshEachRun || task.StateNote == nil || task.StateNote.Text != "last issue #12" || task.StateNote.Revision != 1 {
		t.Fatalf("reloaded state: %+v", task)
	}
}

func TestTaskStateDiscardsDraftWhenPreviousRunIsBusy(t *testing.T) {
	node := readyHub()
	node.setSessions("server", proto.Session{SessionID: "busy", Status: proto.StatusWorking, State: proto.StateWorking})
	s := newStorelessService(t, node)
	task := schedule.Task{ID: "patrol", Repeat: schedule.RepeatInterval, EveryMinutes: 30, Enabled: true, FreshEachRun: true,
		RunMachineID: "server", RunSessionID: "busy", RunLauncher: "claude"}
	setTasks(s, task)
	now := time.Now()
	for _, manual := range []bool{false, true} {
		if _, err := s.sched.RunTask(task, now, now, manual, false); !errors.Is(err, schedule.ErrTaskBusy) {
			t.Fatalf("manual=%v: run did not skip the busy chat: %v", manual, err)
		}

		if _, runs := scheduleState(s); runs[len(runs)-1].State != nil {
			t.Fatalf("manual=%v: a skipped run may still stage state", manual)
		}
	}
	_, runs := scheduleState(s)
	if len(runs) != 2 || runs[0].SessionID != "busy" || runs[1].SessionID != "busy" {
		t.Fatalf("skipped runs should still link to the busy chat: %+v", runs)
	}
}

func TestTaskStateFiveFreshRunsCarryOnlyNewFindings(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		node := newFakeHub().withMachine()
		s := New(Options{Hub: node, Logf: testLogf(t)})
		s.turnPoll = time.Second
		s.runRetry = time.Minute
		setTasks(s, schedule.Task{
			ID: "patrol", Title: "Patrol", Prompt: "Report only new issues", Repeat: schedule.RepeatInterval,
			EveryMinutes: 30, Enabled: true, FreshEachRun: true,
		})
		seenSessions := map[string]bool{}
		for issue := 101; issue <= 105; issue++ {
			session, err := runNow(t, s, "patrol")
			if err != nil {
				t.Fatal(err)
			}
			if seenSessions[session.SessionID] {
				t.Fatalf("reused session %s", session.SessionID)
			}
			seenSessions[session.SessionID] = true
			prompt := node.lastSend(t)["text"].(string)
			if issue > 101 && !strings.Contains(prompt, fmt.Sprintf("last reported #%d", issue-1)) {
				t.Fatalf("run %d did not receive the prior cursor: %s", issue, prompt)
			}
			_, suffix, ok := strings.Cut(prompt, "call schedule_state_set with run_key ")
			if !ok {
				t.Fatalf("run %d lacks a state key", issue)
			}
			key, _, _ := strings.Cut(suffix, " ")
			user := proto.Item{ID: "scheduled", Role: "user", Kind: proto.KindText, Text: prompt}
			node.setItems(user)
			node.setSessions("server", proto.Session{SessionID: session.SessionID, Status: proto.StatusWorking, State: proto.StateWorking})
			synctest.Wait()
			<-time.After(2 * s.turnPoll)
			synctest.Wait()
			note := fmt.Sprintf("last reported #%d", issue)
			args, _ := json.Marshal(map[string]string{"run_key": key, "text": note})
			if _, err := s.runTool(t.Context(), "server", session.SessionID, "schedule_state_set", args); err != nil {
				t.Fatal(err)
			}
			staged, _ := taskByID(s, "patrol")
			var revision uint64
			if staged.StateNote != nil {
				revision = staged.StateNote.Revision
			}
			if revision != uint64(issue-101) {
				t.Fatal("a working turn committed its draft")
			}
			node.setItems(user, proto.Item{ID: "report", Role: "assistant", Kind: proto.KindText, Text: fmt.Sprintf("New issue #%d", issue)})
			node.setSessions("server", proto.Session{SessionID: session.SessionID, Status: proto.StatusDone, State: proto.StateIdle})
			<-time.After(3 * s.turnPoll)
			synctest.Wait()
			task, _ := taskByID(s, "patrol")
			if task.StateNote == nil || task.StateNote.Text != note || task.StateNote.Revision != uint64(issue-100) {
				t.Fatalf("run %d did not commit the cursor: %+v", issue, task.StateNote)
			}
		}
	})
}

func TestTaskStateRecurringFollowupLeavesMainChat(t *testing.T) {
	node := readyHub()
	node.settings = &Settings{Main: "main", Timezone: "UTC"}
	s := newStorelessService(t, node)
	before := len(s.sched.TasksView(t.Context()))
	if _, err := s.toolScheduleFollowup(t.Context(), "server", "main", json.RawMessage(
		`{"title":"Public issue patrol","prompt":"Report only changes","every":"30m"}`,
	)); err != nil {
		t.Fatal(err)
	}
	tasks := s.sched.TasksView(t.Context())
	if len(tasks) != before+1 {
		t.Fatalf("expected one new task, got %d", len(tasks)-before)
	}
	for _, task := range tasks {
		if task.Title != "Public issue patrol" {
			continue
		}
		if task.SessionID != "" || task.FreshEachRun {
			t.Fatalf("expected the task's own reusable chat: %+v", task)
		}
		first, err := runNow(t, s, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		second, err := runNow(t, s, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if first.SessionID == "" || first.SessionID == "main" || second.SessionID != first.SessionID {
			t.Fatalf("recurring runs should share a task chat: first %q, second %q", first.SessionID, second.SessionID)
		}
		return
	}
	t.Fatal("the patrol was not saved")
}

// #8913: a run's turn ends while a subagent it launched, or a worker it delegated to, still works. An assistant
// conversation then reads as done; the other side's report wakes it later, and a supervision message and another
// conversation's message come in between. The run stages its state once all that is in, whatever started the turn, and
// it is saved when that turn ends well. Another conversation cannot use its key. A later turn saves what it learned
// after that, even when the next time was skipped for it, until a newer run is sent.
func TestTaskStateRunGoesOnInALaterTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		node := newFakeHub().withMachine()
		s := New(Options{Hub: node, Logf: testLogf(t)})
		s.turnPoll = time.Second
		setTasks(s, schedule.Task{ID: "patrol", Title: "Patrol", Prompt: "Report only new issues", Repeat: schedule.RepeatInterval, EveryMinutes: 120, Enabled: true})
		session, err := runNow(t, s, "patrol")
		if err != nil {
			t.Fatal(err)
		}
		sid, prompt := session.SessionID, node.lastSend(t)["text"].(string)
		key := runKeyOf(t, prompt)
		stage := func(sid, text string) (string, error) {
			return s.runTool(t.Context(), "server", sid, "schedule_state_set", stateSetArgs(key, text))
		}
		turn := func(state, status string, items ...proto.Item) {
			node.setItems(append([]proto.Item{{ID: "run", Role: "user", Kind: proto.KindText, Text: prompt}}, items...)...)
			node.setSessions("server", proto.Session{SessionID: sid, Assistant: true, Status: status, State: state})
			<-time.After(4 * s.turnPoll)
			synctest.Wait()
		}
		waiting := proto.Item{ID: "wait", Role: "assistant", Kind: proto.KindText, Text: "Waiting for the subagent."}
		turn(proto.StateWorking, proto.StatusWorking)
		turn(proto.StateUnread, proto.StatusDone, waiting)
		<-time.After(20 * time.Minute)
		peer := proto.Item{ID: "peer", Role: "user", Kind: proto.KindText, Text: "the build is green", From: "other"}
		turn(proto.StateWorking, proto.StatusWorking, waiting, peer)
		if _, err := stage("elsewhere", "x"); err == nil || !strings.Contains(err.Error(), "current scheduled turn") {
			t.Fatalf("another conversation used the run's key: %v", err)
		}
		if result, err := stage(sid, "last reported #101"); err != nil || !strings.Contains(result, "not yet saved") {
			t.Fatalf("the run's key was refused after its background work woke it: %q, %v", result, err)
		}
		<-time.After(time.Minute)
		if task, _ := taskByID(s, "patrol"); task.StateNote != nil {
			t.Fatal("a run still at work saved its state")
		}
		turn(proto.StateUnread, proto.StatusDone, waiting, peer, proto.Item{ID: "report", Role: "assistant", Kind: proto.KindText, Text: "New issue #101"})
		if task, _ := taskByID(s, "patrol"); task.StateNote == nil || task.StateNote.Text != "last reported #101" {
			t.Fatalf("the run's state was not saved: %+v", task.StateNote)
		}
		// A later turn of the latest run adds what it learned, and the next run starts from it.
		turn(proto.StateWorking, proto.StatusWorking, waiting, peer)
		if _, err := runNow(t, s, "patrol"); !errors.Is(err, schedule.ErrTaskBusy) {
			t.Fatalf("a run went into the chat at work: %v", err)
		}
		if result, err := stage(sid, "last reported #102"); err != nil || !strings.Contains(result, "not yet saved") {
			t.Fatalf("the latest run's late update was refused: %q, %v", result, err)
		}
		turn(proto.StateUnread, proto.StatusDone, waiting, peer, proto.Item{ID: "report2", Role: "assistant", Kind: proto.KindText, Text: "New issue #102"})
		if task, _ := taskByID(s, "patrol"); task.StateNote == nil || task.StateNote.Text != "last reported #102" {
			t.Fatalf("the late update was not saved: %+v", task.StateNote)
		}
		if _, err := runNow(t, s, "patrol"); err != nil {
			t.Fatal(err)
		}
		if next := node.lastSend(t)["text"].(string); !strings.Contains(next, "last reported #102") {
			t.Fatalf("the next run did not get the late update: %s", next)
		}
		if _, err := stage(sid, "stale"); err == nil || !strings.Contains(err.Error(), "no longer accepting") {
			t.Fatalf("a run replaced by a newer one took state: %v", err)
		}
		node.setSessions("server", proto.Session{SessionID: sid, Assistant: true, Status: proto.StatusDone, State: proto.StateIdle})
		<-time.After(48 * time.Hour) // the second run's watcher ends inside the bubble
		synctest.Wait()
	})
}

// A run that staged its state before its turn ended is saved then, as before #8913, even with background work left
// running: it does not wait for that work.
func TestTaskStateStagedBeforeTheStopIsSavedAtTheStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		node := newFakeHub().withMachine()
		s := New(Options{Hub: node, Logf: testLogf(t)})
		s.turnPoll = time.Second
		s.runRetry = time.Minute
		setTasks(s, schedule.Task{ID: "patrol", Title: "Patrol", Prompt: "Report only new issues", Repeat: schedule.RepeatInterval, EveryMinutes: 120, Enabled: true})
		session, err := runNow(t, s, "patrol")
		if err != nil {
			t.Fatal(err)
		}
		prompt := node.lastSend(t)["text"].(string)
		_, suffix, _ := strings.Cut(prompt, "call schedule_state_set with run_key ")
		key, _, _ := strings.Cut(suffix, " ")
		items := []proto.Item{
			{ID: "run", Role: "user", Kind: proto.KindText, Text: prompt},
			{ID: "launched", Role: "user", Kind: proto.KindToolResult, ToolUseID: "toolu_b1",
				Text: "Command running in background with ID: b1. Output is being written to: /tmp/b1.output"},
		}
		node.setItems(items...)
		node.setSessions("server", proto.Session{SessionID: session.SessionID, Assistant: true, Status: proto.StatusWorking, State: proto.StateWorking})
		synctest.Wait()
		<-time.After(2 * s.turnPoll)
		synctest.Wait()
		args, _ := json.Marshal(map[string]string{"run_key": key, "text": "cursor 7"})
		if _, err := s.runTool(t.Context(), "server", session.SessionID, "schedule_state_set", args); err != nil {
			t.Fatal(err)
		}
		node.setItems(append(items, proto.Item{ID: "done", Role: "assistant", Kind: proto.KindText, Text: "Done; the command runs on."})...)
		node.setSessions("server", proto.Session{SessionID: session.SessionID, Assistant: true, Status: proto.StatusDone, State: proto.StateUnread})
		<-time.After(4 * s.turnPoll)
		synctest.Wait()
		if task, _ := taskByID(s, "patrol"); task.StateNote == nil || task.StateNote.Text != "cursor 7" {
			t.Fatalf("a run that staged before its stop was not saved at the stop: %+v", task.StateNote)
		}
	})
}
