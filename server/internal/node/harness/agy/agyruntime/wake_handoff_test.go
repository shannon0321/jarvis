package agyruntime

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestBackgroundResultHoldsHandoffUntilThePlannerRuns(t *testing.T) {
	for _, order := range []string{
		"held reply after result", "held reply before planner text", "held error before planner text", "result before prompt settles",
		"prompt stays open", "result during reply", "loss during reply", "result after reply",
		"command only during settlement", "command only after settlement",
		"result before usage", "split reply", "repeated result", "no usage",
	} {
		t.Run(order, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				// The ACP reader can receive a result while finishTurn is reading context history.
				var finish chan struct{}
				completions := 0
				old := newFixture(t, func(cfg *RuntimeConfig) {
					cfg.OnTurnCompleted = func(context.Context, string) { completions++ }
					cfg.ContextHistory = func(string) agy.ContextSnapshot {
						if finish != nil {
							<-finish
						}
						return agy.ContextSnapshot{}
					}
				})
				defer old.close()
				id, agent := old.started(t, nil)
				old.stored(t)
				first := old.prompted(t, agent, id, "Build", "start", 0)
				agent.update(t, runs("build", "make"))
				if order != "command only during settlement" && order != "command only after settlement" {
					agent.chunk(t, acp.UpdateAgentChunk, "Waiting for the build.")
				}
				switch order {
				case "result before usage", "split reply", "repeated result", "no usage":
				default:
					agent.update(t, usageOf(100))
				}
				synctest.Wait()
				reply := func() {
					agent.reply(t, first.ID, map[string]any{"stopReason": acp.StopEndTurn, "usage": map[string]int{"totalTokens": 100}})
					synctest.Wait()
				}
				switch order {
				case "held reply after result", "held reply before planner text", "held error before planner text":
					time.Sleep(wakeQuiet)
					old.wantIdle(t, id, "while the build runs")
				case "result during reply", "loss during reply", "command only during settlement":
					finish = make(chan struct{})
					reply()
				case "result after reply", "command only after settlement":
					reply()
				}
				agent.update(t, call(acp.UpdateToolCallUpdate, "build", acp.ToolFailed))
				synctest.Wait()
				next := old.beside(t)
				defer next.close()
				switch order {
				case "held reply after result", "result before prompt settles":
					reply()
				case "held reply before planner text":
					finish = make(chan struct{})
					reply()
				case "held error before planner text":
					finish = make(chan struct{})
					agent.fail(t, first.ID, acp.CodeInternal, "earlier prompt failed")
					synctest.Wait()
				case "result before usage":
					agent.update(t, usageOf(100))
				case "split reply", "repeated result":
					if order == "split reply" {
						idleFor(wakeQuiet + time.Second)
					} else {
						agent.update(t, call(acp.UpdateToolCallUpdate, "build", acp.ToolFailed))
					}
					agent.chunk(t, acp.UpdateAgentChunk, " I will report back.")
					agent.update(t, usageOf(100))
					reply()
				case "no usage":
					idleFor(wakeSilence)
					old.wantIdle(t, id, "after silence without usage")
					moveAfterWake(t, old, next, id, agent, turnUnobserved)
					return
				case "result during reply", "command only during settlement":
					close(finish)
				case "loss during reply":
					if err := agent.Stop(); err != nil {
						t.Fatal(err)
					}
					synctest.Wait()
					close(finish)
					old.wantIdle(t, id, "loss before prompt settlement")
					moveAfterWake(t, old, next, id, agent, turnUnobserved)
					return
				}
				idleFor(5 * time.Second)
				old.r.settleQuietInputs()
				if _, err := old.r.Release(id); !errors.Is(err, harness.ErrBusy) || stopped(agent) {
					t.Fatalf("handoff before planner: release=%v, stopped=%v", err, stopped(agent))
				}
				old.wantWorking(t, id, "waiting for the planner", proto.TurnPhaseThinking)
				if order == "held reply before planner text" || order == "held error before planner text" {
					agent.chunk(t, acp.UpdateAgentChunk, "Result: ")
					synctest.Wait()
					close(finish)
					old.wantWorking(t, id, "mid-reply", proto.TurnPhaseResponding)
				}
				agent.chunk(t, acp.UpdateAgentChunk, "The build failed.")
				agent.update(t, usageOf(140))
				time.Sleep(wakeQuiet)
				old.wantIdle(t, id, "after the planner")
				if ends := old.host.of(proto.EventTurnEnded); len(ends) != 1 || completions != 2 {
					t.Fatalf("want one prompt and one continuation, got %d prompt ends and %d completions", len(ends), completions)
				}
				moveAfterWake(t, old, next, id, agent, "")
			})
		})
	}
}

