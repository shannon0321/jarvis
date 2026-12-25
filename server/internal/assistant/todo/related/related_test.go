package related

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/readview"
)

func TestCriterionExpiryChangesStateVersion(t *testing.T) {
	evidence := []assistantwire.CriterionEvidenceView{{
		CriterionEvidence: assistantwire.CriterionEvidence{CriterionID: "Build passes", SubjectFingerprint: "build-12"},
		Reusable:          true,
	}}
	read := func(version string) (result struct {
		Version   string `json:"state_version"`
		Unchanged bool   `json:"unchanged"`
		Text      string `json:"text"`
	}) {
		t.Helper()
		reply := (Cursor{Version: version}).Result("same task", nil, evidence, func() string { return "same task\n" })
		if err := json.Unmarshal(reply.StructuredContent, &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	before := read("")
	if same := read(before.Version); !same.Unchanged || same.Text != "" {
		t.Fatalf("unchanged cursor: %+v", same)
	}
	evidence[0].Expired, evidence[0].Reusable = true, false
	after := read(before.Version)
	if after.Unchanged || after.Version == before.Version || !strings.Contains(after.Text, `subject_fingerprint="build-12" verifier= expired`) {
		t.Fatalf("cursor at expiry: %+v", after)
	}
}

func TestCompactReturnsOnlyDirectLinksUpToDefaultLimit(t *testing.T) {
	t.Parallel()
	var direct, reachable []string
	activeSet := map[string]bool{}
	for i := range 12 {
		id := fmt.Sprintf("todo_d%02d", i)
		direct = append(direct, id)
		reachable = append(reachable, id)
		if i%2 == 1 {
			activeSet[id] = true
		}
	}
	for i := range 5 {
		id := fmt.Sprintf("todo_t%02d", i)
		reachable = append(reachable, id)
		activeSet[id] = true
	}
	got := Compact(direct, reachable, func(id string) bool { return activeSet[id] })
	if len(got) != DefaultReadLimit {
		t.Fatalf("Compact returned %d ids, want %d: %v", len(got), DefaultReadLimit, got)
	}
	for _, id := range got {
		if strings.HasPrefix(id, "todo_t") {
			t.Fatalf("Compact leaked transitive peer %s: %v", id, got)
		}
	}
	// All 6 active direct links come first.
	if !slices.Equal(got[:6], []string{"todo_d01", "todo_d03", "todo_d05", "todo_d07", "todo_d09", "todo_d11"}) {
		t.Fatalf("active direct links were not prioritized: %v", got)
	}
}

func TestResultDeduplicatesInlineProofsAndCompactsDefaultPeers(t *testing.T) {
	t.Parallel()
	proof := strings.Repeat("verified-output-", 35)
	otherProof := "separate independent probe output"
	evidence := []assistantwire.CriterionEvidenceView{
		{
			CriterionEvidence: assistantwire.CriterionEvidence{
				CriterionID: "Build passes", SubjectFingerprint: "sha:abc", VerifierID: "box/s1",
				Policy: "cacheable", Result: "pass", VerifiedAt: time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC),
				TTL: 3600, Proof: proof,
			},
			Reusable: true,
		},
		{
			CriterionEvidence: assistantwire.CriterionEvidence{
				CriterionID: "Lint passes", SubjectFingerprint: "sha:def", VerifierID: "box/s1",
				Policy: "cacheable", Result: "pass", VerifiedAt: time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC),
				TTL: 3600, Proof: otherProof,
			},
			Reusable: true,
		},
	}
	peers := []Summary{{
		TodoID: "todo_peer1", Title: "Direct peer", Status: "working",
		Supervisor: &Session{MachineID: "box", SessionID: "lead1"},
		Workers:    []Session{{MachineID: "box", SessionID: "work1"}},
	}}
	opts := ResultOptions{
		TotalReachable: 15,
		CriterionIDs:   []string{"Build passes"},
		InlineProofs:   map[string]string{"Build passes": proof},
		FullEvidence:   true,
	}
	res, unchanged := (Cursor{IncludeEvidence: true}).ResultWithOptions("view", peers, evidence, opts, func() string {
		return "done_when:\n1. [met] Build passes\n   " + proof + "\n"
	})
	if unchanged {
		t.Fatal("initial read should not be unchanged")
	}
	text := res.Content[0].Text
	if count := strings.Count(text, proof); count != 1 {
		t.Fatalf("expected inline proof once in text, got %d:\n%s", count, text)
	}
	if strings.Count(text, "Build passes") != 1 {
		t.Fatalf("numbered criterion was duplicated:\n%s", text)
	}
	for _, want := range []string{`"criterion":1`, `"criterion_id":"Lint passes"`, `"subject_fingerprint":"sha:abc"`, `"reusable":true`, otherProof,
		`related_todos: (showing 1 direct of 15 reachable; pass include_related_history=true for all)`,
		`- todo_peer1 [working] "Direct peer" (supervisor=box/lead1; workers=box/work1)`} {
		if !strings.Contains(text, want) {
			t.Errorf("text missing %q:\n%s", want, text)
		}
	}
	// StructuredContent retains full proof on both entries.
	var structured struct {
		StateVersion      string                                `json:"state_version"`
		CriterionEvidence []assistantwire.CriterionEvidenceView `json:"criterion_evidence"`
		RelatedTodos      []Summary                             `json:"related_todos"`
	}
	if err := json.Unmarshal(res.StructuredContent, &structured); err != nil {
		t.Fatal(err)
	}
	if len(structured.CriterionEvidence) != 2 || structured.CriterionEvidence[0].Proof != proof {
		t.Fatalf("StructuredContent lost full proof: %+v", structured.CriterionEvidence)
	}
	// Passing include_notes=true with the same state_version re-renders rather than returning unchanged.
	reread, unchanged := (Cursor{Version: structured.StateVersion, IncludeNotes: true}).ResultWithOptions("view", peers, evidence, opts, func() string {
		return "full notes\n"
	})
	if unchanged || !strings.Contains(reread.Content[0].Text, "full notes") {
		t.Fatalf("include_notes=true did not re-render: unchanged=%v text=%q", unchanged, reread.Content[0].Text)
	}
}

