package node

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// usageLine is an assistant reply of a Claude Code transcript with the given usage.
func usageLine(t *testing.T, id string, input int, sidechain bool, text string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"type": "assistant", "isSidechain": sidechain, "uuid": id,
		"message": map[string]any{"id": "msg_" + id, "role": "assistant", "model": "claude-opus-5-5",
			"content": []map[string]any{{"type": "text", "text": text}},
			"usage": map[string]any{"input_tokens": input, "cache_creation_input_tokens": 0, "cache_read_input_tokens": 0, "output_tokens": 25,
				"iterations": []map[string]any{{"input_tokens": input}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(b) + "\n"
}

// A transcript the way a gateway left it (#3300): zeros on the turn's replies, the turn's sum on the last one, then
// Claude Code's own refusals (synthetic, usage 0).
func gatewayTranscript(t *testing.T) string {
	user := `{"type":"user","message":{"role":"user","content":"整理一下这周的事"}}` + "\n"
	refusal := `{"type":"assistant","isApiErrorMessage":true,"message":{"model":"<synthetic>","role":"assistant","usage":{"input_tokens":0,"output_tokens":0},"content":[{"type":"text","text":"Prompt is too long · automatic compaction failed: no assistant message in summarization response"}]}}` + "\n"
	return user +
		usageLine(t, "a1", 0, false, "先查一下") +
		usageLine(t, "s1", 1_706_464, true, "a subagent's own") + // not the conversation's context: left alone
		usageLine(t, "a2", 1_706_464, false, `quoted: \"input_tokens\": 9999999`) +
		user + refusal
}

// A turn that ended fine with an impossible number: repaired and the process let go, so the next message does not
// compact for nothing; with background tasks running in it, the process stays.
func TestCheckTurnUsageAfterAFinishedTurn(t *testing.T) {
	n := assistantNode(t)
	const id = "11111111-2222-3333-4444-000000000003"
	path := filepath.Join(t.TempDir(), id+".jsonl")
	n.paths[id] = path

	for _, tasks := range [][]string{nil, {"tail -f deploy.log"}} {
		_ = os.WriteFile(path, []byte(usageLine(t, "a1", 1_176_124, false, "done")), 0o600)
		exited := make(chan struct{})
		close(exited)
		p := &assistantProc{id: id, agent: "claude", exited: exited, stdin: nopCloser{io.Discard}, cmd: &exec.Cmd{}}
		p.inventory.Report(tasks)
		n.procs[id] = p
		n.checkTurnUsage(p)
		if b, _ := os.ReadFile(path); bytes.Contains(b, []byte("1176124")) {
			t.Errorf("tasks %v: not repaired", tasks)
		}
		if _, running := n.procs[id]; running != (tasks != nil) {
			t.Errorf("tasks %v: running %v", tasks, running)
		}
	}
}

// A message sent while the check ran is being answered: its process is not killed under it.
func TestCheckTurnUsageLeavesABusyProcess(t *testing.T) {
	n := assistantNode(t)
	const id = "11111111-2222-3333-4444-000000000004"
	path := filepath.Join(t.TempDir(), id+".jsonl")
	_ = os.WriteFile(path, []byte(gatewayTranscript(t)), 0o600)
	n.paths[id] = path

	p := &assistantProc{id: id, agent: "claude", exited: make(chan struct{}), stdin: nopCloser{io.Discard}, cmd: &exec.Cmd{}, busy: true}
	n.procs[id] = p
	n.checkTurnUsage(p)
	if _, running := n.procs[id]; !running {
		t.Error("the busy process was let go")
	}
	if b, _ := os.ReadFile(path); bytes.Count(b, []byte("1706464")) != 2 { // the subagent's line keeps its own
		t.Error("not repaired")
	}
}

// The message sent again shows no bubble in the apps: it is only a <persona-context> block.
func TestUsageRetryShowsNoBubble(t *testing.T) {
	line, _ := json.Marshal(map[string]any{"type": "user", "uuid": "u1",
		"message": map[string]any{"role": "user", "content": []map[string]any{{"type": "text", "text": "<persona-context>\n(Persona: the message above did not reach the model just now. The model gateway reported an impossible token usage for the previous turn, so Claude Code wrongly thought the context was too long and replied \"Prompt is too long\"; Persona has corrected that usage. Just go on and answer the message above, and do not mention this.)\n</persona-context>"}}}})
	var meta transcript.Meta
	if items := transcript.ParseLine(1, line, &meta); len(items) != 0 {
		t.Errorf("items %+v", items)
	}
}

type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }
