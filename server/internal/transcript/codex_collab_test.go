package transcript

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A coordinator's sleeps, its subagents' activity and its waits are work, not notices: they fold with the calls around
// them, so a chat that delegates shows its prompt, one folded row and its reply (#10436).
func TestCodexCollabItemsAreFoldableWork(t *testing.T) {
	f := NewFile(filepath.Join("testdata", "codex-collab.jsonl"))
	items, err := f.Refresh()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, it := range items {
		if it.Kind == proto.KindNotice && !strings.Contains(it.Text, "image.generate") {
			t.Fatalf("collab item left as a notice: %q", it.Text)
		}
		if it.Kind == proto.KindToolUse {
			names = append(names, it.ToolName)
		}
	}
	want := "subagent subagent sleep sleep subagent wait_agent subagent"
	if got := strings.Join(names, " "); got != want {
		t.Fatalf("tool calls\n got %s\nwant %s", got, want)
	}

	var started, sleep map[string]any
	for _, it := range items {
		switch it.ID {
		case "call_start_b#0":
			_ = json.Unmarshal(it.ToolInput, &started)
		case "call_sleep_2#0":
			_ = json.Unmarshal(it.ToolInput, &sleep)
		}
	}
	if started["name"] != "review_docs" || started["event"] != "started" || started["model"] != "example-model-mini" ||
		started["reasoning_effort"] != "low" || started["agent_thread_id"] != "00000000-0000-7000-8000-00000000000b" {
		t.Fatalf("subagent start input: %v", started)
	}
	if sleep["duration"] != "1m30s" || sleep["duration_ms"] != float64(90000) {
		t.Fatalf("sleep input: %v", sleep)
	}

	folded := FoldWork(items)
	var kinds []string
	for _, it := range folded {
		kinds = append(kinds, it.Role+":"+it.Kind)
	}
	if got := strings.Join(kinds, " "); got != "user:text assistant:fold system:notice assistant:text system:turn_duration" {
		t.Fatalf("folded page: %s", got)
	}
	if fo := folded[1].Fold; fo.Tools != 7 || strings.Join(fo.ToolNames, " ") != "subagent sleep wait_agent" {
		t.Fatalf("fold: %+v", fo)
	}
}

func TestCodexCollabCallStatus(t *testing.T) {
	lines := []string{
		codexTestSession,
		codexTestItem(`{"type":"CollabAgentToolCall","id":"w1","tool":"wait","status":"failed","receiver_thread_ids":["t-1","t-2"],"receiver_agents":[],"agents_states":{"t-1":{"status":"running"}}}`),
		codexTestItem(`{"type":"Extension","kind":"clock.sleep","id":"s1"}`),
	}
	items, _ := codexParseAll(t, lines)
	if len(items) != 4 {
		t.Fatalf("items: %+v", items)
	}
	use, res := items[0], items[1]
	if use.ToolName != "wait_agent" || string(use.ToolInput) != `{"receiver_thread_ids":["t-1","t-2"]}` {
		t.Fatalf("wait call: %s %s", use.ToolName, use.ToolInput)
	}
	if !res.IsError || res.Outcome.Status != proto.OutcomeFailed || res.Text != `{"t-1":{"status":"running"}}` {
		t.Fatalf("wait result: %+v %+v", res, res.Outcome)
	}
	if items[2].ToolName != "sleep" || string(items[2].ToolInput) != `{}` {
		t.Fatalf("sleep without a duration: %s %s", items[2].ToolName, items[2].ToolInput)
	}
}

func TestSleepDuration(t *testing.T) {
	for ms, want := range map[int64]string{0: "0s", 1500: "1.5s", 25000: "25s", 120000: "2m", 90000: "1m30s", 3600000: "1h", 3660000: "1h1m"} {
		if got := sleepDuration(ms); got != want {
			t.Errorf("sleepDuration(%d) = %q, want %q", ms, got, want)
		}
	}
}

func TestCodexSpawnTaskNameConnectsNativeActivityWithInstruction(t *testing.T) {
	t.Parallel()
	raw := strings.Join([]string{
		`{"type":"response_item","payload":{"type":"function_call","name":"spawn_agent","call_id":"call-start","arguments":"{\"task_name\":\"/root/verify_release\",\"fork_context\":true,\"message\":\"Verify the release status.\"}"}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"SubAgentActivity","id":"native-start","kind":"started","agent_path":"/root/verify_release","agent_thread_id":"thread-child"}}}`,
		`{"type":"response_item","payload":{"type":"function_call_output","call_id":"call-start","output":"{\"task_name\":\"verify_release\"}"}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"SubAgentActivity","id":"native-end","kind":"completed","agent_path":"/root/verify_release","agent_thread_id":"thread-child"}}}`,
	}, "\n") + "\n"
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	f := NewFile(path)
	items, err := f.Refresh()
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 4 || items[1].Outcome == nil || items[1].Outcome.Status != proto.OutcomeBackground {
		t.Fatalf("launch reply must not finish the child: %+v", items)
	}
	var input map[string]string
	if err := json.Unmarshal(items[0].ToolInput, &input); err != nil || input["message"] != "Verify the release status." ||
		input["task_name"] != "verify_release" || input["agent_thread_id"] != "thread-child" {
		t.Fatalf("launch input not joined: %s (%v)", items[0].ToolInput, err)
	}
}

func TestCodexSpawnProjectionOmitsOpaqueInstructions(t *testing.T) {
	t.Parallel()
	opaque := "gAAAAAB" + strings.Repeat("a_", 60) + "="
	input, err := json.Marshal(map[string]string{"task_name": "/root/verify_release", "message": opaque})
	if err != nil {
		t.Fatal(err)
	}
	rollout := fmt.Sprintf(
		`{"type":"response_item","payload":{"type":"function_call","name":"spawn_agent","call_id":"call-start","arguments":%q}}`+"\n"+
			`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"SubAgentActivity","id":"native-start","kind":"started","agent_path":"/root/verify_release","agent_thread_id":"thread-child"}}}`+"\n", input)
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	if err := os.WriteFile(path, []byte(rollout), 0600); err != nil {
		t.Fatal(err)
	}
	items, err := NewFile(path).Refresh()
	if err != nil || len(items) != 2 {
		t.Fatalf("parse launch: %d items, %v", len(items), err)
	}
	var got map[string]string
	if err := json.Unmarshal(items[0].ToolInput, &got); err != nil || got["name"] != "verify_release" || got["agent_thread_id"] != "thread-child" {
		t.Fatalf("wrong display identity: %v (%v)", got, err)
	}
	if _, present := got["message"]; present {
		t.Fatal("opaque launch instruction entered the transcript presentation")
	}
}
