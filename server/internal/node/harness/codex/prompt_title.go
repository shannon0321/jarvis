package codex

import (
	"cmp"
	"strings"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

const embeddedPreviewMinRunes = 20

// ThreadTitle keeps a native name separate from the prompt preview carried on an app-server or a database row.
type ThreadTitle struct {
	Name, Preview string
}

// Resolve derives a title from the recorded opening when available. A saved name only gives way when it echoes
// the framed opening rather than naming the thread.
func (t ThreadTitle) Resolve(opening string) (title string, derived bool) {
	opening = cmp.Or(opening, t.Preview)
	_, request, quoted := transcript.QuotedReferencePrompt(opening)
	clipped := !quoted && isClippedReferencePreview(opening)
	if request == "" && (quoted || clipped) {
		if _, complete, _ := transcript.QuotedReferencePrompt(t.Preview); complete != "" {
			opening, request, quoted, clipped = t.Preview, complete, true, false
		}
	}
	if t.Name == "" {
		if clipped {
			return "", true
		}
		return harness.PromptTitle(opening), true
	}
	if _, namedRequest, framedName := transcript.QuotedReferencePrompt(t.Name); framedName {
		if request == "" {
			request = namedRequest
		}
		return harness.PromptTitle(request), true
	}
	if prefix := ellipsisPrefix(collapseSpace(t.Name)); quoted && isReferencePreview(prefix) && strings.HasPrefix(collapseSpace(opening), prefix) {
		return harness.PromptTitle(request), true
	}
	return t.Name, false
}

func isClippedReferencePreview(text string) bool {
	preview := collapseSpace(text)
	return isReferencePreview(cmp.Or(ellipsisPrefix(preview), preview))
}

func isReferencePreview(title string) bool {
	return strings.HasPrefix(title, transcript.QuotedReferenceHeading+" ") ||
		strings.HasPrefix(title, transcript.QuotedReferenceLead) && strings.HasPrefix(transcript.QuotedReferenceHeading, title)
}

// ProjectPromptTitle projects a native inventory row with the rollout's opening prompt.
func ProjectPromptTitle(row *proto.Session, opening string) {
	if row.Agent != "codex" || row.Title == "" || row.TitleManual || row.TitleSource == proto.TitleSourceManual {
		return
	}
	if title, derived := (ThreadTitle{Name: row.Title}).Resolve(opening); derived {
		row.Title, row.TitleSource = title, proto.TitleSourcePrompt
	} else if row.TitleSource == proto.TitleSourceUnknown && IsPromptTitle(row.Title, opening) {
		row.TitleSource = proto.TitleSourcePrompt
	}
}

// IsPromptTitle matches native first-message titles, including previews ending in an ellipsis.
func IsPromptTitle(title, first string) bool {
	title = collapseSpace(title)
	cleanFirst := stripAttachedImages(first)
	visible := collapseSpace(transcript.Title(cleanFirst))
	raw := collapseSpace(cleanFirst)
	if title == "" || (visible == "" && raw == "") {
		return false
	}
	prefix := ellipsisPrefix(title)
	visiblePlain := strings.Join(stripMarkdownLines(transcript.Title(cleanFirst)), " ")
	for _, candidate := range []string{visible, raw, visiblePlain} {
		if matchesPromptTitle(title, prefix, candidate) {
			return true
		}
	}
	// When an opening message starts with an injected context block whose body spans multiple
	// paragraphs or Markdown headings, a native preview generator may derive its ellipsis preview
	// from a paragraph inside that block after stripping Markdown syntax.
	if prefix != "" && raw != visible && utf8.RuneCountInString(prefix) >= embeddedPreviewMinRunes {
		return matchesLinePrefix(stripMarkdownLines(cleanFirst), prefix)
	}
	return false
}

func matchesPromptTitle(title, prefix, candidate string) bool {
	if candidate == "" {
		return false
	}
	if title == candidate {
		return true
	}
	return prefix != "" && strings.HasPrefix(candidate, prefix) && len(candidate) > len(prefix)
}

func matchesLinePrefix(lines []string, prefix string) bool {
	for i := range lines {
		joined := strings.Join(lines[i:], " ")
		if strings.HasPrefix(joined, prefix) && len(joined) > len(prefix) {
			return true
		}
	}
	return false
}

func ellipsisPrefix(title string) string {
	prefix := strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(title, "…"), "..."))
	if prefix == "" || prefix == title {
		return ""
	}
	return prefix
}

func collapseSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func stripAttachedImages(s string) string {
	for {
		start := strings.Index(s, "<attached_images>")
		if start < 0 {
			return s
		}
		const closeTag = "</attached_images>"
		end := strings.Index(s[start:], closeTag)
		if end < 0 {
			return strings.TrimSpace(s[:start])
		}
		s = s[:start] + " " + s[start+end+len(closeTag):]
	}
}

func stripMarkdownLines(s string) []string {
	var out []string
	for line := range strings.SplitSeq(s, "\n") {
		if plain := stripMarkdownLine(line); plain != "" {
			out = append(out, plain)
		}
	}
	return out
}

func stripMarkdownLine(line string) string {
	line = strings.TrimSpace(line)
	if line == "" || isThematicBreak(line) {
		return ""
	}
	for {
		switch {
		case strings.HasPrefix(line, ">"):
			line = strings.TrimSpace(line[1:])
		case strings.HasPrefix(line, "#"):
			trimmed := strings.TrimLeft(line, "#")
			if trimmed == "" || (trimmed[0] != ' ' && trimmed[0] != '\t') {
				goto inline
			}
			line = strings.TrimSpace(trimmed)
		case strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ") || strings.HasPrefix(line, "+ "):
			line = strings.TrimSpace(line[2:])
		default:
			goto inline
		}
	}
inline:
	line = strings.NewReplacer("**", "", "__", "", "~~", "", "`", "").Replace(line)
	return collapseSpace(line)
}

func isThematicBreak(s string) bool {
	var ch byte
	count := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == ' ' || c == '\t' {
			continue
		}
		if c != '-' && c != '*' && c != '_' {
			return false
		}
		if ch == 0 {
			ch = c
		} else if c != ch {
			return false
		}
		count++
	}
	return count >= 3
}
