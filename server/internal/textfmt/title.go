package textfmt

import (
	"strings"
	"unicode"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// TitleMax is the most runes, the ellipsis included, a title takes in a list (TitleLine).
const TitleMax = 80

// TitleLine is title as a list shows it, whatever program gave it: its first line that reads as words, white space
// collapsed, cut to TitleMax runes with an ellipsis. Some sources give a whole opening prompt as the title, metadata
// first: a line that reads as data (dataLine) is skipped, and so is the rest of a JSON block it opens, up to the line
// that closes it. "" when no line reads as words.
func TitleLine(title string) string {
	depth := 0 // of the brackets a skipped line left open
	for line := range strings.Lines(title) {
		line = OneLine(strings.TrimLeft(strings.TrimSpace(line), "#"))
		if line == "" {
			continue
		}
		if depth > 0 || dataLine(line) {
			depth = max(0, depth+strings.Count(line, "{")+strings.Count(line, "[")-strings.Count(line, "}")-strings.Count(line, "]"))
			continue
		}
		if _, long := runePrefix(line, TitleMax); long {
			head, _ := runePrefix(line, TitleMax-1)
			return strings.TrimRight(head, " ") + "…"
		}
		return line
	}
	return ""
}

// Clause is what s says first, up to where its first clause ends or a path, a link or code begins, within n runes: a name
// for what has only a description. The number of a list and a label that only says what follows ("Task:") are skipped.
func Clause(s string, n int) string {
	first := strings.TrimLeft(strings.ReplaceAll(FirstLine(s), "**", ""), " *#_-–—")
	if item := strings.TrimLeft(first, "0123456789"); item != first && (strings.HasPrefix(item, ". ") || strings.HasPrefix(item, ") ")) {
		first = item[2:]
	}
	for _, label := range []string{"任务：", "任务:", "目标：", "Task:", "Goal:", "Scope:", "Context:"} { // i18n-ignore: match instruction-template data
		first = strings.TrimSpace(strings.TrimPrefix(first, label))
	}
	var words []string
	for _, word := range strings.Fields(first) {
		if strings.HasPrefix(word, "/") || strings.HasPrefix(word, "~/") || strings.HasPrefix(word, "(") || strings.HasPrefix(word, "`") || strings.Contains(word, "://") {
			break
		}
		if i := strings.IndexAny(word, "，。；：（、！？"); i >= 0 {
			words = append(words, word[:i])
			break
		}
		plain := strings.TrimRight(word, ".,;:!?")
		words = append(words, plain)
		if plain != word {
			break
		}
	}
	return Clip(strings.TrimRight(strings.Join(words, " "), " *_-–—"), n)
}

// ListLabel is AgentLabel with the title as a list shows it (TitleLine).
func ListLabel(s proto.Session) string {
	s.Title = TitleLine(s.Title)
	return AgentLabel(s)
}

// dataLine: l (one trimmed line, not empty) reads as data rather than words: it has no letter or digit, it opens a JSON
// object or array (`{"`, `[{`, `[1`…) or closes one, it is a markup tag (`<tag`, `</tag`, `<!`, `<?`) or a JSON member
// (`"key": …`), or it is a lower-case `key: value` pair.
func dataLine(l string) bool {
	if !strings.ContainsFunc(l, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
		return true
	}
	next := byte(0)
	if len(l) > 1 {
		next = l[1]
	}
	switch l[0] {
	case '}', ']':
		return true
	case '{', '[':
		return strings.IndexByte(`"{[]}-0123456789`, next) >= 0
	case '<':
		return next == '/' || next == '!' || next == '?' || next >= 'a' && next <= 'z'
	case '"':
		return strings.Contains(l, `":`)
	}
	key, rest, ok := strings.Cut(l, ":")
	return ok && (rest == "" || rest[0] == ' ') && strings.Trim(key, "abcdefghijklmnopqrstuvwxyz0123456789_-.") == ""
}
