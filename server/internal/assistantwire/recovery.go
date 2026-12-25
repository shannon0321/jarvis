package assistantwire

import "time"

// The main conversation's setup outside chat (assistant/recovery): what it runs on, the last setup it completed a turn
// with, the change still on probation, and the way back to that setup when a change locked it out.
const (
	RecoveryRoute       = "GET /api/v1/assistant/recovery"
	RecoveryRevertRoute = "POST /api/v1/assistant/recovery/revert"
)

func init() { Routes = append(Routes, RecoveryRoute, RecoveryRevertRoute) }

// CodeNothingToRevert: RecoveryRevertRoute has no last known good setup, or it is the one in effect.
const CodeNothingToRevert = "nothing_to_revert"

// MainSetup is what the main conversation runs on: its launcher, model and effort ("" the launcher's default) and the
// computer its conversations start on.
type MainSetup struct {
	Launcher  string `json:"launcher"`
	Model     string `json:"model"`
	Effort    string `json:"effort"`
	MachineID string `json:"machine_id"`
}

// MainGoodSetup is the setup the main conversation last completed a turn with, and when.
type MainGoodSetup struct {
	MainSetup
	At time.Time `json:"at"`
}

// MainProbation is a change of the main conversation's setup that its next turn has not proven yet.
type MainProbation struct {
	Key   string    `json:"key"`
	Since time.Time `json:"since"`
}

// Recovery is RecoveryRoute's answer. CanRevert: a last known good setup exists and differs from the current one.
type Recovery struct {
	Current       MainSetup      `json:"current"`
	LastKnownGood *MainGoodSetup `json:"last_known_good"`
	Probation     *MainProbation `json:"probation"`
	CanRevert     bool           `json:"can_revert"`
}

// RecoveryRevert is RecoveryRevertRoute's answer.
type RecoveryRevert struct {
	Reverted bool     `json:"reverted"`
	Recovery Recovery `json:"recovery"`
}
