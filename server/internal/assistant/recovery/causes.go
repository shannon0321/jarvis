package recovery

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// What a failed turn says of the setup it ran on: the cause of an interrupted receipt, the start refusal a launcher's
// error reads as, the setup card's actions for a failed model step, and whether the failure can come from a change of
// what the main conversation runs on (and so rolls a change on probation back).

// Causes of an interrupted receipt: what kind of error cut the turn off.
const (
	CauseModelError  = "model_error"  // the model service failed (5xx, overloaded, connection lost…)
	CauseRateLimited = "rate_limited" // too many requests or a usage limit
	CauseAuth        = "auth"         // not signed in, or the key was refused
	CauseModelRoute  = "model_route"  // the model name is not one the service knows
	CauseNoOutput    = "no_output"    // the turn answered nothing (#2349)
	CauseStopped     = "stopped"      // Persona's Stop interrupted it before it had any output, with its conversation (#10187)
)

// Cause is the cause of a cut-off turn by its error's code (silent: the turn had no output at all).
func Cause(code string, silent bool) string {
	if silent {
		return CauseNoOutput
	}
	switch code {
	case proto.TurnErrorRateLimited:
		return CauseRateLimited
	case proto.TurnErrorNotLoggedIn, proto.TurnErrorAuthFailed:
		return CauseAuth
	case proto.TurnErrorModelRoute, proto.TurnErrorModelFallbackUnavailable:
		return CauseModelRoute
	}
	return CauseModelError
}

// MissingCode is the start refusal's code a launcher error reads as (Claude Code or the command missing), "" else.
func MissingCode(text string) string {
	t := strings.ToLower(text)
	switch {
	case strings.Contains(t, "command not found: claude") || strings.Contains(t, "claude: command not found") ||
		strings.Contains(t, "claude not found"):
		return proto.CodeClaudeMissing
	case strings.Contains(t, "command not found"):
		return proto.CodeLauncherMissing
	}
	return ""
}

// locksOut: a main turn that failed with code, or a start refused with it, failed for what it runs on: signed out, a
// refused key, a model the service does not route, Claude Code or the launcher missing. A change on probation is
// rolled back for it; any other failure (a rate limit, an outage) says nothing of the change.
func locksOut(code string) bool {
	switch code {
	case proto.TurnErrorNotLoggedIn, proto.TurnErrorAuthFailed, proto.TurnErrorModelRoute, proto.CodeClaudeMissing, proto.CodeLauncherMissing:
		return true
	}
	return false
}

// RevertAction is the setup card's action that goes back to the last known good setup of the main conversation.
const RevertAction = "revert_main_model"

// stepActions is the setup card's action for a model step that failed with code, and its alternatives.
func stepActions(code string) (action string, alts []string) {
	action = "connect_model"
	switch code {
	case proto.TurnErrorNotLoggedIn:
		alts = []string{"login_claude"}
	case proto.TurnErrorAuthFailed:
		action, alts = "edit_provider", []string{"test_assistant"}
	case proto.TurnErrorModelRoute:
		alts = []string{"test_assistant"}
	case proto.TurnErrorModelFallbackUnavailable:
		action = "" // recovery is a new conversation or the TUI's /model, neither is a model-settings action
	case proto.TurnErrorToolSearchUnsupported:
		action = "test_assistant" // nothing to set up: try again (toolSearchWords)
	case proto.TurnErrorImagesTooLarge:
		action = "" // conversation pictures are over the limit; compact in the chat, not a model-settings action
	case proto.TurnErrorUpstreamUnavailable:
		action = "test_assistant" // upstream capacity outage: nothing on the computer is broken (#13372)
	}
	return action, alts
}
