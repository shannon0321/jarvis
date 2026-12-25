package criteria

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

func TestOnlyAnExactUnexpiredIndependentPassIsReusable(t *testing.T) {
	t.Parallel()
	const id = "Build passes"
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	probe := assistantwire.CriterionVerification{CriterionID: id, SubjectFingerprint: "  Build-ID:α\t42\n", Policy: cacheable,
		Result: passed, VerifiedAt: at, TTL: 60, Proof: "independent build output"}
	independent := func(id string) bool { return id != "" && id != "worker" }
	initial, err := Verify([]string{id}, nil, []assistantwire.CriterionVerification{probe}, nil, "reviewer", independent, Handoff{}, at, false)
	if err != nil || len(initial.Observations) != 1 {
		t.Fatalf("record probe: %+v, %v", initial, err)
	}
	stored := initial.Observations[0]
	if stored.SubjectFingerprint != probe.SubjectFingerprint || stored.VerifierID != "reviewer" || stored.Policy != cacheable || stored.TTL != probe.TTL {
		t.Fatalf("persisted observation: %+v", stored)
	}
	for _, tc := range []struct {
		name, fingerprint string
		age               time.Duration
		change            func(*assistantwire.CriterionEvidence)
		want              string
	}{
		{name: "exact hit", fingerprint: probe.SubjectFingerprint, age: time.Minute - time.Nanosecond},
		{name: "space is significant", fingerprint: strings.TrimSpace(probe.SubjectFingerprint), want: "exact fingerprint"},
		{name: "case is significant", fingerprint: strings.ToLower(probe.SubjectFingerprint), want: "exact fingerprint"},
		{name: "expiry is exclusive", fingerprint: probe.SubjectFingerprint, age: time.Minute, want: "expired"},
		{name: "failed", fingerprint: probe.SubjectFingerprint, change: func(r *assistantwire.CriterionEvidence) { r.Result = failed }, want: "failed"},
		{name: "worker", fingerprint: probe.SubjectFingerprint, change: func(r *assistantwire.CriterionEvidence) { r.VerifierID = "worker" }, want: "independent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			prior := stored
			if tc.change != nil {
				tc.change(&prior)
			}
			ref := assistantwire.CriterionVerification{CriterionID: id, SubjectFingerprint: tc.fingerprint}
			result, err := Verify([]string{id}, []assistantwire.CriterionEvidence{prior}, []assistantwire.CriterionVerification{ref}, nil,
				"another-reviewer", independent, Handoff{}, at.Add(tc.age), true)
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("reuse: %v, want %q", err, tc.want)
				}
				return
			}
			if err != nil || !reflect.DeepEqual(result.Used, []assistantwire.CriterionEvidence{stored}) || len(result.Checks) != 1 || result.Checks[0].Evidence != stored.Proof {
				t.Fatalf("cached proof lost its original verifier, time or proof: %+v, %v", result, err)
			}
		})
	}
	before := ReadEvidence(initial.Observations, at.Add(time.Minute-time.Nanosecond), independent)
	after := ReadEvidence(initial.Observations, at.Add(time.Minute), independent)
	if before[0].Expired || !before[0].Reusable || !after[0].Expired || after[0].Reusable {
		t.Fatalf("expiry view: %+v → %+v", before, after)
	}
}

func TestFreshEvidenceRequiresANewerInTTLProbe(t *testing.T) {
	t.Parallel()
	const id = "Service is reachable"
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	independent := func(s string) bool { return s == "reviewer" }
	probe := assistantwire.CriterionVerification{CriterionID: id, SubjectFingerprint: "build-1", Policy: freshRequired,
		Result: passed, VerifiedAt: now.Add(-2 * time.Second), TTL: 10, Proof: "HTTP 200"}
	verify := func(ledger []assistantwire.CriterionEvidence, input assistantwire.CriterionVerification, accept bool) (VerificationReview, error) {
		return Verify([]string{id}, ledger, []assistantwire.CriterionVerification{input}, nil, "reviewer", independent, Handoff{}, now, accept)
	}
	saved, err := verify(nil, probe, false)
	if err != nil || ReadEvidence(saved.Observations, now, independent)[0].Reusable {
		t.Fatalf("fresh observation: %+v, %v", saved, err)
	}
	_, err = verify(saved.Observations, assistantwire.CriterionVerification{CriterionID: id, SubjectFingerprint: probe.SubjectFingerprint}, true)
	if err == nil || !strings.Contains(err.Error(), "fresh_required") {
		t.Fatalf("cache-only fresh verification: %v", err)
	}
	if _, err := verify(saved.Observations, probe, true); err == nil || !strings.Contains(err.Error(), "newer") {
		t.Fatalf("replayed probe: %v", err)
	}
	// A verified_at a second ahead of the hub's clock is within ClockSkew and taken as now (ServerTime test); one
	// beyond the tolerance is refused, and so is one older than its ttl.
	for at, want := range map[time.Time]string{now.Add(ClockSkew + time.Second): "ahead of the hub's clock", now.Add(-time.Minute): "within ttl"} {
		probe.VerifiedAt = at
		if _, err := verify(saved.Observations, probe, true); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("invalid verification time %s: %v, want %q", at, err, want)
		}
	}
	probe.VerifiedAt = now.Add(-time.Second)
	if result, err := verify(saved.Observations, probe, true); err != nil || len(result.Used) != 1 || !result.Used[0].VerifiedAt.Equal(probe.VerifiedAt) {
		t.Fatalf("new independent probe not used: %+v, %v", result, err)
	}
}

