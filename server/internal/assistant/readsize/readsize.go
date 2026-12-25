// Package readsize fits what a read tool returns into a byte budget small enough for a model's tool-result preview
// (a runtime that shows only the middle of a result above about 10 KB hides the newest part of a transcript).
// It holds pure functions: text and rows in, text and counts out.
package readsize

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

const (
	// TranscriptPreview is the default byte budget for agent_read unless full=true is set.
	TranscriptPreview = 8000
	// ListPreview is what agents_list's rows come to when they are not narrowed by the caller.
	ListPreview = 9000
	// StatusListPreview caps the Agents section inside agents_list(include_status=true) so the combined
	// Agents + Open to-dos + Computers output stays well under truncation thresholds.
	StatusListPreview = 3600
	// FreeText is the budget of one row's conclusion or last-said line.
	FreeText = 120
	// ListReserve is the room agents_list keeps for its group headers and "more" lines.
	ListReserve = 600
	// NoticeMax is the room Notice may take.
	NoticeMax = 140
)

// FitTail keeps the newest blocks (messages, one-line tool calls) that fit budget bytes, oldest first, and never cuts
// inside a block that fits. A newest block that alone is larger than budget is cut from its start, at a rune
// boundary. omitted is how many bytes of the earlier text are left out.
func FitTail(blocks []string, budget int) (kept string, omitted int) {
	total, used, first := 0, 0, len(blocks)
	for _, b := range blocks {
		total += len(b)
	}
	for first > 0 && used+len(blocks[first-1]) <= budget {
		first--
		used += len(blocks[first])
	}
	if first == len(blocks) && len(blocks) > 0 {
		last := blocks[len(blocks)-1]
		start := max(len(last)-budget, 0)
		for start < len(last) && !utf8.RuneStart(last[start]) {
			start++
		}
		return last[start:], total - (len(last) - start)
	}
	return strings.Join(blocks[first:], ""), total - used
}

// Turns is how many recent exchanges a read fetches: 2 when the caller named none, at most 10.
func Turns(n int) int {
	if n <= 0 {
		return 2
	}
	return min(n, 10)
}

// AgentHeading includes the runtime settings available in the session inventory.
func AgentHeading(label, machine, state string, c proto.Session) string {
	head := fmt.Sprintf("%s on %s (%s, %s)", label, machine, state, c.Cwd)
	if c.Model != "" {
		head += " model=" + c.Model
	}
	if c.Effort != "" {
		head += " effort=" + c.Effort
	}
	if pick := c.PendingSwitch; pick != nil {
		if pick.Model != "" {
			head += " pending_model=" + pick.Model
		}
		if pick.Effort != "" {
			head += " pending_effort=" + pick.Effort
		}
	}
	return head
}

// Options configures transcript rendering in TranscriptWithOptions.
type Options struct {
	Turns             int
	Full              bool
	Mode              string
	IncludeToolOutput bool
}

// Transcript renders a bounded transcript preview (within TranscriptPreview) regardless of turns.
func Transcript(head string, items []proto.Item, turns int, link func(id string) string) string {
	return TranscriptWithOptions(head, items, Options{Turns: turns}, link)
}

// TranscriptWithOptions formats a transcript with optional full (up to textfmt.TranscriptMaxBytes) and mode selection.
// Without full=true, output is always bounded by TranscriptPreview even when turns > 0, and each message by
// textfmt.PreviewMessageRunes; full=true keeps whole messages.
func TranscriptWithOptions(head string, items []proto.Item, opts Options, link func(id string) string) string {
	blocks, cut := BlocksWithOptions(items, opts, link)
	if opts.Full {
		return textfmt.JoinTranscript(head, blocks)
	}
	return Preview(head, "", blocks, cut)
}

// Blocks are the transcript blocks of mode, each message whole when full, else cut to textfmt.PreviewMessageRunes;
// cut is how many messages were.
func Blocks(items []proto.Item, mode string, full bool, link func(id string) string) (blocks []string, cut int) {
	return BlocksWithOptions(items, Options{Mode: mode, Full: full}, link)
}

// BlocksWithOptions renders transcript blocks using opts (mode, full message length, optional bounded tool outputs).
func BlocksWithOptions(items []proto.Item, opts Options, link func(id string) string) (blocks []string, cut int) {
	limit := textfmt.PreviewMessageRunes
	if opts.Full {
		limit = 0
	}
	if opts.Mode == textfmt.ModeFinalReply {
		return textfmt.TranscriptFinalReplyBlocks(items, link, limit)
	}
	return textfmt.TranscriptBlocksWithOptions(items, link, textfmt.TranscriptOptions{
		MaxRunes:          limit,
		IncludeToolOutput: opts.IncludeToolOutput,
	})
}

