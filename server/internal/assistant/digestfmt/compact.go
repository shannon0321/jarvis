package digestfmt

import (
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

const (
	maxTrackedRuleSessions = 1024
	// AcceptedPointerMaxBytes is the strict byte ceiling for a single rendered sigAccepted block.
	AcceptedPointerMaxBytes = 300
	acceptedPointerTarget   = AcceptedPointerMaxBytes - 4 // leave headroom for multi-digit block numbers
)

// AcceptedInput carries the completion facts rendered into a compact sigAccepted pointer.
type AcceptedInput struct {
	ID, Title              string
	Outcome, Reason        string
	By, Agent, PR, PRState string
	Quiet                  bool
}

// AcceptedEntry builds a sigAccepted SuperviseEntry whose rendered Main block
// stays strictly under AcceptedPointerMaxBytes while preserving task title,
// todo_id, status/acceptor, PR link (if any), one-sentence conclusion, and a
// todo_get lookup hint.
func AcceptedEntry(in AcceptedInput) prompts.SuperviseEntry {
	title := textfmt.OneLine(in.Title)
	reason := firstSentence(in.Reason)

	build := func(t, r string) prompts.SuperviseEntry {
		detail := prompts.RenderTodoAccepted(prompts.TodoAccepted{
			Outcome: in.Outcome,
			Reason:  r,
			By:      in.By,
			Agent:   in.Agent,
			PR:      in.PR,
			PRState: in.PRState,
			TodoID:  in.ID,
		})
		return prompts.SuperviseEntry{
			ID:     in.ID,
			Title:  t,
			Kind:   "accepted",
			Detail: detail,
			Quiet:  in.Quiet,
		}
	}
	blockLen := func(e prompts.SuperviseEntry) int {
		blocks := prompts.SuperviseBlocks([]prompts.SuperviseEntry{e}, prompts.SuperviseForMain)
		if len(blocks) == 0 {
			return 0
		}
		return len(prompts.RenderSuperviseBlock(blocks[0]))
	}

	e := build(title, reason)
	if blockLen(e) <= acceptedPointerTarget {
		return e
	}

	// Keep todo_id, status/acceptor, PR link, and todo_get intact; trim oversized title first.
	const maxTitleBytes = 64
	if len(title) > maxTitleBytes {
		title = clipUTF8Bytes(title, maxTitleBytes)
		e = build(title, reason)
		if blockLen(e) <= acceptedPointerTarget {
			return e
		}
	}

	// Fit the one-sentence conclusion into the remaining byte budget.
	if reason != "" {
		baseNoReason := blockLen(build(title, ""))
		const minReasonBytes = 12
		avail := acceptedPointerTarget - baseNoReason - 2 // "; " or ": "
		if avail >= minReasonBytes {
			reason = clipUTF8Bytes(reason, avail)
		} else {
			reason = ""
		}
		e = build(title, reason)
		if blockLen(e) <= acceptedPointerTarget {
			return e
		}
	}

	// Final guard: trim title further if a very long PR URL still pushes over budget.
	if over := blockLen(e) - acceptedPointerTarget; over > 0 && len(title) > 12 {
		title = clipUTF8Bytes(title, max(len(title)-over, 12))
		e = build(title, reason)
	}
	return e
}

func firstSentence(s string) string {
	for _, line := range strings.Split(strings.TrimSpace(s), "\n") {
		if line = textfmt.OneLine(line); line != "" {
			s = line
			break
		}
	}
	s = textfmt.OneLine(s)
	if s == "" {
		return ""
	}
	for i, r := range s {
		switch r {
		case '。', '！', '？':
			return strings.TrimSpace(s[:i+utf8.RuneLen(r)])
		case '.', '!', '?':
			if next := i + 1; next < len(s) && s[next] == ' ' {
				return strings.TrimSpace(s[:next])
			}
		}
	}
	return s
}

func clipUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	const ellipsis = "…"
	if maxBytes <= len(ellipsis) {
		n := 0
		for _, r := range s {
			rl := utf8.RuneLen(r)
			if n+rl > maxBytes {
				break
			}
			n += rl
		}
		return s[:n]
	}
	limit := maxBytes - len(ellipsis)
	n := 0
	for _, r := range s {
		rl := utf8.RuneLen(r)
		if n+rl > limit {
			break
		}
		n += rl
	}
	return strings.TrimRight(s[:n], " ,;:") + ellipsis
}

// RuleMemory remembers which supervision signal kinds have already had their
// "How to handle" boilerplate shown to each session since startup or compaction.
type RuleMemory struct {
	next    uint64
	readers map[string]*reader
	mu      sync.Mutex
}

// Reset forgets all shown signal kinds for session (for example after compaction).
func (m *RuleMemory) Reset(session string) {
	if session == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.readers, session)
}
