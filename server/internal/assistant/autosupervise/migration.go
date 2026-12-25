package autosupervise

// LegacySettings reads the retired supervisor ID only during todo reconciliation.
type LegacySettings struct {
	SupervisorID string `json:"background_supervisor"`
}

// LegacyBranchesKey identifies sessions forked by the retired supervisor.
const LegacyBranchesKey = "assistant.background_round_forks"

// Rehome reports whether a saved assignment belongs to a retired or unknown
// conversation. Agent references are reconciled by the separate worker recovery.
func Rehome(supervisor, main, retired string, retiredBranch, agent, knownConversation bool) bool {
	return supervisor != main && !agent && (supervisor == "" || supervisor == retired || retiredBranch || !knownConversation)
}
