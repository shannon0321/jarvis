package assistant

import (
	"fmt"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
)

const (
	// briefAnswerRunes is how much of the model's answer the plain-text notification quotes at the top.
	briefAnswerRunes = 1500
	// timeKeyLayout writes the time a "Please verify" ask was made: compared back to the ask by value.
	timeKeyLayout = "2006-01-02T15:04:05.999999999Z07:00"
)

// briefPlainWithHeader renders the plain-text body for a routine notification (including the model-failure fallback).
// Required owner waits and disabled routines are never clipped; optional trailing sections are clipped to reportFallbackMax.
func (s *Service) briefPlainWithHeader(f *briefFacts, label, answer, header string) string {
	l := f.l
	plain := []string{label}
	if header != "" {
		plain = []string{header, label}
	}
	if answer = strings.TrimSpace(answer); answer != "" {
		plain = append(plain, clip(answer, briefAnswerRunes))
	}

	addSection := func(head string, lines []string, total int) {
		plain = append(plain, "**"+head+"**")
		if total == 0 {
			return
		}
		shown := min(len(lines), briefRowsMax)
		plain = append(plain, lines[:shown]...)
		if more := total - shown; more > 0 {
			plain = append(plain, i18n.T(l, "assistant-briefing.board_more", i18n.Args{"count": more}))
		}
	}

	if len(f.NorthStarLines) > 0 {
		addSection(i18n.T(l, "assistant-north_star.heading"), f.NorthStarLines, len(f.NorthStarLines))
	}

	confirmations := append([]string{f.Confirmations.summary(l)}, f.ConfirmationLines...)
	addSection(i18n.T(l, "assistant-confirmations.heading"), confirmations, len(confirmations))

	if f.WaitingUnknown {
		plain = append(plain, i18n.T(l, "assistant-briefing.waiting_unknown"))
	} else {
		var waiting []string
		for i, r := range f.Waiting {
			waiting = append(waiting, boardRowPlain(l, i+1, r))
		}
		addSection(i18n.T(l, "assistant-briefing.head_waiting", i18n.Args{"n": len(f.Waiting)}), waiting, len(f.Waiting))
	}

	if len(f.Directions) > 0 {
		plain = append(plain, i18n.T(l, "assistant-briefing.head_directions"))
		for _, d := range f.Directions {
			plain = append(plain, i18n.T(l, "assistant-briefing.direction_head", i18n.Args{"name": d.Name, "open": d.Open, "active": d.Active, "undispatched": d.Undispatched}))
			for _, w := range d.Waits {
				row := w.Line
				if boardLinkOK(w.Link) {
					row += " · " + w.Link
				}
				plain = append(plain, row)
			}
			if d.More > 0 {
				plain = append(plain, i18n.T(l, "assistant-briefing.direction_more", i18n.Args{"n": d.More}))
			}
		}
	}
	if len(f.DisabledRoutines) > 0 {
		plain = append(plain, i18n.T(l, "assistant-briefing.head_disabled"))
		for _, r := range f.DisabledRoutines {
			plain = append(plain, r.Line)
		}
	}
	requiredPlain := len(plain)

	var past []string
	for _, x := range f.Failed {
		past = append(past, f.failedLine(x))
	}
	for _, d := range f.Done {
		past = append(past, i18n.T(l, "assistant-briefing.done_line", i18n.Args{"title": clip(oneLine(d.Title), 60), "time": f.clock(d.At)}))
	}
	pastHead := i18n.T(l, "assistant-briefing.head_past", i18n.Args{"hours": int(briefWindow / time.Hour), "done": f.DoneTotal, "failed": f.FailedTotal})
	addSection(pastHead, past, f.DoneTotal+f.FailedTotal)

	var accept []string
	for i, r := range f.Accept {
		accept = append(accept, boardRowPlain(l, i+1, r))
	}
	addSection(i18n.T(l, "assistant-briefing.head_accept", i18n.Args{"n": len(f.Accept)}), accept, len(f.Accept))

	if f.UnshippedTotal > 0 {
		var unshipped []string
		for i, u := range f.Unshipped {
			line := fmt.Sprintf("%d. %s · %s", i+1, clip(oneLine(u.Title), 60), i18n.T(l, "assistant-briefing.unshipped_"+u.State))
			if boardLinkOK(u.PRURL) {
				line += " · " + u.PRURL
			}
			unshipped = append(unshipped, line)
		}
		addSection(i18n.T(l, "assistant-briefing.head_unshipped", i18n.Args{"n": f.UnshippedTotal}), unshipped, f.UnshippedTotal)
	}

	if f.LaterTotal > 0 {
		var later []string
		for i, r := range f.Later {
			later = append(later, boardRowPlain(l, i+1, r))
		}
		addSection(i18n.T(l, "assistant-briefing.head_later", i18n.Args{"n": f.LaterTotal}), later, f.LaterTotal)
	}

	if f.ProgressTotal > 0 {
		var working []string
		for i, p := range f.Progress {
			working = append(working, fmt.Sprintf("%d. %s", i+1, clip(oneLine(p.Title), 60)))
		}
		addSection(i18n.T(l, "assistant-briefing.head_progress", i18n.Args{"n": f.ProgressTotal}), working, f.ProgressTotal)
	}

	if required := strings.Join(plain[:requiredPlain], "\n"); len([]rune(required)) > reportFallbackMax {
		return required
	}
	return clip(strings.Join(plain, "\n"), reportFallbackMax)
}

// clock is t as the owner's time of day.
func (f *briefFacts) clock(t time.Time) string { return t.In(f.loc).Format("15:04") }

// failedLine is one thing that did not go through, as a plain-text line.
func (f *briefFacts) failedLine(x todayFailed) string {
	key := "failed_task"
	switch {
	case x.Kind == "routine" && x.Skipped:
		key = "failed_skipped"
	case x.Kind == "routine":
		key = "failed_run"
	}
	line := i18n.T(f.l, "assistant-briefing."+key, i18n.Args{"title": clip(oneLine(x.Title), 60), "time": f.clock(x.At)})
	if x.Why != "" {
		line += " — " + x.Why
	}
	return line
}

// boardRowPlain is a row as one line of the plain-text briefing.
func boardRowPlain(l i18n.Lang, n int, r boardRow) string {
	return fmt.Sprintf("%d. %s · %s · %s", n, r.summary, i18n.T(l, "assistant-briefing.board_waited", i18n.Args{"wait": boardWait(l, r.waited)}), r.from)
}

// countsIn is the counts the push and the chat list say, in l: "waiting for you 3 · not through 1 · to verify 2".
func (f *briefFacts) countsIn(l i18n.Lang) string {
	var parts []string
	add := func(key string, n int) {
		if n > 0 {
			parts = append(parts, i18n.T(l, "assistant-briefing."+key, i18n.Args{"n": n}))
		}
	}
	if !f.WaitingUnknown {
		add("count_waiting", len(f.Waiting))
	}
	add("count_failed", f.FailedTotal)
	add("count_done", f.DoneTotal)
	add("count_accept", len(f.Accept))
	add("count_unshipped", f.UnshippedTotal)
	add("count_later", f.LaterTotal)
	if len(parts) == 0 {
		return i18n.T(l, "assistant-briefing.count_none")
	}
	return strings.Join(parts, i18n.T(l, "assistant-briefing.count_sep"))
}
