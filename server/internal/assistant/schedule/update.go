package schedule

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistant/schedule/schedcron"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// editStep is a failed step of an edit with the way the app's route answers it; a bare error is a bad request.
type editStep struct {
	err   error
	write func(http.ResponseWriter, error)
}

func (e editStep) Error() string { return e.err.Error() }
func (e editStep) Unwrap() error { return e.err }

func writeEditError(w http.ResponseWriter, err error) {
	if step, ok := errors.AsType[editStep](err); ok {
		step.write(w, step.err)
		return
	}
	apierr.Write(w, http.StatusBadRequest, err)
}

func unavailable(w http.ResponseWriter, err error) {
	apierr.Write(w, http.StatusServiceUnavailable, err)
}

func notFound(w http.ResponseWriter, err error) {
	apierr.Write(w, http.StatusNotFound, err)
}

// editTask changes saved task id by raw, a body as the app's editor sends it (PUT /api/v1/assistant/tasks/{id}), and
// saves it: the app and schedule_update share these checks and this save. adjust is the caller's own part of the
// edit (the app's move to another track, the tool's to-do), applied before the agent target and the checks. It
// returns the task as it was and as it was saved.
func (s *Domain) editTask(ctx context.Context, id string, raw map[string]json.RawMessage, adjust func(*Task) error) (Task, Task, error) {
	// The end time does not depend on the task list. Read it before the lock, so a bad value never
	// waits on the scheduler, and a settings read never holds that lock.
	now := s.deps.Clock.Now()
	end, hasUntil, clearUntil, err := schedcron.UntilIn(raw["until"], now, s.deps.Location(ctx))
	if err != nil {
		return Task{}, Task{}, err
	}
	runIf, err := parseRoutineCheck(raw["run_if"])
	if err != nil {
		return Task{}, Task{}, err
	}
	_, hasRunIf := raw["run_if"]
	rawAgentTarget, hasAgentTarget := raw["agent_target"]
	mayBeMain := s.mayBeMainNow(ctx)
	sc, err := s.lockedSchedule(ctx)
	if err != nil {
		return Task{}, Task{}, editStep{err, unavailable}
	}
	i := sc.indexLocked(id)
	if i < 0 {
		sc.mu.Unlock()
		return Task{}, Task{}, editStep{errTaskEditGone, notFound}
	}
	old := sc.tasks[i]
	sc.mu.Unlock()
	in, err := decodeTaskEdit(raw, old)
	if err != nil {
		return old, Task{}, err
	}
	_, hasCron := raw["cron"]
	KeepLegacyCronRule(old, &in, hasCron)
	t := EditTask(old, in, now)
	if _, rich := raw["structured_prompt"]; rich {
		t.PromptSelections = true
	}
	if hasRunIf {
		t.RunIf = runIf
	}
	if err := editTaskState(&t, in, raw, now); err != nil {
		return old, Task{}, editStep{err, writeTaskStateError}
	}
	if err := adjust(&t); err != nil {
		return old, Task{}, err
	}
	if err := s.ApplyTaskAgentTarget(ctx, old, &t, rawAgentTarget, hasAgentTarget); err != nil {
		return old, Task{}, err
	}
	push, has, err := pushIn(raw)
	if err != nil {
		return old, Task{}, err
	}
	if has { // an app that does not know the field leaves it out: the task keeps its push
		t.Push = push
	}
	if mode, has, err := inboxIn(raw); err != nil {
		return old, Task{}, err
	} else if has { // and its inbox setting
		t.Inbox = mode
	}
	if icon, has, err := iconIn(raw); err != nil {
		return old, Task{}, err
	} else if has { // and its icon
		t.Icon = icon
	}
	if v, ok := raw["facts"]; ok { // and its facts: set only when the body has them
		if err := json.Unmarshal(v, &t.Facts); err != nil {
			return old, Task{}, err
		}
	}
	if v, ok := raw["report"]; ok { // and whether it is a daily report, the same way
		if err := json.Unmarshal(v, &t.Report); err != nil {
			return old, Task{}, err
		}
	}
	applyUntil(&t, end, hasUntil, clearUntil)
	dropStaleUntil(&t, hasUntil, now)
	if err := CheckTask(&t, now); err != nil {
		return old, Task{}, err
	}
	Rearm(old, &t, now)
	// A metadata edit keeps the approved source even when the hub
	// cannot currently tell whether that conversation is the main chat.
	if !t.PromptSelections || TaskInputEditNeedsValidation(old, t) {
		IsolateScheduledConversation(&t, mayBeMain)
	}
	edit, err := s.deps.Configuration.PrepareEdit(ctx, old, &t, raw, false)
	if err != nil {
		return old, Task{}, editStep{err, s.WriteTaskExecutionError}
	}
	if err := s.commitTaskExecutionEdit(ctx, &old, t, edit); err != nil {
		return old, Task{}, editStep{err, s.writeTaskExecutionCommitError}
	}
	s.BroadcastSchedule()
	return old, t, nil
}

