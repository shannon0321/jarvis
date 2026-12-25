package assistant

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// reportLineMax is how long a progress line may be in a language: 30 characters in Chinese, 60 in the others.
func reportLineMax(locale string) int {
	if l := i18n.Lang(locale); i18n.Valid(l) && l != i18n.ZhHans {
		return 60
	}
	return 30
}

// reportLine extracts a concise first-line summary from a worker report without invoking any model.
func reportLine(locale, text string) string {
	return cleanReportLine(text, reportLineMax(locale))
}

// cleanReportLine formats the first non-empty line without quotes, Markdown marks, or a trailing full stop,
// clipped to at most twice max characters.
func cleanReportLine(out string, max int) string {
	line := ""
	for l := range strings.SplitSeq(out, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			line = l
			break
		}
	}
	line = strings.ReplaceAll(line, "**", "")
	line = strings.ReplaceAll(line, "`", "")
	line = strings.Trim(line, "「」『』《》\"'“”`*_# ") // i18n-ignore: quotes and Markdown marks stripped from report text
	line = strings.TrimRight(line, "。.")          // i18n-ignore: trailing full stop stripped from report text
	return clip(oneLine(line), 2*max)
}
