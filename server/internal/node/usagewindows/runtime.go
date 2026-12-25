package usagewindows

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// launcherNameMost bounds the launcher name a runtime's report may give.
const launcherNameMost = 64

// RuntimeSource is the source key of a local runtime's usage.windows report: the runtime's id and, when the report
// names the one launcher whose agents saw the account (launchers), that launcher too. A runtime that starts agents
// through several launchers (plain claude and a wrapper around it, each signed in to an account of its own) keeps one
// sample per launcher, and the newest report of one launcher never replaces another's. ok false when launchers is
// not one plausible launcher name: more than one, empty, too long, or with spaces around it or control characters.
func RuntimeSource(runtime string, launchers []string) (string, bool) {
	source := "runtime:" + runtime
	if len(launchers) == 0 {
		return source, true
	}
	name := launchers[0]
	if len(launchers) != 1 || !validLauncherName(name) {
		return "", false
	}
	return source + "/" + name, true
}

func validLauncherName(name string) bool {
	return name != "" && len(name) <= launcherNameMost && strings.TrimSpace(name) == name &&
		utf8.ValidString(name) && !strings.ContainsFunc(name, unicode.IsControl)
}
