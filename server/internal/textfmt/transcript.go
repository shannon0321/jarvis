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

// ToolOutputPreviewRunes caps each tool result preview when IncludeToolOutput is enabled, keeping head and tail.
const ToolOutputPreviewRunes = 1000

// TranscriptMaxBytes is the most a transcript returns: its newest part, cut at a rune boundary.
const TranscriptMaxBytes = 40000

// TranscriptOptions configures TranscriptBlocksWithOptions.
type TranscriptOptions struct {
	MaxRunes          int
	IncludeToolOutput bool
	ToolOutputRunes   int // 0 defaults to ToolOutputPreviewRunes when IncludeToolOutput is true
}

// Transcript is a conversation's recent items for a model to read (agent_read): the
// messages, tool calls in one line each, failed results, cut to at most the last TranscriptMaxBytes at a rune
// boundary. maxRunes caps each message (0: whole messages). linkToItem optionally supplies a link beside each message.
func Transcript(head string, items []proto.Item, linkToItem func(string) string, maxRunes int) string {
	blocks, _ := TranscriptBlocks(items, linkToItem, maxRunes)
	return JoinTranscript(head, blocks)
}

// JoinTranscript is head and blocks, keeping the newest TranscriptMaxBytes.
func JoinTranscript(head string, blocks []string) string {
	text, _ := JoinTranscriptWithCut(head, blocks)
	return text
}

// JoinTranscriptWithCut also reports whether the transcript lost its beginning.
func JoinTranscriptWithCut(head string, blocks []string) (string, bool) {
	out := head + "\n\n" + strings.Join(blocks, "")
	if len(out) > TranscriptMaxBytes {
		start := len(out) - TranscriptMaxBytes
		for start < len(out) && !utf8.RuneStart(out[start]) {
			start++
		}
		return "…(earlier part cut)\n" + out[start:], true
	}
	return out, false
}

// formatTextBlock is one message, cut to maxRunes (0: whole); cut reports whether it was.
func formatTextBlock(it *proto.Item, linkToItem func(string) string, maxRunes int) (block string, cut bool) {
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
	return who + ": " + text + "\n\n", cut
}