func TestVerifyMergesDualAcceptEvidenceAndRejectsContradictions(t *testing.T) {
	t.Parallel()
	doneWhen := []string{"Build passes", "Docs updated"}
	at := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	independent := func(id string) bool { return id != "" && id != "worker" }
	probe := assistantwire.CriterionVerification{
		CriterionID: doneWhen[0], SubjectFingerprint: "commit:123", Policy: cacheable,
		Result: passed, VerifiedAt: at, TTL: 600, Proof: "independent go build ok",
	}

	// Consistent dual submission: accept.evidence covers both criteria AND verification covers criterion 1.
	checks := []Check{
		{Criterion: doneWhen[0], Met: true, Evidence: "build passed"},
		{Criterion: doneWhen[1], Met: true, Evidence: "README updated"},
	}
	res, err := Verify(doneWhen, nil, []assistantwire.CriterionVerification{probe}, checks, "reviewer", independent, Handoff{}, at.Add(time.Second), true)
	if err != nil {
		t.Fatalf("dual consistent evidence should merge idempotently: %v", err)
	}
	if err := Complete(doneWhen, res.Checks); err != nil {
		t.Fatalf("merged checks failed Complete: %v", err)
	}
	if res.Checks[0].Evidence != probe.Proof {
		t.Fatalf("structured probe should take precedence: got %q, want %q", res.Checks[0].Evidence, probe.Proof)
	}

	// Contradiction: accept check says Met=false while verification says pass -> must reject.
	contradicting := []Check{
		{Criterion: doneWhen[0], Met: false, Evidence: "build failed"},
		{Criterion: doneWhen[1], Met: true, Evidence: "README updated"},
	}
	if _, err := Verify(doneWhen, nil, []assistantwire.CriterionVerification{probe}, contradicting, "reviewer", independent, Handoff{}, at.Add(time.Second), true); err == nil || !strings.Contains(err.Error(), "contradicts") {
		t.Fatalf("contradicting accept check was not rejected: %v", err)
	}

	// Duplicate entries inside accept.evidence itself -> must still reject with "more than one proof".
	dupChecks := []Check{
		{Criterion: doneWhen[0], Met: true, Evidence: "first"},
		{Criterion: doneWhen[0], Met: true, Evidence: "second"},
		{Criterion: doneWhen[1], Met: true, Evidence: "README updated"},
	}
	if _, err := Verify(doneWhen, nil, []assistantwire.CriterionVerification{probe}, dupChecks, "reviewer", independent, Handoff{}, at.Add(time.Second), true); err == nil || !strings.Contains(err.Error(), "more than one proof") {
		t.Fatalf("duplicate accept.evidence was not rejected: %v", err)
	}
}