func TestResultListsEvidenceOneLineEachUnlessRecordsAreAsked(t *testing.T) {
	t.Parallel()
	inline := strings.Repeat("inline-proof-", 40)
	fresh := strings.Repeat("fresh-probe-output ", 30)
	at := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	evidence := []assistantwire.CriterionEvidenceView{
		{CriterionEvidence: assistantwire.CriterionEvidence{CriterionID: "Build passes", SubjectFingerprint: "sha:abc", VerifierID: "box/s1",
			Policy: "cacheable", Result: "pass", VerifiedAt: at, TTL: 3600, Proof: inline}, Reusable: true},
		{CriterionEvidence: assistantwire.CriterionEvidence{CriterionID: "Lint passes", SubjectFingerprint: "sha:def", VerifierID: "box/s1",
			Policy: "fresh_required", Result: "fail", VerifiedAt: at, TTL: 60, Proof: fresh}, Expired: true},
	}
	opts := ResultOptions{CriterionIDs: []string{"Build passes", "Lint passes"}, InlineProofs: map[string]string{"Build passes": inline}}
	res, _ := (Cursor{}).ResultWithOptions("view", nil, evidence, opts, func() string { return "done_when:\n1. [met] Build passes\n   " + inline + "\n" })
	text := res.Content[0].Text
	for _, want := range []string{"- #1 pass cacheable subject_fingerprint=\"sha:abc\" verifier=box/s1 reusable\n",
		"- #2 fail fresh_required subject_fingerprint=\"sha:def\"", " expired proof: fresh-probe-output"} {
		if !strings.Contains(text, want) {
			t.Errorf("compact evidence missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, `"subject_fingerprint"`) || strings.Count(text, inline) != 1 || strings.Contains(text, strings.TrimSpace(fresh)) {
		t.Fatalf("compact evidence repeated records or proofs:\n%s", text)
	}
	if strings.Contains(string(res.StructuredContent), `"criterion_evidence":`) {
		t.Fatalf("a default read put the records whole into the structured result:\n%s", res.StructuredContent)
	}
	full, _ := (Cursor{IncludeEvidence: true}).ResultWithOptions("view", nil, evidence, ResultOptions{CriterionIDs: opts.CriterionIDs, InlineProofs: opts.InlineProofs, FullEvidence: true}, func() string { return "" })
	if !strings.Contains(full.Content[0].Text, `"subject_fingerprint":"sha:def"`) || !strings.Contains(string(full.StructuredContent), fresh) {
		t.Fatalf("include_evidence lost the records:\n%s", full.Content[0].Text)
	}
}

// A default read gives each criterion one conclusion: a record's proof only where done_when shows no evidence of its
// criterion, as one line of at most EvidenceProofRunes runes that keeps the proof's end; CJK counts by rune.
func TestResultSummaryGivesOneConclusionPerCriterion(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	long := "开始 " + strings.Repeat("构建输出正常\n", 80) + "结论：全部通过"
	evidence := []assistantwire.CriterionEvidenceView{
		{CriterionEvidence: assistantwire.CriterionEvidence{CriterionID: "Build passes", SubjectFingerprint: "sha:abc", VerifierID: "box/s1",
			Policy: "cacheable", Result: "pass", VerifiedAt: at, TTL: 3600, Proof: "VERIFIER_PROOF of the build"}, Reusable: true},
		{CriterionEvidence: assistantwire.CriterionEvidence{CriterionID: "Docs updated", SubjectFingerprint: "sha:def", VerifierID: "box/s1",
			Policy: "cacheable", Result: "pass", VerifiedAt: at, TTL: 3600, Proof: long}, Reusable: true},
	}
	opts := ResultOptions{CriterionIDs: []string{"Build passes", "Docs updated"}, InlineProofs: map[string]string{"Build passes": "the agent's report"}}
	res, _ := (Cursor{}).ResultWithOptions("view", nil, evidence, opts, func() string { return "done_when:\n" })
	text := res.Content[0].Text
	if strings.Contains(text, "VERIFIER_PROOF") {
		t.Fatalf("a criterion with evidence in done_when got a second conclusion:\n%s", text)
	}
	_, line, ok := strings.Cut(text, "- #2 ")
	line, _, _ = strings.Cut(line, "\n")
	_, proof, found := strings.Cut(line, " proof: ")
	if !ok || !found || utf8.RuneCountInString(proof) != EvidenceProofRunes || !strings.HasPrefix(proof, "开始 构建输出正常") ||
		!strings.HasSuffix(proof, "结论：全部通过") || !strings.Contains(proof, "…") {
		t.Fatalf("the long proof was not one line of %d runes keeping its end (%d runes): %q", EvidenceProofRunes, utf8.RuneCountInString(proof), proof)
	}
	full, _ := (Cursor{IncludeEvidence: true}).ResultWithOptions("view", nil, evidence, ResultOptions{CriterionIDs: opts.CriterionIDs, InlineProofs: opts.InlineProofs, FullEvidence: true}, func() string { return "" })
	if !strings.Contains(full.Content[0].Text, "VERIFIER_PROOF") || !strings.Contains(full.Content[0].Text, "结论：全部通过") {
		t.Fatalf("include_evidence=true did not return every proof whole:\n%s", full.Content[0].Text)
	}
}

// A repeat of a plain read with a state_version this reader was given answers with the changed blocks alone; an unknown
// version, an explicit detail or a forced new specification answer with the whole view.
func TestRepeatReadListsOnlyWhatChanged(t *testing.T) {
	t.Parallel()
	var book readview.Book
	opts := ResultOptions{Scope: book.Bind(t.Context(), "reader", "todo_1")}
	body := "todo_1 \"Ship it\" [open]\nnotes: (omitted, 900 characters; include_notes=true for full notes)\n" +
		"done_when (current reports, not a task acceptance):\n1. [unmet] the build passes\n2. [unmet] the docs say how it works\n"
	read := func(c Cursor, view string, opts ResultOptions) (string, string, bool) {
		res, _ := c.ResultWithOptions(view, nil, nil, opts, func() string { return view })
		var out struct {
			Version string `json:"state_version"`
			Delta   bool   `json:"delta"`
		}
		if err := json.Unmarshal(res.StructuredContent, &out); err != nil {
			t.Fatal(err)
		}
		return res.Content[0].Text, out.Version, out.Delta
	}
	_, first, _ := read(Cursor{}, body, opts)
	next := strings.Replace(body, "1. [unmet] the build passes", "1. [met] the build passes", 1)
	text, second, delta := read(Cursor{Version: first}, next, opts)
	if !delta || second == first || !strings.HasPrefix(text, "delta since your state_version") ||
		!strings.Contains(text, "1. [met] the build passes\nstate_version: "+second) || strings.Contains(text, "2. [unmet]") {
		t.Fatalf("delta %v:\n%s", delta, text)
	}
	if text, _, delta := read(Cursor{Version: second}, next, opts); delta || !strings.Contains(text, "unchanged: true") {
		t.Fatalf("an unchanged repeat: %v\n%s", delta, text)
	}
	forced := opts
	forced.Force = true
	for name, c := range map[string]struct {
		cursor Cursor
		opts   ResultOptions
	}{
		"unknown version": {Cursor{Version: "nope"}, opts},
		"another view":    {Cursor{Version: first, Brief: true}, opts},
		"detail asked":    {Cursor{Version: first, IncludeNotes: true}, opts},
		"new spec":        {Cursor{Version: first}, forced},
	} {
		if text, _, delta := read(c.cursor, next, c.opts); delta || !strings.Contains(text, "2. [unmet]") {
			t.Errorf("%s: delta %v:\n%s", name, delta, text)
		}
	}
}
