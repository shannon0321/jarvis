package criteria

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/todorecord"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

const (
	cacheable     = "cacheable"
	freshRequired = "fresh_required"
	passed        = "pass"
	failed        = "fail"
)

const (
	// DefaultTTL is how long an observation holds, in seconds, when its call gives no ttl.
	DefaultTTL = 3600
	// MostTTL bounds an observation's ttl, in seconds: a longer one is cut to it, which only shortens its reuse.
	MostTTL = 7 * 24 * 3600
	// ClockSkew is how far a verified_at may run ahead of the hub's clock; such a time is taken as the hub's own.
	ClockSkew = 2 * time.Minute
	// HandoffGrace bounds how long after its supervisor's closeout review Main's acceptance may take a fresh_required
	// pass over without a new probe.
	HandoffGrace = 10 * time.Minute
)

// ReadEvidence computes expiry as part of the view so it changes at TTL even without a new ledger write.
func ReadEvidence(ledger []assistantwire.CriterionEvidence, now time.Time, independent func(string) bool) []assistantwire.CriterionEvidenceView {
	var view []assistantwire.CriterionEvidenceView
	for _, r := range ledger {
		view = append(view, evidenceView(r, now, independent))
	}
	return view
}

func evidenceView(r assistantwire.CriterionEvidence, now time.Time, independent func(string) bool) assistantwire.CriterionEvidenceView {
	expired := !now.Before(expiry(r))
	return assistantwire.CriterionEvidenceView{CriterionEvidence: r, Expired: expired,
		Reusable: r.Policy == cacheable && r.Result == passed && !expired && !now.Before(r.VerifiedAt) && independent(r.VerifierID)}
}

func expiry(r assistantwire.CriterionEvidence) time.Time {
	return r.VerifiedAt.Add(time.Duration(r.TTL) * time.Second)
}

// Handoff is the closeout review Main's acceptance inherits: the verifier id of the supervisor Agent that submitted it
// and the hub's time of that review. The zero Handoff, on every other path, hands nothing over.
type Handoff struct {
	Verifier string
	At       time.Time
}

