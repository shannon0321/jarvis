package claude

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

func TestPlanResultsAgreeAcrossRuntimeAndClaudeDesktopHistory(t *testing.T) {
	t.Parallel()
	fixtureBytes, err := os.ReadFile("../../../../../spec/fixtures/claude-plan/transcript.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSpace(fixtureBytes), []byte("\n"))
	f := connect(t)
	take(t, f.ctx, f.hello)
	p := f.start(t, "Check the example", nil)
	p.emit(t, `{"type":"system","subtype":"init"}`)
	var m = transcript.Meta{ClaudeReader: Reader{}}
	m.TrackTurnState()
	var historical []proto.Item
	for i, line := range lines {
		desktop := append([]byte(`{"entrypoint":"claude-desktop",`), line[1:]...)
		historical = append(historical, transcript.ParseLine(i+1, desktop, &m)...)
		runtime := bytes.Replace(line, []byte(`"toolUseResult":`), []byte(`"tool_use_result":`), 1)
		p.emit(t, string(runtime))
	}
	p.emit(t, `{"type":"result","subtype":"success"}`)
	f.next(t, "runtime.sessions", has(`"status":"idle"`))
	var live page
	f.call(t, "session.items", map[string]any{"session_id": sid}, &live)

	updates := func(items []proto.Item) map[string]string {
		m := make(map[string]string)
		for _, it := range items {
			if it.Facets != nil && it.Facets.Plan != nil {
				data, err := json.Marshal(it.Facets.Plan)
				if err != nil {
					t.Fatal(err)
				}
				m[it.ToolUseID] = string(data)
			}
		}
		return m
	}
	want := updates(transcript.FoldWork(historical))
	got := updates(live.Items)
	if len(want) != 7 || len(got) != len(want) {
		t.Fatalf("history updates: %v, runtime updates: %v", want, got)
	}
	for id, data := range want {
		if got[id] != data {
			t.Errorf("plan at %s: history=%s runtime=%s", id, data, got[id])
		}
	}
	beforeTodo := slices.DeleteFunc(slices.Clone(live.Items), func(it proto.Item) bool { return it.ToolUseID == "example-todos" })
	plan := turnmodel.Reduce(beforeTodo).Plan
	if plan == nil || plan.Done != 1 || plan.Total != 2 || plan.Current != "Updating the example" {
		t.Fatalf("incremental plan: %+v", plan)
	}
	if got["example-todos"] == "" || got["example-denied"] != "" {
		t.Fatalf("TodoWrite or denied update was misread: %v", got)
	}
}
