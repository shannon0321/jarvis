package tooluse

import (
	"bytes"
	"encoding/json"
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
	// marked is how a refusal repeats what somebody wrote: in quotes or in brackets, which may hold others.
	marked = lazyre.New(`"(?:[^"\\]|\\.)*(?:"|$)|“[^”]*(?:”|$)|「[^」]*(?:」|$)|\((?:[^()]|\([^()]*\))*(?:\)|$)`)
	// counted is a number or an id, which would make every refusal a reason of its own.
	counted = lazyre.New(`[0-9a-f]{8,}|\b[0-9]+\b`)
)

// reason tells which refusal of a call with args this is: its first line, with the first item of a list under it, which is
// where task_plan says what is wrong. What it marks as somebody's words, a longer text of the call it repeats and what
// redact.Strict masks are left out, and numbers and ids are N.
func reason(refusal string, args json.RawMessage) string {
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
	call := json.NewDecoder(bytes.NewReader(args))
	for token, err := call.Token(); err == nil; token, err = call.Token() {
		text, _ := token.(string)
		if text = clean(text); len(text) >= callText {
			line = strings.ReplaceAll(line, text, leftOut)
		}
	}
	line = counted.ReplaceAllString(marked.ReplaceAllString(line, leftOut), "N")
	return textfmt.ClipBytes(line, refusalBytes)
}
