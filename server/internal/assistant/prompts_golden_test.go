package assistant

// Golden tests for the prompts the assistant writes, compared byte for byte with
// testdata/prompts/<name>.golden. After changing a prompt on purpose, regenerate with
//
//	UPDATE_GOLDEN=1 go test ./internal/assistant -run Golden
//
// and read the diff before committing it. All inputs are placeholders.

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"
	"github.com/shannon0321/jarvis/server/internal/assistant/turnctx"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

func golden(t *testing.T, name, got string) {
	t.Helper()
	// A message of Persona's carries a fresh intent id each time (assistant/turnctx): kept as a placeholder.
	got = regexp.MustCompile(`"turn_id":"in_[0-9a-f]+"`).ReplaceAllString(got, `"turn_id":"in_…"`)
	path := filepath.Join("testdata", "prompts", name+".golden")
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := writeGolden(path, got); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%s: %v (UPDATE_GOLDEN=1 writes it)", name, err)
	}
	if got != string(want) {
		t.Errorf("%s differs from %s\n--- got ---\n%s\n--- want ---\n%s", name, path, got, want)
	}
}

// writeGolden does not let a narrowly selected partition's incomplete render erase a real fixture (#12482).
func writeGolden(path, got string) error {
	if got == "" {
		if old, err := os.ReadFile(path); err == nil && len(old) > 0 {
			return fmt.Errorf("%s: refusing to replace a nonempty golden with an empty render", path)
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(got), 0o644)
}

func TestGoldenUpdateKeepsARealFixtureOnAnIncompleteRender(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll(filepath.Join("testdata", "prompts"), 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("testdata", "prompts", "kept.golden")
	if err := os.WriteFile(path, []byte("real fixture"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("UPDATE_GOLDEN", "1")
	t.Run("incomplete render", func(t *testing.T) {
		if err := writeGolden(path, ""); err == nil {
			t.Fatal("an incomplete render was accepted")
		}
	})
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != "real fixture" {
		t.Fatalf("an incomplete render replaced the fixture: %q, %v", raw, err)
	}
	golden(t, "kept", "intentional replacement")
	raw, err = os.ReadFile(path)
	if err != nil || string(raw) != "intentional replacement" {
		t.Fatalf("an intentional update was not kept: %q, %v", raw, err)
	}
}

func TestGoldenRelay(t *testing.T) {
	golden(t, "relay", relayText(relayMsg{From: "b2e4d6f8-0000-4000-8000-000000000002", FromTitle: `1101 | 研究 | "示例"<主题>`,
		Tool: "conversation_send", Text: "示例消息：把结果整理一下", Hop: 2}))
}

func TestGoldenRelayQuote(t *testing.T) {
	q := relayRequest{BriefRequest: BriefRequest{
		Text: "示例原话：周五前把导出修好", At: time.Date(2026, 11, 17, 4, 52, 0, 0, time.UTC),
		Conversation: "b2e4d6f8-0000-4000-8000-000000000001", MessageID: "msg-1",
		Via: []string{"b2e4d6f8-0000-4000-8000-000000000001", "b2e4d6f8-0000-4000-8000-000000000003"},
	}}
	msg := relayMsg{From: q.Conversation, FromTitle: "Persona", Tool: "conversation_send", Text: "示例消息：这件交给你", Hop: 1, Quote: &q}
	golden(t, "relay.quote", relayText(msg))
}

func TestGoldenScheduleReport(t *testing.T) {
	for name, blocked := range map[string]bool{"question": false, "blocked": true} {
		golden(t, "schedule_report."+name, prompts.RenderScheduleReport(prompts.ScheduleReport{Blocked: blocked, Report: "示例问题：用哪个账号？\nlink://example-1"}))
	}
}

func TestGoldenTaskPrompt(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Shanghai") // passed in: the output doesn't depend on the machine's zone
	due := time.Date(2026, 10, 31, 1, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name      string
		task      schedule.Task
		late      time.Duration
		manual    bool
		kb        bool
		continued bool
	}{
		{"once_late", schedule.Task{Title: "看 CI", Prompt: "看看 CI 跑完没有", Repeat: schedule.RepeatOnce}, 25 * time.Minute, false, true, false},
		{"once_untitled", schedule.Task{Prompt: "提醒我喝水", Repeat: schedule.RepeatOnce}, time.Minute, false, true, false},
		{"interval_late", schedule.Task{Prompt: "巡检各台电脑上的 Agent，有卡住的告诉我", Repeat: schedule.RepeatInterval, EveryMinutes: 120}, 3 * time.Hour, false, false, false},
		{"interval_manual", schedule.Task{Title: "巡检", Prompt: "巡检", Repeat: schedule.RepeatInterval, EveryMinutes: 30}, 3 * time.Hour, true, true, false},
		{"daily_kb", schedule.Task{Title: "早报", Prompt: "给我今天的早报", Repeat: schedule.RepeatDaily}, 2 * time.Hour, false, true, false},
		{"daily_nokb", schedule.Task{Title: "早报", Prompt: "给我今天的早报", Repeat: schedule.RepeatDaily}, 0, false, false, false},
		// Later runs in the task's own conversation: no knowledge-base hint or "don't reschedule" again.
		{"daily_continued", schedule.Task{Title: "早报", Prompt: "给我今天的早报", Repeat: schedule.RepeatDaily}, 0, false, true, true},
		{"interval_continued_late", schedule.Task{Title: "巡检", Prompt: "巡检", Repeat: schedule.RepeatInterval, EveryMinutes: 30}, 3 * time.Hour, false, true, true},
		// A task that pushes only what the run sends (#2396): the run is told so above its prompt.
		{"interval_push_asked", schedule.Task{Title: "新邮件", Prompt: "看看邮箱有没有新邮件，有就告诉我", Repeat: schedule.RepeatInterval, EveryMinutes: 5, Push: schedule.PushAsked}, 0, false, false, false},
		{"daily_inbox_every", schedule.Task{Title: "早报", Prompt: "给我今天的早报", Repeat: schedule.RepeatDaily, Time: "09:00", Inbox: schedule.InboxEvery}, 0, false, false, false},
		{"daily_continued_push_asked", schedule.Task{Title: "日报", Prompt: "有要紧的事才告诉我", Repeat: schedule.RepeatDaily, Push: schedule.PushAsked}, 0, false, true, true},
	} {
		golden(t, "task_prompt."+c.name, schedule.TaskPrompt(c.task, due, due.Add(c.late), loc, c.manual, c.continued))
	}
}

func TestGoldenDefaultRoutines(t *testing.T) {
	for _, r := range schedule.DefaultRoutines("") {
		golden(t, "routine."+r.ID, r.Prompt)
	}
}

func TestGoldenInboxSpecialist(t *testing.T) {
	m := prompts.ExternalInboxMessage{Language: "en", ID: "run", ItemID: "item", Source: "http:demo", Title: "Checks", Content: "details", Instructions: "Inspect builds."}
	golden(t, "inbox_triage", prompts.RenderInboxTriage(m))
	golden(t, "inbox_escalation", prompts.RenderInboxEscalation(m))
}

func TestGoldenHooksSettingsDescription(t *testing.T) {
	golden(t, "settings_hooks", prompts.SettingsHooks())
}

// The facts a routine with facts is given, and the task prompt they sit in (above the routine's own prompt).
func TestGoldenBriefFacts(t *testing.T) {
	facts := prompts.RenderBriefFacts(prompts.BriefFacts{Card: true, Hours: 12, WaitingTotal: 2, DoneTotal: 3, FailedTotal: 3, AcceptTotal: 1,
		Waiting: []string{"1. 先发预发还是直接上线？ · 已等 1 小时 20 分 · 来自 Agent「登录修复」", "2. 需要你批准 · 已等 5 分钟 · 来自 Persona"},
		Done:    []string{"整理周报", "迁移旧日志", "补测试"},
		Failed: []prompts.BriefFailed{{Title: "修登录崩溃", Why: "machine offline"}, {Title: "巡检", Why: "API Error: 503", Run: true},
			{Title: "值守", Why: "Persona was down", Run: true, Skipped: true}},
		Accept:        []prompts.BriefAccept{{Line: "1. 请验收：改设置页 · 已等 2 小时 · 来自某个 Agent", Changed: "设置页多了一个开关"}},
		ProgressTotal: 2, Progress: []prompts.BriefProgress{{Title: "重构设置页", Stage: "develop"}, {Title: "整理文档"}}})
	golden(t, "routine_facts", facts)
	golden(t, "routine_facts.unknown", prompts.RenderBriefFacts(prompts.BriefFacts{Hours: 12, WaitingUnknown: true, AcceptTotal: 1,
		Accept: []prompts.BriefAccept{{Line: "1. 请验收：改设置页 · 已等 2 小时 · 来自某个 Agent"}}}))
	// Questions that can wait: only how many, whether or not a card lists the rest (never the rows).
	golden(t, "routine_facts.later", prompts.RenderBriefFacts(prompts.BriefFacts{Hours: 12, LaterTotal: 2}))
	loc, _ := time.LoadLocation("Asia/Shanghai")
	due := time.Date(2026, 10, 31, 1, 0, 0, 0, time.UTC)
	golden(t, "task_prompt.daily_facts", schedule.TaskPrompt(schedule.Task{Title: "早报", Prompt: prompts.RenderMorningRoutine(), Repeat: schedule.RepeatDaily, Facts: true, FactsText: facts},
		due, due, loc, false, false))
}

func TestGoldenLogicalSegmentHandoff(t *testing.T) {
	render := func(language string) string {
		return prompts.RenderSegmentHandoff(prompts.SegmentHandoff{Language: language, Summary: "Earlier work", Recent: []prompts.HandoffTurn{{Role: "user", Text: "Continue the same task"}}, Partial: true, Text: "Next message"})
	}
	english := render("en")
	if render("zh-Hans") != english {
		t.Fatal("the locale changed the segment handoff")
	}
	golden(t, "segment_handoff_en", english)
}

func TestGoldenLogicalSegmentSummary(t *testing.T) {
	english := prompts.RenderSegmentSummary("en")
	for _, language := range []string{"", "Chinese", "zh-Hans", "English"} {
		if prompts.RenderSegmentSummary(language) != english {
			t.Errorf("language %q changed the summary prompt", language)
		}
	}
	golden(t, "segment_summary_en", english)
}

// The owner's rules under their scopes, as a first message carries them and as a later change does.
func TestGoldenStandingRules(t *testing.T) {
	rule := func(name, scope string) prompts.StandingRule {
		return prompts.StandingRule{Rule: "Rule of " + name + ".", Name: name, Scope: scope}
	}
	golden(t, "standing_rules", prompts.RenderWorkingKnowledge(prompts.WorkingKnowledge{Rules: []prompts.StandingRule{
		rule("first", "global"), rule("second", "global"), rule("third", "dispatch"), rule("fourth", "repo:desk"),
	}}))
	golden(t, "standing_rules_change", prompts.RenderStandingRuleChanges(prompts.StandingRuleChanges{
		Added: []prompts.StandingRule{rule("fifth", "repo:desk")}, Changed: []prompts.StandingRule{rule("first", "dispatch")},
		Ended: []string{"second"},
	}))
}

// The line a main conversation's tool result carries while supervision reports wait for its turn to end.
func TestGoldenSupervisionWaiting(t *testing.T) {
	golden(t, "supervision_waiting", prompts.RenderSupervisionWaiting(prompts.SupervisionWaiting{Reports: []prompts.SupervisionWaitingReport{
		{ID: "todo_example1", Title: "Fix the login crash", Kind: "accepted"},
		{ID: "todo_example2", Title: "Update the release notes", Kind: "worker_stopped"},
		{ID: "todo_example3", Kind: "worker_input"},
		{ID: "todo_example4", Title: "Archive the logs", Kind: "task_stalled"},
	}}))
}

// Main's [Tasks Watch] line, as the context block a message carries: the oldest three stalled tasks and the rest counted.
func TestGoldenTasksWatch(t *testing.T) {
	line := turnctx.TasksWatch([]turnctx.WatchItem{
		{ID: "todo_example1", Words: "worker offline", For: "17m"},
		{ID: "todo_example2", Words: "supervisor idle, no check set", For: "3m"},
		{ID: "todo_example3", Words: "a wait overdue past its deadline by far, as the stall watch words it", For: "2d"},
		{ID: "todo_example4", Words: "worker interrupted", For: "1m"},
	})
	golden(t, "tasks_watch", turnctx.WithTasksWatch("What is the status?", line))
}

func TestGoldenTaskNext(t *testing.T) {
	golden(t, "task_next", prompts.RenderTaskNext(prompts.TaskNext{Todo: "todo_example2", Last: "todo_example1", Since: "12-28 11:36", Cwd: "/code/app"})+
		"\n\n----\n\n"+prompts.RenderTaskNext(prompts.TaskNext{Todo: "todo_example2"})+
		"\n\n----\n\n"+prompts.RenderTaskSuccessor(prompts.TaskSuccessor{Follows: "todo_example1", FollowsTitle: "Remove the noisy alarm", FollowsAgent: "session-example", Text: "Is it quiet?"})+
		"\n\n----\n\n"+prompts.RenderTaskSuccessor(prompts.TaskSuccessor{Earlier: "todo_example1", Title: "Remove the noisy alarm", Criteria: []string{"It is quiet"}, PreviousID: "session-example", LastReply: "The rule is gone.", Text: "Is it quiet?"})+
		"\n\n----\n\n"+prompts.RenderTaskSuccessor(prompts.TaskSuccessor{Todo: "todo_example1", Title: "Remove the noisy alarm", Previous: "Alarm cleaner", PreviousID: "session-example", LastReply: "The rule is gone.", Text: "Finish it."})+
		"\n\n----\n\n"+prompts.RenderTaskSuccessor(prompts.TaskSuccessor{Todo: "todo_example1", Title: "Remove the noisy alarm", Previous: "Alarm lead", PreviousID: "session-example", Lead: true, Text: "Go on."}))
}

// task_plan's hint on new standalone to-dos that may belong to an open parent.
func TestGoldenPlanParents(t *testing.T) {
	golden(t, "plan_parents", prompts.RenderPlanParents([]prompts.PlanParent{
		{Task: "todo_example1", ID: "todo_example_parent", Title: "Rework the export service", Open: 4},
		{Task: "todo_example2", ID: "todo_example_other", Title: "Release the export service", Open: 1},
	}))
}

func TestGoldenFreshHandoff(t *testing.T) {
	golden(t, "rollover_request", prompts.RenderSessionRolloverRequest("example", "zh-Hans"))
	golden(t, "rollover_resume", prompts.RenderSessionRolloverResume())
	golden(t, "rollover_handoff", prompts.RenderSessionRolloverHandoff(prompts.SessionRolloverHandoff{RolloverID: "example", PreviousSessionID: "main", RolloverAt: "2026-12-15T10:05:00Z", WatermarkSeq: 42, Brief: prompts.SessionRolloverBrief{Notes: "Verify again."}, Recent: []string{"Assistant: Verified once."}, Records: prompts.CompactRecovery{
		State: []prompts.RecoveryEntry{prompts.RecoveryTodoEntry(prompts.RecoveryTodo{ID: "todo_example", Title: "Fix the retry queue", Stage: "develop", OwnerWait: true, DoneWhen: []string{"Tests pass"}, Agents: []string{"box/example (worker, idle)"}}),
			{Source: "followup/example", Text: "daily · Nightly check"}},
		Rules: []prompts.RecoveryEntry{{Source: "rule", Text: "Keep data private."}}, Decisions: []prompts.RecoveryEntry{
			{DecisionTask: "todo_example", Source: "decision/d1", Text: "Use staging."},
			{DecisionTask: "todo_example", Source: "decision/d2", Text: "Keep the old route."},
		}, FoldedDecisions: 2, Knowledge: []prompts.RecoveryEntry{{Source: "runbook:verify", Text: "Check staging"}}, Pins: []prompts.RecoveryEntry{{Source: "item", Text: "Read only."}},
		Images: []prompts.RecoveryEntry{{Source: "item", Text: "image/png 30x20"}}}.Within(4096).Sections()}))
}