func moveAfterWake(t *testing.T, old, next *fixture, id string, agent *fakeAgent, code string) {
	t.Helper()
	record, err := old.r.Release(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := next.r.Adopt(id, record); err != nil {
		t.Fatal(err)
	}
	if held, _ := old.r.Held(); held != 0 || !stopped(agent) {
		t.Fatalf("old runner held %d, stopped=%v", held, stopped(agent))
	}
	if s := next.session(id); s.Conversation != fixtureConversation || s.TurnErrorCode != code || len(s.Background) != 0 || running(s) {
		t.Fatalf("adopted %q, status %q, error %q, background %v", s.Conversation, s.Status, s.TurnErrorCode, s.Background)
	}
	for frame := range agent.frames {
		if frame.Method == acp.MethodSessionPrompt {
			t.Fatal("replayed a prompt")
		}
	}
}

func TestBackgroundResultDuringDrain(t *testing.T) {
	for _, outcome := range []string{"owner", "owner before planner", "owner during tool", "refused owner", "cancel", "server loss", "silence", "tool", "another result"} {
		t.Run(outcome, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				old := newFixture(t, nil)
				defer old.close()
				id, agent := old.started(t, nil)
				old.stored(t)
				first := old.prompted(t, agent, id, "Run tests", "start", 0)
				agent.update(t, runs("test", "make test"))
				if outcome == "another result" || outcome == "owner during tool" {
					agent.update(t, runs("build", "make"))
				}
				agent.chunk(t, acp.UpdateAgentChunk, "Waiting for the tests.")
				agent.update(t, usageOf(100))
				time.Sleep(wakeQuiet)
				old.wantIdle(t, id, "waiting for results")
				agent.update(t, call(acp.UpdateToolCallUpdate, "test", acp.ToolCompleted))
				old.wantWorking(t, id, "test result", proto.TurnPhaseThinking)
				next := old.beside(t)
				defer next.close()
				if _, err := old.r.Release(id); !errors.Is(err, harness.ErrBusy) || stopped(agent) {
					t.Fatalf("released a pending result: %v", err)
				}

				reply := func() {
					agent.reply(t, first.ID, map[string]any{"stopReason": acp.StopEndTurn})
					synctest.Wait()
				}
				code := ""
				switch outcome {
				case "owner during tool":
					agent.update(t, runs("report", "make report"))
					agent.update(t, call(acp.UpdateToolCallUpdate, "build", acp.ToolCompleted))
					second := old.prompted(t, agent, id, "What passed?", "owner", 4)
					reply()
					idleFor(wakeSilence)
					if s := old.session(id); !s.ActiveApplied || s.TurnErrorCode != "" {
						t.Fatal("lost the applied input or timed out while the report was running")
					}
					agent.update(t, call(acp.UpdateToolCallUpdate, "report", acp.ToolCompleted))
					agent.reply(t, second.ID, map[string]any{"stopReason": acp.StopEndTurn})
					idleFor(wakeSilence)
					if s := old.session(id); s.TurnErrorCode != turnUnobserved || s.hasInput() {
						t.Errorf("after silence: status=%s fault=%q", s.Status, s.TurnErrorCode)
					}
					idleFor(wakeSilence + time.Second)
					if ends := old.host.of(proto.EventTurnEnded); len(ends) != 2 {
						t.Fatalf("turn ends = %s", ends)
					}
					code = turnUnobserved
				case "owner", "owner before planner":
					second := old.prompted(t, agent, id, "What passed?", "owner", 4)
					reply()
					if s := old.session(id); s.ActiveTurn == nil || s.ActiveTurn.ClientMessage != "owner" || s.WokeByTask || !s.ActiveApplied {
						t.Fatalf("owner input lost: %+v", s.ActiveTurn)
					}
					if outcome == "owner" {
						agent.chunk(t, acp.UpdateAgentChunk, "All tests passed.")
					}
					agent.reply(t, second.ID, map[string]any{"stopReason": acp.StopEndTurn})
					if outcome == "owner before planner" {
						old.wantWorking(t, id, "owner reply without a model step", proto.TurnPhaseThinking)
						agent.chunk(t, acp.UpdateAgentChunk, "All tests passed.")
						agent.update(t, usageOf(140))
						time.Sleep(wakeQuiet)
					}
					synctest.Wait()
					if ends := old.host.of(proto.EventTurnEnded); len(ends) != 2 {
						t.Fatalf("turn ends = %s", ends)
					}
				case "refused owner":
					send := old.call(t, "session.send", id, map[string]any{"text": "What passed?", "client_msg_id": "owner"})
					second := agent.expect(t, acp.MethodSessionPrompt)
					agent.chunk(t, acp.UpdateAgentChunk, "Tests passed.")
					agent.update(t, usageOf(140))
					agent.fail(t, second.ID, acp.CodeInternal, "the model is busy")
					if err := send.wait(t); err == nil {
						t.Fatal("refused input was reported applied")
					}
					old.wantWorking(t, id, "after refusal", proto.TurnPhaseThinking)
					reply()
				case "cancel":
					if err := old.call(t, "session.interrupt", id, nil).wait(t); err != nil {
						t.Fatal(err)
					}
					agent.expect(t, acp.MethodSessionCancel)
					reply()
				case "server loss":
					if err := agent.Stop(); err != nil {
						t.Fatal(err)
					}
					code = turnUnobserved
				case "silence":
					// Neither usage nor a repeated completion proves the result was read.
					time.Sleep(wakeSilence / 2)
					agent.update(t, usageOf(100))
					agent.update(t, call(acp.UpdateToolCallUpdate, "test", acp.ToolCompleted))
					idleFor(wakeSilence/2 - time.Second)
					old.wantWorking(t, id, "before the silence bound", proto.TurnPhaseThinking)
					time.Sleep(time.Second)
					code = turnUnobserved
				case "tool":
					agent.update(t, runs("report", "make report"))
					reply()
					old.wantWorking(t, id, "while a planner tool runs", proto.TurnPhaseExecuting)
					agent.update(t, call(acp.UpdateToolCallUpdate, "report", acp.ToolCompleted))
					agent.chunk(t, acp.UpdateThoughtChunk, "Done.")
					agent.update(t, usageOf(140))
					time.Sleep(wakeThinking)
				case "another result":
					agent.chunk(t, acp.UpdateAgentChunk, "Tests passed.")
					agent.update(t, usageOf(125))
					agent.update(t, call(acp.UpdateToolCallUpdate, "build", acp.ToolCompleted))
					reply()
					idleFor(wakeQuiet)
					old.wantWorking(t, id, "second result", proto.TurnPhaseThinking)
					agent.chunk(t, acp.UpdateAgentChunk, "Build passed.")
					agent.update(t, usageOf(150))
					time.Sleep(wakeQuiet)
				}
				s := old.wantIdle(t, id, outcome)
				if s.TurnErrorCode != code || code != "" && (s.TurnError == "" || s.TurnErrorKind != proto.TurnErrorTransient) {
					t.Fatalf("outcome %q: %s %s %q", outcome, s.TurnErrorCode, s.TurnErrorKind, s.TurnError)
				}
				moveAfterWake(t, old, next, id, agent, code)
			})
		})
	}
}

