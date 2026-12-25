package assistantwire

import "time"

// CriterionVerification carries a probe, or just the identity of a cached proof. It names its criterion by its
// one-based number in the current done_when (Criterion) or by its exact text (CriterionID), not both.
type CriterionVerification struct {
	Criterion          int       `json:"criterion,omitempty"`
	CriterionID        string    `json:"criterion_id,omitempty"`
	SubjectFingerprint string    `json:"subject_fingerprint"`
	Policy             string    `json:"policy,omitempty"`
	Result             string    `json:"result,omitempty"`
	VerifiedAt         time.Time `json:"verified_at,omitzero"`
	TTL                int64     `json:"ttl,omitempty"`
	Proof              string    `json:"proof,omitempty"`
}

// CriterionEvidence is an independent observation of one exact subject.
type CriterionEvidence struct {
	CriterionID        string    `json:"criterion_id"`
	SubjectFingerprint string    `json:"subject_fingerprint"`
	VerifierID         string    `json:"verifier_id"`
	Policy             string    `json:"policy"`
	Result             string    `json:"result"`
	VerifiedAt         time.Time `json:"verified_at"`
	TTL                int64     `json:"ttl"` // seconds
	Proof              string    `json:"proof"`
}

// CriterionEvidenceView adds the current reuse decision to an observation.
type CriterionEvidenceView struct {
	CriterionEvidence
	Expired  bool `json:"expired"`
	Reusable bool `json:"reusable"`
}

// ReviewCheck is a supervisor's reading of one criterion in task_review. It names the criterion by its text, by its
// one-based number in the current done_when, or by both (which must agree). A stored review keeps the text only.
type ReviewCheck struct {
	Number    int    `json:"number,omitempty"`
	Criterion string `json:"criterion"`
	Met       bool   `json:"met"`
	Evidence  string `json:"evidence,omitempty"`
}
