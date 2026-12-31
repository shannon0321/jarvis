package assistant

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/criteria"
	"github.com/shannon0321/jarvis/server/internal/assistant/ownerfence"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

func TestTodoReviewReusesIndependentEvidenceAfterReload(t *testing.T) {
	store := todoTestDB(t)
	s, f, todo := newSupervisedServiceOn(t, store)
	ctx := t.Context()
	id := todo.Supervision.DoneWhen[0]
	fingerprint := "  build:α #1\t"
	probe := map[string]any{"criterion_id": id, "subject_fingerprint": fingerprint, "policy": "cacheable", "result": "pass",
		"proof": "independent build output", "verified_at": time.Now().Add(-time.Second).UTC(), "ttl": 3600}
	args := map[string]any{"todo_id": todo.ID, "verification": []map[string]any{probe}}
	probe["verifier_id"] = "spoofed/session"
	if _, err := runJSON(t, s, "conv1", "task_review", args); err == nil || !strings.Contains(err.Error(), "verifier_id") {
		t.Fatalf("verifier spoof was not rejected: %v", err)
	}
	delete(probe, "verifier_id")
	for _, field := range []string{"policy", "result", "proof"} {
		value := probe[field]
		delete(probe, field)
		if _, err := runJSON(t, s, "conv1", "task_review", args); err == nil || !strings.Contains(err.Error(), field) {
			t.Fatalf("missing %s: %v", field, err)
		}
		probe[field] = value
	}
	if len(todoNow(s, todo.ID).Supervision.CriterionEvidence) != 0 {
		t.Fatal("incomplete probe persisted")
	}
	if result, err := runJSON(t, s, "conv1", "task_review", args); err != nil || !strings.Contains(result, "Recorded verification") {
		t.Fatalf("record: %s, %v", result, err)
	}
	if observed := todoNow(s, todo.ID); observed.DoneAt != nil || len(observed.Supervision.Reviews) != 0 {
		t.Fatal("recording verification closed or reviewed the task")
	}
	s = newServiceOn(t, f, store)
	setSettings(t, s, func(v *Settings) { v.Main = "conv1" })
	read := func(version string) (string, bool, []assistantwire.CriterionEvidenceView) {
		t.Helper()
		reply, err := s.toolTodoGetResult(ctx, "server", "conv1", mustJSON(map[string]any{"id": todo.ID, "state_version": version, "include_evidence": version == ""}), true)
		var result struct {
			StateVersion string                                `json:"state_version"`
			Unchanged    bool                                  `json:"unchanged"`
			Evidence     []assistantwire.CriterionEvidenceView `json:"criterion_evidence"`
		}
		if err != nil || json.Unmarshal(reply.StructuredContent, &result) != nil {
			t.Fatalf("todo_get after reload: %+v, %v", reply, err)
		}
		return result.StateVersion, result.Unchanged, result.Evidence
	}
	version, _, evidence := read("")
	if len(evidence) != 1 || evidence[0].VerifierID != "server/conv1" || !evidence[0].Reusable || evidence[0].Expired || evidence[0].SubjectFingerprint != fingerprint {
		t.Fatalf("loaded evidence: %+v", evidence)
	}
	if _, unchanged, evidence := read(version); !unchanged || len(evidence) != 0 {
		t.Fatalf("unchanged view: %v, %+v", unchanged, evidence)
	}
	if _, err := runJSON(t, s, "conv1", "task_review", acceptByNumbers(todo.ID, 1, 2)); err == nil || !strings.Contains(err.Error(), "structured verification") {
		t.Fatalf("unstructured proof bypassed evidence policy: %v", err)
	}
	accept := acceptByNumbers(todo.ID, 2)
	accept["verification"] = []map[string]string{{"criterion_id": id, "subject_fingerprint": strings.TrimSpace(fingerprint)}}
	if _, err := runJSON(t, s, "conv1", "task_review", accept); err == nil || !strings.Contains(err.Error(), "exact fingerprint") {
		t.Fatalf("different fingerprint was accepted: %v", err)
	}
	accept["verification"] = []map[string]string{{"criterion_id": id, "subject_fingerprint": fingerprint}}
	workerReportedDone(t, s, todo.ID)
	if result, err := runJSON(t, s, "conv1", "task_review", accept); err != nil || !strings.Contains(result, "accepted and closed") {
		t.Fatalf("cached acceptance: %s, %v", result, err)
	}
	current := todoNow(s, todo.ID)
	if current.DoneAt == nil || len(current.Supervision.Reviews) != 1 || current.Supervision.CriterionEvidence[0] != evidence[0].CriterionEvidence {
		t.Fatalf("accepted task changed the cached observation: %+v", current.Supervision)
	}
}

