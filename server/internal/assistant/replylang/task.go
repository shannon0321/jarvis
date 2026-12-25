package replylang

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

// A task that states its reply language overrides the owner's setting for its supervisor: a role block asking for the
// other one would contradict the brief. Only explicit directions about replies count, never a language asked of the
// product being built ("the UI is in English").
var directions = []struct {
	language string
	pattern  *lazyre.Regexp
}{
	{"English", direction(`english`)},
	{"Simplified Chinese", direction(`(?:simplified\s+)?chinese`)},
	{"English", lazyre.New(`(?:(?:用|使用|以)(?:英文|英语)(?:回复|回答|汇报|报告|答复)|(?:回复|回答|汇报|报告)(?:一律|全部|请)?(?:用|使用)(?:英文|英语))`)},            // i18n-ignore: matched in the task's own words
	{"Simplified Chinese", lazyre.New(`(?:(?:用|使用|以)(?:简体)?中文(?:回复|回答|汇报|报告|答复)|(?:回复|回答|汇报|报告)(?:一律|全部|请)?(?:用|使用)(?:简体)?中文)`)}, // i18n-ignore: matched in the task's own words
}

// direction matches an English sentence asking for replies in language.
func direction(language string) *lazyre.Regexp {
	const replies = `(?:(?:all|your)\s+(?:your\s+)?(?:responses|replies|reports|progress|summaries|communication)|reply\s+language)`
	return lazyre.New(`(?i)(?:\b(?:reply|respond|answer)(?:\s+(?:only|strictly|always))?\s+(?:only\s+)?in\s+` + language + `\b` +
		`|\b` + replies + `\b[^.\n]{0,100}?(?:\bin\s+|:\s*)` + language + `\b)`)
}

// negated are the words that turn a direction around when they stand just before it.
var negated = lazyre.New(`(?i)(?:\bnot|n't|\bnever|不要|别|勿)\s*$`) // i18n-ignore: matched in the task's own words

// Requested is the reply language texts ask for, one of Choices; "" when they ask for none, or for both.
func Requested(texts ...string) string {
	found := ""
	text := strings.Join(texts, "\n")
	for _, d := range directions {
		for _, at := range d.pattern.FindAllStringIndex(text, -1) {
			if negated.MatchString(text[max(0, at[0]-16):at[0]]) {
				continue
			}
			if found != "" && found != d.language {
				return ""
			}
			found = d.language
		}
	}
	return found
}

// ForTask is the reply language of the supervisor of a task whose words are texts: the one they ask for, else fallback.
func ForTask(fallback string, texts ...string) string {
	if asked := Requested(texts...); asked != "" {
		return asked
	}
	return fallback
}
