package textfmt

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/sdk/go/wire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Transcript formatting modes for agent_read.
const (
	ModeDefault    = "default"
	ModeFinalReply = "final_reply"
)

// PreviewMessageRunes is how much of one message a transcript preview keeps. A full read keeps whole messages, cut
// only by TranscriptMaxBytes.
const PreviewMessageRunes = 4000

// TranscriptMaxBytes is the most a transcript returns: its newest part, cut at a rune boundary.
const TranscriptMaxBytes = 40000

// Transcript is a conversation's recent items for a model to read (agent_read): the
// messages, tool calls in one line each, failed results, cut to at most the last TranscriptMaxBytes at a rune
// boundary. maxRunes caps each message (0: whole messages). linkToItem optionally supplies a link beside each message.
func Transcript(head string, items []proto.Item, linkToItem func(string) string, maxRunes int) string {
	blocks, _ := TranscriptBlocks(items, linkToItem, maxRunes)
	return JoinTranscript(head, blocks)
}

// JoinTranscript is head and blocks, keeping the newest TranscriptMaxBytes.
func JoinTranscript(head string, blocks []string) string {
	out := head + "\n\n" + strings.Join(blocks, "")
	if len(out) > TranscriptMaxBytes {
		start := len(out) - TranscriptMaxBytes
		for start < len(out) && !utf8.RuneStart(out[start]) {
			start++
		}
		out = "…(earlier part cut)\n" + out[start:]
	}
	return out
}

// formatTextBlock is one message, cut to maxRunes (0: whole); cut reports whether it was.
func formatTextBlock(it proto.Item, linkToItem func(string) string, maxRunes int) (block string, cut bool) {
	who := "Agent"
	if it.Role == "user" {
		who = "User"
		if it.From != "" {
			who = "Message from " + it.From
		}
	}
	if linkToItem != nil {
		if l := linkToItem(it.ID); l != "" {
			who += " (" + l + ")"
		}
	}
	text := it.Text
	if it.Role == "assistant" {
		text = wire.AssistantCardText(text)
	}
	if maxRunes > 0 {
		clipped := Clip(text, maxRunes)
		cut, text = clipped != text, clipped
	}
	return fmt.Sprintf("%s: %s\n\n", who, text), cut
}

// newestReply is the newest assistant reply in items, and the items before it. Blocks of one native message share a
// sequence.
func newestReply(items []proto.Item) (reply, earlier []proto.Item) {
	isReply := func(it proto.Item) bool {
		return it.Kind == proto.KindText && it.Role == "assistant" && !it.Narration && strings.TrimSpace(it.Text) != ""
	}
	for i := len(items) - 1; i >= 0; i-- {
		if !isReply(items[i]) {
			continue
		}
		start, seq := i, items[i].Seq
		for start > 0 && seq > 0 && items[start-1].Seq == seq {
			start--
		}
		for _, it := range items[start : i+1] {
			if isReply(it) {
				reply = append(reply, it)
			}
		}
		return reply, items[:start]
	}
	return nil, nil
}

// previewRunes is the least a session list shows of a longer reply (node/harness Snippet).
const previewRunes = 200

// FinalReply is the whole text of the newest assistant reply in items that begins with preview, what a session list shows
// of it, and the item it begins with: a turn begun since has words of its own. When none begins so, id is "" and text the
// preview if that is all of it. text is "" where only a part can be had: a preview or a page cut it.
func FinalReply(items []proto.Item, preview string) (text, id string) {
	all := preview
	if strings.HasSuffix(preview, "…") || utf8.RuneCountInString(preview) >= previewRunes {
		all = ""
	}
	preview = OneLine(strings.TrimSuffix(preview, "…"))
	for reply, earlier := newestReply(items); reply != nil; reply, earlier = newestReply(earlier) {
		var parts []string
		shown, cut := false, false
		for _, it := range reply {
			words := wire.AssistantCardText(it.Text)
			shown = shown || strings.HasPrefix(OneLine(TranscriptPreview(words)), preview)
			cut = cut || it.FullSize > 0
			parts = append(parts, strings.TrimSpace(words))
		}
		if shown && cut {
			return "", reply[0].ID
		}
		if shown {
			return StripInputControls(strings.Join(parts, "\n\n")), reply[0].ID
		}
	}
	return StripInputControls(all), ""
}

// TranscriptFinalReplyBlocks returns the text of the newest assistant reply, each message cut to maxRunes (0: whole),
// and how many were cut.
func TranscriptFinalReplyBlocks(items []proto.Item, linkToItem func(string) string, maxRunes int) (blocks []string, cut int) {
	reply, _ := newestReply(items)
	for _, it := range reply {
		block, clipped := formatTextBlock(it, linkToItem, maxRunes)
		blocks = append(blocks, block)
		cut += btoi(clipped)
	}
	return blocks, cut
}

// TranscriptBlocks is Transcript's body, one string per message or one-line item, so a caller can keep whole ones; each
// message is cut to maxRunes (0: whole), and cut is how many were.
func TranscriptBlocks(items []proto.Item, linkToItem func(string) string, maxRunes int) (blocks []string, cut int) {
	add := func(format string, args ...any) { blocks = append(blocks, fmt.Sprintf(format, args...)) }
	for _, it := range items {
		switch it.Kind {
		case proto.KindText:
			block, clipped := formatTextBlock(it, linkToItem, maxRunes)
			blocks = append(blocks, block)
			cut += btoi(clipped)
		case proto.KindThinking:
			if t := strings.TrimSpace(it.Text); t != "" {
				add("(agent, progress summary) %s\n", Clip(OneLine(t), 400))
			}
		case proto.KindToolUse:
			add("→ %s %s\n", it.ToolName, Clip(OneLine(ToolSummary(it.ToolName, it.ToolInput)), 200))
		case proto.KindToolResult:
			if it.IsError {
				add("  ✗ %s\n", Clip(OneLine(it.Text), 300))
			}
		case proto.KindNotice, proto.KindRecap:
			if it.Text != "" {
				add("(%s)\n", Clip(OneLine(it.Text), 300))
			}
		case proto.KindImage:
			add("[image]\n")
		}
	}
	return blocks, cut
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ToolSummary is the one-line gist of a tool call (command, file, url…).
func ToolSummary(name string, input json.RawMessage) string {
	var m map[string]any
	_ = json.Unmarshal(input, &m)
	for _, k := range []string{"command", "file_path", "url", "query", "pattern", "description", "prompt", "path"} {
		if s, ok := m[k].(string); ok && s != "" {
			return s
		}
	}
	b, _ := json.Marshal(m)
	return string(b)
}
