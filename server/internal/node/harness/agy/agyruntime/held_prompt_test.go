package agyruntime

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// armTimer is the model step that calls schedule. agy reports a step's usage
// just before its tool call.
func armTimer(t *testing.T, agent *fakeAgent) {
	t.Helper()
	agent.update(t, map[string]any{"sessionUpdate": acp.UpdateUsage, "used": 100, "size": 1000})
	agent.update(t, map[string]any{"sessionUpdate": acp.UpdateToolCall, "toolCallId": "timer", "name": "schedule", "status": acp.ToolInProgress,
		"rawInput": map[string]any{"DurationSeconds": 1860, "Prompt": "Check the review"}})
}

// agy keeps session/prompt open while a timer it armed runs. The reply is over
// long before that: the turn ends with it, and the timer stays listed. A
// follow-up is held the same way.
func TestAnArmedTimerDoesNotHoldTheFinishedTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent := f.started(t, nil)
		first := f.prompted(t, agent, id, "Remind me", "message-1", 0)
		armTimer(t, agent)
		agent.chunk(t, acp.UpdateAgentChunk, "I will check in 31 minutes.")
		time.Sleep(10 * time.Second)
		synctest.Wait()
		if s := f.session(id); s.Status != proto.StatusWorking {
			t.Fatalf("settled before the reply ended: %s", s.Status)
		}
		agent.update(t, map[string]any{"sessionUpdate": acp.UpdateUsage, "used": 150, "size": 1000})
		time.Sleep(wakeQuiet)
		synctest.Wait()
		s := f.session(id)
		if s.Status != proto.StatusIdle || s.ActiveTurn != nil || s.Facets.TurnPhase != "" {
			t.Fatalf("the finished turn is still %s, active %+v, phase %q", s.Status, s.ActiveTurn, s.Facets.TurnPhase)
		}
		if ended := f.host.of(proto.EventTurnEnded); len(ended) != 1 {
			t.Fatalf("turn ends = %s", ended)
		}
		if len(s.Facets.Timers) != 1 || f.r.quietLocked(id, s) {
			t.Fatalf("the timer is not kept: %+v", s.Facets.Timers)
		}

		// The next message is its own turn; agy answers the first prompt then and
		// holds the new one.
		steer := f.call(t, "session.send", id, map[string]any{"text": "And now?", "client_msg_id": "message-2"})
		second := agent.expect(t, acp.MethodSessionPrompt)
		agent.reply(t, first.ID, map[string]any{"stopReason": acp.StopEndTurn})
		f.writeStep(t, 2, "USER_INPUT")
		if err := steer.wait(t); err != nil {
			t.Fatal(err)
		}
		agent.chunk(t, acp.UpdateAgentChunk, "Nothing yet.")
		synctest.Wait()
		if s = f.session(id); s.Status != proto.StatusWorking || s.ActiveTurn == nil || s.ActiveTurn.ClientMessage != "message-2" {
			t.Fatalf("follow-up = %s %+v", s.Status, s.ActiveTurn)
		}
		agent.update(t, map[string]any{"sessionUpdate": acp.UpdateUsage, "used": 160, "size": 1000})
		time.Sleep(wakeQuiet)
		synctest.Wait()
		if s = f.session(id); s.Status != proto.StatusIdle || s.ActiveTurn != nil || len(f.host.of(proto.EventTurnEnded)) != 2 {
			t.Fatalf("follow-up did not end: %s, ends %s", s.Status, f.host.of(proto.EventTurnEnded))
		}
		agent.reply(t, second.ID, map[string]any{"stopReason": acp.StopEndTurn, "usage": map[string]int{"totalTokens": 3}})
		synctest.Wait()
		if s = f.session(id); s.Status != proto.StatusIdle || len(f.host.of(proto.EventTurnEnded)) != 2 {
			t.Fatalf("the late reply changed the session: %s, ends %s", s.Status, f.host.of(proto.EventTurnEnded))
		}
	})
}

