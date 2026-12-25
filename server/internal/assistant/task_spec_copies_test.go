package assistant

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/todoread"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// specCopiesFixture is a task handed out with agent_send: six criteria of about 200 characters, a 3,000-character
// instruction as its notes and about 3,000 characters of evidence (500 per criterion, in its ledger and its records).
type specCopiesFixture struct {
	s        *Service
	todo     Todo
	notes    string
	doneWhen []string
	proofs   []string
	receipt  string // agent_send's answer
}

func newSpecCopiesFixture(t *testing.T) specCopiesFixture {
	t.Helper()
	store := todoTestDB(t)
	s, f := newQuietServiceOn(t, store)
	f.setSessions("box", boxAgent("free0001"))
	ctx := t.Context()
	x := specCopiesFixture{s: s, notes: strings.Repeat("Instruction line for the release pipeline, with its rollback rules. ", 45)[:3000]}
	for i := range 6 {
		x.doneWhen = append(x.doneWhen, fmt.Sprintf("CRITERION_%d ", i+1)+strings.Repeat("the service answers health checks within the agreed limit ", 4)[:185])
		x.proofs = append(x.proofs, fmt.Sprintf("PROOF_%d ", i+1)+strings.Repeat("command output line ok ", 22)[:470]+fmt.Sprintf(" END_%d", i+1))
	}
	task, _ := json.Marshal(map[string]any{"title": "Release pipeline", "done_when": x.doneWhen})
	receipt, err := s.runTool(ctx, "server", "conv1", "agent_send", sendArgs("free0001", x.notes, string(task)))
	todo, ok := s.openTodoOfAgent("box", "free0001")
	if err != nil || !ok || todo.Supervision == nil {
		t.Fatalf("agent_send with a task: %q %v", receipt, err)
	}
	x.todo, x.receipt = todo, receipt
	now := time.Now().UTC()
	if _, _, err := s.updateSupervision(ctx, todo.ID, func(v *Supervision) bool {
		v.Criteria, v.CriterionEvidence = nil, nil
		for i, c := range v.DoneWhen {
			v.Criteria = append(v.Criteria, db.TodoCriterion{Criterion: c, State: "met", Evidence: x.proofs[i], At: &now, By: "agent:box/free0001"})
			v.CriterionEvidence = append(v.CriterionEvidence, assistantwire.CriterionEvidence{CriterionID: c, SubjectFingerprint: fmt.Sprintf("commit:%040d", i),
				VerifierID: "box/verifier", Policy: "cacheable", Result: "pass", VerifiedAt: now.Add(-time.Minute), TTL: 3600, Proof: x.proofs[i]})
		}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	return x
}

// The copies of one task's specification that reach the conversation that handed it out, measured on one fixture
// (before this change: agent_send 1665 B, todo_get 6728 B of text and 12432 B structured, task_review 1484 B): each
// receipt names the task (id, title, state) and counts its criteria instead of repeating them, and a default todo_get
// shows each criterion once, the notes as one line and each proof as a one-line conclusion.
func TestTaskSpecCopiesStayCompact(t *testing.T) {
	x := newSpecCopiesFixture(t)
	ctx := t.Context()
	for _, want := range []string{x.todo.ID + ` "Release pipeline" [open, task] (done_when: 6 criteria)`, "close it with task_review"} {
		if !strings.Contains(x.receipt, want) {
			t.Errorf("agent_send receipt lacks %q:\n%s", want, x.receipt)
		}
	}
	if strings.Contains(x.receipt, "CRITERION_") || len(x.receipt) > 600 {
		t.Errorf("agent_send receipt repeats done_when (%d B):\n%s", len(x.receipt), x.receipt)
	}

	read, err := x.s.toolTodoGetResult(ctx, "server", "conv1", mustJSON(map[string]any{"id": x.todo.ID}), true)
	if err != nil {
		t.Fatal(err)
	}
	text := read.Content[0].Text
	if !strings.Contains(text, "notes: (omitted, 3000 characters, spec_rev=") || strings.Contains(text, "Instruction line") {
		t.Errorf("default todo_get did not leave the notes out:\n%s", text)
	}
	for i, c := range x.doneWhen {
		if strings.Count(text, c) != 1 || strings.Contains(text, x.proofs[i]) || !strings.Contains(text, fmt.Sprintf("END_%d\n", i+1)) {
			t.Errorf("criterion %d is not shown once with a one-line conclusion:\n%s", i+1, text)
		}
	}
	if strings.Contains(text, " proof: ") || strings.Contains(string(read.StructuredContent), `"criterion_evidence":`) || len(text) > 4500 {
		t.Errorf("default todo_get repeats the evidence (text %d B, structured %d B):\n%s", len(text), len(read.StructuredContent), text)
	}
	whole, err := x.s.toolTodoGet(ctx, "server", "conv1", mustJSON(map[string]any{"id": x.todo.ID, "include_notes": true, "include_evidence": true}))
	if err != nil || !strings.Contains(whole, x.notes) || strings.Count(whole, x.proofs[0]) != 1 || !strings.Contains(whole, `"subject_fingerprint":"commit:`) {
		t.Errorf("include_notes and include_evidence did not return everything whole: %v\n%s", err, whole)
	}

	var evidence, verification []map[string]any
	for i, c := range x.doneWhen {
		evidence = append(evidence, map[string]any{"criterion": i + 1, "proof": fmt.Sprintf("checked %d", i+1)})
		verification = append(verification, map[string]any{"criterion_id": c, "subject_fingerprint": fmt.Sprintf("commit:%040d", i)})
	}
	accepted, err := runJSON(t, x.s, "conv1", "task_review", map[string]any{"todo_id": x.todo.ID, "accept": map[string]any{"evidence": evidence},
		"verification": verification})
	if err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("Task %s (%q) is accepted and closed.", x.todo.ID, "Release pipeline"); !strings.HasPrefix(accepted, want) ||
		!strings.Contains(accepted, " Against its brief: 6 of 6 met.") || strings.Contains(accepted, "CRITERION_") || len(accepted) > 450 {
		t.Errorf("task_review receipt (%d B), want %q and a tally without the criteria:\n%s", len(accepted), want, accepted)
	}
	t.Logf("MEASURE agent_send(task) receipt=%d bytes", len(x.receipt))
	t.Logf("MEASURE todo_get default text=%d bytes structured=%d bytes", len(text), len(read.StructuredContent))
	t.Logf("MEASURE task_review(accept) receipt=%d bytes", len(accepted))
	t.Logf("agent_send receipt:\n%s\n---todo_get:\n%s\n---task_review:\n%s", x.receipt, text, accepted)
}

// todo_get with include_reports=true reads the newest five reports of the to-do whole (each cut at
// todoread.ReportRunes), newest first with kind and time, from the store or from memory; a default read shows none.
func TestTodoGetIncludeReportsReadsTheNewestReportsWhole(t *testing.T) {
	for name, store := range map[string]func() Store{"memory": func() Store { return nil }, "store": func() Store { return todoTestDB(t) }} {
		t.Run(name, func(t *testing.T) {
			s, _, todo := newSupervisedServiceOn(t, store())
			ctx := t.Context()
			start := time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)
			long := "LONG_START " + strings.Repeat("报告内容", 1250) + " LONG_END"
			for i, kind := range []string{"progress", "progress", "blocked", "question", "progress", "done"} {
				body := reportBody{Kind: kind, Text: fmt.Sprintf("REPORT_%d ", i) + strings.Repeat("worked on the pipeline; ", 20)}
				if i == 4 {
					body.Text = long
				}
				if kind == "done" {
					body.Evidence = []string{"go test ./... ok"}
				}
				if _, err := s.appendFeedAt(ctx, "conv1", feedReport, todo.ID, body, start.Add(time.Duration(i)*time.Minute)); err != nil {
					t.Fatal(err)
				}
			}
			read := func(args map[string]any) (string, string) {
				t.Helper()
				args["id"] = todo.ID
				res, err := s.toolTodoGetResult(ctx, "server", "conv1", mustJSON(args), true)
				if err != nil {
					t.Fatal(err)
				}
				var structured struct {
					Version string `json:"state_version"`
				}
				_ = json.Unmarshal(res.StructuredContent, &structured)
				return res.Content[0].Text, structured.Version
			}
			plain, version := read(map[string]any{})
			if strings.Contains(plain, "REPORT_") || strings.Contains(plain, "\nreports") {
				t.Fatalf("a default read showed reports:\n%s", plain)
			}
			text, again := read(map[string]any{"include_reports": true, "state_version": version})
			if again != version {
				t.Fatalf("include_reports changed the state_version: %s != %s", again, version)
			}
			_, rest, ok := strings.Cut(text, "report_cursor: ")
			if !ok {
				t.Fatal("missing report cursor")
			}
			cursor, _, _ := strings.Cut(rest, "\n")
			if _, err := s.appendFeedAt(ctx, "conv1", feedReport, todo.ID, reportBody{Kind: "progress", Text: "arrival"}, start.Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
			if _, after := read(map[string]any{"state_version": version}); after == version {
				t.Fatal("new report did not refresh the state")
			}
			older, _ := read(map[string]any{"report_cursor": cursor})
			if !strings.Contains(older, "REPORT_0") || strings.Contains(older, "REPORT_1") {
				t.Fatal(older)
			}
			if _, err := s.toolTodoGetResult(ctx, "server", "other", mustJSON(map[string]any{"id": todo.ID, "report_cursor": cursor}), true); err == nil {
				t.Fatal("other reader continued page")
			}
			at := func(i int) int {
				return strings.Index(text, start.Add(time.Duration(i)*time.Minute).In(s.location(ctx)).Format(toolTimeLayout))
			}
			if !strings.Contains(text, "reports (newest first, at most 5") || strings.Contains(text, "REPORT_0") ||
				!(at(5) < at(4) && at(4) < at(3) && at(3) < at(1)) || at(1) < 0 || !strings.Contains(text, "- done at ") ||
				!strings.Contains(text, "- blocked at ") || !strings.Contains(text, "evidence:\n    go test ./... ok") {
				t.Fatalf("include_reports did not list the newest five, newest first, with kind and time:\n%s", text)
			}
			if !strings.Contains(text, strings.Repeat("worked on the pipeline; ", 20)[:200]) || !strings.Contains(text, "LONG_START") ||
				strings.Contains(text, "LONG_END") || !strings.Contains(text, textfmt.Clip(long, todoread.ReportRunes)) {
				t.Fatalf("the reports were not whole up to %d characters:\n%.2000s", todoread.ReportRunes, text)
			}
		})
	}
}

func TestFocusedTodoKeepsOriginalNumbersAndDoesNotShareVersions(t *testing.T) {
	s, _, task := newSupervisedServiceOn(t, todoTestDB(t))
	args := map[string]any{"id": task.ID, "brief": true, "criterion": 2}
	read := func(reader string) string {
		r, err := s.toolTodoGetResult(t.Context(), "server", reader, mustJSON(args), true)
		if err != nil {
			t.Fatal(err)
		}
		var got struct {
			Version string `json:"state_version"`
			Text    string
		}
		if json.Unmarshal(r.StructuredContent, &got) != nil || got.Version == "" || !strings.Contains(r.Content[0].Text, got.Text) {
			t.Fatal(r)
		}
		args["state_version"] = got.Version
		return r.Content[0].Text
	}
	if got := read("conv1"); !strings.Contains(got, "2. [") || strings.Contains(got, "1. [") {
		t.Fatal(got)
	}
	if !strings.Contains(read("conv1"), "unchanged: true") {
		t.Fatal("missing conditional result")
	}
	if strings.Contains(read("other"), "unchanged: true") {
		t.Fatal("cross-reader receipt")
	}
	args["criterion"] = 0
	if _, err := s.toolTodoGetResult(t.Context(), "server", "other", mustJSON(args), true); err == nil {
		t.Fatal("accepted zero")
	}
}
