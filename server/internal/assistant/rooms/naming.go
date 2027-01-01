package rooms

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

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

// An older assistant-only parser must also read a human address as a non-call.
func humanMention(p assistantwire.RoomPerson, people []assistantwire.RoomPerson) string {
	if p.Left || p.Name == "" {
		return ""
	}
	mark, name := "@", p.Name
	for _, other := range people {
		if other.Left {
			continue
		}
		if matchesName(p.Name, other.Assistant) || matchesName(other.Assistant, p.Name) {
			mark = "@ "
		}
		if other.Side != p.Side && strings.EqualFold(other.Name, p.Name) {
			if strings.EqualFold(p.Assistant, other.Assistant) {
				return "@ " + p.Name + " (" + p.Side + ")"
			}
			name = p.Name + " (" + p.Assistant + ")"
		}
	}
	return mark + name
}

func matchesName(tail, name string) bool {
	if name == "" || len(tail) < len(name) || !strings.EqualFold(tail[:len(name)], name) {
		return false
	}
	next, _ := utf8.DecodeRuneInString(tail[len(name):])
	return !word(next)
}

type address struct {
	side, name, qualifier string
	human                 bool
}

// The local address book for a line, pinned by roomstore.recordNames.
type callName struct {
	Side      string `json:"side"`
	Name      string `json:"name"`
	Assistant string `json:"assistant"`
	Quoted    bool   `json:"quoted"` // The quoted line was written by this assistant.
}

type addressBook []callName

// The longest full name wins. At equal length the existing assistant address
// wins unless a space after the mark explicitly selects a person.
func (names addressBook) at(tail, writer string) (address, int) {
	tail, personOnly := strings.CutPrefix(tail, " ")
	var matches []address
	for _, p := range names {
		for _, a := range [...]address{{p.Side, p.Name, p.Assistant, true}, {p.Side, p.Assistant, p.Name, false}} {
			if personOnly && !a.human || !matchesName(tail, a.name) {
				continue
			}
			if len(matches) > 0 {
				best := matches[0]
				if len(a.name) < len(best.name) || len(a.name) == len(best.name) && a.human && !best.human {
					continue
				}
				if len(a.name) > len(best.name) || a.human != best.human {
					matches = nil
				}
			}
			matches = append(matches, a)
		}
	}
	if len(matches) == 0 {
		return address{}, 0
	}
	n := len(matches[0].name)
	rest := tail[n:]
	if personOnly {
		n++
	}
	if strings.HasPrefix(rest, " (") && (!matches[0].human || len(matches) > 1) {
		qualifier, _, ok := strings.Cut(rest[2:], ")")
		if !ok {
			return address{}, n
		}
		matches = slices.DeleteFunc(matches, func(a address) bool {
			return !strings.EqualFold(a.qualifier, qualifier) && !(a.human && a.side == qualifier)
		})
		if len(matches) == 1 {
			n += len(qualifier) + 3
		}
	} else if len(matches) > 1 {
		matches = slices.DeleteFunc(matches, func(a address) bool { return a.human || a.side != writer })
	}
	if len(matches) != 1 {
		return address{}, n
	}
	return matches[0], n
}

type addresses struct {
	humans []string
	calls  []Mention
	plain  string // Words outside addresses still count for a personal group push.
}

func addressesIn(text, writer string, assistant bool, people []assistantwire.RoomPerson) addresses {
	names := make(addressBook, 0, len(people))
	for _, p := range people {
		if !p.Left {
			names = append(names, callName{Side: p.Side, Name: p.Name, Assistant: p.Assistant})
		}
	}
	return names.resolve(text, writer, assistant)
}

func (names addressBook) resolve(text, writer string, assistant bool) addresses {
	var out addresses
	var plain strings.Builder
	end := 0
	for i, mark := range text {
		if i < end || !callMark(mark) {
			continue
		}
		prev, _ := utf8.DecodeLastRuneInString(text[:i])
		if word(prev) {
			continue
		}
		start := i + utf8.RuneLen(mark)
		a, n := names.at(text[start:], writer)
		if n == 0 {
			continue
		}
		plain.WriteString(text[end:i])
		plain.WriteByte(' ')
		end = start + n
		if a.side == "" {
			continue
		}
		if a.human {
			if !slices.Contains(out.humans, a.side) {
				out.humans = append(out.humans, a.side)
			}
		} else if !(assistant && a.side == writer) && !slices.ContainsFunc(out.calls, func(m Mention) bool { return m.Side == a.side }) {
			out.calls = append(out.calls, Mention{Side: a.side, Name: a.name})
		}
	}
	// Even a human or ambiguous address takes precedence over a quote.
	if end == 0 && !assistant {
		for _, p := range names {
			if p.Quoted {
				out.calls = []Mention{{Side: p.Side, Name: p.Assistant}}
				break
			}
		}
	}
	plain.WriteString(text[end:])
	out.plain = plain.String()
	return out
}

func word(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) || r == '_'
}
