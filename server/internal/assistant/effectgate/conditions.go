package effectgate

import (
	"slices"
	"strconv"
	"strings"
)

// PR is the current branch's pull request as its node reads it (git.pr): what a standing grant's conditions and a
// card's target are checked against, never what the card says.
type PR struct {
	URL            string    `json:"url"`
	Number         int       `json:"number"`
	HeadOID        string    `json:"head_oid"`
	State          string    `json:"state"`
	Draft          bool      `json:"draft"`
	Mergeable      string    `json:"mergeable"`
	ChecksComplete bool      `json:"checks_complete"`
	Checks         []PRCheck `json:"checks"`
}

// PRCheck is one check of a pull request: pass, or anything else.
type PRCheck struct {
	State string `json:"state"`
}

// ConditionsKnown: every condition is one Persona verifies itself. A grant with another condition stays a useful
// instruction but never answers a card on its own.
func ConditionsKnown(conditions []string) bool {
	return !slices.ContainsFunc(conditions, func(c string) bool { return c != "ci_green" && c != "no_conflicts" })
}

// ConditionsHold: pr is the target named ("" for any) and, when there are conditions, an open, non-draft pull request
// with a known head that meets each: no_conflicts (mergeable) and ci_green (every one of its complete checks passed).
func ConditionsHold(pr PR, target string, conditions []string) bool {
	if target != "" && pr.URL != target && "#"+strconv.Itoa(pr.Number) != target {
		return false
	}
	if len(conditions) == 0 {
		return true
	}
	if pr.HeadOID == "" || pr.Draft || pr.State != "OPEN" {
		return false
	}
	for _, c := range conditions {
		switch c {
		case "no_conflicts":
			if pr.Mergeable != "MERGEABLE" {
				return false
			}
		case "ci_green":
			if !pr.ChecksComplete || len(pr.Checks) == 0 || len(pr.Checks) >= 100 ||
				slices.ContainsFunc(pr.Checks, func(c PRCheck) bool { return c.State != "pass" }) {
				return false
			}
		}
	}
	return true
}

// HeadBound: actions (comma-separated) send the checkout's own commits, so conditions hold only while the checkout's
// head is the pull request's.
func HeadBound(actions string) bool {
	list := strings.Split(actions, ",")
	return slices.Contains(list, Push) || slices.Contains(list, DeployTest)
}
