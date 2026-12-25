// Package pasteparse reads the parts of a pasted provider configuration that need no knowledge of the assistant: which
// names and values are secrets and are left out of a draft, and what a curl command line says. It is pure.
package pasteparse

import (
	"slices"
	"strings"
	"unicode"
)

// secretWords: a header's or a variable's name holding one of these (any case, separators aside) may name a
// secret. A false positive only names one more thing left out.
var secretWords = []string{"KEY", "TOKEN", "AUTH", "SECRET", "PASS", "COOKIE", "SESSION", "BEARER", "CREDENTIAL",
	"JWT", "SIGNATURE"}

// HoldsSecretWord: s, upper-cased and without - _ . and blanks (XApiKey, X-Access-Token, x.api.key), holds one of
// secretWords.
func HoldsSecretWord(s string) bool {
	s = strings.ToUpper(strings.Map(func(r rune) rune {
		if r == '-' || r == '_' || r == '.' || unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s))
	return slices.ContainsFunc(secretWords, func(w string) bool { return strings.Contains(s, w) })
}

// NameWords is a name's words, upper-cased: split at - _ . and blanks and where camelCase starts a word (XApiKey:
// X, API, KEY; bypassPermissions: BYPASS, PERMISSIONS).
func NameWords(s string) []string {
	var words []string
	var cur []rune
	rs := []rune(s)
	for i, r := range rs {
		sep := r == '-' || r == '_' || r == '.' || unicode.IsSpace(r)
		// An upper-case letter after a lower-case one or a digit, or one that starts a word after an acronym (the A of XApi).
		starts := i > 0 && unicode.IsUpper(r) && (unicode.IsLower(rs[i-1]) || unicode.IsDigit(rs[i-1]) ||
			unicode.IsUpper(rs[i-1]) && i+1 < len(rs) && unicode.IsLower(rs[i+1]))
		if (sep || starts) && len(cur) > 0 {
			words, cur = append(words, strings.ToUpper(string(cur))), nil
		}
		if !sep {
			cur = append(cur, r)
		}
	}
	if len(cur) > 0 {
		words = append(words, strings.ToUpper(string(cur)))
	}
	return words
}

// headerWords: a header name with one of these as a word (NameWords) names a secret too, beyond
// secretWords (X-Api, X-Access, X-Sig, X-Otp…).
var headerWords = []string{"PWD", "HMAC", "SIG", "SIGNATURE", "OTP", "SID", "ACCESS", "API"}

// SecretHeader: a header that is a credential, by its name (secretWords, headerWords) or its value
// (SecretValue).
func SecretHeader(name, value string) bool {
	return HoldsSecretWord(name) || slices.ContainsFunc(NameWords(name), func(w string) bool { return slices.Contains(headerWords, w) }) ||
		SecretValue(value)
}

// valuePrefixes start the keys of common services (OpenAI-style sk-, GitHub, Slack, AWS, Google, GitLab).
var valuePrefixes = []string{"sk-", "ghp_", "gho_", "ghs_", "github_pat_", "xox", "AKIA", "AIza", "glpat-"}

// SecretValue: v looks like a secret whatever it is named: it holds a Bearer credential (any case) or starts like a
// common service's key.
func SecretValue(v string) bool {
	v = strings.TrimSpace(v)
	return strings.Contains(strings.ToLower(v), "bearer ") ||
		slices.ContainsFunc(valuePrefixes, func(p string) bool { return strings.HasPrefix(v, p) })
}

// SecretEnv: a variable a paste leaves out as a credential on top of importEnv's rules: its name holds one of
// secretWords, a word TOKENS aside (CLAUDE_CODE_MAX_OUTPUT_TOKENS is a number), has a word PAT or PWD
// (GITHUB_PAT, OPENAIKEY, ACCESSTOKEN, RELAY_AUTH, SESSIONID) or ends in _HEADERS (OTEL_EXPORTER_OTLP_HEADERS); or
// its value looks like a secret (SecretValue).
func SecretEnv(name, value string) bool {
	words := strings.Split(strings.ToUpper(name), "_")
	if slices.Contains(words, "PAT") || slices.Contains(words, "PWD") || strings.HasSuffix(strings.ToUpper(name), "_HEADERS") ||
		SecretValue(value) {
		return true
	}
	return HoldsSecretWord(strings.Join(slices.DeleteFunc(words, func(w string) bool { return w == "TOKENS" }), ""))
}

// OptionWords: an option named with one of these as a word (NameWords) takes a secret: --api-key, --token.
var OptionWords = []string{"KEY", "APIKEY", "TOKEN", "AUTH", "SECRET", "PASSWORD", "PASS", "PASSWD", "PWD", "COOKIE",
	"BEARER", "CREDENTIAL", "CREDENTIALS", "JWT"}