// toolTiming is the schedule tools' at, every and cron, read together.
type toolTiming struct {
	rule  schedcron.Rule
	every int       // minutes between runs of a repeat
	at    time.Time // a one-off's time, a repeat's first run, a cron's next run
	given bool      // false: none of them was set
}

func readToolTiming(atArg, everyArg, cronArg string, now time.Time, loc *time.Location) (toolTiming, error) {
	var tm toolTiming
	if strings.TrimSpace(cronArg) != "" {
		if atArg != "" || everyArg != "" {
			return tm, errors.New("cron replaces at and every: give only one of them")
		}
		var err error
		if tm.rule, err = schedcron.Parse(cronArg); err != nil {
			return tm, err
		}
	}
	if everyArg != "" {
		d, ok := schedcron.Relative(everyArg)
		if !ok || d < MinEvery*time.Minute || d > MaxEvery*time.Minute {
			// The app's range (CheckTask): a longer interval saved here could not be saved again there, not even switched off.
			return tm, fmt.Errorf("every %q: use a duration from %dm to %dd, like 30m or 2h", everyArg, MinEvery, MaxEvery/(24*60))
		}
		tm.every = int(d.Minutes())
	}
	switch {
	case tm.rule.Spec != nil:
		tm.at = tm.rule.Next(now, loc)
	case atArg != "":
		var err error
		if tm.at, err = schedcron.ParseWhen(atArg, now, loc); err != nil {
			return tm, err
		}
	case tm.every > 0:
		tm.at = now.Add(time.Duration(tm.every) * time.Minute)
	default:
		return tm, nil
	}
	if tm.at.Before(now.Add(-time.Minute)) {
		return tm, fmt.Errorf("%s is in the past", tm.at.In(loc).Format("2006-01-02 15:04"))
	}
	tm.given = true
	return tm, nil
}

// scheduleUpdateArgs are schedule_update's arguments: the task's id and only what changes (prompts/mcp/schedule).
type scheduleUpdateArgs struct {
	ID              string          `json:"id"`
	Title           *string         `json:"title"`
	Prompt          *string         `json:"prompt"`
	Enabled         *bool           `json:"enabled"`
	At              string          `json:"at"`
	Every           string          `json:"every"`
	Cron            string          `json:"cron"`
	Until           json.RawMessage `json:"until"`
	NewConversation *bool           `json:"new_conversation"`
	FreshEachRun    *bool           `json:"fresh_each_run"`
	AgentTarget     json.RawMessage `json:"agent_target"`
	Push            *string         `json:"push"`
	Inbox           *string         `json:"inbox"`
	Icon            *string         `json:"icon"`
	TodoID          *string         `json:"todo_id"`
	Launcher        *string         `json:"launcher"`
	Model           *string         `json:"model"`
	Effort          *string         `json:"effort"`
}

