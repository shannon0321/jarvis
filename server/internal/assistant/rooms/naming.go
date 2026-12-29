package rooms

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// Who a text names: the one rule for who a line of a group is for.

// Named is which of people text names, in their order, each by the person's name or their assistant's: the whole name,
// or the first word of a name of several. Case does not count. A name in ASCII letters must stand as a word of its
// own; any other counts wherever it stands.
func Named(text string, people []assistantwire.RoomPerson) []Mention {
	folded := fold(text)
	var out []Mention
	for _, p := range people {
		for _, name := range []string{p.Name, p.Assistant} {
			if namedBy(folded, name) {
				out = append(out, Mention{Side: p.Side, Name: name})
				break
			}
		}
	}
	return out
}

// namedBy reports that folded, a folded text, uses name or its first word.
func namedBy(folded []rune, name string) bool {
	words := strings.Fields(name)
	if len(words) == 0 {
		return false
	}
	if len(words) > 1 && used(folded, words[0]) {
		return true
	}
	return used(folded, name)
}

// used reports that folded holds name: as a whole word when name is written in ASCII letters.
func used(folded []rune, name string) bool {
	want := fold(name)
	ascii := !slices.ContainsFunc(want, func(r rune) bool { return unicode.IsLetter(r) && r > unicode.MaxASCII })
	for at := 0; at+len(want) <= len(folded); at++ {
		end := at + len(want)
		if !slices.Equal(folded[at:end], want) {
			continue
		}
		if !ascii || (at == 0 || !inWord(folded[at-1])) && (end == len(folded) || !inWord(folded[end])) {
			return true
		}
	}
	return false
}

// inWord reports that r beside a name in ASCII letters makes it part of a longer word. A letter of a script that
// writes no spaces, as Chinese, does not.
func inWord(r rune) bool { return unicode.Is(unicode.Latin, r) || unicode.IsDigit(r) }

// fold is s in one case, rune by rune.
func fold(s string) []rune {
	out := []rune(s)
	for i, r := range out {
		out[i] = unicode.ToLower(r)
	}
	return out
}

func callMark(r rune) bool { return r == '@' || r == '\uFF20' }

// Calls resolves the visible address against full assistant names. A shared
// name without an owner belongs to the writer, even in an assistant's text.
func Calls(text, writer string, assistant bool, people []assistantwire.RoomPerson) []Mention {
	var out []Mention
	for i, mark := range text {
		if !callMark(mark) {
			continue
		}
		prev, _ := utf8.DecodeLastRuneInString(text[:i])
		if word(prev) {
			continue
		}
		tail := text[i+utf8.RuneLen(mark):]
		var matches []assistantwire.RoomPerson
		longest := 0
		for _, p := range people {
			if p.Assistant == "" || p.Left {
				continue
			}
			end := len(p.Assistant)
			if end < longest || end > len(tail) || !strings.EqualFold(tail[:end], p.Assistant) {
				continue
			}
			next, _ := utf8.DecodeRuneInString(tail[end:])
			if word(next) {
				continue
			}
			if end > longest {
				matches = nil
				longest = end
			}
			matches = append(matches, p)
		}
		if len(matches) == 0 {
			continue
		}
		rest := tail[longest:]
		var pick assistantwire.RoomPerson
		for _, p := range matches {
			if strings.HasPrefix(rest, " (") {
				owner, _, ok := strings.Cut(rest[2:], ")")
				if !ok || !strings.EqualFold(owner, p.Name) {
					continue
				}
			} else if len(matches) > 1 && p.Side != writer {
				continue
			}
			if pick.Side != "" {
				pick = assistantwire.RoomPerson{}
				break
			}
			pick = p
		}
		if pick.Side == "" || assistant && pick.Side == writer || slices.ContainsFunc(out, func(m Mention) bool { return m.Side == pick.Side }) {
			continue
		}
		out = append(out, Mention{Side: pick.Side, Name: pick.Assistant, Legacy: !pick.Calls})
	}
	return out
}

func word(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) || r == '_'
}
