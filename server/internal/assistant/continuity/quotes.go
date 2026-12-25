package continuity

import (
	"fmt"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// The most a checkpoint quotes of recent turns.
const (
	mostQuotes   = 3
	mostImages   = 3
	mostExcerpts = 6
	excerptBytes = 480
	foldBytes    = 160 // how long a run of quoted lines may be before it folds into one
)

// ownerWords is what the owner wrote in it or chose on a card; ok is false for a digest, a notice, a decision or another
// Agent's message that Persona put into the conversation, and for all the assistant said.
func ownerWords(it proto.Item) (words string, ok bool) {
	if it.Role != "user" || it.From != "" || prompts.ItemSource(it) != nil || prompts.DecisionDelivery(it) != nil {
		return "", false
	}
	return prompts.OwnerWords(it.Text)
}

func itemRef(r Reader, it proto.Item) string {
	return fmt.Sprintf("session/%s/%s/item/%s seq=%d", r.Machine, r.Session, it.ID, it.Seq)
}

// quotes picks, newest first, the owner's own latest messages, each whole but for long runs of lines they quoted, and
// an index of the pictures they attached: a picture is never carried, only its reference, type and size.
func quotes(items []proto.Item, r Reader) (pins, images []prompts.RecoveryEntry) {
	for _, it := range slices.Backward(items) {
		words, ok := ownerWords(it)
		// What Persona put before the owner's words, a board or the seed of this very segment, is not theirs.
		if words = strings.TrimSpace(transcript.StripHiddenContext(words)); !ok || transcript.ContextRe.MatchString(words) {
			continue
		}
		switch {
		case it.Kind == proto.KindText && it.FullSize == 0 && it.Stored == nil && len(pins) < mostQuotes:
			pins = append(pins, prompts.RecoveryEntry{Source: itemRef(r, it), Text: foldQuoted(transcript.StripInlineMedia(words))})
		case it.Kind == proto.KindImage && it.Image != nil && len(images) < mostImages:
			img := it.Image.Placeholder()
			text := img.Mime
			if img.Width > 0 && img.Height > 0 {
				text += fmt.Sprintf(" %dx%d", img.Width, img.Height)
			}
			if img.Size > 0 {
				text += fmt.Sprintf(" %d bytes", img.Size)
			}
			images = append(images, prompts.RecoveryEntry{Source: itemRef(r, it), Text: text})
		}
	}
	return pins, images
}

// excerpts are the last words of both sides, oldest first, cut short: what was being talked about. A message quoted
// whole already is not said again.
func excerpts(items []proto.Item, quoted []prompts.RecoveryEntry, r Reader) (out []string) {
	for _, it := range slices.Backward(items) {
		if len(out) == mostExcerpts {
			break
		}
		text, side := it.Text, "Assistant: "
		if it.Role != "assistant" {
			words, ok := ownerWords(it)
			if !ok {
				continue // neither side's words
			}
			text, side = words, "User: "
		}
		if it.Kind != proto.KindText || slices.ContainsFunc(quoted, func(q prompts.RecoveryEntry) bool { return q.Source == itemRef(r, it) }) {
			continue
		}
		if text = line(transcript.StripInlineMedia(transcript.StripInjected(text)), excerptBytes); text != "" {
			out = append(out, side+text)
		}
	}
	slices.Reverse(out)
	return out
}

// foldQuoted folds each long run of lines quoted with ">" (most often an earlier answer of the assistant's) into one
// with its first words. The writer's own lines stay exactly as they wrote them.
func foldQuoted(text string) string {
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	for i := 0; i < len(lines); {
		j := i
		for j < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[j]), ">") {
			j++
		}
		switch {
		case j == i:
			out = append(out, lines[i])
			j++
		case len(strings.Join(lines[i:j], "\n")) <= foldBytes:
			out = append(out, lines[i:j]...)
		default:
			first := strings.TrimLeft(strings.TrimSpace(lines[i]), "> ")
			out = append(out, fmt.Sprintf("> [quoted %d lines folded: %s]", j-i, textfmt.Clip(textfmt.OneLine(first), 60)))
		}
		i = j
	}
	return strings.Join(out, "\n")
}

func transcriptRef(r Reader, history string) string {
	ref := "session/" + r.Machine + "/" + r.Session
	if history != "" {
		ref += " (history=" + history + ")"
	}
	return ref
}

// line is s on one line within n bytes, without terminal controls.
func line(s string, n int) string {
	return textfmt.ClipBytes(textfmt.OneLine(textfmt.StripTerminalEscapes(s)), n)
}

// clean is brief as a message carries it: without inline media, terminal controls or anything that closes its block, and
// without empty lines.
func clean(b prompts.SessionRolloverBrief) prompts.SessionRolloverBrief {
	text := func(s string) string {
		return strings.TrimSpace(prompts.ContextBody(transcript.StripInlineMedia(textfmt.StripTerminalEscapes(s))))
	}
	list := func(in []string) (out []string) {
		for _, s := range in {
			if s = text(s); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return prompts.SessionRolloverBrief{UserDecisionsVerbatim: list(b.UserDecisionsVerbatim), ActiveTasksSummary: text(b.ActiveTasksSummary),
		NonNegotiableRules: list(b.NonNegotiableRules), WaitingForUser: list(b.WaitingForUser), Notes: text(b.Notes)}
}
