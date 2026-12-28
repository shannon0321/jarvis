package todorecord

import (
	"slices"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// CriterionBySupervisor prefixes the recorded reference of a supervisor who checked a criterion.
const CriterionBySupervisor = "supervisor:"

// Check is one declared check as the ledger keeps it. It belongs to the criterion with exactly this text.
type Check struct {
	Criterion string `json:"criterion"`
	Kind      string `json:"kind"`
	Arg       string `json:"arg,omitempty"`
}

// Align keeps the checks whose criterion is in doneWhen, by its exact text: a criterion that was dropped or edited
// takes its checks with it. The result owns its slice.
func AlignChecks(doneWhen []string, checks []Check) []Check {
	out := make([]Check, 0, len(checks))
	for _, c := range checks {
		if c.Kind == CheckHTTP && slices.Contains(doneWhen, c.Criterion) {
			out = append(out, c)
		}
	}
	return out
}

const CheckHTTP = "http"

// AlignEvidence retains evidence for unchanged criteria in their current order.
func AlignEvidence(doneWhen []string, ledger []assistantwire.CriterionEvidence) []assistantwire.CriterionEvidence {
	var aligned []assistantwire.CriterionEvidence
	for _, id := range doneWhen {
		if i := EvidenceIndex(ledger, id); i >= 0 {
			aligned = append(aligned, ledger[i])
		}
	}
	return aligned
}

func EvidenceIndex(ledger []assistantwire.CriterionEvidence, id string) int {
	return slices.IndexFunc(ledger, func(r assistantwire.CriterionEvidence) bool { return r.CriterionID == id })
}