func TestTaskLeaderFreshEvidenceNeedsNewProbeAndCurrentAuthority(t *testing.T) {
	s, f := newQuietService(t)
	startTaskLeader(t, s, f)
	w := planWorker(t, s, f, nil)
	reservePiece(s, w.ID)
	id := w.Supervision.DoneWhen[0]
	probe := map[string]any{"criterion_id": id, "subject_fingerprint": "deployment-123", "policy": "fresh_required", "result": "fail",
		"proof": "HTTP probe returned 503", "verified_at": time.Now().Add(-2 * time.Second).UTC(), "ttl": 300}
	args := map[string]any{"todo_id": w.ID, "verification": []map[string]any{probe}}
	if out := leaderCall(s, "task_review", args); out.IsError {
		t.Fatalf("record failing probe: %s", resultText(out))
	}
	r := todoNow(s, w.ID).Supervision.CriterionEvidence[0]
	if r.VerifierID != "box/s1" || r.Result != "fail" {
		t.Fatalf("failed probe not retained or not bound to supervisor: %+v", r)
	}
	workerReportedDone(t, s, w.ID)
	accept := acceptByNumbers(w.ID, 2)
	accept["verification"] = []map[string]string{{"criterion_id": id, "subject_fingerprint": "deployment-123"}}
	if out := leaderCall(s, "task_review", accept); !out.IsError || !strings.Contains(resultText(out), "fresh_required") {
		t.Fatalf("cached dynamic proof accepted: %s", resultText(out))
	}
	probe["result"], probe["proof"], probe["verified_at"] = "pass", "HTTP probe returned 200", time.Now().Add(-time.Second).UTC()
	accept["verification"] = []map[string]any{probe}
	if out := leaderCall(s, "task_review", accept); out.IsError || !todoNow(s, w.ID).AwaitingMain() {
		t.Fatalf("fresh observation was not submitted: %s", resultText(out))
	}
	// Main closes out on the supervisor's fresh probe at once: it is taken over without a new one.
	mainAcceptsVerified(t, s, w.ID)
}

func TestSupervisorReusesNumberedEvidenceFromTodoGet(t *testing.T) {
	s, f := newQuietService(t)
	startTaskLeader(t, s, f)
	criterion := "Record the signed fixture build fingerprint and verify the rollback command against the same artifact."
	w := planWorker(t, s, f, map[string]any{"done_when": []string{criterion, "Report the remaining checks."}})
	probe := map[string]any{"criterion_id": criterion, "subject_fingerprint": "  build:α #1\t", "policy": "cacheable",
		"result": "pass", "proof": "independent build output", "verified_at": time.Now().Add(-time.Second).UTC(), "ttl": 3600}
	if out := leaderCall(s, "task_review", map[string]any{"todo_id": w.ID, "verification": []any{probe}}); out.IsError {
		t.Fatal(resultText(out))
	}
	read := leaderCall(s, "todo_get", map[string]any{"id": w.ID})
	body := resultText(read)
	t.Logf("todo_get (open, supervisor): text=%d encoded_result=%d", len(body), len(mustJSON(read)))
	// One line per record: "- #<n> <result> <policy> subject_fingerprint=<quoted> … reusable".
	var entries []struct {
		Number      int
		Fingerprint string
		Reusable    bool
	}
	_, tail, found := strings.Cut(body, "criterion_evidence (include_evidence=true for the records):\n")
	for _, line := range strings.Split(tail, "\n") {
		var n int
		_, quoted, ok := strings.Cut(line, "subject_fingerprint=")
		if _, err := fmt.Sscanf(line, "- #%d ", &n); err != nil || !ok {
			break
		}
		fp, err := strconv.QuotedPrefix(quoted)
		if fp, err = strconv.Unquote(fp); err != nil {
			break
		}
		entries = append(entries, struct {
			Number      int
			Fingerprint string
			Reusable    bool
		}{n, fp, strings.Contains(line, " reusable")})
	}
	if read.IsError || !found || strings.Count(body, criterion) != 1 || len(entries) != 1 || entries[0].Number != 1 || !entries[0].Reusable {
		t.Fatalf("could not reconstruct the verification reference:\n%s", body)
	}
	var exactText string
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, fmt.Sprintf("%d. [", entries[0].Number)) {
			_, exactText, _ = strings.Cut(line, "] ")
			break
		}
	}
	workerReportedDone(t, s, w.ID)
	accept := acceptByNumbers(w.ID, 2)
	accept["verification"] = []map[string]string{{"criterion_id": exactText, "subject_fingerprint": entries[0].Fingerprint}}
	if out := leaderCall(s, "task_review", accept); out.IsError || todoNow(s, w.ID).DoneBy != "review" {
		t.Fatalf("verification copied from todo_get was not taken: %s", resultText(out))
	}
}

