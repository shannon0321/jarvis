package agyruntime

import (
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func liveDeltas(t *testing.T, f *fixture) []proto.SessionTextDelta {
	t.Helper()
	var out []proto.SessionTextDelta
	for _, raw := range f.host.of("session.delta") {
		out = append(out, decode[proto.SessionTextDelta](t, raw))
	}
	return out
}

// The sequence the CLI streamed for a reply that cites a file, asks the owner
// a question and goes on after the answer: the words before the tool call are
// exported with that model step and must not stay the live reply meanwhile.
func TestAReplySegmentLeavesTheLiveStreamWhenItsToolCallStarts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent := f.started(t, nil)
		prompt := f.prompted(t, agent, id, "Report the results", "message-1", 0)
		before := "## Results\n\n- Read [note.txt](file:///tmp/work/note.txt) for the audit.\n\nPlease decide the two items below:"
		agent.chunk(t, acp.UpdateAgentChunk, before[:40])
		agent.chunk(t, acp.UpdateAgentChunk, before[40:])
		agent.update(t, map[string]any{"sessionUpdate": acp.UpdateUsage, "used": 9800, "size": 1048576})
		agent.update(t, map[string]any{"sessionUpdate": acp.UpdateToolCall, "toolCallId": "call_ask", "title": "ask_question", "status": acp.ToolInProgress})
		synctest.Wait()
		time.Sleep(25 * time.Second)
		agent.update(t, map[string]any{"sessionUpdate": acp.UpdateToolCallUpdate, "toolCallId": "call_ask", "status": acp.ToolCompleted})
		agent.chunk(t, acp.UpdateThoughtChunk, "The owner answered.")
		after := "Both items are confirmed."
		agent.chunk(t, acp.UpdateAgentChunk, after)
		agent.update(t, map[string]any{"sessionUpdate": acp.UpdateUsage, "used": 10027, "size": 1048576})
		agent.reply(t, prompt.ID, map[string]any{"stopReason": acp.StopEndTurn, "usage": map[string]int{"totalTokens": 20000}})
		synctest.Wait()

		deltas := liveDeltas(t, f)
		var texts []string
		var revs []uint32
		for _, d := range deltas {
			if d.Turn != 1 || d.InputSeq != 1 {
				t.Fatalf("delta outside its turn: %+v", d)
			}
			texts, revs = append(texts, d.Text), append(revs, d.Rev)
		}
		want := []string{before[:40], before, "", after, "", ""}
		if !slices.Equal(texts, want) {
			t.Fatalf("live reply = %q, want %q", texts, want)
		}
		for i := 1; i < len(revs); i++ {
			if revs[i] <= revs[i-1] {
				t.Fatalf("revisions %v are not strictly increasing", revs)
			}
		}
		for _, d := range deltas[3:] {
			if strings.Contains(d.Text, "Please decide") {
				t.Fatalf("the words before the tool call came back after it: %q", d.Text)
			}
		}
		if ended := f.host.of(proto.EventTurnEnded); len(ended) != 1 {
			t.Fatalf("turn ended = %s", ended)
		}
	})
}

// Every boundary that ends a segment retires it once; a segment that was never
// published, or one already retired, sends nothing more.
func TestEachSegmentBoundaryRetiresThePublishedSegmentOnce(t *testing.T) {
	boundaries := map[string]func(*testing.T, *fakeAgent){
		acp.UpdateThoughtChunk: func(t *testing.T, a *fakeAgent) { a.chunk(t, acp.UpdateThoughtChunk, "Weighing the answer.") },
		acp.UpdateToolCall: func(t *testing.T, a *fakeAgent) {
			a.update(t, map[string]any{"sessionUpdate": acp.UpdateToolCall, "toolCallId": "call_read", "status": acp.ToolPending})
		},
		acp.UpdateToolCallUpdate: func(t *testing.T, a *fakeAgent) {
			a.update(t, map[string]any{"sessionUpdate": acp.UpdateToolCallUpdate, "toolCallId": "call_read", "status": acp.ToolInProgress})
		},
		acp.UpdateUsage: func(t *testing.T, a *fakeAgent) {
			a.update(t, map[string]any{"sessionUpdate": acp.UpdateUsage, "used": 100, "size": 1000})
		},
	}
	for name, boundary := range boundaries {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t, nil)
				defer f.close()
				id, agent := f.started(t, nil)
				prompt := f.prompted(t, agent, id, "Inspect the build", "message-1", 0)
				boundary(t, agent) // nothing written yet: nothing to retire
				agent.chunk(t, acp.UpdateAgentChunk, "Checking the build.")
				boundary(t, agent)
				boundary(t, agent) // already closed
				synctest.Wait()
				deltas := liveDeltas(t, f)
				if len(deltas) != 2 || deltas[0].Text != "Checking the build." || deltas[1].Text != "" || deltas[1].Rev <= deltas[0].Rev {
					t.Fatalf("live reply = %+v", deltas)
				}
				agent.reply(t, prompt.ID, map[string]any{"stopReason": acp.StopEndTurn, "usage": map[string]int{"totalTokens": 100}})
				synctest.Wait()
			})
		})
	}
}

func TestStreamKeepsGeneratedInputOutOfTheReply(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent := f.started(t, nil)
		prompt := f.prompted(t, agent, id, "Send it", "message-1", 0)
		agent.chunk(t, acp.UpdateAgentChunk, "Sent.")
		agent.chunk(t, acp.UpdateAgentChunk, "\n\nuser\n<USER_RE")
		agent.chunk(t, acp.UpdateAgentChunk, "QUEST>\nSupervision: a task needs you")
		agent.chunk(t, acp.UpdateAgentChunk, "\n</USER_REQUEST>\n<ADDITIONAL_METADATA>clock")
		synctest.Wait()
		deltas := liveDeltas(t, f)
		if len(deltas) == 0 {
			t.Fatal("no public reply")
		}
		for _, d := range deltas {
			if d.Text != "Sent." || d.InputSeq != 1 {
				t.Fatalf("unexpected reply: %+v", d)
			}
		}
		agent.reply(t, prompt.ID, map[string]any{"stopReason": acp.StopEndTurn})
		synctest.Wait()
	})
}
