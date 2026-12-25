package prompts

import "strings"

// RecoveryRefused is a change of what the main conversation runs on that its live check refused (assistant/recovery):
// the setting, the computer, launcher and model it would run on, and what failed there: the computer is offline, the
// launcher is not there (Gone) or cannot run the main conversation there (Unfit says why), or the one-word check
// failed (Status, Error).
type RecoveryRefused struct {
	Key, Machine, Launcher, Model string
	Offline, Gone                 bool
	Unfit                         string
	Status, Error                 string
}

// RenderRecoveryRefused is the persona_settings error of a refused change: nothing was saved.
func RenderRecoveryRefused(d RecoveryRefused) string {
	return strings.TrimSpace(render("assistant/recovery_refused", d))
}

// RecoverySetup is what the main conversation runs on ("" is the launcher's default model or effort).
type RecoverySetup struct {
	Launcher, Model, Effort, Machine string
}

// RecoveryGood is the last known good setup and when a main turn completed with it (RFC 3339).
type RecoveryGood struct {
	RecoverySetup
	At string
}

// RecoveryProbation is the change the next main turn tests, and since when (RFC 3339).
type RecoveryProbation struct {
	Key, Since string
}

// RecoveryStatus is persona_settings assistant.recovery: the setup in effect, the last known good one, the change on
// probation, and whether restore has a setup to go back to; Restored heads the answer to restore.
type RecoveryStatus struct {
	Restored   bool
	Current    RecoverySetup
	Good       *RecoveryGood
	Probation  *RecoveryProbation
	CanRestore bool
}

// RenderRecoveryStatus is assistant.recovery's get, and restore's answer.
func RenderRecoveryStatus(d RecoveryStatus) string {
	return strings.TrimSpace(render("assistant/recovery_status", d))
}

// RecoveryLaunchers is assistant.launcher's get: the launcher new conversations start with, and those the assistant's
// computer offers (Err: they could not be listed).
type RecoveryLaunchers struct {
	Now, Err  string
	Available []RecoveryLauncher
}

// RecoveryLauncher is one launcher the assistant's computer offers, with its default model ("" none).
type RecoveryLauncher struct {
	Name, Model string
}

// RenderRecoveryLaunchers is assistant.launcher's get.
func RenderRecoveryLaunchers(d RecoveryLaunchers) string {
	return render("assistant/recovery_launchers", d)
}
