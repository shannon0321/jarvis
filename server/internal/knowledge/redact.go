package knowledge

import (
	"math"
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

type fixedMask struct {
	expression  *lazyre.Regexp
	replacement string
}

var fixedMasks = []fixedMask{
	{lazyre.New(`\b(?:ou|on)_[0-9a-f]{20,}\b`), "[REDACTED_LARK_USER_ID]"},
	{lazyre.New(`(?s)-----BEGIN (?:[A-Z]+ )*PRIVATE KEY-----.*?(?:-----END (?:[A-Z]+ )*PRIVATE KEY-----|$)`), "[REDACTED_PRIVATE_KEY]"},
	{lazyre.New(`(?s)-----BEGIN PUBLIC KEY-----.*?-----END PUBLIC KEY-----`), "[REDACTED_PUBLIC_KEY]"},
	{lazyre.New(`Bearer[ \t\r\n]+[A-Za-z0-9._-]{16,}`), "Bearer [REDACTED_TOKEN]"},
	{lazyre.New(`\beyJ[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`), "[REDACTED_JWT]"},
	{lazyre.New(`\b(?:ghp_|github_pat_|sk-)[A-Za-z0-9_-]{12,}\b`), "[REDACTED_API_KEY]"},
	{lazyre.New(`\bAKIA[0-9A-Z]{16}\b`), "[REDACTED_AWS_ACCESS_KEY]"},
	{lazyre.New(`\bcli_[0-9a-f]{16,}\b`), "[REDACTED_FEISHU_APP_ID]"},
	{lazyre.New(`(?i)((?:postgres(?:ql)?|mysql|redis)://)[^\s@/]+@`), "${1}[REDACTED]@"},
	{lazyre.New(`(?i)((?:api[_-]?key|secret|token|ak|sk)\s*[:=]\s*)["']?[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}["']?`), "${1}[REDACTED_SECRET]"},
	{lazyre.New(`(?i)(token\s*\\?=\s*)["']?[0-9a-f]{32}["']?`), "${1}[REDACTED_SECRET]"},
}

var (
	credentialURI     = lazyre.New(`(?i)\b([a-z][a-z0-9+.-]{0,30}://)[a-z0-9._~%+-]{0,128}:([a-z0-9._~%+!$&*=\-]{1,256})@`)
	secretValue       = lazyre.New(`(?i)([\p{L}\p{N}_.-]*(?:secret|api[_-]?key|access[_-]?key|private[_-]?key|salt|credential|密钥|令牌)[\p{L}\p{N}_.-]*["'` + "`" + `]?[ \t]*[:=：][ \t]*["'` + "`" + `]?)([A-Za-z0-9+/_=\-]{16,})`)
	passwordValue     = lazyre.New(`(?i)([\p{L}\p{N}_.-]*(?:password|passwd|pwd|密码|口令)[\p{L}\p{N}_.-]*["'` + "`" + `]?[ \t]*[:=：][ \t]*["'` + "`" + `]?)([^\s"'\x60,;，；）)]{8,})`)
	environmentSecret = lazyre.New(`\b([A-Z0-9_]*(?:API[_-]?KEY|SECRET|TOKEN)[A-Z0-9_]*[ \t]*=[ \t]*)["']?([A-Za-z0-9._+/=\-]{12,})["']?`)
	keyParts          = lazyre.New(`[_.\-/+=]`)
	characterRuns     = lazyre.New(`[0-9]+|[^0-9]+`)
	wordHumps         = lazyre.New(`[A-Z]?[a-z]+|[A-Z]+`)
)

// maskTexts is everything a mask may put in the place of a text.
var maskTexts = sync.OnceValue(func() string {
	texts := "[REDACTED PATH] [REDACTED]@ [REDACTED_SECRET]"
	for _, rule := range fixedMasks {
		texts += " " + rule.replacement
	}
	return texts
})

func redact(text, root string) string {
	if root != "" {
		text = strings.ReplaceAll(text, root, "[REDACTED PATH]")
	}
	for _, rule := range fixedMasks {
		text = rule.expression.ReplaceAllString(text, rule.replacement)
	}
	text = applyMask(text, credentialURI, func(value string) bool {
		return !placeholder(value) && !(numeric(value) && len(value) <= 5)
	}, "[REDACTED]@")
	text = applyMask(text, secretValue, func(value string) bool {
		return !placeholder(value) && !location(value) && entropy(value) >= 3 && generated(value)
	}, "[REDACTED_SECRET]")
	text = applyMask(text, passwordValue, likelyPassword, "[REDACTED_SECRET]")
	return applyMask(text, environmentSecret, func(value string) bool {
		return !placeholder(value) && !strings.HasPrefix(strings.ToLower(value), "xxx")
	}, "[REDACTED_SECRET]")
}

// sensitive is the first line of text that redact changes, as redact shows it.
func sensitive(text, root string) string {
	before := strings.Split(text, "\n")
	for i, line := range strings.Split(redact(text, root), "\n") {
		if i >= len(before) || line != before[i] {
			return snippet(line, max(0, strings.Index(line, "[REDACTED")), 120)
		}
	}
	return ""
}

func applyMask(text string, expression *lazyre.Regexp, redactValue func(string) bool, marker string) string {
	return expression.ReplaceAllStringFunc(text, func(raw string) string {
		parts := expression.FindStringSubmatch(raw)
		if !redactValue(parts[2]) {
			return raw
		}
		return parts[1] + marker
	})
}

func placeholder(value string) bool {
	value = strings.Trim(value, "\"'`")
	if value == "" || strings.ContainsRune("<[${%*", rune(value[0])) {
		return true
	}
	lower := strings.ToLower(value)
	if strings.HasPrefix(lower, "your") || slices.Contains(strings.Fields("password passwd pass pwd secret token key user username changeme example sample test default none null xxx xxxx"), lower) {
		return true
	}
	return len(frequencies(value)) <= 2
}

func numeric(value string) bool {
	return value != "" && !strings.ContainsFunc(value, func(r rune) bool { return r < '0' || r > '9' })
}

func generated(value string) bool {
	for _, part := range keyParts.Split(value, -1) {
		if len(part) < 8 || numeric(part) {
			continue
		}
		var words strings.Builder
		var digits int
		for _, run := range characterRuns.FindAllString(part, -1) {
			if numeric(run) {
				digits++
			} else {
				words.WriteString(run)
			}
		}
		humps := len(wordHumps.FindAllString(words.String(), -1))
		if digits > 2 || humps == 0 || words.Len() < 3*humps {
			return true
		}
	}
	return false
}

func location(value string) bool {
	return strings.HasPrefix(value, "./") || strings.HasPrefix(value, "../") ||
		strings.HasPrefix(value, "~") || strings.Contains(value, "://") ||
		strings.HasPrefix(value, "/") && !generated(value)
}

func likelyPassword(value string) bool {
	if strings.ContainsFunc(value, func(r rune) bool { return r > unicode.MaxASCII }) ||
		placeholder(value) || location(value) || entropy(value) < 2.5 ||
		!strings.ContainsFunc(value, unicode.IsLetter) {
		return false
	}
	return generated(value) || strings.ContainsFunc(value, func(r rune) bool {
		return unicode.IsDigit(r) || !unicode.IsLetter(r) && !strings.ContainsRune("_-.", r)
	})
}

func frequencies(value string) map[rune]int {
	counts := make(map[rune]int)
	for _, r := range value {
		counts[r]++
	}
	return counts
}

func entropy(value string) float64 {
	counts := frequencies(value)
	total := 0
	for _, count := range counts {
		total += count
	}
	var result float64
	for _, count := range counts {
		fraction := float64(count) / float64(total)
		result -= fraction * math.Log2(fraction)
	}
	return result
}
