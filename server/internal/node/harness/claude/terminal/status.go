package terminal

import (
	"math"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/screen"
)

// Claude Code's status line while it works (AGENTS/protocol/protocol.md "Live status"): a spinner, the verb with an ellipsis and, in
// parentheses, the parts it has right now separated by "·":
//
//	✻ Frosting… (16m 15s · ↓ 22.8k tokens · thinking with xhigh effort)
//
// Only the screen has it (the transcript does not), so the node reads it off the pane while a client watches.

var (
	// statusLineRE: a spinner at column 0, the verb, "…" (or "..."), and the rest. Claude's own output starts with
	// "⏺", tool results and tips are indented, and what the user wrote starts with "❯" or ">": none of those match.
	statusLineRE = lazyre.New(`^(\S) +([^\s….(][^….(]*?)(?:…|\.\.\.)\s*(.*)$`)
	retryLineRE  = lazyre.New(`^(\S) +(.+) · (?i:retrying) in \d+(?:\.\d+)?s · attempt (\d+)/(\d+)\s*$`)
	durationRE   = lazyre.New(`^(?:(\d+)h)?\s*(?:(\d+)m)?\s*(?:(\d+)s)?$`)
	tokensRE     = lazyre.New(`^([↓↑])\s*([\d.,]+)\s*([kKmM]?)\s*tokens?$`)
)

// notSpinner are the column-0 marks Claude draws that are not a spinner: its replies, the prompt, quotes, tool output.
const notSpinner = "⏺❯>⎿│|─━╭╰"

// ParseStatus finds the status line above Claude Code's input box and reads it. Rows are taken from the box's
// top rule upwards: blank and indented rows (the tip, the todo list, a right-aligned "/goal" pill) are skipped, and
// the first row that starts at column 0 is the status line or there is none — so a status line quoted further up in
// the conversation is never taken for the live one.
func ParseStatus(text string) (proto.SessionLive, bool) {
	lines := screen.AboveInputBox(text)
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimRight(lines[i], " \t\u00a0")
		if l == "" || l[0] == ' ' || l[0] == '\t' {
			continue
		}
		return parseStatusLine(l)
	}
	return proto.SessionLive{}, false
}

func parseStatusLine(line string) (proto.SessionLive, bool) {
	if live, ok := parseRetryStatusLine(line); ok {
		return live, true
	}
	m := statusLineRE.FindStringSubmatch(line)
	if m == nil {
		return proto.SessionLive{}, false
	}
	spin, _ := utf8.DecodeRuneInString(m[1])
	if unicode.IsLetter(spin) || unicode.IsDigit(spin) || strings.ContainsRune(notSpinner, spin) {
		return proto.SessionLive{}, false
	}
	live := proto.SessionLive{Verb: strings.TrimSpace(m[2])}
	rest := strings.TrimSpace(m[3])
	if rest == "" {
		return live, true
	}
	inside, ok := strings.CutPrefix(rest, "(")
	closing := strings.IndexByte(inside, ')')
	if !ok || closing < 0 {
		return proto.SessionLive{}, false // text after the verb that is not its parenthesis: not a status line
	}
	for _, part := range strings.Split(inside[:closing], "·") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if strings.HasPrefix(part, "thinking") {
			live.Thinking = true
		} else if d, ok := strings.CutPrefix(part, "thought for "); ok {
			live.ThoughtS, _ = parseDuration(d)
		} else if t := tokensRE.FindStringSubmatch(part); t != nil {
			if t[1] == "↓" { // ↑ is the input sent so far, not what it wrote
				live.TokensDown = parseCount(t[2], t[3])
			}
		} else if s, ok := parseDuration(part); ok {
			live.ElapsedS = s
		} // anything else ("esc to interrupt", hints) is not ours
	}
	return live, true
}

// parseRetryStatusLine reads the retry banner Claude draws above the same input box while the request is still
// running: "✻ 429 … · retrying in 4s · attempt 5/10". Only facts on the screen become live state; the countdown is
// deliberately left out, so a new attempt (not elapsed time) is what changes the value.
func parseRetryStatusLine(line string) (proto.SessionLive, bool) {
	m := retryLineRE.FindStringSubmatch(line)
	if m == nil {
		return proto.SessionLive{}, false
	}
	spin, _ := utf8.DecodeRuneInString(m[1])
	if unicode.IsLetter(spin) || unicode.IsDigit(spin) || strings.ContainsRune(notSpinner, spin) {
		return proto.SessionLive{}, false
	}
	attempt, attemptErr := strconv.Atoi(m[3])
	maxAttempts, maxErr := strconv.Atoi(m[4])
	message := strings.TrimSpace(m[2])
	if attemptErr != nil || maxErr != nil || attempt <= 0 || maxAttempts <= 0 || message == "" {
		return proto.SessionLive{}, false
	}
	return proto.SessionLive{RetryError: message, RetryAttempt: attempt, RetryMax: maxAttempts}, true
}

// parseDuration reads "2s", "1m 5s", "1h 2m 3s" (and "2m", "1h") as seconds.
func parseDuration(s string) (int, bool) {
	m := durationRE.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil || m[1]+m[2]+m[3] == "" {
		return 0, false
	}
	h, _ := strconv.Atoi(m[1])
	mi, _ := strconv.Atoi(m[2])
	sec, _ := strconv.Atoi(m[3])
	return h*3600 + mi*60 + sec, true
}

// parseCount reads "22.8" "k" as 22800 ("1,234" as 1234).
func parseCount(num, unit string) int {
	f, err := strconv.ParseFloat(strings.ReplaceAll(num, ",", ""), 64)
	if err != nil {
		return 0
	}
	switch unit {
	case "k", "K":
		f *= 1e3
	case "m", "M":
		f *= 1e6
	}
	return int(math.Round(f))
}
