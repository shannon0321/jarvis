// Package criteria is the pure logic of a supervised task's acceptance criteria (done_when): cleaning and validating
// them, numbering them, matching a review check to one by number or text, and validating replacements. It
// works on plain values and imports neither the assistant root nor a sibling domain.
package criteria

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

const (
	// Max is the most runes a criterion may have: a bound against oversized input, not a style rule (a display
	// shortens a long one). Procedure and context still belong in the prompt.
	Max = 4096
	// MostCount is the most criteria a task keeps.
	MostCount = 6
)

// Clean is a list of criteria as stored: trimmed, one line each, no empty or repeated ones, at most MostCount. A
// longer criterion is clipped: that is for text already stored; every entry path refuses a new criterion over Max
// with TooLong first, so new input is never clipped.
func Clean(list []string) []string {
	out := []string{}
	for _, c := range list {
		c = textfmt.Clip(textfmt.OneLine(c), Max)
		if c != "" && !slices.Contains(out, c) && len(out) < MostCount {
			out = append(out, c)
		}
	}
	return out
}

// Fit is a criterion's text as a check may carry it: one line, clipped to Max runes, except that a stored criterion
// Clean clipped (Max runes and the clip mark) is already a whole criterion and keeps its mark.
func Fit(s string) string {
	s = textfmt.OneLine(s)
	if strings.HasSuffix(s, "…") && utf8.RuneCountInString(s) == Max+1 {
		return s
	}
	return textfmt.Clip(s, Max)
}

// ValidateAssignment checks fresh agent_send input before Clean can discard excess criteria.
func ValidateAssignment(path string, list []string) error {
	if len(list) > MostCount {
		return fmt.Errorf("%s: actual=%d limit=%d unit=items written=false", path, len(list), MostCount)
	}
	return checkLengths(path, list, nil, false)
}

// TooLong refuses a new criterion longer than Max runes (after one-lining) and says which one. what names the field.
// A stored criterion that Clean clipped (Max runes and the clip mark, see Fit) is not new and passes.
func TooLong(what string, list []string) error { return TooLongNew(what, list, nil) }

// TooLongNew is TooLong for a whole list sent back: an item that is already in current, unchanged, is not new.
func TooLongNew(what string, list, current []string) error {
	return checkLengths(what, list, current, true)
}

// checkLengths refuses every criterion of list over Max, naming each by its one-based number.
func checkLengths(what string, list, current []string, stored bool) error {
	var problems []error
	for i, c := range list {
		if slices.Contains(current, c) {
			continue
		}
		if n := utf8.RuneCountInString(textfmt.OneLine(c)); n > Max && (!stored || Fit(c) != textfmt.OneLine(c)) {
			problems = append(problems, fmt.Errorf("%s[%d]: at most %d characters (actual=%d limit=%d unit=runes written=false): criterion %d is %d characters long. "+
				"Keep only the checkable result in the criterion and move the detail into the assignment", what, i+1, Max, n, Max, i+1, n))
		}
	}
	return errors.Join(problems...)
}

// Same reports whether got is want, spacing aside.
func Same(got, want string) bool {
	return strings.Join(strings.Fields(got), " ") == strings.Join(strings.Fields(want), " ")
}

// Numbered lists criteria one per line with their one-based numbers.
func Numbered(list []string) string {
	var b strings.Builder
	for i, c := range list {
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "%d. %s", i+1, c)
	}
	return b.String()
}

// Resolve is the criterion a review check names by its one-based number, its text, or both (which must agree). The
// text is returned as the list keeps it; a check with neither is the empty text.
func Resolve(doneWhen []string, number int, text string) (string, error) {
	text = Fit(text)
	if number == 0 {
		return text, nil
	}
	if number < 1 || number > len(doneWhen) {
		return "", fmt.Errorf("criterion %d: done_when has %d criteria, numbered from 1; nothing was written", number, len(doneWhen))
	}
	if text != "" && !Same(text, Fit(doneWhen[number-1])) {
		return "", fmt.Errorf("criterion %d is %q but the text given names another one; nothing was written", number, doneWhen[number-1])
	}
	return doneWhen[number-1], nil
}

// Replacement validates a whole list while keeping an unchanged criterion's stored text.
func Replacement(current, requested []string) ([]string, error) {
	if err := TooLongNew("done_when", requested, current); err != nil {
		return nil, err
	}
	var next []string
	for _, text := range requested {
		text = textfmt.OneLine(text)
		if text == "" || slices.ContainsFunc(next, func(c string) bool { return Same(c, text) }) {
			continue
		}
		if i := slices.IndexFunc(current, func(c string) bool { return Same(c, text) }); i >= 0 {
			text = current[i]
		}
		next = append(next, text)
	}
	switch {
	case len(next) == 0:
		return nil, errors.New("done_when: give the whole list of criteria; a task is never left with none")
	case len(next) > MostCount:
		return nil, fmt.Errorf("done_when: a task has at most %d criteria; the list has %d", MostCount, len(next))
	}
	// Keep established numbering when the requested list changes only its order.
	if len(next) == len(current) && !slices.ContainsFunc(next, func(text string) bool { return !slices.Contains(current, text) }) {
		return current, nil
	}
	return next, nil
}