func TestPromptSettlementRespectsCommandOwnership(t *testing.T) {
	for _, order := range []string{"inherited during settlement", "inherited after settlement", "newer prompt"} {
		t.Run(order, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				var finish chan struct{}
				old := newFixture(t, func(cfg *RuntimeConfig) {
					cfg.ContextHistory = func(string) agy.ContextSnapshot {
						if finish != nil {
							<-finish
						}
						return agy.ContextSnapshot{}
					}
				})
				defer old.close()
				id, agent, first := released(t, old)
				old.stored(t)
				timerFires(t, agent)
				agent.update(t, runs("report", "make report"))
				owner := old.prompted(t, agent, id, "Check the report", "owner", 4)
				agent.reply(t, first.ID, map[string]any{"stopReason": acp.StopEndTurn})
				synctest.Wait()
				if order != "inherited after settlement" {
					finish = make(chan struct{})
				}
				agent.reply(t, owner.ID, map[string]any{"stopReason": acp.StopEndTurn})
				synctest.Wait()
				if order == "newer prompt" {
					latest := old.prompted(t, agent, id, "Check the build", "latest", 6)
					agent.update(t, runs("build", "make"))
					synctest.Wait()
					close(finish)
					synctest.Wait()
					if s := old.session(id); !s.ActiveApplied || len(s.Background) != 1 || s.Background[0].ID != "report" {
						t.Fatalf("new prompt applied=%v, background=%+v", s.ActiveApplied, s.Background)
					}
					agent.update(t, call(acp.UpdateToolCallUpdate, "build", acp.ToolCompleted))
					agent.reply(t, latest.ID, map[string]any{"stopReason": acp.StopEndTurn})
					old.wantIdle(t, id, "after the newer foreground call")
				}
				agent.update(t, call(acp.UpdateToolCallUpdate, "report", acp.ToolCompleted))
				synctest.Wait()
				if order == "inherited during settlement" {
					close(finish)
					synctest.Wait()
				}
				next := old.beside(t)
				defer next.close()
				if _, err := old.r.Release(id); !errors.Is(err, harness.ErrBusy) {
					t.Fatalf("released before the inherited result was consumed: %v", err)
				}
				old.wantWorking(t, id, "waiting for the planner", proto.TurnPhaseThinking)
				agent.chunk(t, acp.UpdateAgentChunk, "Report ready.")
				agent.update(t, usageOf(200))
				idleFor(wakeQuiet)
				old.wantIdle(t, id, "after the planner")
				moveAfterWake(t, old, next, id, agent, "")
			})
		})
	}
}

