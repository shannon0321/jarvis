package a2aproject

import (
	"cmp"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/a2awire"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// TaskIDPrefix starts the A2A task id of a projected to-do: "todo:" + its id. Its contextId is the to-do's id.
const TaskIDPrefix = "todo:"

// The bounds of one projected task: every text is cleaned of control characters and clipped, and every list keeps its
// newest entries.
const (
	maxMessageRunes   = 2000 // a report's text, in the status and in the history
	maxEvidenceRunes  = 4000 // a criterion's evidence, a review check's, an item of a report's, a verification's proof
	maxNameRunes      = 500  // a title, a criterion's text
	maxLabelRunes     = 200  // a kind, a verdict, a state, who wrote or verified something
	maxHistory        = 20   // the reports a task keeps in its history
	maxReportEvidence = 8    // the evidence items of one report
	maxCriteria       = 64   // the criteria a task has artifacts for
	maxReviews        = 10   // the verdicts the review artifact keeps
)

// The store's names this projection reads: the feed kind of a report (assistant tasks.go feedReport), a review state
// and the report kinds that wait on someone.
const (
	feedReport      = "report"
	reviewRework    = "rework"
	reviewCancelled = "cancelled"
	reportQuestion  = "question"
	reportBlocked   = "blocked"
)

// The artifacts' ids: one per criterion with evidence (criterionArtifact + its one-based number in done_when) and one
// for the task_review verdicts.
const (
	criterionArtifact = "criterion-"
	reviewArtifact    = "review"
)

// Source is one supervised to-do as the manager stores it: its row, its supervision ledger, and the feed items its
// agents' reports left (report_to_supervisor; kind "report", ref the to-do's id), in any order.
type Source struct {
	Todo    db.TodoRow
	Ledger  db.TodoSupervisionRow
	Reports []db.FeedRow
}

// Project is the A2A task one supervised to-do reads as at now (now decides whether a criterion's independent
// verification has expired). It reads only s: the same source always projects to the same task.
//
// The state: a closed to-do is TASK_STATE_CANCELED when it was cancelled, TASK_STATE_FAILED when its start failed or
// it closed while its latest review sent the work back (rework), else TASK_STATE_COMPLETED. An open one is
// TASK_STATE_INPUT_REQUIRED while it waits on Main or the owner (a supervisor Agent's open escalation) or its newest report is a question or a block no review came after,
// else TASK_STATE_WORKING. The status message is the newest report; the history the newest reports, oldest first.
func Project(s Source, now time.Time) a2awire.Task {
	id := s.Todo.ID
	taskID := TaskIDPrefix + id
	reports := reportsOf(s)
	reviews := reviewsOf(s.Ledger.Reviews)
	var last *report
	if len(reports) > 0 {
		last = &reports[len(reports)-1]
	}
	var reviewed time.Time
	for _, r := range reviews {
		reviewed = later(reviewed, r.At)
	}
	task := a2awire.Task{ID: taskID, ContextID: id, Status: a2awire.TaskStatusSnapshot{
		State:     stateOf(s.Todo, s.Ledger, last, reviewed, len(reviews) > 0 && reviews[len(reviews)-1].Verdict == reviewRework),
		Timestamp: stamp(statusTime(s, last, reviewed)),
	}}
	if last != nil {
		msg := last.message(id, taskID, false)
		task.Status.Message = &msg
	}
	for _, r := range reports {
		task.History = append(task.History, r.message(id, taskID, true))
	}
	task.Artifacts = criterionArtifacts(s.Ledger, now)
	if a, ok := reviewArtifactOf(reviews); ok {
		task.Artifacts = append(task.Artifacts, a)
	}
	return task
}

// stateOf maps a to-do, its ledger, its newest report, its newest review's time and whether that review sent the work
// back to the task's state.
func stateOf(t db.TodoRow, l db.TodoSupervisionRow, last *report, reviewed time.Time, rework bool) a2awire.TaskState {
	if t.DoneAt != nil {
		switch {
		case t.DoneBy == db.DoneByCancelled, t.DoneBy == db.DoneByReview && l.State == reviewCancelled:
			return a2awire.TaskStateCanceled
		case rework:
			return a2awire.TaskStateFailed
		}
		return a2awire.TaskStateCompleted
	}
	switch {
	case t.StartError != "":
		return a2awire.TaskStateFailed
	case escalationOf(l.Escalation) != nil:
		return a2awire.TaskStateInputRequired
	case last != nil && (last.Kind == reportQuestion || last.Kind == reportBlocked) && last.At.After(reviewed):
		return a2awire.TaskStateInputRequired
	}
	return a2awire.TaskStateWorking
}

// statusTime is when the task's state was reached: the to-do's close, else its latest change, report or review.
func statusTime(s Source, last *report, reviewed time.Time) time.Time {
	if at := cmp.Or(s.Todo.DoneAt, s.Todo.StartFailedAt); at != nil {
		return *at
	}
	at := later(later(s.Todo.UpdatedAt, s.Ledger.UpdatedAt), reviewed)
	if last != nil {
		at = later(at, last.At)
	}
	return at
}

// report is one supervisor report: a report feed item, or a supervisor Agent's open escalation.
type report struct {
	ID       string
	Kind     string
	Text     string
	Evidence []string
	At       time.Time
}

// message is r as an A2A message of the agent; full adds its evidence as a data part (the history has it, the status
// message is the report's text alone).
func (r report) message(contextID, taskID string, full bool) a2awire.Message {
	parts := []a2awire.Part{a2awire.TextPart(r.Text)}
	if full && len(r.Evidence) > 0 {
		parts = append(parts, a2awire.DataPart(mustJSON(map[string][]string{"evidence": r.Evidence})))
	}
	return a2awire.Message{MessageID: r.ID, ContextID: contextID, TaskID: taskID, Role: a2awire.RoleAgent, Parts: parts,
		Metadata: mustJSON(map[string]string{"kind": r.Kind, "at": stamp(r.At)})}
}

// reportsOf are s's reports, cleaned and clipped, oldest first, the newest maxHistory of them.
func reportsOf(s Source) []report {
	var out []report
	for _, f := range s.Reports {
		if f.Kind != feedReport {
			continue
		}
		var body struct {
			Kind     string   `json:"kind"`
			Text     string   `json:"text"`
			Evidence []string `json:"evidence"`
		}
		if json.Unmarshal(f.Body, &body) != nil {
			continue
		}
		r := report{ID: f.ID, Kind: label(body.Kind), Text: clip(clean(body.Text), maxMessageRunes), At: f.At}
		for _, e := range body.Evidence {
			if e = clip(clean(e), maxEvidenceRunes); e != "" && len(r.Evidence) < maxReportEvidence {
				r.Evidence = append(r.Evidence, e)
			}
		}
		if r.Text != "" {
			out = append(out, r)
		}
	}
	if e := escalationOf(s.Ledger.Escalation); e != nil && s.Todo.DoneAt == nil {
		text := cmp.Or(clip(clean(e.Body), maxMessageRunes), clip(clean(e.Text), maxMessageRunes))
		if text != "" {
			out = append(out, report{ID: "escalation-" + strconv.FormatInt(e.At.UnixNano(), 10), Kind: label(e.Kind), Text: text, At: e.At})
		}
	}
	slices.SortStableFunc(out, func(a, b report) int {
		return cmp.Or(a.At.Compare(b.At), strings.Compare(a.ID, b.ID))
	})
	return out[max(0, len(out)-maxHistory):]
}

// escalation is the part of a supervisor Agent's open question or blocker to the conversation above
// (assistant/supervision Escalation) that the projection reads.
type escalation struct {
	Kind string    `json:"kind"`
	Text string    `json:"text"`
	Body string    `json:"body"`
	At   time.Time `json:"at"`
}

func escalationOf(raw json.RawMessage) *escalation {
	var e escalation
	if !present(raw) || json.Unmarshal(raw, &e) != nil || e.Kind == "" {
		return nil
	}
	return &e
}

// criterionArtifacts are one artifact per criterion of l that has evidence: the evidence its agent or supervisor
// reported as a text part, and its independent verification, if any, as a data part.
func criterionArtifacts(l db.TodoSupervisionRow, now time.Time) []a2awire.Artifact {
	var out []a2awire.Artifact
	for i, c := range db.AlignTodoCriteria(l.DoneWhen, l.Criteria) {
		if i == maxCriteria {
			break
		}
		var parts []a2awire.Part
		if e := clip(clean(c.Evidence), maxEvidenceRunes); e != "" {
			parts = append(parts, a2awire.TextPart(e))
		}
		if j := slices.IndexFunc(l.CriterionEvidence, func(e assistantwire.CriterionEvidence) bool {
			return e.CriterionID == c.Criterion
		}); j >= 0 {
			parts = append(parts, a2awire.DataPart(mustJSON(verificationOf(l.CriterionEvidence[j], now))))
		}
		if len(parts) == 0 { // an artifact has at least one part
			continue
		}
		meta := map[string]string{"state": label(c.State)}
		if c.By != "" {
			meta["by"] = label(c.By)
		}
		if c.At != nil {
			meta["at"] = stamp(*c.At)
		}
		out = append(out, a2awire.Artifact{ArtifactID: criterionArtifact + strconv.Itoa(i+1), Name: name(c.Criterion),
			Parts: parts, Metadata: mustJSON(meta)})
	}
	return out
}

// verification is an independent observation of a criterion (assistantwire.CriterionEvidenceView's fields).
type verification struct {
	VerifierID         string `json:"verifier_id,omitempty"`
	Policy             string `json:"policy,omitempty"`
	Result             string `json:"result,omitempty"`
	SubjectFingerprint string `json:"subject_fingerprint,omitempty"`
	VerifiedAt         string `json:"verified_at,omitempty"`
	TTL                int64  `json:"ttl"`
	Expired            bool   `json:"expired"`
	Proof              string `json:"proof,omitempty"`
}

func verificationOf(e assistantwire.CriterionEvidence, now time.Time) verification {
	v := verification{VerifierID: label(e.VerifierID), Policy: label(e.Policy), Result: label(e.Result),
		SubjectFingerprint: label(e.SubjectFingerprint), TTL: e.TTL, Proof: clip(clean(e.Proof), maxEvidenceRunes),
		Expired: !now.Before(e.VerifiedAt.Add(time.Duration(e.TTL) * time.Second))}
	if !e.VerifiedAt.IsZero() {
		v.VerifiedAt = stamp(e.VerifiedAt)
	}
	return v
}

// review is the part of a task_review verdict (assistant/supervision TaskReview) that the projection reads.
type review struct {
	At         time.Time                   `json:"at"`
	Verdict    string                      `json:"verdict"`
	By         string                      `json:"by"`
	Reviewer   string                      `json:"reviewer"`
	Round      int                         `json:"round"`
	ReworkKind string                      `json:"rework_kind"`
	Note       string                      `json:"note"`
	Reason     string                      `json:"reason"`
	Checks     []assistantwire.ReviewCheck `json:"checks"`
}

// reviewsOf reads a ledger's reviews, oldest first as it keeps them; one it cannot read is left out.
func reviewsOf(raw json.RawMessage) []review {
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) != nil {
		return nil
	}
	var out []review
	for _, item := range list {
		var r review
		if json.Unmarshal(item, &r) == nil && r.Verdict != "" {
			out = append(out, r)
		}
	}
	return out
}

