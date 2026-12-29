package identity

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/compat"
)

// Everybody has two names, the person's own and their assistant's. The hub and the manager hold both to one rule.

// DefaultAssistantName is what the hub calls the assistant it starts until somebody names it.
const DefaultAssistantName = "助手" // i18n-ignore: the roster has always stored it

// nameRunes is the most characters a name has.
const nameRunes = 40

// The codes of a refused name, as the API answers them.
const (
	CodeReservedName = "reserved_name"
	CodeBadName      = "bad_name"
)

// NameError is why a name is refused: Code is the API's, Name what was refused (trimmed).
type NameError struct {
	Code, Name, why string
}

func (e *NameError) Error() string { return e.why }

// Name is s as a name is kept: trimmed, 1 to 40 characters, no control characters (C0 and C1), no bidirectional
// formatting characters (they would let a name show as another) and not the app's own name, which is nobody's.
func Name(s string) (string, error) {
	s = strings.TrimSpace(s)
	refuse := func(code, why string) (string, error) { return "", &NameError{Code: code, Name: s, why: why} }
	if s == "" {
		return refuse(CodeBadName, "name is required")
	}
	if why := unfit(s); why != "" {
		return refuse(CodeBadName, "name "+why)
	}
	if appName(s) {
		return refuse(CodeReservedName, "the name is the app's own")
	}
	return s, nil
}

// Label is s as a few words about somebody are kept, a team for one: held to a name's rule, but nothing is reserved and
// "" is none.
func Label(s string) (string, error) {
	s = strings.TrimSpace(s)
	if why := unfit(s); why != "" {
		return "", &NameError{Code: CodeBadName, Name: s, why: "label " + why}
	}
	return s, nil
}

// unfit is why the trimmed s cannot be shown as a name is, "" when it can.
func unfit(s string) string {
	if utf8.RuneCountInString(s) > nameRunes {
		return "is longer than 40 characters"
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return "has a control character"
		}
		if bidiFormat(r) {
			return "has a bidirectional formatting character"
		}
	}
	return ""
}

// Named reports whether name is a name of somebody's own. The hub's placeholder, the app's name and none are not: an
// assistant kept under one of them has no name yet.
func Named(name string) bool {
	name = strings.TrimSpace(name)
	return name != "" && name != DefaultAssistantName && !appName(name)
}

func appName(s string) bool {
	return strings.EqualFold(s, compat.FormerName) || strings.EqualFold(s, "persona")
}

// bidiFormat: r is a bidirectional formatting character (marks, embeddings, overrides, isolates).
func bidiFormat(r rune) bool {
	switch {
	case r == 0x061C, r == 0x200E, r == 0x200F, r >= 0x202A && r <= 0x202E, r >= 0x2066 && r <= 0x2069:
		return true
	}
	return false
}