func TestVerifyIdempotentlyReusesIdenticalCacheableProbeAndEnforcesRedLines(t *testing.T) {
	t.Parallel()
	const id = "Build passes"
	at := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	independent := func(v string) bool { return v != "" && v != "worker" }
	probe := assistantwire.CriterionVerification{
		CriterionID: id, SubjectFingerprint: "sha:abc123", Policy: cacheable,
		Result: passed, VerifiedAt: at, TTL: 60, Proof: "independent build output",
	}
	saved, err := Verify([]string{id}, nil, []assistantwire.CriterionVerification{probe}, nil, "reviewer-1", independent, Handoff{}, at, false)
	if err != nil {
		t.Fatal(err)
	}
	stored := saved.Observations[0]

	// Identical cacheable pass probe re-submitted with accept=true -> reuses cached probe idempotently
	// and preserves original verifier, TTL, and proof.
	replay := probe
	replay.TTL = 7200
	replay.Proof = "re-sent proof"
	reused, err := Verify([]string{id}, saved.Observations, []assistantwire.CriterionVerification{replay}, nil, "reviewer-2", independent, Handoff{}, at.Add(30*time.Second), true)
	if err != nil {
		t.Fatalf("identical cacheable probe should reuse idempotently: %v", err)
	}
	if len(reused.Used) != 1 || reused.Used[0] != stored {
		t.Fatalf("idempotent reuse must preserve original observation: got %+v, want %+v", reused.Used, stored)
	}

	// Red line 1: expired prior probe MUST be rejected even if caller inflates incoming TTL.
	if _, err := Verify([]string{id}, saved.Observations, []assistantwire.CriterionVerification{replay}, nil, "reviewer-2", independent, Handoff{}, at.Add(60*time.Second), true); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expired prior probe was reused: %v", err)
	}

	// Red line 2: non-independent prior verifier MUST be rejected.
	nonIndep := stored
	nonIndep.VerifierID = "worker"
	if _, err := Verify([]string{id}, []assistantwire.CriterionEvidence{nonIndep}, []assistantwire.CriterionVerification{probe}, nil, "reviewer-2", independent, Handoff{}, at.Add(10*time.Second), true); err == nil || !strings.Contains(err.Error(), "independent") {
		t.Fatalf("non-independent prior probe was reused: %v", err)
	}

	// Red line 3: worker caller MUST be rejected.
	if _, err := Verify([]string{id}, saved.Observations, []assistantwire.CriterionVerification{probe}, nil, "worker", independent, Handoff{}, at.Add(10*time.Second), true); err == nil || !strings.Contains(err.Error(), "independent") {
		t.Fatalf("worker caller was allowed to reuse probe: %v", err)
	}

	// Red line 4: different SubjectFingerprint with same VerifiedAt MUST be rejected.
	diffFP := probe
	diffFP.SubjectFingerprint = "sha:abc123 "
	if _, err := Verify([]string{id}, saved.Observations, []assistantwire.CriterionVerification{diffFP}, nil, "reviewer-2", independent, Handoff{}, at.Add(10*time.Second), true); err == nil || !strings.Contains(err.Error(), "newer") {
		t.Fatalf("different fingerprint with same verified_at was accepted: %v", err)
	}

	// Red line 5: older VerifiedAt MUST be rejected.
	older := probe
	older.VerifiedAt = at.Add(-time.Second)
	if _, err := Verify([]string{id}, saved.Observations, []assistantwire.CriterionVerification{older}, nil, "reviewer-2", independent, Handoff{}, at.Add(10*time.Second), true); err == nil || !strings.Contains(err.Error(), "newer") {
		t.Fatalf("older verified_at was accepted: %v", err)
	}
}

func TestInheritedChecksPreserveCurrentNumbersAndProbeGates(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	list := []string{"build", "tests", "review"}
	checks := []Check{{Criterion: "review", Met: true, Evidence: "reviewed"}, {Criterion: "tests", Met: true, Evidence: "tests passed"}, {Criterion: "build", Met: true, Evidence: "compiled"}}
	OrderChecks(list, checks)
	for i, c := range checks {
		if c.Criterion != list[i] {
			t.Fatalf("wrong order: %+v", checks)
		}
	}
	for _, tc := range []struct {
		policy string
		age    time.Duration
		want   string
	}{{cacheable, 0, ""}, {cacheable, time.Minute, "expired"}, {freshRequired, 0, "fresh_required"}} {
		prior := []assistantwire.CriterionEvidence{{CriterionID: "build", VerifierID: "supervisor", SubjectFingerprint: "build-5", Result: passed, Policy: tc.policy, TTL: 60, VerifiedAt: at, Proof: "compiled"}}
		proofs, inputs := Inherit(list, checks, prior, []Check{{Criterion: "review", Met: true, Evidence: "Main inspected"}}, nil)
		got, err := Verify(list, prior, inputs, proofs, "main", func(id string) bool { return id != "worker" }, Handoff{}, at.Add(tc.age), true)
		if tc.want != "" {
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("wanted %s, got %v", tc.want, err)
			}
		} else if err != nil || Complete(list, got.Checks) != nil || got.Checks[0].Evidence != "Main inspected" || got.Used[0] != prior[0] {
			t.Fatalf("inherited: %+v %v", got, err)
		}
	}
}