// The timer firing is the agent at work again, and its end retires the timer
// instead of arming another one.
func TestAFiredTimerWakesTheSessionAndIsRetired(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent := f.started(t, nil)
		first := f.prompted(t, agent, id, "Remind me", "message-1", 0)
		armTimer(t, agent)
		agent.chunk(t, acp.UpdateAgentChunk, "I will check in 31 minutes.")
		agent.update(t, map[string]any{"sessionUpdate": acp.UpdateUsage, "used": 150, "size": 1000})
		time.Sleep(31 * time.Minute)
		agent.update(t, map[string]any{"sessionUpdate": acp.UpdateToolCallUpdate, "toolCallId": "timer", "status": acp.ToolCompleted})
		agent.chunk(t, acp.UpdateAgentChunk, "The review is still open.")
		synctest.Wait()
		s := f.session(id)
		if s.Status != proto.StatusWorking || len(s.Facets.Timers) != 0 {
			t.Fatalf("after the timer = %s, timers %+v", s.Status, s.Facets.Timers)
		}
		agent.reply(t, first.ID, map[string]any{"stopReason": acp.StopEndTurn, "usage": map[string]int{"totalTokens": 3}})
		time.Sleep(wakeQuiet)
		synctest.Wait()
		if s = f.session(id); s.Status != proto.StatusIdle || s.ActiveTurn != nil {
			t.Fatalf("the wake never settled: %s", s.Status)
		}
		if ended := f.host.of(proto.EventTurnEnded); len(ended) != 1 {
			t.Fatalf("turn ends = %s", ended)
		}
	})
}

// Usage closes every model step. Only a step that ended in words, with nothing
// but background work left, ends the turn.
func TestUsageBetweenStepsKeepsTheTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent := f.started(t, nil)
		prompt := f.prompted(t, agent, id, "Remind me, then build", "message-1", 0)
		armTimer(t, agent)
		time.Sleep(time.Minute) // the next model step is slow to its first token
		agent.chunk(t, acp.UpdateAgentChunk, "Building now.")
		agent.update(t, map[string]any{"sessionUpdate": acp.UpdateUsage, "used": 150, "size": 1000})
		agent.update(t, map[string]any{"sessionUpdate": acp.UpdateToolCall, "toolCallId": "build", "name": "mcp_persona_machine_exec", "status": acp.ToolInProgress})
		time.Sleep(time.Minute) // a slow tool
		synctest.Wait()
		if s := f.session(id); s.Status != proto.StatusWorking || s.ActiveTurn == nil {
			t.Fatalf("a running tool lost its turn: %s", s.Status)
		}
		agent.update(t, map[string]any{"sessionUpdate": acp.UpdateToolCallUpdate, "toolCallId": "build", "status": acp.ToolCompleted})
		agent.chunk(t, acp.UpdateAgentChunk, "Built.")
		agent.update(t, map[string]any{"sessionUpdate": acp.UpdateUsage, "used": 160, "size": 1000})
		time.Sleep(time.Second)
		agent.chunk(t, acp.UpdateThoughtChunk, "One more thing") // more work within the quiet window
		time.Sleep(time.Minute)
		synctest.Wait()
		if s := f.session(id); s.Status != proto.StatusWorking || s.ActiveTurn == nil {
			t.Fatalf("a turn that went on was ended: %s", s.Status)
		}
		agent.reply(t, prompt.ID, map[string]any{"stopReason": acp.StopEndTurn, "usage": map[string]int{"totalTokens": 3}})
		synctest.Wait()
		if s := f.session(id); s.Status != proto.StatusIdle || len(f.host.of(proto.EventTurnEnded)) != 1 {
			t.Fatalf("end = %s, ends %s", s.Status, f.host.of(proto.EventTurnEnded))
		}
	})
}

// Stop cancels the timer too. agy reports the timer's call completed beside the
// cancelled prompt's reply, on either side of it, and neither order may list a
// timer that no longer runs.
func TestStoppingATurnRetiresItsTimer(t *testing.T) {
	for _, order := range []struct {
		name      string
		callFirst bool
	}{{"call ends before the reply", true}, {"call ends after the reply", false}} {
		t.Run(order.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t, nil)
				defer f.close()
				id, agent := f.started(t, nil)
				prompt := f.prompted(t, agent, id, "Remind me", "message-1", 0)
				armTimer(t, agent)
				synctest.Wait()
				if err := f.call(t, "session.interrupt", id, nil).wait(t); err != nil {
					t.Fatal(err)
				}
				agent.expect(t, acp.MethodSessionCancel)
				callEnds := func() {
					agent.update(t, map[string]any{"sessionUpdate": acp.UpdateToolCallUpdate, "toolCallId": "timer", "name": "schedule", "status": acp.ToolCompleted,
						"rawInput": map[string]any{"DurationSeconds": 1860, "Prompt": "Check the review"}})
				}
				if order.callFirst {
					callEnds()
				}
				agent.reply(t, prompt.ID, map[string]any{"stopReason": acp.StopCancelled})
				if !order.callFirst {
					synctest.Wait()
					callEnds()
				}
				synctest.Wait()
				if s := f.session(id); s.Status != proto.StatusIdle || s.Facets != nil && len(s.Facets.Timers) != 0 {
					t.Fatalf("after Stop = %s, timers %+v", s.Status, s.Facets.Timers)
				}
			})
		})
	}
}
