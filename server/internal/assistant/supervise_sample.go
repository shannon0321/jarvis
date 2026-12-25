package assistant

// Spot-check reviews (#3128): with
// assistant.review_sample_percent below 100, the done judge also checks each done_when criterion (taskAutoCheck).
// The checks are delivery evidence only: every finished task still waits for the main conversation's task_review,
// including work that passed and was not sampled (#5732). At 100 (the default) the judge checks nothing more.

// reviewerJudge marks a review the done judge made itself (TaskReview.By).
const reviewerJudge = "judge"

// reviewSamplePercent is assistant.review_sample_percent: the share of passing judge checks marked as spot checks.
// Every finished task goes to the main conversation regardless; 100 when unset.
func (cfg Settings) reviewSamplePercent() int {
	return boundedIntOr(cfg.ReviewSamplePercent, 0, 100, 100)
}

// taskAutoCheck is the judge's own check of a supervised task's done_when: each criterion (in the ledger's words and
// order) with whether it can be checked from evidence, whether it is met and the evidence, and how far the work went
// out (a delivery state).
type taskAutoCheck struct {
	Checks   []autoCheckItem `json:"checks"`
	Delivery string          `json:"delivery"`
}

type autoCheckItem struct {
	ReviewCheck
	Checkable bool `json:"checkable"`
}