// Preview keeps the newest blocks within TranscriptPreview after head and prefix, and says first what it left out:
// earlier bytes, and messages cut to textfmt.PreviewMessageRunes (cut of them).
func Preview(head, prefix string, blocks []string, cut int) string {
	budget := max(TranscriptPreview-len(head)-len(prefix)-2*NoticeMax, 256)
	kept, omitted := FitTail(blocks, budget)
	out := head + "\n\n" + kept
	if cut > 0 {
		out = CutNotice(cut) + out
	}
	if omitted > 0 {
		out = Notice(omitted, "agent_read with full=true") + out
	}
	return out
}

// Notice is the first line of a cut transcript: how much earlier text there is and which call fetches it.
func Notice(omitted int, call string) string {
	return fmt.Sprintf("[%d earlier bytes not shown; %s returns them (up to 40000 bytes; turns reach older exchanges)]\n", omitted, call)
}

// CutNotice says that n messages were cut to textfmt.PreviewMessageRunes and how to read them whole.
func CutNotice(n int) string {
	return fmt.Sprintf("[%d message(s) cut at %d characters (…); agent_read with full=true returns them whole, up to 40000 bytes]\n",
		n, textfmt.PreviewMessageRunes)
}

// Row is one rendered listing row. Short is a smaller rendering (empty: none); a Pinned row is never dropped.
type Row struct {
	Full, Short string
	Pinned      bool
}

// Group is rows in order of importance. A Sticky group's rows go last: the other groups lose their tails first.
type Group struct {
	Rows   []Row
	Sticky bool
}

// FitRows brings the groups' rows under budget bytes. It drops the tails of the groups that are not Sticky, then
// switches rows to their Short rendering from the end, then drops the tails of the Sticky groups, never a Pinned
// row. left is how many rows each group lost; text is the rendering of the kept rows.
func FitRows(budget int, groups []Group) (text [][]string, left []int) {
	n := make([]int, len(groups))
	short := make([][]bool, len(groups))
	size := 0
	for g, grp := range groups {
		n[g], short[g] = len(grp.Rows), make([]bool, len(grp.Rows))
		for _, r := range grp.Rows {
			size += len(r.Full)
		}
	}
	drop := func(sticky bool) {
		for g := len(groups) - 1; g >= 0 && size > budget; g-- {
			for groups[g].Sticky == sticky && n[g] > 0 && size > budget && !groups[g].Rows[n[g]-1].Pinned {
				n[g]--
				r := groups[g].Rows[n[g]]
				size -= len(r.Full)
				if short[g][n[g]] {
					size += len(r.Full) - len(r.Short)
				}
			}
		}
	}
	drop(false)
	for g := len(groups) - 1; g >= 0 && size > budget; g-- {
		for i := n[g] - 1; i >= 0 && size > budget; i-- {
			if r := groups[g].Rows[i]; r.Short != "" && len(r.Short) < len(r.Full) {
				short[g][i] = true
				size -= len(r.Full) - len(r.Short)
			}
		}
	}
	drop(true)
	text, left = make([][]string, len(groups)), make([]int, len(groups))
	for g, grp := range groups {
		left[g] = len(grp.Rows) - n[g]
		for i := 0; i < n[g]; i++ {
			if short[g][i] {
				text[g] = append(text[g], grp.Rows[i].Short)
			} else {
				text[g] = append(text[g], grp.Rows[i].Full)
			}
		}
	}
	return text, left
}

// Window is head and a byte window of the whole-message transcript blocks: from offset, or its newest part when
// offset is nil, at most size bytes (0 or more than textfmt.TranscriptMaxBytes: that much), cut at rune boundaries.
// Its first line says where the window lies, so the next call can page on from it.
func Window(head string, blocks []string, offset *int, size int) string {
	text := strings.Join(blocks, "")
	if size <= 0 || size > textfmt.TranscriptMaxBytes {
		size = textfmt.TranscriptMaxBytes
	}
	start := max(len(text)-size, 0)
	if offset != nil {
		start = min(max(*offset, 0), len(text))
	}
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	end := min(start+size, len(text))
	for end < len(text) && end > start && !utf8.RuneStart(text[end]) {
		end--
	}
	return fmt.Sprintf("window: bytes %d-%d of %d (offset and max_chars page through it)\n", start, end, len(text)) +
		head + "\n\n" + text[start:end]
}
