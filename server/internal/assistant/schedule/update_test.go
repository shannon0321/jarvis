package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule/schedcron"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// The owner's zone and a Thursday morning there (10:05).
var (
	updateZone = time.FixedZone("UTC+8", 8*60*60)
	updateNow  = time.Date(2026, 12, 17, 10, 5, 0, 0, updateZone)
)

type updateStore struct{ puts atomic.Int32 }

func (*updateStore) Setting(context.Context, string, any) (bool, error) { return false, nil }
func (s *updateStore) PutSetting(context.Context, string, any) error    { s.puts.Add(1); return nil }

// updateConversations: conv-health is a conversation of the health track, every other one the assistant's own.
type updateConversations struct{ Conversations }

func (updateConversations) Main(context.Context) (string, bool) { return "conv-main", true }
func (updateConversations) SelfSpace(_ context.Context, session string) (string, bool) {
	if session == "conv-health" {
		return "health", true
	}
	return "", true
}

// updateConfiguration is the execution configuration of tasks that run in Assistant conversations on Main chat's
// model; an unexpected call panics on the nil interface.
type updateConfiguration struct {
	Configuration
	prepared atomic.Int32
}

func (*updateConfiguration) ValidateScheduleTodo(context.Context, string, *string) error { return nil }
func (c *updateConfiguration) PrepareEdit(context.Context, Task, *Task, map[string]json.RawMessage, bool) (ModelEdit, error) {
	c.prepared.Add(1)
	return ModelEdit{}, nil
}
func (*updateConfiguration) ModelRevision(context.Context, string) (int64, error) { return 0, nil }
func (*updateConfiguration) LockModels()                                          {}
func (*updateConfiguration) UnlockModels()                                        {}
func (*updateConfiguration) SameAgentTarget(a, b *assistantwire.AgentTarget) bool {
	return reflect.DeepEqual(a, b)
}
func (*updateConfiguration) DescribeAgentTarget(context.Context, Task) string { return "" }

type updateFixture struct {
	*Domain
	store  *updateStore
	config *updateConfiguration
}

func newUpdateFixture(t *testing.T, tasks ...Task) updateFixture {
	t.Helper()
	f := updateFixture{store: &updateStore{}, config: &updateConfiguration{}}
	f.Domain = New(Dependencies{Store: func() Store { return f.store }, Clock: fixedClock{at: updateNow},
		Conversations: updateConversations{}, Configuration: f.config, Notifications: quietNotifications{},
		Location: func(context.Context) *time.Location { return updateZone }, Language: func(context.Context) i18n.Lang { return i18n.En },
		Logf: t.Logf})
	f.state.loaded = true
	f.state.tasks = tasks
	return f
}

func (f updateFixture) update(t *testing.T, args string) (string, error) {
	t.Helper()
	return f.ToolScheduleUpdate(t.Context(), "server", "conv-main", json.RawMessage(args))
}

func (f updateFixture) task(t *testing.T, id string) Task {
	t.Helper()
	task, ok := f.ScheduledTask(t.Context(), id)
	if !ok {
		t.Fatalf("no task %s", id)
	}
	return task
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("..", "testdata", "prompts", name+".golden")
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%s: %v (UPDATE_GOLDEN=1 writes it)", name, err)
	}
	if got != string(want) {
		t.Fatalf("%s\n--- got ---\n%s\n--- want ---\n%s", name, got, want)
	}
}

// isMessage: err is the person-readable message key, as the app would show it.
func isMessage(err error, key string) bool {
	m, ok := errors.AsType[*i18n.Message](err)
	return ok && m.Key == key
}

func stamps(times ...time.Time) []string {
	out := make([]string, len(times))
	for i, at := range times {
		out[i] = at.In(updateZone).Format("01-02 15:04 Mon")
	}
	return out
}

func wantNextRuns(t *testing.T, reply string, runs []string) {
	t.Helper()
	if want := "Next runs (UTC+8): " + strings.Join(runs, ", ") + "."; !strings.Contains(reply, want) {
		t.Fatalf("reply does not list the next runs %q:\n%s", want, reply)
	}
}

