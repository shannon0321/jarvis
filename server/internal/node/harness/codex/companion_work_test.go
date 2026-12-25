package codex

import (
	"encoding/json"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// threadFixture feeds one thread the app-server's notifications of its turns and items.
func threadFixture(t *testing.T, dialect string) (s *companionSession, turn func(method, id string), item func(method, turn, raw string)) {
	t.Helper()
	r := NewRuntime(Config{Clock: clockFixture{}, Dialect: dialect})
	s = r.newSession(Profile{Name: "fixture"}, "/work")
	p := &companion{r: r}
	turn = func(method, id string) {
		p.notificationLocked(s, method, nativeEvent{Turn: nativeTurn{ID: id}})
	}
	item = func(method, turn, raw string) {
		var it nativeItem
		if err := json.Unmarshal([]byte(raw), &it); err != nil {
			t.Fatal(err)
		}
		if reason := p.notificationLocked(s, method, nativeEvent{TurnID: turn, Item: it}); reason != "" {
			t.Fatalf("%s %s: %s", method, raw, reason)
		}
	}
	return s, turn, item
}

// A row says what its turn's latest tool call does, and the turn is at a tool until the last of the calls that run
// side by side ends; a sleep is one.
func TestARowSaysWhatItsToolDoes(t *testing.T) {
	t.Parallel()
	for _, dialect := range []string{"codex"} {
		t.Run(dialect, func(t *testing.T) {
			t.Parallel()
			s, turn, item := threadFixture(t, dialect)
			want := func(what, phase, doing string) {
				t.Helper()
				got := ""
				if s.row.Facets != nil {
					got = s.row.Facets.TurnPhase
				}
				if got != phase || s.row.Activity != doing || (s.row.ActivityAt != nil) != (doing != "") {
					t.Fatalf("%s: phase %q, activity %q (at %v); want %q, %q", what, got, s.row.Activity, s.row.ActivityAt, phase, doing)
				}
			}
			turn("turn/started", "t1")
			want("as the turn starts", proto.TurnPhaseThinking, "")
			item("item/started", "t1", `{"id":"test","type":"commandExecution","command":"/bin/bash -lc 'go test ./...'"}`)
			want("the tests run", proto.TurnPhaseExecuting, "在跑测试")
			item("item/started", "t1", `{"id":"search","type":"commandExecution","command":"rg TODO"}`)
			want("a search beside them", proto.TurnPhaseExecuting, "在搜代码")
			item("item/completed", "t1", `{"id":"search","type":"commandExecution","command":"rg TODO","status":"completed","exitCode":0}`)
			want("the tests still run", proto.TurnPhaseExecuting, "在跑测试")
			item("item/completed", "t1", `{"id":"test","type":"commandExecution","status":"completed","exitCode":0}`)
			want("all over, the last one said", proto.TurnPhaseThinking, "在跑测试")
			item("item/started", "t1", `{"id":"nap","type":"sleep","durationMs":30000}`)
			want("a sleep", proto.TurnPhaseExecuting, "在等待")
			item("item/completed", "t1", `{"id":"nap","type":"sleep","durationMs":30000}`)
			want("the sleep over", proto.TurnPhaseThinking, "在等待")
			item("item/started", "t1", `{"id":"edit","type":"fileChange"}`)
			want("an edit", proto.TurnPhaseExecuting, "在改")
			item("item/completed", "t1", `{"id":"edit","type":"fileChange","status":"completed"}`)
			item("item/started", "t1", `{"id":"answer","type":"agentMessage","text":""}`)
			want("it writes", proto.TurnPhaseResponding, "")
			item("item/started", "t1", `{"id":"last","type":"commandExecution","command":"git status"}`)
			turn("turn/completed", "t1")
			want("the turn over", "", "")
		})
	}
}

// A compatible app-server wakes an idle thread with a task's report: that turn is nobody's message, until one comes into it.
func TestATaskReportThatStartsATurnMarksIt(t *testing.T) {
	t.Parallel()
	s, turn, item := threadFixture(t, "codex")
	const report = `{"id":"report","type":"taskNotification","taskNotification":{"id":"job","status":"completed","summary":"Build exited"}}`
	want := func(what string, woke bool) {
		t.Helper()
		if s.row.WokeByTask != woke {
			t.Fatalf("%s: woke_by_task %v, want %v", what, s.row.WokeByTask, woke)
		}
	}
	turn("turn/started", "t1")
	want("as the turn starts", false)
	item("item/completed", "t1", report)
	want("begun by the report", true)
	item("item/started", "t1", `{"id":"m1","type":"userMessage"}`)
	want("a message came in", false)
	turn("turn/completed", "t1")

	turn("turn/started", "t2")
	item("item/started", "t2", `{"id":"m2","type":"userMessage"}`)
	item("item/completed", "t2", report)
	want("a report during a message's turn", false)
	turn("turn/completed", "t2")

	turn("turn/started", "t3")
	item("item/completed", "t3", report)
	turn("turn/completed", "t3")
	want("the latest turn was the report's", true)
	turn("turn/started", "t4")
	want("the next turn", false)
}

func TestCompanionSubagentSetsStartedAtAndToolLineExtractsDetails(t *testing.T) {
	t.Parallel()
	for _, dialect := range []string{"codex"} {
		t.Run(dialect, func(t *testing.T) {
			t.Parallel()
			r := NewRuntime(Config{Clock: clockFixture{}, Dialect: dialect})
			parent := r.newSession(Profile{Name: dialect}, "/work")
			parent.row.SourceThreadID = "parent-thread"
			p := &companion{r: r, primary: parent, threads: map[string]*companionSession{"parent-thread": parent}}

			p.childLocked(parent, "child-thread", "Reviewer", "explorer", "gpt-5", "running", "", "t1")
			child := p.threads["child-thread"]
			if child == nil {
				t.Fatal("child session was not created")
			}
			wantAt := clockFixture{}.Now().UTC()
			if !child.row.StartedAt().Equal(wantAt) {
				t.Fatalf("child StartedAt = %v, want %v", child.row.StartedAt(), wantAt)
			}
			if len(parent.row.Subagents) != 1 || !parent.row.Subagents[0].StartedAt.Equal(wantAt) {
				t.Fatalf("parent subagents = %+v", parent.row.Subagents)
			}

			cases := []struct {
				name, raw, want string
			}{
				{"fileChange changes path", `{"id":"fc1","type":"fileChange","changes":[{"path":"/work/app/handler.go"}]}`, "在改 handler.go"},
				{"fileChange top-level path", `{"id":"fc2","type":"fileChange","path":"/work/app/config.go"}`, "在改 config.go"},
				{"webSearch query", `{"id":"ws1","type":"webSearch","query":"golang synctest"}`, "在搜网页 golang synctest"},
				{"webSearch action queries", `{"id":"ws2","type":"webSearch","action":{"type":"search","queries":["sqlite wal mode"]}}`, "在搜网页 sqlite wal mode"},
				{"collab description", `{"id":"c1","type":"collabAgentToolCall","tool":"spawn_agent","agentNickname":"Reviewer","description":"Audit diff"}`, "在派子任务 Audit diff"},
				{"collab nickname", `{"id":"c2","type":"collabAgentToolCall","tool":"spawn_agent","agentNickname":"Reviewer"}`, "在派子任务 Reviewer"},
				{"collab prompt", `{"id":"c3","type":"collabAgentToolCall","tool":"spawn_agent","prompt":"Inspect auth flow"}`, "在派子任务 Inspect auth flow"},
				{"collab wait", `{"id":"c4","type":"collabAgentToolCall","tool":"wait"}`, "在等待"},
			}
			for _, tc := range cases {
				var it nativeItem
				if err := json.Unmarshal([]byte(tc.raw), &it); err != nil {
					t.Fatalf("%s: unmarshal: %v", tc.name, err)
				}
				if got := toolLine(it); got != tc.want {
					t.Errorf("%s: toolLine = %q, want %q", tc.name, got, tc.want)
				}
			}
		})
	}
}
