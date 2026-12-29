package textfmt

import (
	"strings"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

// legacySilentReply recognizes markers in saved patrol transcripts.
func legacySilentReply(s string) bool {
	s = silentReplyToken(s)
	// Bound the uppercase copy to the length of the longest reserved token.
	if len(s) > len("[NOTHING_TO_REPORT]") {
		return false
	}
	switch strings.ToUpper(s) {
	case "SILENT", "[SILENT]", "[NO_NEW_DMS]", "NO_NEW_DMS", "[NO_UPDATES]", "NO_UPDATES",
		"[NO_ACTION]", "NO_ACTION", "[NOTHING_TO_REPORT]", "NOTHING_TO_REPORT":
		return true
	}
	return false
}

func silentReplyToken(s string) string {
	const decoration = "`*_\"'\u201c\u201d\u2018\u2019"
	s = strings.Trim(strings.TrimSpace(s), decoration)
	s = strings.TrimRight(s, ".\u3002!\uff01;\uff1b")
	return strings.TrimSpace(strings.Trim(strings.TrimSpace(s), decoration))
}

var (
	internalProseBlock = lazyre.New(`(?s)<SYSTEM_MESSAGE\b[^>]*>.*?</SYSTEM_MESSAGE>|<persona-(?:context|envelope|supervision|view-errors)\b[^>]*>.*?</persona-(?:context|envelope|supervision|view-errors)>|<attached_images>.*?</attached_images>|<persona-(?:supervision|side-conversation)\b[^>]*/>`)
	systemProseLead    = lazyre.New(`(?m)^The following is a <SYSTEM_MESSAGE> not actually sent by the user\. It is provided by the system as important information to pay attention to\.[ \t]*\r?\n*`)
	clippedProseBlock  = lazyre.New(`(?ms)(?:^|\n)[ \t]*<(?:SYSTEM_MESSAGE|persona-context|persona-envelope|persona-supervision|persona-view-errors|attached_images)\b[^>]*>.*\z`)
	legacyReport       = lazyre.New(`(?s)<closeout\b[^>]*>.*?</closeout>`)
	legacyClaim        = lazyre.New(`\s*\[it says (?:not )?(?:merged(?:, (?:not )?deployed)?|deployed)(?:; the hub found [^\]\r\n]+)?\]\s*$`)
)

// TranscriptProse removes model-only material from an assistant's presentation copy.
func TranscriptProse(s string) string {
	s = replyProse(s)
	if legacySilentReply(s) {
		return ""
	}
	return s
}

func replyProse(s string) string {
	s = WithoutModelProse(s)
	if strings.Contains(s, "[it says ") {
		s = legacyClaim.ReplaceAllString(s, "")
	}
	return strings.TrimSpace(s)
}

// WithoutModelProse strips the runtime's model-only wrappers from plain transcript text.
func WithoutModelProse(s string) string {
	if !strings.Contains(s, "<") {
		return s
	}
	s = systemProseLead.ReplaceAllString(s, "")
	s = internalProseBlock.ReplaceAllString(s, "")
	return clippedProseBlock.ReplaceAllString(s, "")
}

// InputPreview gives the first non-quote line for the navigation rail.
// The second result reports that only quoted text was available.
func InputPreview(text string) (string, bool) {
	var quote string
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, ">") {
			return boundInputPreview(line), false
		}
		if quote == "" {
			quote = line
		}
	}
	return boundInputPreview(strings.TrimSpace(strings.TrimPrefix(quote, ">"))), true
}

func boundInputPreview(line string) string {
	const maxUnits = 120
	units, end := 0, 0
	for i, r := range line {
		units++
		if r > 0xffff {
			units++
		}
		if units < maxUnits {
			end = i + utf8.RuneLen(r)
		}
		if units > maxUnits {
			return line[:end] + "…"
		}
	}
	return strings.Clone(line)
}

// TranscriptPreview is the readable portion of a stored turn.
func TranscriptPreview(s string) string {
	s = ReplyPreview(s)
	if legacySilentReply(s) {
		return ""
	}
	return s
}

// ReplyPreview is the readable portion of a current reply for a summary or notification.
func ReplyPreview(s string) string {
	if r, ok := FinalWorkReport(s); ok {
		s = s[:r.Start]
	}
	if strings.Contains(s, "<closeout") {
		s = legacyReport.ReplaceAllString(s, "")
	}
	return replyProse(s)
}