// Until is when Main's acceptance stops taking r, a fresh_required pass, over without a new probe: HandoffGrace after
// the review, and never past r's expiry. It is zero unless that supervisor recorded r, independently, by its review.
func (h Handoff) Until(r assistantwire.CriterionEvidence, independent func(string) bool) time.Time {
	if h.Verifier == "" || r.Policy != freshRequired || r.Result != passed || r.VerifierID != h.Verifier ||
		!independent(r.VerifierID) || r.VerifiedAt.After(h.At) {
		return time.Time{}
	}
	return minTime(h.At.Add(HandoffGrace), expiry(r))
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// FreshNeeds lists, in criterion order, the current fresh_required observations of a closeout and what each needs
// from Main at now: how many whole minutes its acceptance still takes the supervisor's probe over, or a new probe.
func FreshNeeds(doneWhen []string, ledger []assistantwire.CriterionEvidence, h Handoff, independent func(string) bool, now time.Time) []prompts.SuperviseFresh {
	var out []prompts.SuperviseFresh
	for _, r := range AlignEvidence(doneWhen, ledger) {
		if r.Policy != freshRequired {
			continue
		}
		f := prompts.SuperviseFresh{N: slices.Index(doneWhen, r.CriterionID) + 1}
		if left := h.Until(r, independent).Sub(now); left > 0 {
			f.Minutes = int(math.Ceil(left.Minutes()))
		}
		out = append(out, f)
	}
	return out
}

type VerificationReview struct {
	Observations []assistantwire.CriterionEvidence
	Used         []assistantwire.CriterionEvidence
	Checks       []Check
}

// Pin fixes a call's verification once, so every Verify of the same call sees the same observations: an entry that
// names its criterion only by number gets the text it has in doneWhen, the list the call was read against, and a probe
// whose verified_at is absent or at most ClockSkew ahead gets the hub's time now. byNumber says some entry named a
// number, so the review belongs to that list (ErrChanged). What it cannot pin is left for Verify to refuse.
func Pin(doneWhen []string, inputs []assistantwire.CriterionVerification, now time.Time) (out []assistantwire.CriterionVerification, byNumber bool) {
	out = slices.Clone(inputs)
	for i, in := range out {
		probe := in.Policy != "" || in.Result != "" || in.TTL != 0 || !in.VerifiedAt.IsZero() || in.Proof != ""
		if probe && (in.VerifiedAt.IsZero() || in.VerifiedAt.After(now) && !in.VerifiedAt.After(now.Add(ClockSkew))) {
			out[i].VerifiedAt = now.UTC()
		}
		if in.Criterion == 0 {
			continue
		}
		byNumber = true
		if in.CriterionID == "" && in.Criterion >= 1 && in.Criterion <= len(doneWhen) {
			out[i].CriterionID, out[i].Criterion = doneWhen[in.Criterion-1], 0
		}
	}
	return out, byNumber
}

// ResolveReview is ResolveChecks for a review's checks and Pin for its verification; byNumber says either named a
// criterion by number.
func ResolveReview(doneWhen []string, checks []Check, inputs []assistantwire.CriterionVerification, now time.Time) ([]Check, []assistantwire.CriterionVerification, bool, error) {
	resolved, checksByNumber, err := ResolveChecks(doneWhen, checks)
	if err != nil {
		return nil, nil, false, err
	}
	pinned, byNumber := Pin(doneWhen, inputs, now)
	return resolved, pinned, checksByNumber || byNumber, nil
}

// Verify resolves exact fingerprints and stages a whole review without changing the supplied ledger. handoff is the
// closeout review an inheriting acceptance takes over (the zero Handoff elsewhere). Every problem of the call is
// refused at once, each naming its criterion by number.
func Verify(doneWhen []string, ledger []assistantwire.CriterionEvidence, inputs []assistantwire.CriterionVerification, checks []Check,
	verifier string, independent func(string) bool, handoff Handoff, now time.Time, accept bool) (VerificationReview, error) {
	review := VerificationReview{Observations: AlignEvidence(doneWhen, ledger), Checks: slices.Clone(checks)}
	if len(inputs) > 0 && !independent(verifier) {
		return VerificationReview{}, fmt.Errorf("structured evidence requires an independent reviewer who did not work on the task")
	}
	var problems []string
	seen := make(map[string]bool, len(inputs))
	for k, input := range inputs {
		at, err := identify(doneWhen, input)
		if err != nil {
			problems = append(problems, fmt.Sprintf("verification[%d]: %v", k+1, err))
			continue
		}
		id, n := doneWhen[at], at+1
		if seen[id] {
			problems = append(problems, fmt.Sprintf("criterion %d: named more than once; give each criterion once", n))
			continue
		}
		seen[id] = true
		input.CriterionID, input.Criterion = id, 0
		i := todorecord.EvidenceIndex(review.Observations, id)
		var previous assistantwire.CriterionEvidence
		if i >= 0 {
			previous = review.Observations[i]
		}
		r, issues := resolveEvidence(input, previous, verifier, independent, handoff, now, accept)
		if len(issues) == 0 && accept && r.Result != passed {
			issues = append(issues, "failed its probe; record it with verification alone and leave the task open")
		}
		if len(issues) > 0 {
			for _, issue := range issues {
				problems = append(problems, fmt.Sprintf("criterion %d: %s", n, issue))
			}
			continue
		}
		if i < 0 {
			review.Observations = append(review.Observations, r)
		} else {
			review.Observations[i] = r
		}
		if accept {
			review.Used = append(review.Used, r)
			if err := mergeVerifiedCheck(&review.Checks, id, n, r.Proof); err != nil {
				problems = append(problems, err.Error())
			}
		}
	}
	if accept {
		for _, r := range review.Observations {
			if !seen[r.CriterionID] {
				problems = append(problems, fmt.Sprintf("criterion %d requires structured verification: give it in verification "+
					"(its number and subject_fingerprint reuse a current observation); read todo_get", slices.Index(doneWhen, r.CriterionID)+1))
			}
		}
	}
	if len(problems) > 0 {
		return VerificationReview{}, refusal(problems)
	}
	return review, nil
}

// identify is the index in doneWhen of the criterion in names, by its number (criterion) or exact text (criterion_id).
func identify(doneWhen []string, in assistantwire.CriterionVerification) (int, error) {
	switch {
	case in.Criterion != 0 && in.CriterionID != "":
		return -1, errors.New("give criterion (its number in done_when) or criterion_id, not both; use criterion")
	case in.Criterion != 0:
		if in.Criterion < 1 || in.Criterion > len(doneWhen) {
			return -1, fmt.Errorf("criterion %d: done_when has %d criteria, numbered from 1; read todo_get", in.Criterion, len(doneWhen))
		}
		return in.Criterion - 1, nil
	case in.CriterionID == "":
		return -1, errors.New("give criterion: the criterion's number in done_when, as todo_get prints it")
	}
	if at := slices.Index(doneWhen, in.CriterionID); at >= 0 {
		return at, nil
	}
	return -1, fmt.Errorf("criterion_id %q is no current criterion; give criterion, its number in done_when, instead; read todo_get", textfmt.Clip(in.CriterionID, 80))
}

// refusal is one error for every problem of a call; nothing of it was written.
func refusal(problems []string) error {
	if len(problems) == 1 {
		return errors.New(problems[0])
	}
	return fmt.Errorf("task_review verification has %d problems; nothing was written:\n- %s", len(problems), strings.Join(problems, "\n- "))
}

// mergeVerifiedCheck merges a passing structured verification into accept.evidence checks.
// When accept.evidence also provides a single consistent entry for the same criterion, the
// structured probe takes precedence; contradictions (!Met) and duplicate accept.evidence entries
// remain rejected. n is the criterion's number.
func mergeVerifiedCheck(checks *[]Check, id string, n int, proof string) error {
	var matched []int
	for i, c := range *checks {
		if Same(textfmt.OneLine(c.Criterion), id) {
			matched = append(matched, i)
		}
	}
	switch len(matched) {
	case 0:
		*checks = append(*checks, Check{Criterion: id, Met: true, Evidence: proof})
	case 1:
		if !(*checks)[matched[0]].Met {
			return fmt.Errorf("accept: criterion %d contradicts passing verification; nothing was written", n)
		}
		(*checks)[matched[0]] = Check{Criterion: id, Met: true, Evidence: proof}
	default:
		return fmt.Errorf("accept: criterion %d has more than one proof; give exactly one proof per criterion; nothing was written", n)
	}
	return nil
}

// resolveEvidence is the observation in records, or every problem of it. The hub supplies what is its to supply: the
// verifier, verified_at when absent or slightly ahead of its clock, and ttl when absent or above MostTTL.
func resolveEvidence(in assistantwire.CriterionVerification, prior assistantwire.CriterionEvidence, verifier string,
	independent func(string) bool, handoff Handoff, now time.Time, accept bool) (assistantwire.CriterionEvidence, []string) {
	if in.Policy == "" && in.Result == "" && in.TTL == 0 && in.VerifiedAt.IsZero() && in.Proof == "" {
		var issue string
		switch {
		case in.SubjectFingerprint == "":
			issue = "give a subject_fingerprint"
		case !accept:
			issue = "give the full observation (policy, result and proof) to record a probe"
		case prior.SubjectFingerprint != in.SubjectFingerprint:
			issue = "no current observation for that exact fingerprint; run a probe"
		case prior.Policy == freshRequired && now.Before(handoff.Until(prior, independent)):
		case prior.Policy == freshRequired:
			issue = "fresh_required: run a new probe and submit it with accept"
		case !evidenceView(prior, now, independent).Reusable:
			issue = "cached proof is expired, failed, or no longer independent; run a probe"
		}
		if issue != "" {
			return assistantwire.CriterionEvidence{}, []string{issue}
		}
		return prior, nil
	}
	var issues []string
	if in.SubjectFingerprint == "" {
		issues = append(issues, "give a subject_fingerprint")
	}
	switch {
	case in.Policy != cacheable && in.Policy != freshRequired:
		issues = append(issues, "policy must be cacheable or fresh_required")
	case prior.Policy != "" && prior.Policy != in.Policy:
		issues = append(issues, fmt.Sprintf("policy is already %s for this criterion", prior.Policy))
	}
	if in.Result != passed && in.Result != failed {
		issues = append(issues, "result must be pass or fail")
	}
	proof := strings.TrimSpace(in.Proof)
	if proof == "" {
		issues = append(issues, "give the probe's proof")
	}
	ttl := in.TTL
	switch {
	case ttl == 0:
		ttl = DefaultTTL
	case ttl < 0:
		issues = append(issues, fmt.Sprintf("ttl must be a positive number of seconds; omit it for %d", DefaultTTL))
	case ttl > MostTTL:
		ttl = MostTTL
	}
	at := in.VerifiedAt
	switch {
	case at.IsZero():
		at = now
	case at.After(now.Add(ClockSkew)):
		issues = append(issues, fmt.Sprintf("verified_at is %s ahead of the hub's clock (at most %s is taken as now); omit verified_at to use the hub's time",
			at.Sub(now).Round(time.Second), ClockSkew))
	case at.After(now):
		at = now
	case ttl > 0 && !now.Before(at.Add(time.Duration(ttl)*time.Second)):
		issues = append(issues, "verified_at must be within ttl of the hub's clock; run a new probe and omit verified_at")
	}
	if len(issues) > 0 {
		return assistantwire.CriterionEvidence{}, issues
	}
	if !at.After(prior.VerifiedAt) {
		if at.Equal(prior.VerifiedAt) &&
			in.SubjectFingerprint == prior.SubjectFingerprint &&
			in.Policy == cacheable && prior.Policy == cacheable &&
			in.Result == passed && prior.Result == passed {
			if !evidenceView(prior, now, independent).Reusable {
				return assistantwire.CriterionEvidence{}, []string{"cached proof is expired, failed, or no longer independent; run a probe"}
			}
			return prior, nil
		}
		return assistantwire.CriterionEvidence{}, []string{"the observation must be newer than the recorded probe"}
	}
	return assistantwire.CriterionEvidence{CriterionID: in.CriterionID, SubjectFingerprint: in.SubjectFingerprint,
		VerifierID: verifier, Policy: in.Policy, Result: in.Result, VerifiedAt: at.UTC(), TTL: ttl,
		Proof: textfmt.Clip(proof, 600)}, nil
}

// Inherit fills gaps from a current independent review. Structured observations
// still pass through Verify, including its fingerprint, TTL and independence gates.
func Inherit(doneWhen []string, prior []Check, observations []assistantwire.CriterionEvidence, checks []Check, inputs []assistantwire.CriterionVerification) ([]Check, []assistantwire.CriterionVerification) {
	for _, id := range doneWhen {
		if slices.ContainsFunc(inputs, func(v assistantwire.CriterionVerification) bool { return v.CriterionID == id }) {
			continue
		}
		if i := todorecord.EvidenceIndex(observations, id); i >= 0 {
			inputs = append(inputs, assistantwire.CriterionVerification{CriterionID: id, SubjectFingerprint: observations[i].SubjectFingerprint})
			continue
		}
		matches := func(c Check) bool { return Same(c.Criterion, id) }
		if !slices.ContainsFunc(checks, matches) {
			if i := slices.IndexFunc(prior, matches); i >= 0 {
				checks = append(checks, prior[i])
			}
		}
	}
	return checks, inputs
}

func AlignEvidence(doneWhen []string, ledger []assistantwire.CriterionEvidence) []assistantwire.CriterionEvidence {
	return todorecord.AlignEvidence(doneWhen, ledger)
}
