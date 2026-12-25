package agyruntime

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// released runs a turn that arms a 31-minute timer and ends with its reply while agy holds its prompt, and returns
// with the session idle.
func released(t *testing.T, f *fixture) (id string, agent *fakeAgent, prompt agentFrame) {
	t.Helper()
	id, agent = f.started(t, nil)
	prompt = f.prompted(t, agent, id, "Remind me", "message-1", 0)
	armTimer(t, agent)
	agent.chunk(t, acp.UpdateAgentChunk, "I will check in 31 minutes.")
	agent.update(t, usageOf(150))
	time.Sleep(wakeQuiet)
	synctest.Wait()
	if s := f.session(id); s.Status != proto.StatusIdle || s.ActiveTurn != nil {
		t.Fatalf("the reply did not end the turn: %s", s.Status)
	}
	return id, agent, prompt
}

func usageOf(used int) map[string]any {
	return map[string]any{"sessionUpdate": acp.UpdateUsage, "used": used, "size": 1000}
}

// call is a tool call as agy declares it, or (kind tool_call_update) says where it stands.
func call(kind, id, status string, fields ...map[string]any) map[string]any {
	update := map[string]any{"sessionUpdate": kind, "toolCallId": id, "status": status}
	for _, extra := range fields {
		for key, value := range extra {
			update[key] = value
		}
	}
	return update
}

// runs is a shell command agy declares.
func runs(id, command string) map[string]any {
	return call(acp.UpdateToolCall, id, acp.ToolInProgress, map[string]any{"name": "run_command", "rawInput": map[string]any{"CommandLine": command}})
}

// timerFires ends the schedule call, as agy does when its timer fires.
func timerFires(t *testing.T, agent *fakeAgent) {
	t.Helper()
	agent.update(t, call(acp.UpdateToolCallUpdate, "timer", acp.ToolCompleted))
}

// told is how many lists the host has had, and statuses the session's status in each list from the from-th on, one of
// a run of equal ones.
func (f *fixture) told() int {
	synctest.Wait()
	return len(f.host.of("runtime.sessions"))
}

func (f *fixture) statuses(t *testing.T, id string, from int) []string {
	t.Helper()
	synctest.Wait()
	var out []string
	for _, raw := range f.host.of("runtime.sessions")[from:] {
		for _, s := range decode[struct{ Sessions []row }](t, raw).Sessions {
			if s.SessionID == id {
				out = append(out, s.Status)
			}
		}
	}
	return slices.Compact(out)
}

// wantWorking fails unless the session is at the work the CLI started itself, in phase.
func (f *fixture) wantWorking(t *testing.T, id, what, phase string) {
	t.Helper()
	synctest.Wait()
	s := f.session(id)
	if s.Status != proto.StatusWorking || !s.WokeByTask || s.Facets == nil || s.Facets.TurnPhase != phase {
		t.Fatalf("%s: %s, woke %v, facets %+v; want working at %s", what, s.Status, s.WokeByTask, s.Facets, phase)
	}
}

func (f *fixture) wantIdle(t *testing.T, id, what string) row {
	t.Helper()
	synctest.Wait()
	s := f.session(id)
	if s.Status != proto.StatusIdle || s.Facets != nil && s.Facets.TurnPhase != "" {
		t.Fatalf("%s: %s, facets %+v; want idle", what, s.Status, s.Facets)
	}
	return s
}

