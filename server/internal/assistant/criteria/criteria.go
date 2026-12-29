// Package criteria is the pure logic of a supervised task's acceptance criteria (done_when): cleaning and validating
// them, numbering them, matching a review check to one by number or text, and validating replacements. It
// works on plain values and imports neither the assistant root nor a sibling domain.
package criteria

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// MostCount is the most criteria a task keeps.
const MostCount = 6

// Clean normalizes stored criteria without shortening the text used to identify each one.
func Clean(list []string) []string {
	out := []string{}
	for _, c := range list {
		c = textfmt.OneLine(c)
		if c != "" && !slices.Contains(out, c) && len(out) < MostCount {
			out = append(out, c)
		}
	}
	return out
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
	text = textfmt.OneLine(text)
	if number == 0 {
		return text, nil
	}
	if number < 1 || number > len(doneWhen) {
		return "", fmt.Errorf("criterion %d: done_when has %d criteria, numbered from 1; nothing was written", number, len(doneWhen))
	}
	if text != "" && !Same(text, textfmt.OneLine(doneWhen[number-1])) {
		return "", fmt.Errorf("criterion %d is %q but the text given names another one; nothing was written", number, doneWhen[number-1])
	}
	return doneWhen[number-1], nil
}

// Replacement validates a whole list while keeping an unchanged criterion's stored text.
func Replacement(current, requested []string) ([]string, error) {
	var next []string
	for _, text := range requested {
		text = textfmt.OneLine(text)
		if text == "" {
			return nil, errors.New("done_when: each criterion must be non-empty")
		}
		if slices.ContainsFunc(next, func(c string) bool { return Same(c, text) }) {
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