func TestTodoGetFoldsClosedEvidenceOnlyInMain(t *testing.T) {
	s, _ := newQuietService(t)
	setSettings(t, s, func(v *Settings) { v.Main = "conv1" })
	now := time.Now().UTC()
	criterion := "Record the signed fixture build fingerprint and verify the rollback command against the same artifact."
	for _, state := range []string{"done", "cancelled", "retryable"} {
		t.Run(state, func(t *testing.T) {
			task := Todo{ID: "todo_evidence_" + state, Title: "Sample Task", Notes: "Verification scope", DoneAt: &now,
				Supervision: &Supervision{Supervisor: "box/lead", DoneWhen: []string{criterion},
					Criteria: []managerstore.TodoCriterion{{Criterion: criterion, State: "met"}},
					CriterionEvidence: []assistantwire.CriterionEvidence{{CriterionID: criterion, SubjectFingerprint: "sha:0123",
						VerifierID: "box/lead", Policy: "cacheable", Result: "pass", VerifiedAt: now.Add(-time.Second), TTL: 3600,
						Proof: "Independent test confirms rollback."}}}}
			switch state {
			case "cancelled":
				task.CancelledAt = &now
			case "retryable":
				task.DoneAt, task.StartFailedAt, task.StartError = nil, &now, "worker did not start"
			}
			putTodo(s, task)
			call := func(self string, notes bool) (string, bool) {
				t.Helper()
				res, err := s.toolTodoGetResult(t.Context(), "box", self, mustJSON(map[string]any{"id": task.ID, "include_notes": notes}), false)
				if err != nil {
					t.Fatal(err)
				}
				out := res.Content[0].Text
				t.Logf("todo_get (%s, %s, include_notes=%v): text=%d encoded_result=%d", state, self, notes, len(out), len(mustJSON(res)))
				if !strings.Contains(out, criterion) {
					t.Fatalf("criteria lost: %s", out)
				}
				if strings.Contains(string(res.StructuredContent), `"criterion_evidence":`) { // the records whole only with include_evidence=true
					t.Fatalf("a read without include_evidence put the records into the structured result: %s", res.StructuredContent)
				}
				return out, strings.Contains(out, "criterion_evidence")
			}
			out, structured := call("conv1", false)
			wantEvidence := state == "retryable"
			if strings.Contains(out, "criterion_evidence") != wantEvidence || structured != wantEvidence {
				t.Errorf("default Main evidence = %v, want %v:\n%s", structured, wantEvidence, out)
			}
			for _, read := range []struct {
				self  string
				notes bool
			}{{"lead", false}, {"conv1", true}} {
				out, structured := call(read.self, read.notes)
				if !strings.Contains(out, `subject_fingerprint="sha:0123"`) || !structured {
					t.Errorf("explicit or supervisor read lost evidence:\n%s", out)
				}
			}
		})
	}
}