// The work a fired timer starts is a turn of the session: working, with its phase, marked as started by no message,
// until the usage of its last step and three quiet seconds. A model that thinks for longer than that, or a command
// that runs for a minute, never reads as idle.
func TestWorkTheCLIStartsIsOneTurnUntilItsLastStep(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent, _ := released(t, f)
		time.Sleep(31 * time.Minute)
		from := f.told()
		timerFires(t, agent)
		f.wantWorking(t, id, "as the timer fires", proto.TurnPhaseThinking)
		time.Sleep(20 * time.Second)
		f.wantWorking(t, id, "while the model has said nothing yet", proto.TurnPhaseThinking)
		agent.chunk(t, acp.UpdateThoughtChunk, "Checking the review.")
		agent.update(t, usageOf(200))
		agent.update(t, runs("test", "make test"))
		f.wantWorking(t, id, "as the command starts", proto.TurnPhaseExecuting)
		time.Sleep(time.Minute)
		f.wantWorking(t, id, "a minute into the command", proto.TurnPhaseExecuting)
		agent.update(t, call(acp.UpdateToolCallUpdate, "test", acp.ToolCompleted))
		f.wantWorking(t, id, "as the command ends", proto.TurnPhaseThinking)
		time.Sleep(20 * time.Second)
		f.wantWorking(t, id, "while the model reads its result", proto.TurnPhaseThinking)
		agent.chunk(t, acp.UpdateAgentChunk, "The review is still open.")
		agent.update(t, usageOf(250))
		time.Sleep(wakeQuiet - time.Second)
		f.wantWorking(t, id, "just after its last words", proto.TurnPhaseResponding)
		time.Sleep(time.Second)
		s := f.wantIdle(t, id, "three seconds after its last step")
		if !s.WokeByTask || len(s.Facets.Timers) != 0 {
			t.Fatalf("the ended turn: woke %v, timers %+v", s.WokeByTask, s.Facets.Timers)
		}
		if got := f.statuses(t, id, from); !slices.Equal(got, []string{proto.StatusWorking, proto.StatusIdle}) {
			t.Fatalf("the lists went %v, want working once and then idle", got)
		}
		if ended := f.host.of(proto.EventTurnEnded); len(ended) != 1 {
			t.Fatalf("turn ends = %s", ended) // the prompt's: the CLI's own work has no input to number it by
		}
	})
}

// A command that ended in the background wakes the agent as a timer does. A wake that only calls tools ends at the
// usage of its last step, without a word: a longer quiet after a step that only thought, from which agy goes on.
func TestAWordlessWakeEndsAtItsLastUsage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent := f.started(t, nil)
		f.prompted(t, agent, id, "Build it", "message-1", 0)
		agent.update(t, runs("build", "npm run build"))
		agent.chunk(t, acp.UpdateAgentChunk, "Building in the background.")
		agent.update(t, usageOf(100))
		time.Sleep(wakeQuiet)
		if s := f.wantIdle(t, id, "the reply over while the build runs"); len(s.Background) != 1 {
			t.Fatalf("background = %+v", s.Background)
		}
		time.Sleep(time.Minute)
		from := f.told()
		agent.update(t, call(acp.UpdateToolCallUpdate, "build", acp.ToolCompleted, map[string]any{"rawOutput": map[string]any{"exit_code": 0}}))
		f.wantWorking(t, id, "as the build ends", proto.TurnPhaseThinking)
		agent.chunk(t, acp.UpdateThoughtChunk, "Look at the output.")
		agent.update(t, usageOf(150))
		agent.update(t, call(acp.UpdateToolCall, "view", acp.ToolInProgress, map[string]any{"name": "view_file"}))
		time.Sleep(10 * time.Second)
		f.wantWorking(t, id, "while it reads", proto.TurnPhaseExecuting)
		agent.update(t, call(acp.UpdateToolCallUpdate, "view", acp.ToolCompleted))
		time.Sleep(10 * time.Second)
		f.wantWorking(t, id, "before the step's usage", proto.TurnPhaseThinking)
		agent.chunk(t, acp.UpdateThoughtChunk, "Nothing to say.")
		agent.update(t, usageOf(180))
		time.Sleep(5 * time.Second) // as agy 1.6.4 goes on from a step that only thought
		f.wantWorking(t, id, "between a step that only thought and the next", proto.TurnPhaseThinking)
		agent.chunk(t, acp.UpdateThoughtChunk, "Still nothing.")
		agent.update(t, usageOf(190))
		time.Sleep(wakeThinking - time.Second)
		f.wantWorking(t, id, "short of the quiet after its last step", proto.TurnPhaseThinking)
		time.Sleep(time.Second)
		if s := f.wantIdle(t, id, "after the last step's usage"); len(s.Background) != 0 {
			t.Fatalf("background = %+v", s.Background)
		}
		if got := f.statuses(t, id, from); !slices.Equal(got, []string{proto.StatusWorking, proto.StatusIdle}) {
			t.Fatalf("the lists went %v, want working once and then idle", got)
		}
	})
}