func TestScheduleUpdateRetimesARepeat(t *testing.T) {
	t.Parallel()
	f := newUpdateFixture(t, Task{ID: "fu_ab12", Title: "Queue patrol", Prompt: "Check the build queue", Repeat: RepeatInterval,
		EveryMinutes: 30, At: updateNow.Add(10 * time.Minute).UTC(), Enabled: true, CreatedBy: "assistant"})
	out, err := f.update(t, `{"id":"fu_ab12","every":"2h"}`)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "schedule_update.every", out)
	got := f.task(t, "fu_ab12")
	if got.Repeat != RepeatInterval || got.EveryMinutes != 120 || !got.At.Equal(updateNow.Add(2*time.Hour)) || got.Title != "Queue patrol" {
		t.Fatalf("saved %+v", got)
	}
	first := updateNow.Add(2 * time.Hour)
	wantNextRuns(t, out, stamps(first, first.Add(2*time.Hour), first.Add(4*time.Hour), first.Add(6*time.Hour), first.Add(8*time.Hour)))

	// With every, at is the next run, even beyond one interval from now.
	out, err = f.update(t, `{"id":"fu_ab12","every":"2h","at":"2026-12-18T09:00:00+08:00"}`)
	if err != nil {
		t.Fatal(err)
	}
	next := time.Date(2026, 12, 18, 9, 0, 0, 0, updateZone)
	if got = f.task(t, "fu_ab12"); !got.At.Equal(next) || !got.ArmedAt.Equal(updateNow) || got.EveryMinutes != 120 {
		t.Fatalf("saved %+v", got)
	}
	wantNextRuns(t, out, stamps(next, next.Add(2*time.Hour), next.Add(4*time.Hour), next.Add(6*time.Hour), next.Add(8*time.Hour)))
	if !strings.Contains(out, "- schedule: every 2 hours, next 12-17 12:05 Thu → every 2 hours, next 12-18 09:00 Fri") {
		t.Fatalf("the moved next run is not shown before → after:\n%s", out)
	}
}

func TestScheduleUpdateRetimesACronRoutine(t *testing.T) {
	t.Parallel()
	f := newUpdateFixture(t, Task{ID: "task_cd34", Title: "Morning brief", Prompt: "Summarize the overnight mail", Repeat: RepeatCron,
		Cron: "0 9 * * *", Enabled: true, Until: time.Date(2027, 1, 31, 0, 0, 0, 0, time.UTC)})
	out, err := f.update(t, `{"id":"task_cd34","cron":"30 8 * * 1-5","until":null}`)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "schedule_update.cron", out)
	got := f.task(t, "task_cd34")
	if got.Repeat != RepeatCron || got.Cron != "30 8 * * 1-5" || !got.Until.IsZero() || got.ArmedAt.IsZero() || got.Prompt != "Summarize the overnight mail" {
		t.Fatalf("saved %+v", got)
	}
	rule, err := schedcron.Parse("30 8 * * 1-5")
	if err != nil {
		t.Fatal(err)
	}
	wantNextRuns(t, out, stamps(rule.NextRuns(updateNow, updateZone, CronRuns)...))
	if f.store.puts.Load() != 1 || f.config.prepared.Load() != 1 {
		t.Fatalf("saved %d times through %d prepared edits, want once", f.store.puts.Load(), f.config.prepared.Load())
	}
}

func TestScheduleUpdateChangesOnlyTheTitleAndPrompt(t *testing.T) {
	t.Parallel()
	saved := Task{ID: "task_cd34", Title: "Morning brief", Prompt: "Summarize the overnight mail", Repeat: RepeatCron, Cron: "0 9 * * *",
		Enabled: true, SessionID: "conv-7f3a9c", Push: PushEvery}
	f := newUpdateFixture(t, saved)
	out, err := f.update(t, `{"id":"task_cd34","title":"Evening brief","prompt":"Summarize the day's mail and open reviews"}`)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "schedule_update.title_prompt", out)
	got := f.task(t, "task_cd34")
	want := saved
	want.Title, want.Prompt = "Evening brief", "Summarize the day's mail and open reviews"
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("saved %+v\nwant  %+v", got, want)
	}
	if strings.Contains(out, "schedule:") || strings.Contains(out, "new_conversation") {
		t.Fatalf("unchanged fields reported as changed:\n%s", out)
	}
}