// newestReply is the newest assistant reply in items, and the items before it. Blocks of one native message share a
// sequence.
func newestReply(items []proto.Item) (reply []*proto.Item, earlier []proto.Item) {
	isReply := func(it *proto.Item) bool {
		return it.Kind == proto.KindText && it.Role == "assistant" && !it.Narration && strings.TrimSpace(it.Text) != ""
	}
	for i := len(items) - 1; i >= 0; i-- {
		if !isReply(&items[i]) {
			continue
		}
		start, seq := i, items[i].Seq
		for start > 0 && seq > 0 && items[start-1].Seq == seq {
			start--
		}
		for j := start; j <= i; j++ {
			if isReply(&items[j]) {
				reply = append(reply, &items[j])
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

// TranscriptFinalReplyBlocks returns the newest assistant reply and counts blocks
// clipped by the source or the local rune limit (0 for no local limit).
func TranscriptFinalReplyBlocks(items []proto.Item, linkToItem func(string) string, maxRunes int) (blocks []string, cut int) {
	reply, _ := newestReply(items)
	for _, it := range reply {
		block, clipped := formatTextBlock(it, linkToItem, maxRunes)
		blocks = append(blocks, block)
		cut += btoi(clipped || it.FullSize > 0)
	}
	return blocks, cut
}

// TranscriptBlocks is Transcript's body, one string per message or one-line item, so a caller can keep whole ones; each
// message is cut to maxRunes (0: whole), and cut is how many were.
func TranscriptBlocks(items []proto.Item, linkToItem func(string) string, maxRunes int) (blocks []string, cut int) {
	return TranscriptBlocksWithOptions(items, linkToItem, TranscriptOptions{MaxRunes: maxRunes})
}

// TranscriptBlocksWithOptions formats transcript items into blocks, optionally including bounded previews of
// successful tool outputs and preserving image paths and item references.
func TranscriptBlocksWithOptions(items []proto.Item, linkToItem func(string) string, opts TranscriptOptions) (blocks []string, cut int) {
	var f TranscriptFormatter
	return f.Blocks(items, linkToItem, opts)
}

// TranscriptFormatter associates images with tool calls across consecutive pages of one read.
type TranscriptFormatter struct {
	toolUses map[string]*proto.Item
}

// Blocks formats only this page. The input items must remain unchanged throughout the read.
func (f *TranscriptFormatter) Blocks(items []proto.Item, linkToItem func(string) string, opts TranscriptOptions) (blocks []string, cut int) {
	add := func(format string, args ...any) { blocks = append(blocks, fmt.Sprintf(format, args...)) }
	toolLimit := opts.ToolOutputRunes
	if toolLimit <= 0 {
		toolLimit = ToolOutputPreviewRunes
	}
	for i := range items {
		it := &items[i]
		switch it.Kind {
		case proto.KindText:
			block, clipped := formatTextBlock(it, linkToItem, opts.MaxRunes)
			blocks = append(blocks, block)
			cut += btoi(clipped)
		case proto.KindThinking:
			if t := strings.TrimSpace(it.Text); t != "" {
				add("(agent, progress summary) %s\n", Clip(OneLine(t), 400))
			}
		case proto.KindToolUse:
			if it.ToolUseID != "" {
				if f.toolUses == nil {
					f.toolUses = make(map[string]*proto.Item)
				}
				f.toolUses[it.ToolUseID] = it
			}
			add("→ %s %s\n", it.ToolName, Clip(OneLine(ToolSummary(it.ToolName, it.ToolInput)), 200))
		case proto.KindToolResult:
			if opts.IncludeToolOutput {
				if line := formatToolResultBlock(it, toolLimit); line != "" {
					blocks = append(blocks, line)
				}
			} else if it.IsError {
				add("  ✗ %s\n", Clip(OneLine(it.Text), 300))
			}
		case proto.KindNotice, proto.KindRecap:
			if it.Text != "" {
				add("(%s)\n", Clip(OneLine(it.Text), 300))
			}
		case proto.KindImage:
			blocks = append(blocks, formatImageBlock(it, f.toolUses[it.ToolUseID], linkToItem))
		}
	}
	return blocks, cut
}

func formatToolResultBlock(it *proto.Item, maxRunes int) string {
	body := strings.TrimSpace(it.Text)
	if it.Outcome != nil && it.Outcome.Tail != "" {
		tail := strings.TrimSpace(it.Outcome.Tail)
		if tail != "" && !strings.HasSuffix(body, tail) {
			if body == "" {
				body = tail
			} else {
				body += "\n…\n" + tail
			}
		}
	}
	persisted := ""
	if it.Outcome != nil && it.Outcome.Persisted != nil && strings.TrimSpace(it.Outcome.Persisted.Path) != "" {
		persisted = strings.TrimSpace(it.Outcome.Persisted.Path)
	}
	if !it.IsError && body == "" && persisted == "" {
		return ""
	}
	prefix := "  ✓ "
	if it.IsError {
		prefix = "  ✗ "
	}
	if it.Outcome != nil && it.Outcome.ExitCode != nil {
		prefix += fmt.Sprintf("[exit %d] ", *it.Outcome.ExitCode)
	}
	clipped := clipMultilineMiddle(body, maxRunes)
	if persisted != "" {
		if clipped != "" {
			clipped += " "
		}
		clipped += fmt.Sprintf("(full output: %s)", persisted)
	}
	if strings.Contains(clipped, "\n") {
		clipped = strings.ReplaceAll(clipped, "\n", "\n    ")
	}
	return prefix + clipped + "\n"
}

// clipMultilineMiddle keeps up to maxRunes preserving line breaks; when longer, it keeps the first two-thirds and
// last third so both headers and final PASS/FAIL summaries remain readable.
func clipMultilineMiddle(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	const sep = "\n…\n"
	const sepRunes = 3
	if maxRunes <= sepRunes+2 {
		return string(r[:maxRunes])
	}
	tail := (maxRunes - sepRunes) / 3
	head := maxRunes - sepRunes - tail
	return strings.TrimRight(string(r[:head]), " \t\r\n") + sep + strings.TrimLeft(string(r[len(r)-tail:]), " \t\r\n")
}

func formatImageBlock(it, use *proto.Item, linkToItem func(string) string) string {
	var parts []string
	if path := imagePathFromToolUse(use); path != "" {
		parts = append(parts, Clip(OneLine(path), 200))
	} else if t := strings.TrimSpace(it.Text); t != "" {
		parts = append(parts, Clip(OneLine(t), 200))
	} else if use != nil && use.ToolName != "" {
		parts = append(parts, "via="+use.ToolName)
	}
	if it.Image != nil {
		if it.Image.Mime != "" {
			parts = append(parts, it.Image.Mime)
		}
		if it.Image.Width > 0 && it.Image.Height > 0 {
			parts = append(parts, fmt.Sprintf("%dx%d", it.Image.Width, it.Image.Height))
		}
		if it.Image.Size > 0 {
			parts = append(parts, formatImageSize(it.Image.Size))
		}
	}
	if it.ID != "" {
		parts = append(parts, "item="+it.ID)
	}
	if linkToItem != nil && it.ID != "" {
		if l := linkToItem(it.ID); l != "" {
			parts = append(parts, "("+l+")")
		}
	}
	if len(parts) == 0 {
		return "[image]\n"
	}
	return "[image " + strings.Join(parts, " ") + "]\n"
}

func imagePathFromToolUse(use *proto.Item) string {
	if use == nil {
		return ""
	}
	if use.Facets != nil && use.Facets.Tool != nil && len(use.Facets.Tool.Locations) > 0 {
		if p := strings.TrimSpace(use.Facets.Tool.Locations[0].Path); p != "" {
			return p
		}
	}
	if len(use.ToolInput) == 0 {
		return ""
	}
	var m map[string]any
	if json.Unmarshal(use.ToolInput, &m) != nil {
		return ""
	}
	for _, k := range []string{"file_path", "path", "image_path", "file"} {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func formatImageSize(n int) string {
	const kib = 1024
	const mib = 1024 * kib
	switch {
	case n >= mib:
		return fmt.Sprintf("%.1fMB", float64(n)/float64(mib))
	case n >= kib:
		return fmt.Sprintf("%dKB", n/kib)
	default:
		return fmt.Sprintf("%dB", n)
	}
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
