package supervision

import "github.com/shannon0321/jarvis/server/internal/i18n"

// CompletionReason presents an automatic judgment using the owner's language.
// The original reason remains available to the supervisor.
func CompletionReason(lang i18n.Lang, verdict, reason, reasonKey string) string {
	if reasonKey != "" {
		reason = i18n.T(lang, reasonKey)
	}
	if reason == "" && verdict == "done" {
		return i18n.T(lang, "assistant-tasks.done")
	}
	return reason
}