// The order and pauses of agy 1.6.4, recorded: a command sent to the background ends, the wake runs one tool and
// writes nothing, goes on from a step that only thought, and the held prompt is answered. The session works from the
// command's end to that answer without a break.
func TestAgysRecordedBackgroundWakeIsOneTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent := f.started(t, nil)
		prompt := f.prompted(t, agent, id, "Sleep in the background", "message-1", 0)
		permitted := func(id string) {
			agent.update(t, runs(id, "sleep 40"))
			agent.update(t, call(acp.UpdateToolCallUpdate, id, acp.ToolPending))
			agent.update(t, call(acp.UpdateToolCallUpdate, id, acp.ToolInProgress))
		}
		agent.update(t, usageOf(100))
		permitted("sleep")
		time.Sleep(4890 * time.Millisecond)
		agent.chunk(t, acp.UpdateAgentChunk, "OK")
		agent.update(t, usageOf(110))
		time.Sleep(34933 * time.Millisecond)
		if s := f.wantIdle(t, id, "released while the command runs"); len(s.Background) != 1 {
			t.Fatalf("background = %+v", s.Background)
		}
		from := f.told()
		agent.update(t, call(acp.UpdateToolCallUpdate, "sleep", acp.ToolCompleted, map[string]any{"rawOutput": map[string]any{"exit_code": 0}}))
		time.Sleep(6161 * time.Millisecond)
		agent.update(t, usageOf(120))
		time.Sleep(8 * time.Millisecond)
		permitted("true")
		agent.update(t, call(acp.UpdateToolCallUpdate, "true", acp.ToolCompleted))
		time.Sleep(3779 * time.Millisecond)
		agent.chunk(t, acp.UpdateThoughtChunk, "Done.")
		agent.update(t, usageOf(130))
		time.Sleep(4882 * time.Millisecond)
		agent.chunk(t, acp.UpdateThoughtChunk, "Say nothing.")
		time.Sleep(512 * time.Millisecond)
		agent.chunk(t, acp.UpdateAgentChunk, "…")
		time.Sleep(330 * time.Millisecond)
		agent.update(t, usageOf(140))
		time.Sleep(8 * time.Millisecond)
		agent.reply(t, prompt.ID, map[string]any{"stopReason": acp.StopEndTurn, "usage": map[string]int{"totalTokens": 140}})
		f.wantIdle(t, id, "at the held prompt's answer")
		if got := f.statuses(t, id, from); !slices.Equal(got, []string{proto.StatusWorking, proto.StatusIdle}) {
			t.Fatalf("the lists went %v, want working once and then idle", got)
		}
	})
}

// When the usage never comes, ten silent minutes end the work, and only when nothing runs in front of the agent.
func TestASilentWakeEndsOnlyWhenNothingRuns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		var logged []string
		f := newFixture(t, func(cfg *RuntimeConfig) {
			cfg.Logf = func(format string, args ...any) {
				mu.Lock()
				defer mu.Unlock()
				logged = append(logged, fmt.Sprintf(format, args...))
			}
		})
		defer f.close()
		id, agent, _ := released(t, f)
		time.Sleep(31 * time.Minute)
		timerFires(t, agent)
		agent.update(t, runs("test", "make test"))
		time.Sleep(3 * wakeSilence)
		f.wantWorking(t, id, "half an hour into a command", proto.TurnPhaseExecuting)
		agent.update(t, call(acp.UpdateToolCallUpdate, "test", acp.ToolCompleted))
		time.Sleep(wakeSilence - time.Second)
		f.wantWorking(t, id, "short of ten silent minutes", proto.TurnPhaseThinking)
		time.Sleep(time.Second)
		f.wantIdle(t, id, "after ten silent minutes")
		mu.Lock()
		defer mu.Unlock()
		if !slices.ContainsFunc(logged, func(line string) bool { return strings.Contains(line, "said nothing for") }) {
			t.Fatalf("logged %q", logged)
		}
	})
}