// ToolScheduleUpdate is schedule_update: conversation sessionID changes one of its space's tasks in place, through the
// app's checks and save (editTask), and is told each change before → after and the next runs.
func (s *Domain) ToolScheduleUpdate(ctx context.Context, _, sessionID string, args json.RawMessage) (string, error) {
	var a scheduleUpdateArgs
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&a); err != nil {
		return "", fmt.Errorf("schedule_update: %w", err)
	}
	space, _ := s.deps.Conversations.SelfSpace(ctx, sessionID)
	before, ok := s.ScheduledTask(ctx, a.ID)
	if !ok || before.Space != space { // another space's task is as good as none
		if err := s.ScheduleReadable(ctx); err != nil {
			return "", err
		}
		return "", fmt.Errorf("no task %q: list_followups lists the ids", a.ID)
	}
	loc, now := s.deps.Location(ctx), s.deps.Clock.Now()
	timing, err := readToolTiming(a.At, a.Every, a.Cron, now, loc)
	if err != nil {
		return "", err
	}
	raw := map[string]json.RawMessage{}
	set := func(key string, v any) { raw[key], _ = json.Marshal(v) }
	if a.Title != nil {
		set("title", *a.Title)
	}
	if a.Prompt != nil {
		prompt := StripScheduleHeader(*a.Prompt)
		if prompt == "" {
			return "", errors.New("prompt cannot be empty: leave it out to keep the current one")
		}
		set("prompt", prompt)
	}
	if a.Enabled != nil {
		set("enabled", *a.Enabled)
	}
	switch { // the timing is replaced as a whole; cron is always sent, so a cron task is never kept one (KeepLegacyCronRule)
	case timing.rule.Spec != nil:
		set("repeat", RepeatCron)
		set("cron", timing.rule.Expr)
	case timing.every > 0:
		set("repeat", RepeatInterval)
		set("every_minutes", timing.every)
		set("cron", "")
	case timing.given:
		set("repeat", RepeatOnce)
		set("at", timing.at)
		set("cron", "")
	}
	if a.Until != nil {
		raw["until"] = a.Until
	}
	if a.NewConversation != nil {
		if !*a.NewConversation && before.SessionID == "" {
			return "", errors.New("new_conversation: runs that left a chat do not go back into one; schedule it with schedule_followup from that chat")
		}
		if *a.NewConversation {
			set("session_id", "")
		}
	}
	if a.FreshEachRun != nil {
		set("fresh_each_run", *a.FreshEachRun)
	}
	target := before.AgentTarget
	if a.AgentTarget != nil {
		raw["agent_target"] = a.AgentTarget
		if target = nil; !bytes.Equal(bytes.TrimSpace(a.AgentTarget), []byte("null")) {
			target = &assistantwire.AgentTarget{} // its fields are checked with the edit
		}
	}
	if a.Push != nil {
		push, err := pushArg(*a.Push)
		if err != nil {
			return "", err
		}
		set("push", push)
	}
	if a.Inbox != nil {
		inbox, err := inboxArg(*a.Inbox)
		if err != nil {
			return "", err
		}
		set("inbox", inbox)
	}
	if a.Icon != nil {
		icon, err := iconArg(*a.Icon)
		if err != nil {
			return "", err
		}
		set("icon", icon)
	}
	model := HasTaskModel(a.Launcher, a.Model, a.Effort)
	if err := ValidateNoAssistantModelWithAgentTarget(target, model); err != nil {
		return "", err
	}
	for key, arg := range map[string]*string{"launcher": a.Launcher, "model": a.Model, "effort": a.Effort} {
		if arg != nil {
			set(key, *arg)
		}
	}
	if len(raw) == 0 && a.TodoID == nil {
		return "", errors.New("nothing to change: give the id and the fields to change")
	}
	if err := s.deps.Configuration.ValidateScheduleTodo(ctx, sessionID, a.TodoID); err != nil {
		return "", err
	}
	if model {
		s.deps.Configuration.EnrichExecutionView(ctx, &before)
	}
	old, saved, err := s.editTask(ctx, a.ID, raw, func(t *Task) error {
		if timing.every > 0 && a.At != "" { // with every, at is the next run, wherever it falls
			t.At, t.ArmedAt = timing.at.UTC(), now.UTC()
		}
		todo := a.TodoID
		if todo == nil && t.Repeat == RepeatOnce && t.TodoID != "" {
			todo = &t.TodoID // a one-off refuses the to-do it would keep
		}
		return bindScheduleTodo(t, todo)
	})
	if err != nil {
		return "", err
	}
	after, ok := s.ScheduledTask(ctx, saved.ID) // as saved, with what the scheduler did meanwhile
	if !ok {
		after = saved
	}
	if model {
		old.Launcher, old.Model, old.Effort = before.Launcher, before.Model, before.Effort
		s.deps.Configuration.EnrichExecutionView(ctx, &after)
	}
	return s.updateReply(ctx, old, after, loc, now), nil
}

const (
	replyTextRunes   = 80
	replyDiffContext = 16
)

func quotedText(text string) string {
	if text = textfmt.Clip(textfmt.OneLine(text), replyTextRunes); text == "" {
		return ""
	}
	return strconv.Quote(text)
}

func textChange(before, after string) (string, string, bool) {
	if before == after {
		return "", "", false
	}
	if b, a := quotedText(before), quotedText(after); b != a {
		return b, a, true
	}
	if bl, al := textfmt.OneLine(before), textfmt.OneLine(after); bl != al {
		return diffClip(bl, al)
	}
	return diffClip(before, after)
}

func diffClip(before, after string) (string, string, bool) {
	br, ar := []rune(before), []rune(after)
	i := 0
	for i < len(br) && i < len(ar) && br[i] == ar[i] {
		i++
	}
	start := max(0, i-replyDiffContext)
	clipFrom := func(r []rune) string {
		s := textfmt.Clip(string(r[start:]), replyTextRunes)
		if start > 0 {
			s = "…" + s
		}
		return strconv.Quote(s)
	}
	return clipFrom(br), clipFrom(ar), true
}

