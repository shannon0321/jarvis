package textfmt

import (
	"fmt"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// finalReply is the latest reply under head, joined as the callers join it.
func finalReply(head string, items []proto.Item, maxRunes int) string {
	blocks, _ := TranscriptFinalReplyBlocks(items, nil, maxRunes)
	return JoinTranscript(head, blocks)
}

func TestTranscriptFinalReplyBlocksKeepOnlyTheLatestReply(t *testing.T) {
	t.Parallel()
	items := []proto.Item{
		{Kind: proto.KindText, Role: "user", Text: "Please check build"},
		{Kind: proto.KindThinking, Text: "Thinking about the failure"},
		{Kind: proto.KindToolUse, ToolName: "run_command", ToolInput: []byte(`{"command":"go test"}`)},
		{Kind: proto.KindToolResult, IsError: true, Text: "command failed with exit 1"},
		{Kind: proto.KindText, Role: "assistant", Text: "Early status update"},
		{Kind: proto.KindToolUse, ToolName: "read_file", ToolInput: []byte(`{"path":"main.go"}`)},
		{Kind: proto.KindText, Role: "assistant", Text: "All checks now pass."},
		{Kind: proto.KindText, Role: "assistant", Narration: true, Text: "A later progress update"},
		{Kind: proto.KindNotice, Text: "Turn notice"},
	}
	blocks, _ := TranscriptFinalReplyBlocks(items, nil, PreviewMessageRunes)
	got := strings.Join(blocks, "")
	if got != "Agent: All checks now pass.\n\n" {
		t.Fatalf("unexpected final reply:\n%s", got)
	}
	if got := finalReply("Agent on box", append(items[:4:4], items[7:]...), PreviewMessageRunes); got != "Agent on box\n\n" {
		t.Fatalf("a read without a reply should keep only the heading: %q", got)
	}
}

func TestTranscriptFinalReplyKeepsTextBlocksFromTheSameMessage(t *testing.T) {
	t.Parallel()
	items := []proto.Item{
		{Kind: proto.KindText, Role: "assistant", Seq: 2, Text: "Older reply"},
		{Kind: proto.KindText, Role: "assistant", Seq: 3, Text: "Build passed."},
		{Kind: proto.KindToolResult, Seq: 3, IsError: true, Text: "Hidden error"},
		{Kind: proto.KindText, Role: "assistant", Seq: 3, Text: "The artifact is ready."},
	}
	got := finalReply("Agent on box", items, PreviewMessageRunes)
	if got != "Agent on box\n\nAgent: Build passed.\n\nAgent: The artifact is ready.\n\n" {
		t.Fatalf("unexpected reply: %q", got)
	}
}

// The whole reply is the one a list showed the first words of, in every shape a list shows them, and never a part of it
// or what its Agent said since.
func TestFinalReplyIsTheOneAListShowsTheStartOf(t *testing.T) {
	t.Parallel()
	long := "I need a decision:\n\n" + strings.Repeat("the old table has rows, ", 20) + "may I drop it?"
	say := func(seq int, text string) proto.Item {
		return proto.Item{ID: fmt.Sprintf("m%d-%d", seq, len(text)), Kind: proto.KindText, Role: "assistant", Seq: seq, Text: text}
	}
	items := []proto.Item{say(1, "Older reply"), say(3, "Build passed."), {Kind: proto.KindToolResult, Seq: 3, IsError: true, Text: "Hidden error"},
		say(3, long), {Kind: proto.KindText, Role: "user", Seq: 4, Text: "A build ended"}, say(5, "It ended, let me look at its log.")}
	const both = "Build passed.\n\nI need a decision:"
	for name, preview := range map[string]string{
		"the first block":               "Build passed.",
		"the last block, on one line":   "I need a decision: the old table has rows, the old…",
		"the last block, cut as it was": long[:120],
	} {
		if got, id := FinalReply(items, preview); !strings.HasPrefix(got, both) || !strings.HasSuffix(got, "may I drop it?") || id != items[1].ID {
			t.Errorf("%s: %q from %q", name, got, id)
		}
	}
	if got, id := FinalReply(items, ""); got != "It ended, let me look at its log." || id != items[5].ID {
		t.Errorf("a list that shows no words: the newest reply, not %q from %q", got, id)
	}
	if got, id := FinalReply(items, "Words that nobody said…"); got != "" || id != "" {
		t.Errorf("taken for another reply: %q from %q", got, id)
	}
	if got, id := FinalReply(nil, "Words that nobody can read again."); got != "Words that nobody can read again." || id != "" {
		t.Errorf("a list that shows all of it: %q from %q", got, id)
	}
	items[3].FullSize = 90_000
	if got, id := FinalReply(items, "Build passed."); got != "" || id != items[1].ID {
		t.Errorf("a reply its page cut counts as whole, or its place is lost: %q from %q", got, id)
	}
	if got, _ := FinalReply([]proto.Item{say(1, "It stops at the byte \x00 here.")}, "It stops…"); got != "It stops at the byte  here." {
		t.Errorf("a control character that no message can carry: %q", got)
	}
}

func TestTranscriptBlocksCutMessagesOnlyUnderAPreviewCap(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("界", PreviewMessageRunes+500) + "TAIL"
	items := []proto.Item{{Kind: proto.KindText, Role: "assistant", Text: long}}
	preview, cut := TranscriptFinalReplyBlocks(items, nil, PreviewMessageRunes)
	if cut != 1 || strings.Contains(preview[0], "TAIL") {
		t.Fatalf("a preview kept the whole message (cut=%d)", cut)
	}
	whole, cut := TranscriptBlocks(items, nil, 0)
	if cut != 0 || !strings.Contains(whole[0], long) {
		t.Fatalf("maxRunes=0 cut the message (cut=%d)", cut)
	}
	if got := finalReply("head", items, 0); !strings.HasSuffix(got, "TAIL\n\n") {
		t.Fatalf("a full final reply lost its end: %q", got[len(got)-40:])
	}
}

func TestJoinTranscriptKeepsTheNewestBytesWithinItsBudget(t *testing.T) {
	t.Parallel()
	got := JoinTranscript("head", []string{strings.Repeat("a", TranscriptMaxBytes), "NEWEST"})
	if !strings.HasPrefix(got, "…(earlier part cut)\n") || !strings.HasSuffix(got, "NEWEST") || len(got) > TranscriptMaxBytes+len("…(earlier part cut)\n") {
		t.Fatalf("unexpected join: len=%d", len(got))
	}
}
