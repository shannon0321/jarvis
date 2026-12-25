package prompts

import (
	"fmt"
	"slices"
	"unicode/utf8"
)

// SuperviseRepliesBytes is how much the last replies of the Agents one supervision message tells of take together. All
// else in it is bounded where it comes in (a report, its evidence, a criterion's) and goes whole: a reader given a part
// of what it has to act on spends a round over its whole context on reading the rest. Nine in ten replies are shorter
// than this.
const SuperviseRepliesBytes = 8 * 1024

// boundReplies cuts the last replies in entries that are over their share, shortest first: what a short one does not
// need goes to the longer ones.
func boundReplies(entries []SuperviseEntry) {
	order := make([]int, len(entries))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return len(entries[a].Last) - len(entries[b].Last) })
	room := SuperviseRepliesBytes
	for n, i := range order {
		e := &entries[i]
		if share := room / (len(order) - n); len(e.Last) > share {
			e.Last, e.LastWhole = clipHeadTail(e.Last, share), false
		}
		room -= len(e.Last)
	}
}

// clipHeadTail is s within limit bytes: its first three fifths and its last two, where a reply says what was done and
// what is left, around how many characters are left out.
func clipHeadTail(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	const mark = " … [omitted %d chars] … "
	room := max(limit-len(mark)-8, 0)
	head, tail := room*3/5, len(s)-room*2/5
	for !utf8.RuneStart(s[head]) {
		head--
	}
	for tail < len(s) && !utf8.RuneStart(s[tail]) {
		tail++
	}
	return s[:head] + fmt.Sprintf(mark, utf8.RuneCountInString(s[head:tail])) + s[tail:]
}
