package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// reportingTask is a supervised task of conversation conv1 whose agent is box/s1abcdef.
func reportingTask(t *testing.T, s *Service) Todo {
	t.Helper()
	ctx := context.Background()
	todo, err := s.createTodo(ctx, "Migrate the database", "x", "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	s.superviseTodo(ctx, todo.ID, "conv1", []string{"migration done"}, 0)
	if err := s.linkTodoAgent(ctx, todo.ID, "box", "s1abcdef", "Migrate the database", "/code/app", "claude"); err != nil {
		t.Fatal(err)
	}
	return todo
}

func reportAs(t *testing.T, s *Service, args string) string {
	t.Helper()
	res := s.agentTool(context.Background(), "box", "s1abcdef", "report_to_supervisor", json.RawMessage(args))
	if res.IsError {
		t.Fatalf("report %s: %+v", args, res)
	}
	return res.Content[0].Text
}

func progressOf(t *testing.T, s *Service, id string) TaskProgress {
	t.Helper()
	v := todoNow(s, id).Supervision
	if v == nil || v.Progress == nil {
		t.Fatalf("no progress: %+v", v)
	}
	return *v.Progress
}

// A report's one-line summary is derived deterministically from its text with zero model calls.
func TestReportLineIsWrittenSynchronously(t *testing.T) {
	s, f := newQuietService(t)
	todo := reportingTask(t, s)
	long := "Ran the **migration** script on staging:\n\n- 41 tables moved\n- `orders` needs a backfill\n\n" +
		strings.Repeat("Details of the run. ", 12) + "TAIL-MARKER"
	raw, _ := json.Marshal(map[string]any{"kind": "progress", "text": long})
	if res := reportAs(t, s, string(raw)); !strings.Contains(res, "Noted for your supervisor") {
		t.Fatalf("answer: %s", res)
	}
	p := progressOf(t, s, todo.ID)
	if p.Line == "" || strings.Contains(p.Line, "**") {
		t.Fatalf("line %q", p.Line)
	}
	if p.Text != clip(oneLine(long), 200) || p.Detail != long {
		t.Fatalf("progress: %+v", p)
	}
	f.mu.Lock()
	asked := len(f.reportLineAsked)
	f.mu.Unlock()
	if asked != 0 {
		t.Fatalf("expected zero model calls, got %d", asked)
	}
	b, _ := json.Marshal(formatTodo(todoNow(s, todo.ID)))
	if !strings.Contains(string(b), `"line":`) || !strings.Contains(string(b), `"detail":"Ran the **migration**`) {
		t.Fatalf("the apps do not get it: %s", b)
	}
	if strings.Contains(feedKinds(s, "conv1"), "report") {
		t.Fatalf("a progress report is in the feed: %s", feedKinds(s, "conv1"))
	}

	reportAs(t, s, `{"kind":"blocked","text":"Blocked: the backfill needs a maintenance window."}`)
	if p := progressOf(t, s, todo.ID); p.Detail != "" || p.Text != "Blocked: the backfill needs a maintenance window." || p.Line == "" {
		t.Fatalf("short report: %+v", p)
	}
}

func TestCleanReportLine(t *testing.T) {
	for in, want := range map[string]string{
		"迁移完成，在补测试。":                 "迁移完成，在补测试",
		"\n  \"Tables copied.\"  \n": "Tables copied",
		"**Waiting on CI**":          "Waiting on CI",
		"「」":                         "",
		strings.Repeat("长", 70):      strings.Repeat("长", 60) + "…",
	} {
		if got := cleanReportLine(in, 30); got != want {
			t.Errorf("cleanReportLine(%q) = %q, want %q", in, got, want)
		}
	}
}
