// Package launcherdiag classifies a failed CLI start or check. Its own classes rest on structured evidence only: the
// run's error (a program that is not there, the shell's exit status for a command it cannot find, a deadline) and the
// codes a node or runtime puts on its refusals (Of, OfRun, OfCode). The health classes no code carries yet are read off
// what the CLI or its gateway printed (Class).
// HTTP status alone does not identify a local proxy or an authentication issue.
package launcherdiag

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os/exec"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/modelretry"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

const (
	Missing = "launcher_binary_missing"
	// Proxy is produced by older nodes only; its message stays for their checks and the records they left.
	Proxy   = "launcher_proxy"
	Profile = "launcher_profile_auth"
	Login   = proto.TurnErrorNotLoggedIn
	Timeout = "timeout"
)

// notFoundStatus is the exit status a shell answers a command it cannot find with (POSIX).
const notFoundStatus = 127

// OfRun is the class of a run that failed with err: the program is not there (exec found none, its path is gone, or
// the shell answered notFoundStatus), or its deadline passed (timedOut, or err is the deadline); "" otherwise.
func OfRun(err error, timedOut bool) string {
	var exit interface{ ExitCode() int } // *exec.ExitError
	switch {
	case timedOut, errors.Is(err, context.DeadlineExceeded):
		return Timeout
	case errors.Is(err, exec.ErrNotFound), errors.Is(err, fs.ErrNotExist):
		return Missing
	case errors.As(err, &exit) && exit.ExitCode() == notFoundStatus:
		return Missing
	}
	return ""
}

// OfCode is the class a coded refusal names: Claude Code or the launcher missing where the start ran, a sign-in the
// isolated profile lacks, a CLI not logged in, or one of this package's classes as an older node coded it; "" for any
// other code.
func OfCode(code string) string {
	switch code {
	case proto.CodeClaudeMissing, proto.CodeLauncherMissing, Missing:
		return Missing
	case Profile, Login, Proxy, Timeout:
		return code
	}
	return ""
}

// Of is the class of err: the reason its rpc refusal's data names, else its code's (OfCode), else its run's (OfRun).
func Of(err error) string {
	var re *rpc.Error
	if errors.As(err, &re) {
		var data struct {
			Reason string `json:"reason"`
		}
		if json.Unmarshal(re.Data, &data) == nil {
			if kind := OfCode(data.Reason); kind != "" {
				return kind
			}
		}
		if kind := OfCode(re.Code); kind != "" {
			return kind
		}
	}
	return OfRun(err, false)
}

// The health classes of a CLI's or gateway's failure that no code carries yet (Class), first match wins.
var launcherErrorKinds = []struct {
	kind string
	re   *lazyre.Regexp
}{
	// First: its markers are specific to onboarding messages from earlier nodes. Both the Chinese
	// and the English message carry hasCompletedOnboarding, so no Chinese literal is needed here (i18n baseline).
	{"onboarding", lazyre.New(`hasCompletedOnboarding|first-run setup`)},
	// Then the limit: its words name no other cause, and its line may carry a prefix ("Error: …"). Claude Code's own
	// line ("You've hit your session limit · resets 4:20pm (…)", an older "Claude AI usage limit reached|…") and
	// Codex's (its message, its error kinds in a rollout and the app-server). A gateway's 429, "rate limit" or "quota"
	// is not a subscription's limit and stays in its class.
	{"usage_limit", lazyre.New(`(?i)\byou(?:'|’)ve hit your [^·\n.]{0,40}\blimit\b|usage limit reached|usage_limit_exceeded|usageLimitExceeded`)},
	// Before model_route: an exhausted upstream pool message may also name the requested model ("no eligible upstream
	// account for model …"), which is a pool outage rather than a bad model name (#13372).
	{"upstream", lazyre.New(`(?i)no other eligible account|no eligible upstream|upstream attempt budget`)},
	{"model_route", lazyre.New(`(?i)cannot be routed|no account match|model[^.\n]{0,60}(not found|not supported|not available|does not exist|unknown)|unknown model|invalid model`)},
	{"auth", lazyre.New(`(?i)\b40[13]\b|invalid (or missing )?(api[ _-]?key|x-api-key|token|bearer)|authentication_error|unauthori[sz]ed|not logged in|please run /login|token (has )?expired|permission_error|forbidden|requires \w+ auth|no \w+ auth token|auth login`)},
	{"cli_outdated", lazyre.New(`(?i)unknown option|unrecognized option|unexpected argument|please (update|upgrade)|(update|upgrade) your|version[^.\n]{0,40}(too old|no longer supported|not supported|outdated)|minimum (required )?version|requires (a )?newer`)},
}

// A rejected identifier can itself contain a status number, e.g. example-503.
// A missing list says nothing about any particular identifier.
var rejectedModelID = lazyre.New(`(?i)\b(?:unknown|invalid) model id:\s*\S+`)
var unavailableCatalog = lazyre.New(`(?i)\bmodel (?:catalog|list) (?:is )?(?:not available|unavailable|not found)\b`)

// Class is the health class of what a failed CLI or its gateway printed, for the classes no code carries: onboarding,
// usage_limit, upstream, model_route, auth or cli_outdated; "" for none.
func Class(text string) string {
	for _, entry := range launcherErrorKinds {
		if entry.re.MatchString(text) {
			// A temporary outage can name the model or its internal catalog key.
			// Neither is evidence that changing the selected model would help.
			if entry.kind == "model_route" && !rejectedModelID.MatchString(text) &&
				(modelretry.MissingCatalogKey(text) || unavailableCatalog.MatchString(text) || modelretry.Temporary(text)) {
				continue
			}
			return entry.kind
		}
	}
	return ""
}

func Message(kind string) error {
	switch kind {
	case Profile:
		return i18n.Err("rpc-errors.launcher_profile_auth")
	case Missing:
		return i18n.Err("rpc-errors.launcher_binary_missing")
	case Proxy:
		return i18n.Err("rpc-errors.launcher_proxy")
	case Login:
		return i18n.Err("rpc-errors.launcher_login")
	case Timeout:
		return i18n.Err("rpc-errors.launcher_timeout")
	}
	return nil
}
