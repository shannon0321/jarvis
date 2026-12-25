package supervision

import (
	"strings"
	"testing"
	"time"
)

func TestOnlyAQuestionOrABlockerEscalates(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 10, 11, 0, 0, 0, time.FixedZone("x", 3600))
	if e := Escalate("progress", "halfway", "box/leader", at); e != nil {
		t.Fatalf("progress escalated: %+v", e)
	}
	e := Escalate("blocked", "  the deploy\nkey is missing  "+strings.Repeat("x", 4100), "box/leader", at)
	if e == nil || e.Kind != "blocked" || !strings.HasPrefix(e.Text, "the deploy key is missing x") ||
		len([]rune(e.Text)) != EscalationTextMost+1 || !e.At.Equal(at) || e.At.Location() != time.UTC {
		t.Fatalf("escalation = %+v", e)
	}
	back := ReadEscalation(e.Record())
	if back == nil || back.Body != e.Body || back.From != "box/leader" || !strings.Contains(back.ToolLine("todo1", back.From), "the deploy\nkey is missing") {
		t.Fatalf("stored escalation lost the report body or its source: %+v", back)
	}
}

func TestAPersonaLinkIsOnTheOwnWebOnly(t *testing.T) {
	t.Parallel()
	web := "https://hub.example.com/"
	for source, want := range map[string]bool{
		"https://hub.example.com":               true,
		"https://HUB.example.com/persona/conv1": true,
		"https://hub.example.com/#/todos":       true,
		"https://hub.example.com.evil.test/x":   false,
		"https://github.com/example/app/pull/1": false,
	} {
		if got := PersonaLink(source, web); got != want {
			t.Errorf("PersonaLink(%q) = %v, want %v", source, got, want)
		}
	}
	if PersonaLink("https://hub.example.com/x", "") {
		t.Error("a link counted as Persona's with no public address")
	}
}

func TestAWaitOnMainOrTheOwnerIsRefusedWithWhatToDo(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		question string
		why      string
	}{{"", "its source is a Persona page"}, {"todo_root", "your open question to Main or the owner; see open_question in todo_get todo_root"}} {
		msg := WaitRefused("todo_1", tc.question, true).Error()
		for _, want := range []string{"task todo_1", tc.why, "not an outside wait", "arrives as a message", "native question tool", "a PR, CI, a third party or a date"} {
			if !strings.Contains(msg, want) {
				t.Errorf("the supervisor's refusal %q lacks %q", msg, want)
			}
		}
	}
	// Main, or any conversation above, is the one to answer: it is told how, never to stop and wait for an answer.
	for _, tc := range []struct {
		question string
		want     []string
	}{
		{"", []string{"its source is a Persona page", "act on that page yourself, or ask the owner"}},
		{"todo_root", []string{"its supervisor Agent's open question; see open_question in todo_get todo_root", "answer it with agent_send to the supervisor"}},
	} {
		msg := WaitRefused("todo_1", tc.question, false).Error()
		for _, want := range append(tc.want, "task todo_1", "not an outside wait", "a PR, CI, a third party or a date") {
			if !strings.Contains(msg, want) {
				t.Errorf("Main's refusal %q lacks %q", msg, want)
			}
		}
		if strings.Contains(msg, "your open question") || strings.Contains(msg, "stop now") {
			t.Errorf("Main's refusal addresses the supervisor: %q", msg)
		}
	}
}

// While a closeout awaits Main, a question from the supervisor that submitted it is refused with what to do instead;
// another kind of report, a question from anyone else, or one while nothing awaits Main passes.
func TestOnlyTheCloseoutSupervisorsQuestionIsFencedWhileMainDecides(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	closeout := &TaskReview{At: at, Verdict: MainCloseout, Reviewer: "box/s1"}
	question := Escalate("question", "Please do the final review", "box/s1", at)
	err := FenceQuestion("todo_1", question, true, closeout)
	if err == nil {
		t.Fatal("the closeout supervisor's question was admitted while Main decides")
	}
	for _, want := range []string{"question is refused", "task todo_1 awaits Main's closeout", "would block that acceptance",
		"report_to_supervisor kind progress", "submit again", "native question tool"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal %q lacks %q", err, want)
		}
	}
	for name, tc := range map[string]struct {
		e        *Escalation
		awaiting bool
		closeout *TaskReview
	}{
		"blocked report":     {Escalate("blocked", "The key is missing", "box/s1", at), true, closeout},
		"progress":           {Escalate("progress", "Halfway", "box/s1", at), true, closeout},
		"another supervisor": {Escalate("question", "Which region?", "box/s2", at), true, closeout},
		"not awaiting Main":  {question, false, closeout},
		"no review":          {question, true, nil},
	} {
		if err := FenceQuestion("todo_1", tc.e, tc.awaiting, tc.closeout); err != nil {
			t.Errorf("%s was fenced: %v", name, err)
		}
	}
}
