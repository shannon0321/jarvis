package agyruntime

import (
	"testing"
	"testing/synctest"

	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The session is at a tool from the first call of a model step to the end of its last one. The order of the updates is
// that of agy 1.6.4: a step's usage, then each call under way, waiting to be allowed, under way again, and over.
func TestThePhaseIsAtAToolUntilTheLastCallOfAStepIsOver(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent := f.started(t, nil)
		prompt := f.prompted(t, agent, id, "Check the build", "message-1", 0)
		call := func(kind, call, status string) func() {
			return func() {
				update := map[string]any{"sessionUpdate": kind, "toolCallId": call, "name": "run_command"}
				if status != "" {
					update["status"] = status
				}
				agent.update(t, update)
			}
		}
		usage := func() { agent.update(t, map[string]any{"sessionUpdate": acp.UpdateUsage, "used": 100, "size": 1000}) }
		thinks := func() { agent.chunk(t, acp.UpdateThoughtChunk, "Weighing it.") }
		const declared, updated = acp.UpdateToolCall, acp.UpdateToolCallUpdate
		steps := []struct {
			what  string
			do    func()
			phase string
		}{
			{"it reasons", thinks, proto.TurnPhaseThinking},
			{"the step's usage", usage, proto.TurnPhaseThinking},
			{"a call", call(declared, "one", acp.ToolInProgress), proto.TurnPhaseExecuting},
			{"which waits to be allowed", call(updated, "one", acp.ToolPending), proto.TurnPhaseExecuting},
			{"and runs", call(updated, "one", acp.ToolInProgress), proto.TurnPhaseExecuting},
			{"it is over", call(updated, "one", acp.ToolCompleted), proto.TurnPhaseThinking},
			{"its output comes late", call(updated, "one", ""), proto.TurnPhaseThinking},

			{"usage", usage, proto.TurnPhaseThinking},
			{"the first of two at once", call(declared, "short", acp.ToolInProgress), proto.TurnPhaseExecuting},
			{"the second", call(declared, "long", acp.ToolInProgress), proto.TurnPhaseExecuting},
			{"the first is over", call(updated, "short", acp.ToolCompleted), proto.TurnPhaseExecuting},
			{"the second failed", call(updated, "long", acp.ToolFailed), proto.TurnPhaseThinking},

			{"usage", usage, proto.TurnPhaseThinking},
			{"a call whose end never comes", call(declared, "left", acp.ToolInProgress), proto.TurnPhaseExecuting},
			{"it reasons on", thinks, proto.TurnPhaseThinking},
			{"usage", usage, proto.TurnPhaseThinking},
			{"the next step's call", call(declared, "next", acp.ToolInProgress), proto.TurnPhaseExecuting},
			{"it is over, and the one left behind holds nothing", call(updated, "next", acp.ToolCompleted), proto.TurnPhaseThinking},
			{"it writes", func() { agent.chunk(t, acp.UpdateAgentChunk, "Built.") }, proto.TurnPhaseResponding},
		}
		for _, step := range steps {
			step.do()
			synctest.Wait()
			if s := f.session(id); s.Facets == nil || s.Facets.TurnPhase != step.phase || s.Status != proto.StatusWorking {
				t.Fatalf("%s: phase %+v, status %s, want %s", step.what, s.Facets, s.Status, step.phase)
			}
		}
		agent.reply(t, prompt.ID, map[string]any{"stopReason": acp.StopEndTurn, "usage": map[string]int{"totalTokens": 3}})
		synctest.Wait()
		if s := f.session(id); s.Status != proto.StatusIdle || s.Facets.TurnPhase != "" {
			t.Fatalf("after the turn: phase %q, status %s", s.Facets.TurnPhase, s.Status)
		}
	})
}

// A turn stopped inside a call leaves no phase behind, and none of its calls counts for the next turn.
func TestAStoppedTurnLeavesNoPhase(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent := f.started(t, nil)
		first := f.prompted(t, agent, id, "Build", "message-1", 0)
		agent.update(t, map[string]any{"sessionUpdate": acp.UpdateToolCall, "toolCallId": "build", "name": "run_command", "status": acp.ToolInProgress})
		synctest.Wait()
		if s := f.session(id); s.Facets.TurnPhase != proto.TurnPhaseExecuting {
			t.Fatalf("while it runs: %q", s.Facets.TurnPhase)
		}
		stop := f.call(t, "session.interrupt", id, nil)
		agent.expect(t, acp.MethodSessionCancel)
		agent.reply(t, first.ID, map[string]any{"stopReason": acp.StopCancelled})
		if err := stop.wait(t); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if s := f.session(id); s.Status != proto.StatusIdle || s.Facets.TurnPhase != "" {
			t.Fatalf("after the stop: phase %q, status %s", s.Facets.TurnPhase, s.Status)
		}
		second := f.prompted(t, agent, id, "Look", "message-2", 2)
		agent.update(t, map[string]any{"sessionUpdate": acp.UpdateToolCall, "toolCallId": "look", "name": "view_file", "status": acp.ToolInProgress})
		agent.update(t, map[string]any{"sessionUpdate": acp.UpdateToolCallUpdate, "toolCallId": "look", "status": acp.ToolCompleted})
		synctest.Wait()
		if s := f.session(id); s.Facets.TurnPhase != proto.TurnPhaseThinking {
			t.Fatalf("in the next turn: %q", s.Facets.TurnPhase)
		}
		agent.reply(t, second.ID, map[string]any{"stopReason": acp.StopEndTurn, "usage": map[string]int{"totalTokens": 3}})
		synctest.Wait()
	})
}
