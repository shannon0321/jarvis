package transcript

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestObserveNamingMetadataCapturesCodexFirstUserOnce(t *testing.T) {
	t.Parallel()
	var m Meta
	m.ObserveNamingMetadata([]byte(`{"timestamp":"2026-01-01T00:00:01Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","id":"u1","content":[{"type":"text","text":"First opening question"}]}}}` + "\n"))
	m.ObserveNamingMetadata([]byte(`{"timestamp":"2026-01-01T00:00:02Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","id":"u2","content":[{"type":"text","text":"Follow-up question"}]}}}` + "\n"))
	if m.FirstUser != "First opening question" {
		t.Fatalf("FirstUser = %q, want first opening question", m.FirstUser)
	}
}

func TestParseLinePreservesFirstUserTextPastLargeContextBlocks(t *testing.T) {
	t.Parallel()
	const userText = "Check why the quota summary card omits recent entries."
	raw := `<persona-context kind="context" title="Quota dashboard">` + "\n" +
		strings.Repeat("Context line from referenced thread.\n", 900) +
		"</persona-context>\n\n" + userText
	encoded, _ := json.Marshal(raw)
	var m Meta
	ParseLine(1, []byte(`{"timestamp":"2026-01-01T00:00:01Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","id":"u1","content":[{"type":"text","text":`+string(encoded)+`}]}}}`), &m)
	if got := Title(m.FirstUser); got != userText {
		t.Fatalf("Title(FirstUser) = %q, want %q", got, userText)
	}
}
