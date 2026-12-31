package agyruntime

import (
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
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

// A forwarded call belongs to the child even if it lands between the parent's
// last words and usage. Only the native prompt result retires the child.
func TestSubagentOutlivesAnsweredPrompt(t *testing.T) {
	for _, order := range []string{"child between replies", "child during reply", "new input", "wake"} {
		t.Run(order, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t, nil)
				defer f.close()
				id, agent := f.started(t, nil)
				prompt := f.prompted(t, agent, id, "Delegate", "first", 0)
				agent.update(t, call(acp.UpdateToolCall, "spawn", acp.ToolCompleted, map[string]any{
					"name": "invoke_subagent", "rawOutput": map[string]any{"conversationId": fixtureChild},
				}))
				agent.chunk(t, acp.UpdateAgentChunk, "Delegated.")
				if order == "child during reply" {
					agent.update(t, runs(fixtureChild+":early", "make"))
				}
				agent.update(t, usageOf(100))
				check := func(ends int) {
					t.Helper()
					time.Sleep(wakeQuiet)
					synctest.Wait()
					s := f.session(id)
					if s.Status != proto.StatusIdle || s.ActiveTurn != nil || len(f.host.of(proto.EventTurnEnded)) != ends {
						t.Fatalf("after reply: status=%s active=%v ends=%d", s.Status, s.ActiveTurn != nil, len(f.host.of(proto.EventTurnEnded)))
					}
					if len(s.Subagents) != 1 || !s.Subagents[0].Running || f.session("agy-"+fixtureChild).Status != proto.StatusWorking {
						t.Fatalf("child lost on parent release: %+v", s.Subagents)
					}
				}
				check(1)
				agent.update(t, runs(fixtureChild+":later", "make test"))
				f.wantIdle(t, id, "during child activity")
				ends := 1
				switch order {
				case "new input":
					next := f.prompted(t, agent, id, "Progress?", "second", 2)
					agent.reply(t, prompt.ID, map[string]any{"stopReason": acp.StopEndTurn})
					prompt = next
					ends++
				case "wake":
					agent.chunk(t, acp.UpdateAgentChunk, "Update.")
					f.wantWorking(t, id, "during wake", proto.TurnPhaseResponding)
				}
				if order == "new input" || order == "wake" {
					agent.chunk(t, acp.UpdateAgentChunk, "Still running.")
					agent.update(t, usageOf(200))
					check(ends)
				}
				agent.reply(t, prompt.ID, map[string]any{"stopReason": acp.StopEndTurn})
				s := f.wantIdle(t, id, "on native completion")
				if len(s.Subagents) != 1 || s.Subagents[0].Running || f.session("agy-"+fixtureChild).Status != proto.StatusIdle || len(f.host.of(proto.EventTurnEnded)) != ends {
					t.Fatalf("native completion: subagents=%+v ends=%d", s.Subagents, len(f.host.of(proto.EventTurnEnded)))
				}
			})
		})
	}
}

