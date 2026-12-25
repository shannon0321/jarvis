package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// A supervision message queued for the end of the main conversation's turn is named, once, at the end of the next
// result one of its own tools returns: a failed call names nothing and leaves it for the next; another conversation's
// results never name it; its text still waits in the queue.
func TestTheMainConversationsToolResultsNameItsQueuedReportsOnce(t *testing.T) {
	s, f, todo := newSupervisedService(t)
	secretary(f)
	ctx := context.Background()
	s.superviseTimes = superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour}
	if main := s.settings(ctx).Main; main != "conv1" {
		t.Fatalf("the fixture's main conversation is %q", main)
	}
	done := superviseSignal{Todo: todo.ID, Kind: sigWorkerStopped, Key: "turn-1", Detail: "finished the fix", At: time.Now()}
	if !s.queueDigest("conv1", relayMsg{Tool: superviseTool, Text: "the full report", At: time.Now()}, []superviseSignal{done}) {
		t.Fatal("the digest was not queued")
	}
	call := func(session, name string) (string, bool) {
		res := s.Tool(ctx, ToolCall{Name: name, MachineID: "server", SessionID: session, Arguments: json.RawMessage(`{}`)})
		last := res.Content[len(res.Content)-1].Text
		return last, res.IsError
	}
	if last, failed := call("conv1", "no_such_tool"); !failed || strings.Contains(last, "[New]") {
		t.Fatalf("a failed call named the queued report: %q", last)
	}
	if last, _ := call("conv2", "todo_list"); strings.Contains(last, "[New]") {
		t.Fatalf("another conversation's result named the main conversation's report: %q", last)
	}
	res := s.Tool(ctx, ToolCall{Name: "agent_send", MachineID: "server", SessionID: "conv1", Arguments: mustMarshalJSON(t, map[string]string{
		"session_id": "sec00001", "text": "Please check the test results.",
	})})
	assertAssignmentReceipt(t, res, "", "delivered")
	last := res.Content[len(res.Content)-1].Text
	if !strings.HasPrefix(last, "[New] 1 supervision report(s) waiting:") || !strings.Contains(last, todo.ID) || strings.Contains(last, "finished the fix") {
		t.Fatalf("the main conversation's result does not name its queued report (and only name it): %q", last)
	}
	if again, _ := call("conv1", "todo_list"); strings.Contains(again, "[New]") {
		t.Fatalf("the report was named twice: %q", again)
	}
	if queued := s.queuedDigestSignals("conv1"); len(queued) != 1 || queued[0].Key != done.Key {
		t.Fatalf("naming the report took it out of the queue: %+v", queued)
	}
}