// A message that arrives while the CLI works on its own takes that work into its turn: the session works from the
// wake to the message's reply without a break, and the message's turn is the only one counted.
func TestAMessageDuringAWakeTakesItsWorkIntoOneTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent, first := released(t, f)
		time.Sleep(31 * time.Minute)
		from := f.told()
		timerFires(t, agent)
		agent.update(t, usageOf(200))
		agent.update(t, runs("test", "make test"))
		synctest.Wait()

		send := f.call(t, "session.send", id, map[string]any{"text": "How is it going?", "client_msg_id": "message-2"})
		second := agent.expect(t, acp.MethodSessionPrompt)
		agent.reply(t, first.ID, map[string]any{"stopReason": acp.StopEndTurn}) // agy answers the held prompt as it takes a newer one
		f.writeStep(t, 5, "USER_INPUT")
		if err := send.wait(t); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if s := f.session(id); s.Status != proto.StatusWorking || s.WokeByTask || s.ActiveTurn == nil || s.ActiveTurn.ClientMessage != "message-2" ||
			s.Facets.TurnPhase != proto.TurnPhaseExecuting {
			t.Fatalf("with the message: %s, woke %v, active %+v, facets %+v", s.Status, s.WokeByTask, s.ActiveTurn, s.Facets)
		}
		time.Sleep(time.Hour) // neither quiet nor silence ends a turn a message is in
		if s := f.session(id); s.Status != proto.StatusWorking {
			t.Fatalf("an hour into the command: %s", s.Status)
		}
		agent.update(t, call(acp.UpdateToolCallUpdate, "test", acp.ToolCompleted))
		agent.chunk(t, acp.UpdateAgentChunk, "All green.")
		agent.update(t, usageOf(260))
		time.Sleep(10 * time.Second)
		agent.reply(t, second.ID, map[string]any{"stopReason": acp.StopEndTurn, "usage": map[string]int{"totalTokens": 3}})
		if s := f.wantIdle(t, id, "after the reply"); s.WokeByTask {
			t.Fatal("the message's turn reads as the CLI's own")
		}
		if got := f.statuses(t, id, from); !slices.Equal(got, []string{proto.StatusWorking, proto.StatusIdle}) {
			t.Fatalf("the lists went %v, want working once and then idle", got)
		}
		if starts, ends := f.host.of(proto.EventTurnStarted), f.host.of(proto.EventTurnEnded); len(starts) != 2 || len(ends) != 2 {
			t.Fatalf("turn starts %s, ends %s; want the two messages' alone", starts, ends)
		}
	})
}

// A message the CLI refuses leaves the work it was at on its own as it was.
func TestARefusedMessageLeavesTheWakeRunning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent, _ := released(t, f)
		time.Sleep(31 * time.Minute)
		timerFires(t, agent)
		agent.update(t, usageOf(200))
		agent.update(t, runs("test", "make test"))
		synctest.Wait()
		send := f.call(t, "session.send", id, map[string]any{"text": "Stop that", "client_msg_id": "message-2"})
		second := agent.expect(t, acp.MethodSessionPrompt)
		agent.chunk(t, acp.UpdateThoughtChunk, "Still running the tests.") // the earlier work goes on meanwhile
		agent.fail(t, second.ID, acp.CodeInternal, "the model is busy")
		if err := send.wait(t); err == nil {
			t.Fatal("the refused message was reported taken")
		}
		f.wantWorking(t, id, "after the refusal", proto.TurnPhaseThinking)
		agent.update(t, call(acp.UpdateToolCallUpdate, "test", acp.ToolCompleted))
		agent.update(t, usageOf(220))
		time.Sleep(wakeThinking)
		f.wantIdle(t, id, "after the work's last step")
		if starts := f.host.of(proto.EventTurnStarted); len(starts) != 1 {
			t.Fatalf("turn starts = %s", starts)
		}
	})
}

