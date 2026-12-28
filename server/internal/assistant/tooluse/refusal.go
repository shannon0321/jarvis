package tooluse

import (
	"bytes"
	"cmp"
	"encoding/json"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/redact"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

const (
	maxRefusals  = 5   // reasons kept of a tool, by runtime and day: the first ones
	refusalBytes = 200 // of a reason
	callText     = 20  // bytes a text of the call has at least to be cut from a refusal that repeats it
	leftOut      = "…"
)

var (
	// quoted is how a refusal repeats what somebody wrote in quotes (ASCII, curly, or CJK corner quotes).
	quoted = lazyre.New(`"(?:[^"\\]|\\.)*(?:"|$)|\x{201c}[^\x{201d}]*(?:\x{201d}|$)|\x{300c}[^\x{300d}]*(?:\x{300d}|$)`)
	// counted is a number or an id, which would make every refusal a reason of its own.
	counted = lazyre.New(`[0-9a-f]{8,}|\b[0-9]+\b`)
)

// maskParens replaces parenthesized groups of any nesting depth (including an unclosed group to the end of s) with leftOut.
func maskParens(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			if depth == 0 {
				b.WriteString(leftOut)
			}
			depth++
		case ')':
			if depth > 0 {
				depth--
			} else {
				b.WriteByte(')')
			}
		default:
			if depth == 0 {
				b.WriteByte(s[i])
			}
		}
	}
	return b.String()
}

// reason tells which refusal of a call with args this is: its first line, with the first item of a list under it, which is
// where task_plan says what is wrong. What it marks as somebody's words, a longer text of the call it repeats and what
// redact.Strict masks are left out, and numbers and ids are N.
func reason(refusal string, args json.RawMessage) string {
	if strings.TrimSpace(refusal) == "" {
		return ""
	}
	var answer struct{ Error string }
	if json.Unmarshal([]byte(refusal), &answer) == nil && answer.Error != "" {
		refusal = answer.Error // knowledge_create refuses in JSON
	}
	line, list, _ := strings.Cut(strings.TrimSpace(refusal), "\n")
	if strings.HasPrefix(list, "- ") {
		item, _, _ := strings.Cut(list, "\n")
		line += " " + item
	}
	clean := func(s string) string { return redact.Strict(textfmt.OneLine(s), leftOut) }
	line = clean(line)
	var needles []string
	seen := map[string]bool{}
	addNeedle := func(s string) {
		if s = clean(s); len(s) >= callText && !seen[s] {
			seen[s] = true
			needles = append(needles, s)
		}
	}
	call := json.NewDecoder(bytes.NewReader(args))
	for token, err := call.Token(); err == nil; token, err = call.Token() {
		raw, ok := token.(string)
		if !ok {
			continue
		}
		addNeedle(raw)
		if strings.Contains(raw, "\n") {
			for part := range strings.SplitSeq(raw, "\n") {
				addNeedle(part)
			}
		}
	}
	slices.SortFunc(needles, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	for _, text := range needles {
		line = strings.ReplaceAll(line, text, leftOut)
	}
	line = maskParens(quoted.ReplaceAllString(line, leftOut))
	line = counted.ReplaceAllString(line, "N")
	return textfmt.ClipBytes(line, refusalBytes)
}
