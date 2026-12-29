package identity

import (
	"errors"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/compat"
)

// The former name as somebody would type it, in title case.
var formerName = strings.ToUpper(compat.FormerName[:1]) + compat.FormerName[1:]

func TestAKeptNameIsTrimmedAndHeldToTheRule(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		" Alice ":               "Alice",
		"Friday":                "Friday",
		"王小明":                   "王小明",
		"工作 Home":               "工作 Home",
		strings.Repeat("é", 40): strings.Repeat("é", 40),
		// Only the app's own name is taken; a name that holds it is somebody's.
		formerName + " Smith": formerName + " Smith",
		"Personal":            "Personal",
		"助手":                  "助手",
	} {
		if got, err := Name(in); err != nil || got != want {
			t.Errorf("Name(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for in, code := range map[string]string{
		"":                          CodeBadName,
		"   ":                       CodeBadName,
		strings.Repeat("a", 41):     CodeBadName,
		"a\x00b":                    CodeBadName,
		"a\tb":                      CodeBadName,
		"a\u0085b":                  CodeBadName,
		"a\u202eb":                  CodeBadName,
		"a\u2066b":                  CodeBadName,
		"a\u200fb":                  CodeBadName,
		"a\u061cb":                  CodeBadName,
		formerName:                  CodeReservedName,
		"persona":                   CodeReservedName,
		" pERSONa ":                 CodeReservedName,
		strings.ToUpper(formerName): CodeReservedName,
	} {
		got, err := Name(in)
		var refused *NameError
		if !errors.As(err, &refused) || got != "" || refused.Code != code || refused.Name != strings.TrimSpace(in) {
			t.Errorf("Name(%q) = %q, %v; want code %s", in, got, err, code)
		}
	}
}

// A label, as a team, is held to a name's rule, but nothing is reserved and none is fine.
func TestALabelIsHeldToANamesRule(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"":                      "",
		"  ":                    "",
		" Order storage ":       "Order storage",
		"persona":               "persona",
		formerName:              formerName,
		strings.Repeat("é", 40): strings.Repeat("é", 40),
	} {
		if got, err := Label(in); err != nil || got != want {
			t.Errorf("Label(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{strings.Repeat("a", 41), "a\nb", "a\tb", "a\u0085b", "a\u202eb", "a\u200fb"} {
		if got, err := Label(in); err == nil || got != "" {
			t.Errorf("Label(%q) = %q, %v; want a refusal", in, got, err)
		}
	}
}

func TestPlaceholdersAreNobodysName(t *testing.T) {
	t.Parallel()
	for name, named := range map[string]bool{
		"":                   false,
		"  ":                 false,
		DefaultAssistantName: false,
		"Persona":            false,
		compat.FormerName:    false,
		"Friday":             true,
		"小助手":                true,
	} {
		if got := Named(name); got != named {
			t.Errorf("Named(%q) = %v, want %v", name, got, named)
		}
	}
}