// Stop ends the CLI's own work with its timers and commands, and what the CLI still says of it starts nothing. The next
// message lifts that.
func TestStoppingAWakeLeavesNothingRunning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent, _ := released(t, f)
		time.Sleep(31 * time.Minute)
		timerFires(t, agent)
		agent.update(t, usageOf(200))
		agent.update(t, call(acp.UpdateToolCall, "again", acp.ToolInProgress,
			map[string]any{"name": "schedule", "rawInput": map[string]any{"DurationSeconds": 600, "Prompt": "Look again"}}))
		agent.update(t, runs("test", "make test"))
		synctest.Wait()
		if err := f.call(t, "session.interrupt", id, nil).wait(t); err != nil {
			t.Fatal(err)
		}
		agent.expect(t, acp.MethodSessionCancel)
		if s := f.wantIdle(t, id, "after Stop"); len(s.Facets.Timers) != 0 || len(s.Background) != 0 {
			t.Fatalf("after Stop: timers %+v, background %+v", s.Facets.Timers, s.Background)
		}
		agent.update(t, call(acp.UpdateToolCallUpdate, "test", acp.ToolFailed))
		agent.chunk(t, acp.UpdateThoughtChunk, "The command was cancelled.")
		agent.chunk(t, acp.UpdateAgentChunk, "Stopped.")
		f.wantIdle(t, id, "as the CLI says the last of it")

		second := f.prompted(t, agent, id, "Go on", "message-2", 7)
		agent.chunk(t, acp.UpdateAgentChunk, "Going on.")
		agent.reply(t, second.ID, map[string]any{"stopReason": acp.StopEndTurn, "usage": map[string]int{"totalTokens": 3}})
		f.wantIdle(t, id, "after the next reply")
		agent.chunk(t, acp.UpdateThoughtChunk, "A message came in.")
		f.wantWorking(t, id, "working on its own again", proto.TurnPhaseThinking)
		agent.chunk(t, acp.UpdateAgentChunk, "Read it.")
		agent.update(t, usageOf(300))
		time.Sleep(wakeQuiet)
		f.wantIdle(t, id, "done")
	})
}

// agy holds a prompt open for all it still runs: its answer ends the work the CLI did on its own at once. A failure
// it reports instead of words is that work's error.
func TestTheHeldPromptsAnswerAndAFailureEndAWake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent, first := released(t, f)
		time.Sleep(31 * time.Minute)
		timerFires(t, agent)
		agent.chunk(t, acp.UpdateAgentChunk, "Nothing left to watch.")
		f.wantWorking(t, id, "before the answer", proto.TurnPhaseResponding)
		agent.reply(t, first.ID, map[string]any{"stopReason": acp.StopEndTurn, "usage": map[string]int{"totalTokens": 3}})
		f.wantIdle(t, id, "as the held prompt is answered")

		agent.chunk(t, acp.UpdateAgentChunk, "⚠ RESOURCE_EXHAUSTED: Individual quota reached for this model.")
		synctest.Wait()
		time.Sleep(wakeQuiet)
		if s := f.wantIdle(t, id, "after the failure"); s.TurnErrorKind != proto.TurnErrorUsageLimit {
			t.Fatalf("turn error %q (%s)", s.TurnError, s.TurnErrorKind)
		}
	})
}

// A server that exits under the CLI's own work leaves it cut off, as it does a prompt's turn.
func TestAServerThatExitsMidWakeLeavesItUnobserved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent, _ := released(t, f)
		time.Sleep(31 * time.Minute)
		timerFires(t, agent)
		agent.update(t, runs("test", "make test"))
		synctest.Wait()
		if err := agent.Stop(); err != nil {
			t.Fatal(err)
		}
		if s := f.wantIdle(t, id, "after the server exited"); s.TurnErrorCode != turnUnobserved || len(s.Background) != 0 {
			t.Fatalf("turn error %q, background %+v", s.TurnErrorCode, s.Background)
		}
	})
}

// Neither a late end of a call that ran in front of the agent nor a subagent's own call begins a turn.
func TestOnlyTheSessionsOwnWorkBeginsAWake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent := f.started(t, nil)
		f.turned(t, agent, id)
		agent.update(t, call(acp.UpdateToolCallUpdate, "gone", acp.ToolCompleted))
		agent.update(t, usageOf(10))
		f.wantIdle(t, id, "after a late update")
		agent.update(t, call(acp.UpdateToolCall, fixtureChild+":call-1", acp.ToolInProgress, map[string]any{"name": "run_command"}))
		if s := f.wantIdle(t, id, "a subagent's call"); len(s.Subagents) != 1 || !s.Subagents[0].Running {
			t.Fatalf("the subagent is not listed as running: %+v", s.Subagents)
		}
	})
}