func TestScheduleUpdateRefusesBadValuesAndSavesNothing(t *testing.T) {
	t.Parallel()
	saved := Task{ID: "task_cd34", Title: "Morning brief", Prompt: "Summarize the overnight mail", Repeat: RepeatCron, Cron: "0 9 * * *", Enabled: true}
	f := newUpdateFixture(t, saved)
	for args, says := range map[string]string{
		`{"id":"task_cd34","cron":"61 9 * * *"}`:              `"61"`,
		`{"id":"task_cd34","cron":"0 9 * * *","every":"1h"}`:  "cron replaces at and every",
		`{"id":"task_cd34","every":"1m"}`:                     "5m to 7d",
		`{"id":"task_cd34","at":"2026-12-16T09:00:00+08:00"}`: "in the past",
		`{"id":"task_cd34","prompt":"  "}`:                    "prompt cannot be empty",
		`{"id":"task_cd34","push":"never"}`:                   "push",
		`{"id":"task_cd34","repeat":"daily"}`:                 `unknown field "repeat"`,
		`{"id":"task_cd34"}`:                                  "nothing to change",
		`{"id":"task_cd34","new_conversation":false}`:         "do not go back",
	} {
		if _, err := f.update(t, args); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%s: %v, want a refusal saying %q", args, err, says)
		}
	}
	// The app's own checks refuse inside the shared edit, before anything is saved.
	if _, err := f.update(t, `{"id":"task_cd34","title":"Renamed","until":"2026-12-16T09:00:00+08:00"}`); !isMessage(err, "assistant-schedule.until_passed") {
		t.Errorf("a past end time: %v", err)
	}
	if got := f.task(t, "task_cd34"); !reflect.DeepEqual(got, saved) || f.store.puts.Load() != 0 || f.config.prepared.Load() != 0 {
		t.Fatalf("a refused update saved %+v (%d writes, %d prepared edits)", got, f.store.puts.Load(), f.config.prepared.Load())
	}
}

func TestScheduleUpdateKnowsOnlyTheConversationsOwnTasks(t *testing.T) {
	t.Parallel()
	f := newUpdateFixture(t, Task{ID: "task_ef56", Title: "Sleep summary", Prompt: "Summarize last night's sleep", Repeat: RepeatCron,
		Cron: "0 8 * * *", Enabled: true, Space: "health"})
	for _, id := range []string{"task_none", "task_ef56"} { // unknown, and another track's
		if _, err := f.update(t, `{"id":"`+id+`","title":"Renamed"}`); err == nil || !strings.Contains(err.Error(), `no task "`+id+`"`) {
			t.Errorf("%s: %v", id, err)
		}
	}
	if out, err := f.ToolScheduleUpdate(t.Context(), "server", "conv-health", json.RawMessage(`{"id":"task_ef56","enabled":false}`)); err != nil ||
		!strings.Contains(out, "enabled: true → false") || !strings.Contains(out, "It is off") {
		t.Fatalf("its own track's conversation: %q, %v", out, err)
	}
	if got := f.task(t, "task_ef56"); got.Enabled || got.DisabledAt.IsZero() || got.Title != "Sleep summary" {
		t.Fatalf("saved %+v", got)
	}
}

func TestScheduleUpdateMakesAOneOffRepeat(t *testing.T) {
	t.Parallel()
	f := newUpdateFixture(t, Task{ID: "fu_gh78", Title: "Check the deploy", Prompt: "Check the deploy", Repeat: RepeatOnce,
		At: updateNow.Add(time.Hour).UTC(), Enabled: true, SessionID: "conv-main"})
	out, err := f.update(t, `{"id":"fu_gh78","every":"30m"}`)
	if err != nil {
		t.Fatal(err)
	}
	got := f.task(t, "fu_gh78")
	// A repeat never runs into the main conversation (IsolateScheduledConversation).
	if got.Repeat != RepeatInterval || got.EveryMinutes != 30 || !got.At.Equal(updateNow.Add(30*time.Minute)) || got.SessionID != "" {
		t.Fatalf("saved %+v", got)
	}
	for _, want := range []string{"new_conversation: false → true", "It repeats by itself"} {
		if !strings.Contains(out, want) {
			t.Errorf("reply lacks %q:\n%s", want, out)
		}
	}
}

