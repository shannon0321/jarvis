package a2aproject

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/a2awire"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

var t0 = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

func at(minutes int) time.Time { return t0.Add(time.Duration(minutes) * time.Minute) }

func ptr[T any](v T) *T { return &v }

func reportRow(todo, id string, minutes int, kind, text string, evidence ...string) managerstore.FeedRow {
	body, _ := json.Marshal(map[string]any{"kind": kind, "text": text, "evidence": evidence})
	return managerstore.FeedRow{ID: id, Conversation: "main", At: at(minutes), Kind: "report", Ref: todo, Body: body}
}

func reviewsJSON(t *testing.T, reviews ...map[string]any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(reviews)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestTheStateFollowsTheToDoItsReviewAndItsReports(t *testing.T) {
	t.Parallel()
	open := managerstore.TodoRow{ID: "todo_1", Title: "Ship it", CreatedAt: at(0), UpdatedAt: at(1)}
	closed := func(by string) managerstore.TodoRow {
		r := open
		r.DoneAt, r.DoneBy = ptr(at(30)), by
		return r
	}
	notStarted := open
	notStarted.StartFailedAt, notStarted.StartError = ptr(at(30)), "no such directory"
	ledger := func(state string) managerstore.TodoSupervisionRow {
		return managerstore.TodoSupervisionRow{TodoID: "todo_1", Supervisor: "main", State: state, UpdatedAt: at(2)}
	}
	escalated := ledger("")
	escalated.Escalation = json.RawMessage(`{"kind":"question","text":"Which region?","at":"2026-12-10T12:04:00Z"}`)
	sentBack := ledger("") // closing it left no position, only the review
	sentBack.Reviews = reviewsJSON(t, map[string]any{"at": at(10), "verdict": "rework"})
	reviewedLater := ledger("rework")
	reviewedLater.Reviews = reviewsJSON(t, map[string]any{"at": at(10), "verdict": "rework"})
	question := reportRow("todo_1", "feed_q", 5, "question", "Which region?")
	cases := []struct {
		name    string
		todo    managerstore.TodoRow
		ledger  managerstore.TodoSupervisionRow
		reports []managerstore.FeedRow
		want    a2awire.TaskState
	}{
		{"open and going on", open, ledger(""), nil, a2awire.TaskStateWorking},
		{"waiting for its supervisor's review", open, ledger("pending_review"), nil, a2awire.TaskStateWorking},
		{"sent back for rework", open, ledger("rework"), nil, a2awire.TaskStateWorking},
		{"parked until later", open, ledger("parked"), nil, a2awire.TaskStateWorking},
		{"reopened after it was accepted", open, ledger("accepted"), nil, a2awire.TaskStateWorking},
		{"reopened after it was cancelled", open, ledger("cancelled"), nil, a2awire.TaskStateWorking},
		{"a supervisor Agent's open escalation", open, escalated, nil, a2awire.TaskStateInputRequired},
		{"its agent asks", open, ledger(""), []managerstore.FeedRow{question}, a2awire.TaskStateInputRequired},
		{"its agent is blocked", open, ledger(""), []managerstore.FeedRow{reportRow("todo_1", "feed_b", 5, "blocked", "No access")}, a2awire.TaskStateInputRequired},
		{"a review after the question", open, reviewedLater, []managerstore.FeedRow{question}, a2awire.TaskStateWorking},
		{"progress after the question", open, ledger(""), []managerstore.FeedRow{question, reportRow("todo_1", "feed_p", 6, "progress", "Picked eu-west")}, a2awire.TaskStateWorking},
		{"accepted", closed(managerstore.DoneByReview), ledger("accepted"), nil, a2awire.TaskStateCompleted},
		{"accepted for the owner's own check", closed(managerstore.DoneByReview), ledger("user_check"), nil, a2awire.TaskStateCompleted},
		{"closed by its owner while it waited for review", closed(""), ledger("pending_review"), nil, a2awire.TaskStateCompleted},
		{"closed with a question unanswered", closed(""), ledger(""), []managerstore.FeedRow{question}, a2awire.TaskStateCompleted},
		{"cancelled", closed(managerstore.DoneByCancelled), ledger("cancelled"), nil, a2awire.TaskStateCanceled},
		{"cancelled as an older build marked it", closed(managerstore.DoneByReview), ledger("cancelled"), nil, a2awire.TaskStateCanceled},
		{"cancelled after its start failed", closed(managerstore.DoneByCancelled), ledger(""), nil, a2awire.TaskStateCanceled},
		{"its start failed", notStarted, ledger(""), nil, a2awire.TaskStateFailed},
		{"closed while its work was sent back", closed(""), sentBack, nil, a2awire.TaskStateFailed},
	}
	for _, c := range cases {
		got := Project(Source{Todo: c.todo, Ledger: c.ledger, Reports: c.reports}, at(40))
		if got.Status.State != c.want {
			t.Errorf("%s: state %s, want %s", c.name, got.Status.State, c.want)
		}
		if got.ID != "todo:todo_1" || got.ContextID != "todo_1" {
			t.Errorf("%s: id %q context %q", c.name, got.ID, got.ContextID)
		}
	}
}

func TestTheStatusIsStampedWhenTheStateWasReached(t *testing.T) {
	t.Parallel()
	open := managerstore.TodoRow{ID: "todo_1", UpdatedAt: at(1)}
	ledger := managerstore.TodoSupervisionRow{TodoID: "todo_1", UpdatedAt: at(2)}
	if got := Project(Source{Todo: open, Ledger: ledger}, at(40)).Status.Timestamp; got != "2026-12-10T12:02:00.000Z" {
		t.Fatalf("open without reports: %s", got)
	}
	reports := []managerstore.FeedRow{reportRow("todo_1", "feed_1", 7, "progress", "Halfway")}
	if got := Project(Source{Todo: open, Ledger: ledger, Reports: reports}, at(40)).Status.Timestamp; got != "2026-12-10T12:07:00.000Z" {
		t.Fatalf("open with a newer report: %s", got)
	}
	open.DoneAt = ptr(at(9))
	if got := Project(Source{Todo: open, Ledger: ledger, Reports: reports}, at(40)).Status.Timestamp; got != "2026-12-10T12:09:00.000Z" {
		t.Fatalf("closed: %s", got)
	}
}

func TestTheHistoryIsTheNewestReportsOldestFirst(t *testing.T) {
	t.Parallel()
	var reports []managerstore.FeedRow
	for i := range maxHistory + 5 { // newest first, as FeedByRef reads them, plus an item of another kind
		n := maxHistory + 4 - i
		reports = append(reports, reportRow("todo_1", fmt.Sprintf("feed_%02d", n), n, "progress", fmt.Sprintf("step %d", n), fmt.Sprintf("commit %d", n)))
	}
	reports = append(reports, managerstore.FeedRow{ID: "feed_review", At: at(99), Kind: "review", Ref: "todo_1", Body: json.RawMessage(`{"verdict":"accepted"}`)},
		managerstore.FeedRow{ID: "feed_broken", At: at(98), Kind: "report", Ref: "todo_1", Body: json.RawMessage(`{"kind":`)},
		managerstore.FeedRow{ID: "feed_empty", At: at(97), Kind: "report", Ref: "todo_1", Body: json.RawMessage(`{"kind":"progress","text":" \u0000 "}`)})
	task := Project(Source{Todo: managerstore.TodoRow{ID: "todo_1"}, Ledger: managerstore.TodoSupervisionRow{TodoID: "todo_1"}, Reports: reports}, at(40))
	if len(task.History) != maxHistory {
		t.Fatalf("history has %d messages, want %d", len(task.History), maxHistory)
	}
	for i, m := range task.History {
		n := 5 + i
		if m.MessageID != fmt.Sprintf("feed_%02d", n) || m.Role != a2awire.RoleAgent || m.TaskID != "todo:todo_1" || m.ContextID != "todo_1" {
			t.Fatalf("history[%d] = %+v", i, m)
		}
		if len(m.Parts) != 2 || *m.Parts[0].Text != fmt.Sprintf("step %d", n) || string(m.Parts[1].Data) != fmt.Sprintf(`{"evidence":["commit %d"]}`, n) {
			t.Fatalf("history[%d] parts = %s", i, mustJSON(m.Parts))
		}
		var meta map[string]string
		if json.Unmarshal(m.Metadata, &meta) != nil || meta["kind"] != "progress" || meta["at"] != at(n).Format("2006-01-02T15:04:05.000Z") {
			t.Fatalf("history[%d] metadata = %s", i, m.Metadata)
		}
	}
	msg := task.Status.Message
	if msg == nil || msg.MessageID != "feed_24" || msg.Role != a2awire.RoleAgent || len(msg.Parts) != 1 || *msg.Parts[0].Text != "step 24" {
		t.Fatalf("status message = %s", mustJSON(msg))
	}
}

func TestAnOpenEscalationIsTheNewestReport(t *testing.T) {
	t.Parallel()
	ledger := managerstore.TodoSupervisionRow{TodoID: "todo_1",
		Escalation: json.RawMessage(`{"kind":"blocked","text":"No deploy key","body":"No deploy key for prod.\nPlease add one.","at":"2026-12-10T12:09:00Z"}`)}
	reports := []managerstore.FeedRow{reportRow("todo_1", "feed_1", 5, "progress", "Built")}
	task := Project(Source{Todo: managerstore.TodoRow{ID: "todo_1"}, Ledger: ledger, Reports: reports}, at(40))
	if task.Status.State != a2awire.TaskStateInputRequired || len(task.History) != 2 {
		t.Fatalf("task = %s", mustJSON(task))
	}
	if m := task.Status.Message; *m.Parts[0].Text != "No deploy key for prod.\nPlease add one." || !strings.Contains(string(m.Metadata), `"kind":"blocked"`) {
		t.Fatalf("status message = %s", mustJSON(m))
	}
	closed := Project(Source{Todo: managerstore.TodoRow{ID: "todo_1", DoneAt: ptr(at(20))}, Ledger: ledger, Reports: reports}, at(40))
	if len(closed.History) != 1 || *closed.Status.Message.Parts[0].Text != "Built" {
		t.Fatalf("a closed to-do's leftover escalation: %s", mustJSON(closed))
	}
}

func TestArtifactsCarryEachCriterionsEvidenceAndTheVerdicts(t *testing.T) {
	t.Parallel()
	ledger := managerstore.TodoSupervisionRow{TodoID: "todo_1", DoneWhen: []string{"Tests pass", "Docs updated", "Deployed", "Changelog"},
		Criteria: []managerstore.TodoCriterion{
			{Criterion: "Deployed", State: "not_met", Evidence: "health check answers 502"},
			{Criterion: "Tests pass", State: "met", Evidence: "go test ./... ok", At: ptr(at(3)), By: "agent:box/s1"},
			{Criterion: "Docs updated", State: "pending"},
		},
		CriterionEvidence: []assistantwire.CriterionEvidence{
			{CriterionID: "Tests pass", SubjectFingerprint: "sha256:aa", VerifierID: "reviewer:rv_1", Policy: "cacheable", Result: "passed",
				VerifiedAt: at(0), TTL: 600, Proof: "ok 41 tests"},
			{CriterionID: "Changelog", SubjectFingerprint: "sha256:bb", VerifierID: "judge", Policy: "always", Result: "passed",
				VerifiedAt: at(0), TTL: 60},
			{CriterionID: "Gone criterion", VerifierID: "judge", Result: "passed"},
		},
		Reviews: reviewsJSON(t,
			map[string]any{"at": at(10), "verdict": "rework", "note": "Deploy failed", "round": 1, "rework_kind": "substantive_new",
				"checks": []map[string]any{{"criterion": "Deployed", "met": false, "evidence": "502"}}},
			map[string]any{"at": at(11), "note": "not a verdict"},
			map[string]any{"at": at(20), "verdict": "accepted", "by": "judge", "reviewer": "main"}),
	}
	task := Project(Source{Todo: managerstore.TodoRow{ID: "todo_1"}, Ledger: ledger}, at(5))
	var ids []string
	for _, a := range task.Artifacts {
		ids = append(ids, a.ArtifactID)
	}
	if strings.Join(ids, ",") != "criterion-1,criterion-3,criterion-4,review" {
		t.Fatalf("artifacts %v", ids)
	}
	tests, deployed, changelog, review := task.Artifacts[0], task.Artifacts[1], task.Artifacts[2], task.Artifacts[3]
	if tests.Name != "Tests pass" || len(tests.Parts) != 2 || *tests.Parts[0].Text != "go test ./... ok" ||
		string(tests.Metadata) != `{"at":"2026-12-10T12:03:00.000Z","by":"agent:box/s1","state":"met"}` {
		t.Fatalf("criterion 1 = %s", mustJSON(tests))
	}
	if string(tests.Parts[1].Data) != `{"verifier_id":"reviewer:rv_1","policy":"cacheable","result":"passed","subject_fingerprint":"sha256:aa","verified_at":"2026-12-10T12:00:00.000Z","ttl":600,"expired":false,"proof":"ok 41 tests"}` {
		t.Fatalf("criterion 1 verification = %s", tests.Parts[1].Data)
	}
	if deployed.Name != "Deployed" || len(deployed.Parts) != 1 || *deployed.Parts[0].Text != "health check answers 502" ||
		string(deployed.Metadata) != `{"state":"not_met"}` {
		t.Fatalf("criterion 3 = %s", mustJSON(deployed))
	}
	if changelog.Name != "Changelog" || len(changelog.Parts) != 1 || changelog.Parts[0].Kind() != a2awire.PartData ||
		!strings.Contains(string(changelog.Parts[0].Data), `"expired":true`) || string(changelog.Metadata) != `{"state":"pending"}` {
		t.Fatalf("criterion 4 (verified only, its verification expired) = %s", mustJSON(changelog))
	}
	if review.Name != "review" || len(review.Parts) != 2 || string(review.Metadata) != `{"verdict":"accepted"}` {
		t.Fatalf("review = %s", mustJSON(review))
	}
	if string(review.Parts[0].Data) != `{"verdict":"rework","at":"2026-12-10T12:10:00.000Z","round":1,"note":"Deploy failed","checks":[{"criterion":"Deployed","met":false,"evidence":"502"}]}` ||
		string(review.Parts[1].Data) != `{"verdict":"accepted","at":"2026-12-10T12:20:00.000Z","by":"judge","reviewer":"main"}` {
		t.Fatalf("review parts = %s / %s", review.Parts[0].Data, review.Parts[1].Data)
	}
	if bare := Project(Source{Todo: managerstore.TodoRow{ID: "todo_2"}, Ledger: managerstore.TodoSupervisionRow{TodoID: "todo_2", DoneWhen: []string{"Done"}}}, at(5)); len(bare.Artifacts) != 0 {
		t.Fatalf("a to-do with no evidence and no review has artifacts: %s", mustJSON(bare.Artifacts))
	}
}

func TestTheReviewArtifactKeepsTheNewestVerdicts(t *testing.T) {
	t.Parallel()
	var reviews []map[string]any
	for i := range maxReviews + 3 {
		reviews = append(reviews, map[string]any{"at": at(i), "verdict": "rework", "round": i + 1})
	}
	ledger := managerstore.TodoSupervisionRow{TodoID: "todo_1", Reviews: reviewsJSON(t, reviews...)}
	a := Project(Source{Todo: managerstore.TodoRow{ID: "todo_1"}, Ledger: ledger}, at(40)).Artifacts
	if len(a) != 1 || len(a[0].Parts) != maxReviews || string(a[0].Parts[0].Data) != `{"verdict":"rework","at":"2026-12-10T12:03:00.000Z","round":4}` {
		t.Fatalf("review artifact = %s", mustJSON(a))
	}
	ledger.Reviews = json.RawMessage(`{"not":"a list"}`)
	if a := Project(Source{Todo: managerstore.TodoRow{ID: "todo_1"}, Ledger: ledger}, at(40)).Artifacts; len(a) != 0 {
		t.Fatalf("unreadable reviews made %s", mustJSON(a))
	}
}

func TestTextsAreCleanedOfControlsAndClipped(t *testing.T) {
	t.Parallel()
	if got := clean(" a\x00b\u202ec\u200bd\r\ne\x7f\u0085f\tg\rh\ufeff\x1b "); got != "abcd\nef\tg\nh" {
		t.Fatalf("clean = %q", got)
	}
	if got := clean("bad \xff byte"); got != "bad \ufffd byte" {
		t.Fatalf("invalid UTF-8: %q", got)
	}
	long, longer := strings.Repeat("é", 3000), strings.Repeat("证", 5000)
	ledger := managerstore.TodoSupervisionRow{TodoID: "todo_1", DoneWhen: []string{"line one\nline two " + strings.Repeat("x", 600)},
		Criteria: []managerstore.TodoCriterion{{Criterion: "line one\nline two " + strings.Repeat("x", 600), State: "met", Evidence: longer}},
		Reviews:  reviewsJSON(t, map[string]any{"at": at(1), "verdict": "accepted\u202e", "note": long})}
	reports := []managerstore.FeedRow{reportRow("todo_1", "feed_1", 2, "progress\n", "\u202e"+long, longer)}
	task := Project(Source{Todo: managerstore.TodoRow{ID: "todo_1"}, Ledger: ledger, Reports: reports}, at(40))
	runes := func(s string) int { return utf8.RuneCountInString(s) }
	status := *task.Status.Message.Parts[0].Text
	if runes(status) != maxMessageRunes || !strings.HasSuffix(status, "…") || !strings.HasPrefix(status, "éé") {
		t.Fatalf("status message: %d runes, starts %q", runes(status), status[:8])
	}
	var evidence struct{ Evidence []string }
	if json.Unmarshal(task.History[0].Parts[1].Data, &evidence) != nil || runes(evidence.Evidence[0]) != maxEvidenceRunes {
		t.Fatalf("report evidence: %s", task.History[0].Parts[1].Data[:40])
	}
	if !strings.Contains(string(task.History[0].Metadata), `"kind":"progress"`) {
		t.Fatalf("report kind: %s", task.History[0].Metadata)
	}
	criterion := task.Artifacts[0]
	if runes(*criterion.Parts[0].Text) != maxEvidenceRunes || runes(criterion.Name) != maxNameRunes || strings.Contains(criterion.Name, "\n") ||
		!strings.HasPrefix(criterion.Name, "line one line two x") {
		t.Fatalf("criterion: evidence %d runes, name %d runes %q", runes(*criterion.Parts[0].Text), runes(criterion.Name), criterion.Name[:20])
	}
	var verdict reviewData
	if json.Unmarshal(task.Artifacts[1].Parts[0].Data, &verdict) != nil || verdict.Verdict != "accepted" || runes(verdict.Note) != maxMessageRunes {
		t.Fatalf("verdict %q, note %d runes", verdict.Verdict, runes(verdict.Note))
	}
	if got := name(strings.Repeat("t", 600)); runes(got) != maxNameRunes {
		t.Fatalf("title clipped to %d runes", runes(got))
	}
	if got := clip("exactly", 7); got != "exactly" {
		t.Fatalf("clip of a string that fits = %q", got)
	}
}

func TestTheTaskTravelsAsA2AJSON(t *testing.T) {
	t.Parallel()
	ledger := managerstore.TodoSupervisionRow{TodoID: "todo_1", DoneWhen: []string{"Tests pass"},
		Criteria: []managerstore.TodoCriterion{{Criterion: "Tests pass", State: "met", Evidence: "ok"}},
		Reviews:  reviewsJSON(t, map[string]any{"at": at(1), "verdict": "rework"}), State: "rework"}
	reports := []managerstore.FeedRow{reportRow("todo_1", "feed_1", 2, "question", "Which region?")}
	raw, err := json.Marshal(Project(Source{Todo: managerstore.TodoRow{ID: "todo_1"}, Ledger: ledger, Reports: reports}, at(40)))
	if err != nil {
		t.Fatal(err)
	}
	var task struct {
		ID        string `json:"id"`
		ContextID string `json:"contextId"`
		Status    struct {
			State   string `json:"state"`
			Message struct {
				MessageID string `json:"messageId"`
				Role      string `json:"role"`
				Parts     []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"message"`
			Timestamp string `json:"timestamp"`
		} `json:"status"`
		Artifacts []struct {
			ArtifactID string            `json:"artifactId"`
			Name       string            `json:"name"`
			Metadata   map[string]string `json:"metadata"`
		} `json:"artifacts"`
		History []struct {
			MessageID string            `json:"messageId"`
			TaskID    string            `json:"taskId"`
			Metadata  map[string]string `json:"metadata"`
		} `json:"history"`
	}
	if err := json.Unmarshal(raw, &task); err != nil {
		t.Fatal(err)
	}
	if task.ID != "todo:todo_1" || task.ContextID != "todo_1" || task.Status.State != "TASK_STATE_INPUT_REQUIRED" ||
		task.Status.Message.MessageID != "feed_1" || task.Status.Message.Role != "ROLE_AGENT" || task.Status.Message.Parts[0].Text != "Which region?" ||
		task.Status.Timestamp != "2026-12-10T12:02:00.000Z" {
		t.Fatalf("task = %s", raw)
	}
	if len(task.Artifacts) != 2 || task.Artifacts[0].ArtifactID != "criterion-1" || task.Artifacts[0].Metadata["state"] != "met" ||
		task.Artifacts[1].ArtifactID != "review" || len(task.History) != 1 || task.History[0].TaskID != "todo:todo_1" ||
		task.History[0].Metadata["kind"] != "question" {
		t.Fatalf("task = %s", raw)
	}
	for _, snake := range []string{"context_id", "message_id", "artifact_id", "task_id"} {
		if strings.Contains(string(raw), `"`+snake+`"`) {
			t.Fatalf("A2A field %s is not lowerCamelCase: %s", snake, raw)
		}
	}
}
