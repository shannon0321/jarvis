package reuse

import (
	"regexp"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

// The specific things a text can name. Prose and short numbers are none of them.
var (
	recordRef  = lazyre.New(`\b(?:todo|oc)_[0-9a-f]{8,}\b`)                                          // a to-do, a chat
	requestRef = lazyre.New(`(?:([#!])|\b(issues|pull|merge_requests)/)([0-9]{2,7})\b`)              // an issue, pull or merge request
	commitRef  = lazyre.New(`\b[0-9a-f]{8,40}\b`)                                                    // a commit, or a session
	numberRef  = lazyre.New(`\b[0-9]{6,}\b`)                                                         // a ticket, a run, an alarm
	documentRe = lazyre.New(`/(?:wiki|docx?|docs|sheets?|slides|base|minutes|d)/([A-Za-z0-9]{10,})`) // a linked document
	serviceRef = lazyre.New(`\b[a-z][a-z0-9_]*(?:\.[a-z][a-z0-9_]*){2,}\b`)                          // a service or host
	digitsOnly = lazyre.New(`^[0-9]+$`)
)

// commitWidth is how much of a commit names it: texts abbreviate one commit to different lengths.
const commitWidth = 8

// Refs are the specific things text names, each once and in the form the text gives it, a request as #n or !n: a to-do, a
// chat, an issue, pull or merge request, a commit, a long number, a linked document, a dotted service name.
func Refs(text string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(ref string) {
		if key := needleOf(ref).forms[0]; !seen[key] {
			seen[key] = true
			out = append(out, ref)
		}
	}
	for _, m := range recordRef.FindAllString(text, -1) {
		add(m)
	}
	for _, m := range requestRef.FindAllStringSubmatch(text, -1) {
		mark, digits := m[1], m[3]
		switch m[2] {
		case "issues", "pull":
			mark = "#"
		case "merge_requests":
			mark = "!"
		}
		if mark == "#" && len(digits) < 3 {
			continue // a list's #1, or a slot of the plan
		}
		add(mark + digits)
	}
	for _, m := range documentRe.FindAllStringSubmatch(text, -1) {
		add(m[1])
	}
	for _, re := range []*regexp.Regexp{commitRef.Regexp(), numberRef.Regexp(), serviceRef.Regexp()} {
		for _, m := range re.FindAllString(text, -1) {
			add(m)
		}
	}
	return out
}

// needle is a ref as it is looked for in a text: the words that name it, the first of which tells it from other refs, and
// whether they may go on in hex, as a longer abbreviation of one commit does.
type needle struct {
	forms []string
	open  bool
}

func needleOf(ref string) needle {
	low := strings.ToLower(ref)
	if low == "" {
		return needle{}
	}
	if commitRef.FindString(low) == low && !digitsOnly.MatchString(low) {
		return needle{forms: []string{low[:commitWidth]}, open: true}
	}
	n := needle{forms: []string{low}}
	switch digits := low[1:]; low[0] {
	case '#':
		n.forms = append(n.forms, "issues/"+digits, "pull/"+digits)
	case '!':
		n.forms = append(n.forms, "merge_requests/"+digits)
	}
	return n
}

// in reports whether low, a text in lower case, names the ref as a whole word.
func (n needle) in(low string) bool {
	return slices.ContainsFunc(n.forms, func(form string) bool {
		for from := 0; ; {
			i := strings.Index(low[from:], form)
			if i < 0 {
				return false
			}
			start, end := from+i, from+i+len(form)
			if (start == 0 || !wordByte(form[0]) || !wordByte(low[start-1])) && (n.open || endsWord(low, form, end)) {
				return true
			}
			from = start + 1
		}
	})
}

func wordByte(c byte) bool { return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' }

// endsWord reports whether form, found in low up to end, stops there: a dotted name does not where another part follows.
func endsWord(low, form string, end int) bool {
	if end == len(low) {
		return true
	}
	if low[end] == '.' && strings.Contains(form, ".") {
		return end+1 == len(low) || !wordByte(low[end+1])
	}
	return !wordByte(low[end])
}