func TestOnlyThePromptHeldForThisWakeCanEndItsReply(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		old := newFixture(t, nil)
		defer old.close()
		id, agent, first := released(t, old)
		second := old.prompted(t, agent, id, "Build", "build", 3)
		agent.update(t, runs("build", "make"))
		agent.chunk(t, acp.UpdateAgentChunk, "Building.")
		agent.update(t, usageOf(200))
		time.Sleep(wakeQuiet)
		old.wantIdle(t, id, "while the build runs")
		agent.update(t, call(acp.UpdateToolCallUpdate, "build", acp.ToolCompleted))
		agent.chunk(t, acp.UpdateAgentChunk, "Built.")
		agent.reply(t, first.ID, map[string]any{"stopReason": acp.StopEndTurn})
		old.wantWorking(t, id, "after the earlier reply", proto.TurnPhaseResponding)
		agent.reply(t, second.ID, map[string]any{"stopReason": acp.StopEndTurn})
		old.wantIdle(t, id, "after the matching reply")
	})
}

func TestBackgroundResultCannotAcknowledgeUnappliedInput(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		old := newFixture(t, nil)
		defer old.close()
		id, agent := old.started(t, nil)
		first := old.prompted(t, agent, id, "Build", "start", 0)
		agent.update(t, runs("build", "make"))
		agent.chunk(t, acp.UpdateAgentChunk, "Building.")
		agent.update(t, usageOf(100))
		time.Sleep(wakeQuiet)
		old.wantIdle(t, id, "during build")
		send := old.call(t, "session.send", id, map[string]any{"text": "What passed?", "client_msg_id": "owner"})
		second := agent.expect(t, acp.MethodSessionPrompt)
		agent.update(t, call(acp.UpdateToolCallUpdate, "build", acp.ToolCompleted))
		agent.fail(t, second.ID, acp.CodeInternal, "the model is busy")
		if err := send.wait(t); err == nil {
			t.Fatal("background result acknowledged a refused prompt")
		}
		old.wantWorking(t, id, "after refusal", proto.TurnPhaseThinking)
		agent.chunk(t, acp.UpdateAgentChunk, "Built.")
		agent.reply(t, first.ID, map[string]any{"stopReason": acp.StopEndTurn})
		old.wantIdle(t, id, "completed after refusal")
	})
}

func TestResultWithOnlyToolCallsHasBoundedHandoff(t *testing.T) {
	for _, timing := range []string{"input observed", "input awaiting observation"} {
		t.Run(timing, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				old := newFixture(t, nil)
				defer old.close()
				id, agent := old.started(t, nil)
				old.stored(t)
				var send pending
				if timing == "input observed" {
					old.prompted(t, agent, id, "Build", "start", 0)
				} else {
					send = old.call(t, "session.send", id, map[string]any{"text": "Build", "client_msg_id": "start"})
					agent.expect(t, acp.MethodSessionPrompt)
					synctest.Wait() // the input observer is waiting for its next tick
					old.writeStep(t, 0, "USER_INPUT")
				}
				agent.update(t, runs("slow", "make slow"))
				agent.update(t, runs("fast", "make fast"))
				agent.update(t, call(acp.UpdateToolCallUpdate, "fast", acp.ToolCompleted))
				agent.update(t, usageOf(99))
				synctest.Wait()
				if s := old.session(id); len(s.Background) != 1 || s.Background[0].ID != "slow" {
					t.Fatalf("background = %+v", s.Background)
				}
				agent.update(t, call(acp.UpdateToolCallUpdate, "slow", acp.ToolCompleted))
				synctest.Wait()
				if old.session(id).ActiveApplied != (timing == "input observed") {
					t.Fatal("unexpected input observation order")
				}
				next := old.beside(t)
				defer next.close()
				idleFor(wakeSilence - time.Second)
				if timing == "input awaiting observation" {
					if err := send.wait(t); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := old.r.Release(id); !errors.Is(err, harness.ErrBusy) || stopped(agent) {
					t.Fatalf("released before the result was consumed: %v", err)
				}
				idleFor(time.Second)
				if s := old.listed(t, id); s.Status != proto.StatusIdle || s.TurnErrorCode != turnUnobserved ||
					s.TurnErrorKind != proto.TurnErrorTransient || s.TurnError == "" {
					t.Errorf("at silence bound: status=%s fault=%q", s.Status, s.TurnErrorCode)
				}
				if old.session(id).hasInput() || len(old.host.of(proto.EventTurnEnded)) != 1 {
					t.Error("the stalled prompt did not end exactly once")
				}
				idleFor(wakeSilence + time.Second)
				old.r.settleQuietInputs()
				moveAfterWake(t, old, next, id, agent, turnUnobserved)
			})
		})
	}
}