func TestVerificationNamesItsCriterionByNumberOrExactText(t *testing.T) {
	t.Parallel()
	list := []string{"Build passes", "Docs updated"}
	at := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	independent := func(v string) bool { return v == "reviewer" }
	probe := func(number int, text string) assistantwire.CriterionVerification {
		return assistantwire.CriterionVerification{Criterion: number, CriterionID: text, SubjectFingerprint: "sha:1", Policy: cacheable,
			Result: passed, Proof: "go build ok"}
	}
	for name, in := range map[string]assistantwire.CriterionVerification{"number": probe(2, ""), "text": probe(0, "Docs updated")} {
		got, err := Verify(list, nil, []assistantwire.CriterionVerification{in}, nil, "reviewer", independent, Handoff{}, at, false)
		if err != nil || len(got.Observations) != 1 || got.Observations[0].CriterionID != "Docs updated" {
			t.Fatalf("%s: %+v, %v", name, got, err)
		}
	}
	for name, tc := range map[string]struct {
		in   []assistantwire.CriterionVerification
		want string
	}{
		"both":         {[]assistantwire.CriterionVerification{probe(1, "Build passes")}, "verification[1]: give criterion (its number in done_when) or criterion_id, not both; use criterion"},
		"neither":      {[]assistantwire.CriterionVerification{probe(0, "")}, "verification[1]: give criterion: the criterion's number in done_when"},
		"out of range": {[]assistantwire.CriterionVerification{probe(3, "")}, "verification[1]: criterion 3: done_when has 2 criteria"},
		"unknown text": {[]assistantwire.CriterionVerification{probe(0, "Build")}, "give criterion, its number in done_when, instead"},
		"twice":        {[]assistantwire.CriterionVerification{probe(1, ""), probe(0, "Build passes")}, "criterion 1: named more than once"},
	} {
		if _, err := Verify(list, nil, tc.in, nil, "reviewer", independent, Handoff{}, at, false); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

func TestPinKeepsTheListAndTheTimeTheCallFound(t *testing.T) {
	t.Parallel()
	list := []string{"build", "test"}
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	in := []assistantwire.CriterionVerification{{Criterion: 2, SubjectFingerprint: "a"}, {CriterionID: "build", SubjectFingerprint: "b"},
		{Criterion: 1, CriterionID: "build"}, {Criterion: 9}}
	pinned, byNumber := Pin(list, in, now)
	if !byNumber || pinned[0].CriterionID != "test" || pinned[0].Criterion != 0 || pinned[1] != in[1] || pinned[2] != in[2] || pinned[3] != in[3] || in[0].CriterionID != "" {
		t.Fatalf("pinned %+v (by number %v) from %+v", pinned, byNumber, in)
	}
	if _, byNumber := Pin(list, in[1:2], now); byNumber {
		t.Fatal("a text-only call counted as numbered")
	}
	// A probe is stamped once with the hub's time, so the check before a write and the one inside it agree.
	probe := assistantwire.CriterionVerification{CriterionID: "build", SubjectFingerprint: "c", Policy: cacheable, Result: passed, Proof: "ok"}
	ahead, far, past := probe, probe, probe
	ahead.VerifiedAt, far.VerifiedAt, past.VerifiedAt = now.Add(time.Second), now.Add(ClockSkew+time.Second), now.Add(-time.Minute)
	stamped, _ := Pin(list, []assistantwire.CriterionVerification{probe, ahead, far, past}, now)
	if !stamped[0].VerifiedAt.Equal(now) || !stamped[1].VerifiedAt.Equal(now) || !stamped[2].VerifiedAt.Equal(far.VerifiedAt) || !stamped[3].VerifiedAt.Equal(past.VerifiedAt) {
		t.Fatalf("stamped %+v", stamped)
	}
	first, err := Verify(list, nil, stamped[:1], nil, "reviewer", func(string) bool { return true }, Handoff{}, now, false)
	again, err2 := Verify(list, nil, stamped[:1], nil, "reviewer", func(string) bool { return true }, Handoff{}, now.Add(time.Second), false)
	if err != nil || err2 != nil || first.Observations[0] != again.Observations[0] {
		t.Fatalf("two checks of one call differ: %+v %+v %v %v", first, again, err, err2)
	}
	checks, pinned, byNumber, err := ResolveReview(list, []Check{{Number: 1, Met: true, Evidence: "ok"}}, in[1:2], now)
	if err != nil || !byNumber || checks[0].Criterion != "build" || pinned[0].CriterionID != "build" {
		t.Fatalf("resolve review: %+v %+v %v %v", checks, pinned, byNumber, err)
	}
	if _, _, _, err := ResolveReview(list, []Check{{Number: 3}}, nil, now); err == nil {
		t.Fatal("a proof out of range was resolved")
	}
}

func TestTheHubSuppliesTimeAndBoundsTTL(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	independent := func(v string) bool { return v == "reviewer" }
	record := func(at time.Time, ttl int64) (assistantwire.CriterionEvidence, error) {
		in := assistantwire.CriterionVerification{Criterion: 1, SubjectFingerprint: "sha:1", Policy: cacheable, Result: passed,
			Proof: "ok", VerifiedAt: at, TTL: ttl}
		got, err := Verify([]string{"Build passes"}, nil, []assistantwire.CriterionVerification{in}, nil, "reviewer", independent, Handoff{}, now, false)
		if err != nil {
			return assistantwire.CriterionEvidence{}, err
		}
		return got.Observations[0], nil
	}
	for name, tc := range map[string]struct {
		at      time.Time
		ttl     int64
		wantAt  time.Time
		wantTTL int64
	}{
		"absent time and ttl":          {time.Time{}, 0, now, DefaultTTL},
		"skew inside tolerance":        {now.Add(ClockSkew), 60, now, 60},
		"past time kept":               {now.Add(-time.Second), 60, now.Add(-time.Second), 60},
		"ttl over the cap is cut":      {time.Time{}, MostTTL + 1, now, MostTTL},
		"ttl at the cap is kept as is": {time.Time{}, MostTTL, now, MostTTL},
	} {
		got, err := record(tc.at, tc.ttl)
		if err != nil || !got.VerifiedAt.Equal(tc.wantAt) || got.TTL != tc.wantTTL {
			t.Errorf("%s: %+v, %v; want verified_at %s ttl %d", name, got, err, tc.wantAt, tc.wantTTL)
		}
	}
	if _, err := record(now.Add(ClockSkew+time.Second), 60); err == nil || !strings.Contains(err.Error(), "2m1s ahead of the hub's clock") ||
		!strings.Contains(err.Error(), "omit verified_at") {
		t.Fatalf("skew beyond tolerance: %v", err)
	}
	if _, err := record(time.Time{}, -1); err == nil || !strings.Contains(err.Error(), "ttl must be a positive number of seconds; omit it for 3600") {
		t.Fatalf("negative ttl: %v", err)
	}
}

func TestEveryProblemOfAVerificationCallIsReportedTogether(t *testing.T) {
	t.Parallel()
	list := []string{"Build passes", "Docs updated", "Service is up"}
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	in := []assistantwire.CriterionVerification{
		{Criterion: 1, SubjectFingerprint: "sha:1", Policy: "sometimes", Result: "maybe", VerifiedAt: now.Add(time.Hour), TTL: -5},
		{Criterion: 3, Policy: freshRequired, Result: passed},
		{Criterion: 4, SubjectFingerprint: "x"},
	}
	_, err := Verify(list, nil, in, nil, "reviewer", func(string) bool { return true }, Handoff{}, now, false)
	if err == nil {
		t.Fatal("a call with problems was accepted")
	}
	for _, want := range []string{"has 8 problems; nothing was written",
		"criterion 1: policy must be cacheable or fresh_required", "criterion 1: result must be pass or fail",
		"criterion 1: give the probe's proof", "criterion 1: ttl must be a positive number", "criterion 1: verified_at is 1h0m0s ahead",
		"criterion 3: give a subject_fingerprint", "criterion 3: give the probe's proof", "verification[3]: criterion 4: done_when has 3 criteria"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal lacks %q:\n%v", want, err)
		}
	}
}

// On the closeout-inherit path a fresh_required pass is taken over without a new probe only while every condition
// holds: the closeout's supervisor recorded it, independently, for the same fingerprint, and the hub's time of that
// review is within HandoffGrace and within the observation's ttl. Every other path refuses it as before.
func TestAFreshPassIsHandedOverOnlyFromTheCloseoutSupervisorInTime(t *testing.T) {
	t.Parallel()
	const id = "Service is reachable"
	review := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	independent := func(v string) bool { return v != "box/worker" }
	stored := assistantwire.CriterionEvidence{CriterionID: id, SubjectFingerprint: "deploy-7", VerifierID: "box/lead", Policy: freshRequired,
		Result: passed, VerifiedAt: review.Add(-30 * time.Second), TTL: 3600, Proof: "HTTP 200"}
	handoff := Handoff{Verifier: "box/lead", At: review}
	accept := func(prior assistantwire.CriterionEvidence, h Handoff, fingerprint string, now time.Time) error {
		ref := assistantwire.CriterionVerification{CriterionID: id, SubjectFingerprint: fingerprint}
		got, err := Verify([]string{id}, []assistantwire.CriterionEvidence{prior}, []assistantwire.CriterionVerification{ref}, nil, "box/main",
			independent, h, now, true)
		if err == nil && (len(got.Used) != 1 || got.Used[0] != prior || got.Checks[0].Evidence != prior.Proof) {
			t.Fatalf("handed-over pass lost its record: %+v", got)
		}
		return err
	}
	if err := accept(stored, handoff, "deploy-7", review.Add(HandoffGrace-time.Second)); err != nil {
		t.Fatalf("a fresh pass inside the grace was refused: %v", err)
	}
	change := func(f func(*assistantwire.CriterionEvidence)) assistantwire.CriterionEvidence {
		r := stored
		f(&r)
		return r
	}
	for name, tc := range map[string]struct {
		prior       assistantwire.CriterionEvidence
		handoff     Handoff
		fingerprint string
		now         time.Time
		want        string
	}{
		"not the closeout path":     {stored, Handoff{}, "deploy-7", review.Add(time.Second), "fresh_required"},
		"another verifier recorded": {change(func(r *assistantwire.CriterionEvidence) { r.VerifierID = "box/other" }), handoff, "deploy-7", review.Add(time.Second), "fresh_required"},
		"the worker recorded":       {change(func(r *assistantwire.CriterionEvidence) { r.VerifierID = "box/worker" }), Handoff{Verifier: "box/worker", At: review}, "deploy-7", review.Add(time.Second), "fresh_required"},
		"fingerprint changed":       {stored, handoff, "deploy-8", review.Add(time.Second), "exact fingerprint"},
		"review past the grace":     {stored, handoff, "deploy-7", review.Add(HandoffGrace), "fresh_required"},
		"observation expired":       {change(func(r *assistantwire.CriterionEvidence) { r.TTL = 60 }), handoff, "deploy-7", review.Add(31 * time.Second), "fresh_required"},
		"failed probe":              {change(func(r *assistantwire.CriterionEvidence) { r.Result = failed }), handoff, "deploy-7", review.Add(time.Second), "fresh_required"},
		"recorded after the review": {change(func(r *assistantwire.CriterionEvidence) { r.VerifiedAt = review.Add(time.Second) }), handoff, "deploy-7", review.Add(2 * time.Second), "fresh_required"},
	} {
		if err := accept(tc.prior, tc.handoff, tc.fingerprint, tc.now); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

func TestFreshNeedsTellsMainWhatEachFreshCriterionTakes(t *testing.T) {
	t.Parallel()
	list := []string{"Build passes", "Service is reachable", "Page is live"}
	review := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	ledger := []assistantwire.CriterionEvidence{
		{CriterionID: "Page is live", VerifierID: "box/lead", Policy: freshRequired, Result: failed, VerifiedAt: review, TTL: 600},
		{CriterionID: "Build passes", VerifierID: "box/lead", Policy: cacheable, Result: passed, VerifiedAt: review, TTL: 600},
		{CriterionID: "Service is reachable", VerifierID: "box/lead", Policy: freshRequired, Result: passed, VerifiedAt: review, TTL: 600},
		{CriterionID: "Dropped criterion", VerifierID: "box/lead", Policy: freshRequired, Result: passed, VerifiedAt: review, TTL: 600},
	}
	independent := func(string) bool { return true }
	got := FreshNeeds(list, ledger, Handoff{Verifier: "box/lead", At: review}, independent, review.Add(90*time.Second))
	if len(got) != 2 || got[0].N != 2 || got[0].Minutes != 9 || got[1].N != 3 || got[1].Minutes != 0 {
		t.Fatalf("fresh needs: %+v", got)
	}
	if got := FreshNeeds(list, ledger, Handoff{}, independent, review); len(got) != 2 || got[0].Minutes != 0 {
		t.Fatalf("without a handoff every fresh criterion needs a probe: %+v", got)
	}
}
