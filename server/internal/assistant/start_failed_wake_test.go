package assistant

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// A task from the main conversation whose directory does not exist on its computer: the agent never starts. The main
// conversation, the only one that can retry it, hears of it at once, even when a supervision message just went to
// another conversation and the shared gap would hold it for minutes. The task is open
// with its start error: the to-do list files it as waiting for action, and the
// assistant's snapshot lists it first as a failed start to handle.
func TestFailedStartWakesTheMainConversationAtOnce(t *testing.T) {
	s, f := newQuietService(t)
	setSettings(t, s, func(v *Settings) { v.MainTasksQuiet = new(false) }) // not quiet: the incident's main-conversation task
	s.taskRetry = 20 * time.Millisecond
	// Every routine signal for the main conversation waits out its cooldown; a message just went to it.
	s.superviseTimes = superviseTimings{gather: 20 * time.Millisecond, every: time.Hour, urgent: time.Hour}
	s.toldRecipient(s.settings(t.Context()).Main, time.Now())

	todo := reviewTestTask(t, s, f, map[string]any{"cwd": "/Users/nobody"},
		errors.New("session.start: directory /Users/nobody does not exist"))

	// (a) the failed-start wake, not held back by the gap
	waitFor(t, "the failed-start supervision message in the main conversation", func() bool {
		for _, n := range f.notices() {
			if strings.Contains(n, "📋 Supervision") && strings.Contains(n, "start_failed") && strings.Contains(n, todo.ID) {
				return true
			}
		}
		return false
	})

	// (b) not presented as an ordinary finished task
	got := todoNow(s, todo.ID)
	if got.StartError == "" || !strings.Contains(got.StartError, "does not exist") {
		t.Fatalf("todo = %+v, want its start error kept", got)
	}
	if v := projectedView(listedTodo{Todo: got}, time.Now()); v.Section != assistantwire.TodoListSectionNeedsYou || v.Reason != assistantwire.TodoReasonFailedStart {
		t.Fatalf("view = %+v, want needs_you / failed_start", v)
	}
	if line := s.todoLine(got, time.UTC); !strings.Contains(line, "[failed to start") || strings.Contains(line, "[done") {
		t.Fatalf("todo line = %q", line)
	}
}

// Failed starts and other decision-bearing signals do not gather.
func TestDigestWaitFailedStartIsImmediate(t *testing.T) {
	now := time.Date(2026, 11, 13, 8, 51, 0, 0, time.UTC)
	p := superviseTimings{gather: 15 * time.Second, every: 10 * time.Minute, urgent: 2 * time.Minute}
	if got, ok := digestWait(now, []superviseSignal{{Kind: sigWorkerFault, FaultKind: "start_failed", At: now}}, p); !ok || got != 0 {
		t.Fatalf("failed start waits %v, %v; want %v", got, ok, time.Duration(0))
	}
	if got, _ := digestWait(now, []superviseSignal{{Kind: sigWorkerInput, Report: upReportQuestion, At: now}}, p); got != 0 {
		t.Fatalf("needs-you waits %v; want immediate", got)
	}
}
