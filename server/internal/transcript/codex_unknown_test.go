package transcript

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestCodexUnknownItemsAreNotUserInputOrProof(t *testing.T) {
	line := `{"timestamp":"2026-11-01T00:00:00Z","type":"event_msg","payload":{"type":"item_completed","item":{"id":"unknown-1","type":"UnknownVerification","proof":"synthetic-proof"}}}`
	path := filepath.Join(t.TempDir(), "rollout-synthetic.jsonl")
	if err := os.WriteFile(path, []byte(line+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	f := NewFile(path)
	items, err := f.Refresh()
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Role != "system" || items[0].Kind != proto.KindNotice || strings.Contains(items[0].Text, "synthetic-proof") {
		t.Fatalf("unknown event boundary: %+v", items)
	}
}

func TestCodexRolloutSkipsSafetyBufferingMetadata(t *testing.T) {
	t.Parallel()
	meta := &Meta{Codex: true}
	lines := []string{
		`{"timestamp":"2026-01-01T00:00:01Z","type":"event_msg","payload":{"type":"task_started","turn_id":"turn"}}`,
		`{"timestamp":"2026-01-01T00:00:02Z","type":"event_msg","payload":{"type":"model_safety_buffering_updated","turn_id":"turn","show_buffering_ui":true}}`,
		`{"method":"model/safetyBuffering/updated","params":{"threadId":"thread","turnId":"turn","showBufferingUi":false}}`,
	}
	for i, line := range lines {
		if items := ParseLine(i+1, []byte(line), meta); len(items) != 0 || !meta.TurnOpen {
			t.Fatalf("status metadata changed the transcript: items=%+v, open=%t", items, meta.TurnOpen)
		}
	}
	message := `{"timestamp":"2026-01-01T00:00:03Z","type":"event_msg","payload":{"type":"item_completed","turn_id":"turn","item":{"type":"AgentMessage","id":"answer","content":[{"type":"Text","text":"Output resumed"}]}}}`
	if items := ParseLine(4, []byte(message), meta); len(items) != 1 || items[0].Text != "Output resumed" {
		t.Fatalf("output after buffering was lost: %+v", items)
	}
}