// A supervisor names the criterion of a probe by number, as accept.evidence does, and leaves the time to the hub; a
// call that names a criterion both ways, or neither, is refused with what to use, and every problem comes at once.
func TestVerificationByCriterionNumberTakesTheHubsTime(t *testing.T) {
	s, f := newQuietService(t)
	startTaskLeader(t, s, f)
	w := planWorker(t, s, f, nil)
	before := time.Now().UTC()
	probe := map[string]any{"criterion": 2, "subject_fingerprint": "build-9", "policy": "cacheable", "result": "pass", "proof": "go test ./... ok"}
	if out := leaderCall(s, "task_review", map[string]any{"todo_id": w.ID, "verification": []any{probe}}); out.IsError {
		t.Fatalf("record by number: %s", resultText(out))
	}
	r := todoNow(s, w.ID).Supervision.CriterionEvidence[0]
	if r.CriterionID != w.Supervision.DoneWhen[1] || r.VerifierID != "box/s1" || r.TTL != criteria.DefaultTTL || r.VerifiedAt.Before(before) || r.VerifiedAt.After(time.Now()) {
		t.Fatalf("observation by number: %+v", r)
	}
	for name, tc := range map[string]struct {
		entries []any
		want    []string
	}{
		"both":    {[]any{map[string]any{"criterion": 1, "criterion_id": w.Supervision.DoneWhen[0], "subject_fingerprint": "x"}}, []string{"not both; use criterion"}},
		"neither": {[]any{map[string]any{"subject_fingerprint": "x", "policy": "cacheable", "result": "pass", "proof": "ok"}}, []string{"give criterion: the criterion's number"}},
		"several": {[]any{map[string]any{"criterion": 1, "subject_fingerprint": "x", "policy": "always", "result": "pass", "proof": "ok", "ttl": -1},
			map[string]any{"criterion": 2, "subject_fingerprint": "x", "result": "pass", "proof": "ok", "verified_at": time.Now().Add(time.Hour).UTC()}},
			[]string{"4 problems", "criterion 1: policy must be", "criterion 1: ttl must be", "criterion 2: policy must be", "criterion 2: verified_at is"}},
	} {
		out := leaderCall(s, "task_review", map[string]any{"todo_id": w.ID, "verification": tc.entries})
		for _, want := range tc.want {
			if !out.IsError || !strings.Contains(resultText(out), want) {
				t.Errorf("%s: %s, want %q", name, resultText(out), want)
			}
		}
	}
	if got := todoNow(s, w.ID).Supervision.CriterionEvidence; len(got) != 1 || got[0] != r {
		t.Fatalf("a refused call wrote evidence: %+v", got)
	}
}

// Numbers name the criteria as the call found them: a list that changed before the write refuses the whole call.
func TestARecordedVerificationByNumberIsRefusedWhenTheListChanged(t *testing.T) {
	s, f := newQuietService(t)
	startTaskLeader(t, s, f)
	w := planWorker(t, s, f, nil)
	read := todoNow(s, w.ID)
	if _, _, err := s.updateSupervision(t.Context(), w.ID, func(v *Supervision) bool {
		v.DoneWhen = slices.Concat([]string{"A new first criterion"}, v.DoneWhen)
		return true
	}); err != nil {
		t.Fatal(err)
	}
	a := reviewRequest{TodoID: w.ID, Verdict: reviewVerified, Verification: []assistantwire.CriterionVerification{{Criterion: 1,
		SubjectFingerprint: "x", Policy: "cacheable", Result: "pass", Proof: "ok"}}}
	_, err := s.recordCriterionVerification(t.Context(), read, a, ownerfence.Ref{Machine: "box", Session: "s1"}, "box/s1", func(Todo) bool { return true })
	if !errors.Is(err, criteria.ErrChanged) || len(todoNow(s, w.ID).Supervision.CriterionEvidence) != 0 {
		t.Fatalf("stale numbers: %v, %+v", err, todoNow(s, w.ID).Supervision.CriterionEvidence)
	}
}
