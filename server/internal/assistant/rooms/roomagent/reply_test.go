package roomagent

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestRoomAnswerBindsOneFinalTextToItsInput(t *testing.T) {
	t.Parallel()
	id := "room:room_x:line_000000000000000000000001"
	for _, cli := range []string{"codex", "agy", "claude"} {
		source := RoomSource("Example", id)
		input := proto.Item{Kind: proto.KindText, Role: "user", Source: source, Text: "call"}
		if cli == "agy" {
			input.Text = prompts.MessageSourceText(input.Text, source)
			input.ClientMsgID = "segment-once:" + id
			input.Source = nil
		}
		events := []proto.Item{
			input,
			{Role: "assistant", Kind: proto.KindText, Text: "private progress"},
			{Role: "assistant", Kind: proto.KindToolUse},
			{Role: "assistant", Kind: proto.KindText, Text: "@Kira internal progress", Narration: true},
			{Role: "assistant", Kind: proto.KindText, Text: "At noon."},
			{Role: "user", Kind: proto.KindText, Text: "private request"},
			{Role: "assistant", Kind: proto.KindText, Text: "private answer"},
		}
		if got, ok := finalText(events, id); !ok || got != "At noon." {
			t.Errorf("%s: %q %v", cli, got, ok)
		}
		if got, ok := finalText(events[:4], id); !ok || got != "" {
			t.Errorf("%s exposed a step: %q %v", cli, got, ok)
		}
		if _, ok := finalText(events, "room:room_x:line_000000000000000000000002"); ok {
			t.Error("another turn was accepted")
		}
		events[0] = proto.Item{Role: "user", Kind: proto.KindText, Source: RoomSource("Example", "room:room_x:1-2")}
		if _, ok := finalText(events, id); ok {
			t.Error("admitted a legacy private answer")
		}
	}
}