func TestScheduleUpdateReportsPromptAndTitleChangesPastPreviewClip(t *testing.T) {
	t.Parallel()
	prefix := strings.Repeat("Inspect active build queues and verify every release checklist item carefully. ", 2) // >80 runes
	cjkPrefix := strings.Repeat("巡检所有在跑任务并核对发布清单与告警状态，确保每个关键步骤都有完整记录。", 3)                                         // >80 runes
	saved := Task{
		ID:      "fu_long1",
		Title:   "Queue patrol",
		Prompt:  prefix + "Report failures using format v1.",
		Repeat:  RepeatCron,
		Cron:    "0 9 * * *",
		Enabled: true,
	}
	f := newUpdateFixture(t, saved)

	// 1. Standalone prompt edit past the 80-rune preview window must persist and be reported.
	wantV2 := prefix + "Report failures using format v2 and flag blockers."
	out, err := f.update(t, `{"id":"fu_long1","prompt":`+mustJSONString(wantV2)+`}`)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "already had these settings") {
		t.Fatalf("long prompt edit falsely reported unchanged:\n%s", out)
	}
	if !strings.Contains(out, "- prompt: ") || !strings.Contains(out, "format v1") || !strings.Contains(out, "format v2") {
		t.Fatalf("reply did not show changed prompt region:\n%s", out)
	}
	if got := f.task(t, "fu_long1"); got.Prompt != wantV2 || f.store.puts.Load() != 1 {
		t.Fatalf("saved prompt %q (puts=%d), want %q", got.Prompt, f.store.puts.Load(), wantV2)
	}

	// 2. Combined title + long prompt edit must report both fields, not only title.
	wantV3 := prefix + "Report failures using format v3 with owner summary."
	out, err = f.update(t, `{"id":"fu_long1","title":"Queue patrol v3","prompt":`+mustJSONString(wantV3)+`}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`- title: "Queue patrol" → "Queue patrol v3"`, "- prompt: ", "format v2", "format v3"} {
		if !strings.Contains(out, want) {
			t.Fatalf("combined update reply lacks %q:\n%s", want, out)
		}
	}
	if got := f.task(t, "fu_long1"); got.Title != "Queue patrol v3" || got.Prompt != wantV3 {
		t.Fatalf("saved %+v", got)
	}

	// 3. Multi-byte CJK prompt edited past 80 runes must report cleanly without splitting runes.
	cjkV1 := cjkPrefix + "输出简报版本一。"
	cjkV2 := cjkPrefix + "输出简报版本二并标注风险。"
	if _, err := f.update(t, `{"id":"fu_long1","prompt":`+mustJSONString(cjkV1)+`}`); err != nil {
		t.Fatal(err)
	}
	out, err = f.update(t, `{"id":"fu_long1","prompt":`+mustJSONString(cjkV2)+`}`)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "already had these settings") || !strings.Contains(out, "版本一") || !strings.Contains(out, "版本二") {
		t.Fatalf("CJK long prompt edit reply wrong:\n%s", out)
	}

	// 4. Formatting-only (newline) prompt change must still be detected and reported.
	if _, err := f.update(t, `{"id":"fu_long1","prompt":"Step 1.\nStep 2."}`); err != nil {
		t.Fatal(err)
	}
	out, err = f.update(t, `{"id":"fu_long1","prompt":"Step 1.\n\nStep 2."}`)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "already had these settings") || !strings.Contains(out, `- prompt: "Step 1.\nStep 2." → "Step 1.\n\nStep 2."`) {
		t.Fatalf("newline-only prompt edit reply wrong:\n%s", out)
	}

	// 5. Long title edited past 80 runes must also be detected and reported.
	longTitleV1 := prefix + "alpha"
	longTitleV2 := prefix + "beta"
	if _, err := f.update(t, `{"id":"fu_long1","title":`+mustJSONString(longTitleV1)+`}`); err != nil {
		t.Fatal(err)
	}
	out, err = f.update(t, `{"id":"fu_long1","title":`+mustJSONString(longTitleV2)+`}`)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "already had these settings") || !strings.Contains(out, "- title: ") || !strings.Contains(out, "alpha") || !strings.Contains(out, "beta") {
		t.Fatalf("long title edit reply wrong:\n%s", out)
	}

	// 6. Repeating the exact same prompt still reports nothing changed.
	out, err = f.update(t, `{"id":"fu_long1","prompt":"Step 1.\n\nStep 2."}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "already had these settings; nothing changed.") {
		t.Fatalf("no-op prompt edit should report unchanged:\n%s", out)
	}
}

func mustJSONString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

type quietNotifications struct{}

func (quietNotifications) ScheduleChanged(context.Context)                         {}
func (quietNotifications) KeepScheduledSessions(context.Context)                   {}
func (quietNotifications) CoverFinishedPush(string)                                {}
func (quietNotifications) RunEnded(context.Context, Task, ScheduleRun, bool, bool) {}