// reviewData is one verdict in the review artifact.
type reviewData struct {
	Verdict    string      `json:"verdict"`
	At         string      `json:"at,omitempty"`
	By         string      `json:"by,omitempty"`
	Reviewer   string      `json:"reviewer,omitempty"`
	Round      int         `json:"round,omitempty"`
	ReworkKind string      `json:"rework_kind,omitempty"`
	Note       string      `json:"note,omitempty"`
	Reason     string      `json:"reason,omitempty"`
	Checks     []checkData `json:"checks,omitempty"`
}

// checkData is a verdict's reading of one criterion.
type checkData struct {
	Criterion string `json:"criterion"`
	Met       bool   `json:"met"`
	Evidence  string `json:"evidence,omitempty"`
}

// reviewArtifactOf is the review artifact: a data part per verdict, oldest first, the newest maxReviews of them, with
// the newest verdict in its metadata; false when the to-do was never reviewed.
func reviewArtifactOf(reviews []review) (a2awire.Artifact, bool) {
	if len(reviews) == 0 {
		return a2awire.Artifact{}, false
	}
	reviews = reviews[max(0, len(reviews)-maxReviews):]
	parts := make([]a2awire.Part, 0, len(reviews))
	for _, r := range reviews {
		d := reviewData{Verdict: label(r.Verdict), By: label(r.By), Reviewer: label(r.Reviewer), Round: r.Round,
			ReworkKind: label(r.ReworkKind), Note: clip(clean(r.Note), maxMessageRunes), Reason: clip(clean(r.Reason), maxMessageRunes)}
		if !r.At.IsZero() {
			d.At = stamp(r.At)
		}
		for i, c := range r.Checks {
			if i == maxCriteria {
				break
			}
			d.Checks = append(d.Checks, checkData{Criterion: name(c.Criterion), Met: c.Met, Evidence: clip(clean(c.Evidence), maxEvidenceRunes)})
		}
		parts = append(parts, a2awire.DataPart(mustJSON(d)))
	}
	return a2awire.Artifact{ArtifactID: reviewArtifact, Name: reviewArtifact, Parts: parts,
		Metadata: mustJSON(map[string]string{"verdict": label(reviews[len(reviews)-1].Verdict)})}, true
}

// clean is s without control characters: C0 and C1 controls but tab and line feed (a carriage return becomes a line
// feed), and format characters (bidirectional overrides and isolates, zero-width characters, the byte order mark).
// Invalid UTF-8 becomes U+FFFD. The result is trimmed.
func clean(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case r == '\r':
			return '\n'
		case unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, s))
}

// clip is s cut to at most n runes, the last of them an ellipsis when anything was left off.
func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return textfmt.Cut(s, n-1) + "…"
}

// name is a title or a criterion's text: clean, on one line, clipped.
func name(s string) string { return clip(textfmt.OneLine(clean(s)), maxNameRunes) }

// label is a short word or id: clean, on one line, clipped.
func label(s string) string { return clip(textfmt.OneLine(clean(s)), maxLabelRunes) }

// stamp is t as the A2A JSON mapping writes a timestamp: RFC 3339 in UTC, to the millisecond.
func stamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z07:00") }

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// present reports whether raw holds a JSON value other than null.
func present(raw json.RawMessage) bool {
	s := strings.TrimSpace(string(raw))
	return s != "" && s != "null"
}

func mustJSON(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}
