// Package redact takes credentials out of free text before it is logged, stored, shown or handed to a model: a
// program's output, a command line, an error from outside. Text that has named fields goes by the names instead
// (proto.SecretKey, proto.RedactArgs). Each caller brings the mark its readers know.
package redact

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

const (
	// secretEnd says it at the end of any name: PGPASSWORD, accessToken, aws_secret_access_key. A name that only holds
	// one is not a secret's (max_tokens, PASSWORD_FILE).
	secretEnd = `password|passwd|passphrase|passcode|secret|token|(?:api|access)[ _-]?key`
	// secretName says it as a name of its own or after words joined by _ or -: MYSQL_PWD is a secret's, OLDPWD is not.
	secretName = `(?:[a-z0-9]+[_-])*(?:pwd|ticket|(?:secret|private)[_-]?key|access[_-]?key[_-]?id|credentials?|dsn|` +
		`session_?id)|(?:[a-z0-9]+[_-])+pat|(?:proxy-)?authorization|(?:set-)?cookie`
	// quotedValue is a quoted value whole, blanks and escaped quotes in it included, and cut off by the end of the text;
	// the first form is a value of JSON inside a JSON string.
	quotedValue = `\\"[^"\\]*(?:\\"|$)|"(?:[^"\\]|\\.)*(?:"|$)|'(?:[^'\\]|\\.)*(?:'|$)`
)

var (
	// scheme://user:password@host; a long user alone is a token (git@ is not)
	userPassword = lazyre.New(`([a-zA-Z][a-zA-Z0-9+.\-]*://[^/\s"'<>:@]*:)[^/\s"'<>]*@`)
	userToken    = lazyre.New(`([a-zA-Z][a-zA-Z0-9+.\-]*://)[^/\s"'<>:@]{8,}@`)
	// name=value, name: value, "name": "value"; an auth scheme goes with its credential
	named = lazyre.New(`(?i)((?:\b(?:` + secretName + `)|` + secretEnd + `)(?:\\?["'])?\s*[:=]\s*)(` + quotedValue +
		`|(?:bearer|basic|token)\s+[^\s"'&,;}]+|[^\s"'&,;}]+)`)
	// The short names say it only where they are certainly names: before = or quoted. "auth: not signed in" is prose.
	shortNamed = lazyre.New(`(?i)((?:\b|[?&])(?:key|auth|sid|sig|signature)(?:\\?["']\s*:|\s*=)\s*)(` + quotedValue + `|[^\s"'&,;}]+)`)
	// --password value: an option takes the next word
	option = lazyre.New(`(?i)((?:^|[\s"'])--?(?:` + secretName + `|[a-z0-9_-]*(?:` + secretEnd + `))\s+)(` + quotedValue + `|[^\s"'\-][^\s"']*)`)
	// curl -u user:password
	optionUser = lazyre.New(`(?i)((?:^|\s)(?:-u|--user|--proxy-user)(?:\s+|=)["']?[^\s:"']+:)[^\s"']+`)
	// Bearer x anywhere; "basic" and "token" are words too, so what follows has to look like a credential
	bearer = lazyre.New(`(?i)\b(bearer\s+)[a-z0-9._~+/=\-]{8,}`)
	scheme = lazyre.New(`(?i)\b((?:basic|token)\s+)([a-z0-9._~+/\-]{8,}=*)`)
	// tokens by their look: Persona's own, the well-known prefixes, JWTs
	known = lazyre.New(`\b(?:pext_[A-Za-z0-9_\-]{6,}|j[cdpx]_[A-Za-z0-9_\-]{20,}|sk-[A-Za-z0-9._\-]{4,}|` +
		`(?:[rs]k_|gh[oprsu]_|github_pat_|xox[abeoprs]-|glpat-|npm_|hf_|AKIA|AIza|ya29\.)[A-Za-z0-9._\-]{6,}|` +
		`eyJ[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}(?:\.[A-Za-z0-9_\-]*)?)`)
	// what only looks random: long hex, long runs with both letters and digits
	opaque = lazyre.New(`\b[0-9a-fA-F]{24,}\b|[A-Za-z0-9+_\-]{32,}={0,2}`)
)