func TestResultSilencePreservesNewerInput(t *testing.T) {
	for _, order := range []string{"input before result", "input after result", "input queued behind stalled prompt"} {
		t.Run(order, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				old := newFixture(t, nil)
				defer old.close()
				id, agent := old.started(t, nil)
				old.stored(t)
				first := old.prompted(t, agent, id, "Build", "start", 0)
				agent.update(t, runs("slow", "make slow"))
				if order == "input queued behind stalled prompt" {
					agent.update(t, runs("fast", "make fast"))
					agent.update(t, call(acp.UpdateToolCallUpdate, "fast", acp.ToolCompleted))
				} else {
					agent.chunk(t, acp.UpdateAgentChunk, "Building.")
				}
				agent.update(t, usageOf(99))
				idleFor(wakeQuiet)
				finish := func() {
					agent.update(t, call(acp.UpdateToolCallUpdate, "slow", acp.ToolCompleted))
					synctest.Wait()
				}
				if order != "input before result" {
					finish()
				}
				second := old.prompted(t, agent, id, "Check progress", "owner", 4)
				if order != "input queued behind stalled prompt" {
					agent.reply(t, first.ID, map[string]any{"stopReason": acp.StopEndTurn})
				}
				if order == "input before result" {
					finish()
				}
				next := old.beside(t)
				defer next.close()
				idleFor(wakeSilence + time.Second)
				if s := old.session(id); s.ActiveTurn == nil || s.ActiveTurn.ClientMessage != "owner" || !s.ActiveApplied {
					t.Fatalf("lost the owner's prompt: %+v", s.ActiveTurn)
				}
				if _, err := old.r.Release(id); !errors.Is(err, harness.ErrBusy) || stopped(agent) {
					t.Fatalf("released the owner's prompt: %v", err)
				}
				agent.chunk(t, acp.UpdateAgentChunk, "Checked.")
				agent.reply(t, second.ID, map[string]any{"stopReason": acp.StopEndTurn})
				old.wantIdle(t, id, "after owner reply")
				moveAfterWake(t, old, next, id, agent, "")
			})
		})
	}
}

func TestResultSilenceWaitsForForegroundTool(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		old := newFixture(t, nil)
		defer old.close()
		id, agent := old.started(t, nil)
		old.stored(t)
		old.prompted(t, agent, id, "Build", "start", 0)
		agent.update(t, runs("background", "make build"))
		agent.update(t, runs("foreground", "make check"))
		agent.update(t, call(acp.UpdateToolCallUpdate, "background", acp.ToolCompleted))
		synctest.Wait()
		next := old.beside(t)
		defer next.close()
		idleFor(wakeSilence)
		if s := old.session(id); s.ActiveTurn == nil || s.TurnErrorCode != "" || s.Facets.TurnPhase != proto.TurnPhaseExecuting {
			t.Errorf("while command runs: active=%v fault=%q phase=%s", s.hasInput(), s.TurnErrorCode, s.Facets.TurnPhase)
		}
		agent.update(t, call(acp.UpdateToolCallUpdate, "foreground", acp.ToolCompleted))
		// Output arriving separately does not put a finished call back in flight.
		agent.update(t, call(acp.UpdateToolCallUpdate, "background", "", map[string]any{"rawOutput": map[string]int{"exit_code": 0}}))
		idleFor(wakeSilence)
		old.wantIdle(t, id, "after the foreground tool and silence")
		moveAfterWake(t, old, next, id, agent, turnUnobserved)
	})
}