func TestHeldChildTerminal(t *testing.T) {
	for _, event := range []string{"stop", "cancel during settlement", "cancel during tool", "failure during tool", "failure", "refused input", "late export", "wake without prompt"} {
		t.Run(event, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				finish := make(chan struct{})
				var settling atomic.Bool
				f := newFixture(t, func(cfg *RuntimeConfig) {
					cfg.ContextHistory = func(string) agy.ContextSnapshot {
						if settling.Load() {
							<-finish
						}
						return agy.ContextSnapshot{}
					}
				})
				defer f.close()
				id, agent := f.started(t, nil)
				send := f.call(t, "session.send", id, map[string]any{"text": "Delegate"})
				prompt := agent.expect(t, acp.MethodSessionPrompt)
				if event != "late export" {
					f.writeStep(t, 0, "USER_INPUT")
				}
				if err := send.wait(t); event == "late export" {
					var wire *rpc.Error
					if !errors.As(err, &wire) || wire.Code != assistantwire.CodeDeliveryUnknown {
						t.Fatalf("unexported input: %v", err)
					}
				} else if err != nil {
					t.Fatal(err)
				}
				if event == "wake without prompt" {
					agent.update(t, runs("build", "make"))
					agent.reply(t, prompt.ID, map[string]any{"stopReason": acp.StopEndTurn})
					f.wantIdle(t, id, "before wake")
					agent.update(t, call(acp.UpdateToolCallUpdate, "build", acp.ToolCompleted))
					agent.chunk(t, acp.UpdateThoughtChunk, "Check results")
				}
				agent.update(t, runs(fixtureChild+":test", "make test"))
				agent.chunk(t, acp.UpdateAgentChunk, "Delegated.")
				agent.update(t, usageOf(100))
				synctest.Wait()
				settling.Store(event == "cancel during settlement")
				if event == "late export" {
					time.Sleep(wakeQuiet - time.Millisecond)
					f.writeStep(t, 0, "USER_INPUT")
					time.Sleep(time.Millisecond)
				} else {
					time.Sleep(wakeQuiet)
				}
				synctest.Wait()
				want := proto.SubagentStatusCancelled
				switch event {
				case "stop":
					if err := f.call(t, "session.interrupt", id, nil).wait(t); err != nil {
						t.Fatal(err)
					}
					synctest.Wait()
					if len(agent.frames) == 0 {
						t.Fatal("Stop never reached the held prompt")
					}
					agent.expect(t, acp.MethodSessionCancel)
					agent.update(t, call(acp.UpdateToolCallUpdate, fixtureChild+":test", acp.ToolFailed))
					agent.reply(t, prompt.ID, map[string]any{"stopReason": acp.StopCancelled})
				case "cancel during tool", "failure during tool":
					agent.update(t, runs("foreground", "make"))
					f.wantWorking(t, id, "wake tool", proto.TurnPhaseExecuting)
					if event == "failure during tool" {
						agent.fail(t, prompt.ID, acp.CodeInternal, "tool failed")
						if f.wantIdle(t, id, event).TurnErrorCode == "" {
							t.Fatal("lost tool failure")
						}
						break
					}
					agent.reply(t, prompt.ID, map[string]any{"stopReason": acp.StopCancelled})
				case "cancel during settlement":
					agent.reply(t, prompt.ID, map[string]any{"stopReason": acp.StopCancelled})
					synctest.Wait()
					close(finish)
				case "failure":
					agent.fail(t, prompt.ID, acp.CodeInternal, "native failure")
					if f.wantIdle(t, id, event).TurnErrorCode == "" {
						t.Fatal("lost native failure")
					}
					return
				case "refused input":
					next := f.call(t, "session.send", id, map[string]any{"text": "Progress?"})
					second := agent.expect(t, acp.MethodSessionPrompt)
					agent.reply(t, prompt.ID, map[string]any{"stopReason": acp.StopEndTurn})
					agent.fail(t, second.ID, acp.CodeInternal, "refused")
					if next.wait(t) == nil {
						t.Fatal("accepted refused input")
					}
					want = proto.SubagentStatusCompleted
				default:
					want = proto.SubagentStatusRunning
				}
				s := f.wantIdle(t, id, event)
				if len(s.Subagents) != 1 || s.Subagents[0].Status != want {
					t.Fatalf("child after %s: %+v, want %s", event, s.Subagents, want)
				}
				if event == "stop" || event == "failure during tool" {
					if _, err := f.r.Release(id); err != nil {
						t.Fatalf("handoff after %s: %v", event, err)
					}
				}
			})
		})
	}
}

func TestNativeEndCoversOnlyChildrenBeforeThatFrame(t *testing.T) {
	for _, held := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			f := newFixture(t, nil)
			defer f.close()
			id, agent := f.started(t, nil)
			prompt := f.prompted(t, agent, id, "Build", "first", 0)
			agent.update(t, runs(fixtureChild+":first", "make check"))
			agent.update(t, runs("build", "make"))
			agent.chunk(t, acp.UpdateAgentChunk, "Building.")
			agent.update(t, usageOf(100))
			if held {
				time.Sleep(wakeQuiet)
				f.wantIdle(t, id, "while the build runs")
			}
			agent.update(t, call(acp.UpdateToolCallUpdate, "build", acp.ToolCompleted))
			agent.reply(t, prompt.ID, map[string]any{"stopReason": acp.StopEndTurn})
			f.wantWorking(t, id, "awaiting planner", proto.TurnPhaseThinking)
			const next = "11111111-2222-4333-8444-555555555553"
			agent.update(t, call(acp.UpdateToolCall, "spawn", acp.ToolCompleted, map[string]any{
				"name": "invoke_subagent", "rawOutput": map[string]any{"conversationId": next},
			}))
			agent.chunk(t, acp.UpdateAgentChunk, "Checking.")
			agent.update(t, usageOf(200))
			time.Sleep(wakeQuiet)
			f.wantIdle(t, id, "after wake")
			first, second := f.session("agy-"+fixtureChild), f.session("agy-"+next)
			if first.Status != proto.StatusIdle || second.Status != proto.StatusWorking {
				t.Errorf("held=%v: earlier child=%s later child=%s", held, first.Status, second.Status)
			}
		})
	}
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