// Text is s with every credential it can tell by its name or its form replaced by mark. Text without one comes back as
// it is, without a copy.
func Text(s, mark string) string {
	if !suspect(s) {
		return s
	}
	s = userPassword.ReplaceAllString(s, "${1}"+mark+"@")
	s = userToken.ReplaceAllString(s, "${1}"+mark+"@")
	for _, re := range []*lazyre.Regexp{named, shortNamed, option} {
		s = re.ReplaceAllStringFunc(s, func(m string) string {
			at := re.FindStringSubmatchIndex(m)
			return m[:at[3]] + quoted(m[at[4]:at[5]], mark) + m[at[1]:]
		})
	}
	s = optionUser.ReplaceAllString(s, "${1}"+mark)
	s = bearer.ReplaceAllString(s, "${1}"+mark)
	s = scheme.ReplaceAllStringFunc(s, func(m string) string {
		at := scheme.FindStringSubmatchIndex(m)
		if strings.IndexFunc(m[at[4]:at[5]], func(r rune) bool { return unicode.IsUpper(r) || unicode.IsDigit(r) }) < 0 {
			return m // "basic authentication", "--token --verbose"
		}
		return m[:at[4]] + mark
	})
	return known.ReplaceAllString(s, mark)
}

// Strict is Text that also takes out what only looks random (a hash, an id, an encoded blob), for what leaves the
// owner's machines or goes to a model, where losing an id costs less than a missed key.
func Strict(s, mark string) string {
	return opaque.ReplaceAllStringFunc(Text(s, mark), func(m string) string {
		if strings.ContainsAny(m, "0123456789") && strings.IndexFunc(m, unicode.IsLetter) >= 0 || len(strings.Trim(m, "0123456789")) == 0 {
			return mark
		}
		return m // an identifier of letters only is code, not a key
	})
}

// quoted is mark in the quotes value came in.
func quoted(value, mark string) string {
	for _, q := range []string{`\"`, `"`, `'`} {
		if rest, ok := strings.CutPrefix(value, q); ok {
			if strings.HasSuffix(rest, q) {
				return q + mark + q
			}
			return q + mark
		}
	}
	return mark
}

// triggers: every match of a pattern of Text holds one of them, letters in any case. Most text holds none and runs no
// pattern. TestAMatchHoldsATrigger keeps it so.
var triggers = []string{"://", "pass", "pwd", "secret", "token", "ticket", "key", "credential", "dsn", "session", "_pat", "-pat", "auth",
	"cookie", "sid", "sig", "-u", "bearer", "basic", "pext_", "jc_", "jd_", "jp_", "jx_", "sk-", "sk_", "rk_", "gho_", "ghp_",
	"ghr_", "ghs_", "ghu_", "github_pat_", "xox", "glpat-", "npm_", "hf_", "akia", "aiza", "ya29.", "eyj"}

var triggersBy = func() (by [utf8.RuneSelf][]string) {
	for _, t := range triggers {
		by[t[0]] = append(by[t[0]], t)
	}
	return by
}()

// suspect: s holds one of triggers. It copies nothing. (?i) folds Unicode simply, and the only runes outside ASCII that
// fold into ASCII letters are U+017F (s) and U+212A (k): text with either is suspect.
func suspect(s string) bool {
	for i := 0; i < len(s); i++ {
		c := lower(s[i])
		if c >= utf8.RuneSelf {
			if (c == 0xC5 || c == 0xE2) && (strings.HasPrefix(s[i:], "\u017f") || strings.HasPrefix(s[i:], "\u212a")) {
				return true
			}
			continue
		}
		for _, t := range triggersBy[c] {
			if holds(s[i:], t) {
				return true
			}
		}
	}
	return false
}

func holds(s, word string) bool {
	if len(s) < len(word) {
		return false
	}
	for j := 1; j < len(word); j++ {
		if lower(s[j]) != word[j] {
			return false
		}
	}
	return true
}

func lower(c byte) byte {
	if 'A' <= c && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}
