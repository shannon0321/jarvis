package textfmt

import (
	"strings"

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
	if strings.Contains(s, "<") {
		s = systemProseLead.ReplaceAllString(s, "")
		s = internalProseBlock.ReplaceAllString(s, "")
		s = clippedProseBlock.ReplaceAllString(s, "")
	}
	if strings.Contains(s, "[it says ") {
		s = legacyClaim.ReplaceAllString(s, "")
	}
	return strings.TrimSpace(s)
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