// updateReply is schedule_update's answer: each argument whose value moved, before → after, then the next runs.
func (s *Domain) updateReply(ctx context.Context, old, t Task, loc *time.Location, now time.Time) string {
	stamp := func(at time.Time) string { return at.In(loc).Format("01-02 15:04 Mon") }
	fieldDiff := func(of func(Task) string) func(Task, Task) (string, string, bool) {
		return func(old, cur Task) (string, string, bool) {
			before, after := of(old), of(cur)
			return before, after, before != after
		}
	}
	textFieldDiff := func(of func(Task) string) func(Task, Task) (string, string, bool) {
		return func(old, cur Task) (string, string, bool) {
			return textChange(of(old), of(cur))
		}
	}
	fields := []struct {
		name string
		diff func(old, cur Task) (before, after string, changed bool)
	}{
		{"schedule", fieldDiff(func(t Task) string {
			if t.Repeat == RepeatInterval && !t.At.IsZero() {
				return ruleText(t, loc) + ", next " + stamp(t.At)
			}
			return ruleText(t, loc)
		})},
		{"until", fieldDiff(func(t Task) string {
			if t.Repeat == RepeatOnce || t.Until.IsZero() {
				return ""
			}
			return t.Until.In(loc).Format("2006-01-02 15:04")
		})},
		{"enabled", fieldDiff(func(t Task) string { return strconv.FormatBool(t.Enabled) })},
		{"title", textFieldDiff(func(t Task) string { return t.Title })},
		{"icon", fieldDiff(func(t Task) string { return t.Icon })},
		{"prompt", textFieldDiff(func(t Task) string { return t.Prompt })},
		{"new_conversation", fieldDiff(func(t Task) string { return strconv.FormatBool(t.SessionID == "") })},
		{"fresh_each_run", fieldDiff(func(t Task) string { return strconv.FormatBool(t.StartsFresh()) })},
		{"agent_target", fieldDiff(func(t Task) string { return s.deps.Configuration.DescribeAgentTarget(ctx, t) })},
		{"push", fieldDiff(func(t Task) string { return cmp.Or(t.Push, "every") })},
		{"inbox", fieldDiff(func(t Task) string { return cmp.Or(t.Inbox, "off") })},
		{"todo_id", fieldDiff(func(t Task) string { return t.TodoID })},
		{"launcher", fieldDiff(func(t Task) string { return t.Launcher })},
		{"model", fieldDiff(func(t Task) string { return t.Model })},
		{"effort", fieldDiff(func(t Task) string { return t.Effort })},
	}
	reply := prompts.ScheduleUpdate{ID: t.ID, Label: t.Label(), Off: !t.Enabled, Zone: loc.String(),
		Repeats: old.Repeat == RepeatOnce && t.Repeat != RepeatOnce}
	for _, f := range fields {
		if before, after, changed := f.diff(old, t); changed {
			reply.Changes = append(reply.Changes, prompts.ScheduleChange{Field: f.name, Before: before, After: after})
		}
	}
	for _, at := range t.nextRuns(now, loc, CronRuns) {
		reply.Next = append(reply.Next, stamp(at))
	}
	return prompts.RenderScheduleUpdate(reply)
}

// nextRuns are up to n runs of t after now that its end time still lets happen; none while it is off.
func (t Task) nextRuns(now time.Time, loc *time.Location, n int) []time.Time {
	var out []time.Time
	for at := t.Next(now, loc); !at.IsZero() && len(out) < n && !t.endedBy(at); {
		out = append(out, at)
		switch t.Repeat {
		case RepeatOnce:
			return out
		case RepeatInterval:
			at = at.Add(time.Duration(t.EveryMinutes) * time.Minute)
		default:
			at = t.Next(at, loc)
		}
	}
	return out
}

// ToolScheduleCancel is schedule_cancel: conversation sessionID deletes one of its space's tasks.
func (s *Domain) ToolScheduleCancel(ctx context.Context, _, sessionID string, args json.RawMessage) (string, error) {
	var a struct{ ID string }
	_ = json.Unmarshal(args, &a)
	space, _ := s.deps.Conversations.SelfSpace(ctx, sessionID)
	if !s.TaskInSpace(ctx, a.ID, space) { // another space's task is as good as none
		return "", fmt.Errorf("no task %q", a.ID)
	}
	ok, err := s.DeleteTaskFrom(ctx, a.ID, sessionID) // this conversation may ask for it again (scheduleOwn)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("no task %q", a.ID)
	}
	return "Cancelled.", nil
}
