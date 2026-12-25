package transcripttail

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestReadHeadFindsCodexFirstUserPastLargePreambleAndInlineImage(t *testing.T) {
	t.Parallel()
	const prompt = "Review the deployment checklist and verify every migration script before rollout."
	var buf bytes.Buffer
	buf.WriteString(`{"timestamp":"2026-01-01T00:00:00Z","type":"session_meta","payload":{"cwd":"/work/example","cli_version":"0.171.0","originator":"codex-tui"}}` + "\n")
	// Simulate large developer instructions and an inline base64 image payload exceeding 256 KiB.
	buf.WriteString(`{"timestamp":"2026-01-01T00:00:01Z","type":"response_item","payload":{"type":"message","role":"developer","content":[{"type":"input_text","text":"` + strings.Repeat("d", 200<<10) + `"}]}}` + "\n")
	buf.WriteString(`{"timestamp":"2026-01-01T00:00:02Z","type":"turn_context","payload":{"cwd":"/work/example","model":"gpt-6","effort":"medium"}}` + "\n")
	buf.WriteString(`{"timestamp":"2026-01-01T00:00:03Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_image","image_url":"data:image/jpeg;base64,` + strings.Repeat("A", 320<<10) + `"}]}}` + "\n")
	msg, _ := json.Marshal(prompt)
	buf.WriteString(`{"timestamp":"2026-01-01T00:00:04Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","id":"u1","content":[{"type":"local_image","path":"/work/shot.jpg"},{"type":"text","text":` + string(msg) + `}]}}}` + "\n")

	head, start := ReadHead(bytes.NewReader(buf.Bytes()))
	if !head.Codex || start != "/work/example" || head.Cwd != "/work/example" || head.Model != "gpt-6" {
		t.Fatalf("head metadata = %+v start=%q", head, start)
	}
	if !strings.HasPrefix(head.FirstUser, prompt) {
		t.Fatalf("FirstUser = %q, want prefix %q", head.FirstUser, prompt)
	}
}

func TestReadHeadStopsOnOversizedNonCodexOpeningPrompt(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	buf.WriteString(`{"type":"user","uuid":"u1","timestamp":"2026-01-01T00:00:00Z","cwd":"/work/start","message":{"role":"user","content":"` + strings.Repeat("x", 300<<10) + `"}}` + "\n")
	buf.WriteString(`{"type":"user","uuid":"u2","timestamp":"2026-01-01T00:00:01Z","cwd":"/work/later","message":{"role":"user","content":"follow up"}}` + "\n")
	head, start := ReadHead(bytes.NewReader(buf.Bytes()))
	if start != "" || head.Cwd != "" || head.FirstUser != "" {
		t.Fatalf("oversized non-Codex opening prompt leaked later line: start=%q head=%+v", start, head)
	}
}
