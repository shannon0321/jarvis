package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistant/schedule/schedcron"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// Stable model-facing names used by existing schedule tool receipts.
const schedulePage = "Persona › Scheduled tasks"
const scheduleLabel = "「%s」" // i18n-ignore: preserve delimiters around a title containing quotes

func (s *Domain) ToolScheduleFollowup(ctx context.Context, machine, sessionID string, args json.RawMessage) (string, error) {
	var a struct {
		TodoID          *string         `json:"todo_id"`
		FreshEachRun    *bool           `json:"fresh_each_run"`
		At              string          `json:"at"`
		Every           string          `json:"every"`
		Cron            string          `json:"cron"`
		Prompt          string          `json:"prompt"`
		Title           string          `json:"title"`
		NewConversation bool            `json:"new_conversation"`
		Push            *string         `json:"push"`  // left out: a new follow-up pushes every run, one rescheduled keeps its push
		Inbox           *string         `json:"inbox"` // left out: a new follow-up puts nothing in the Inbox, one rescheduled keeps its setting
		Icon            *string         `json:"icon"`  // a new task's mark; one rescheduled keeps its own (schedule_update changes it)
		Until           json.RawMessage `json:"until"`
		// The task's own model configuration (schedule_model.go): nil leaves it as it is, "" clears that part.
		Launcher    *string         `json:"launcher"`
		Model       *string         `json:"model"`
		Effort      *string         `json:"effort"`
		AgentTarget json.RawMessage `json:"agent_target"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "", err
	}
	agentTarget, hasTarget, err := s.deps.Configuration.ResolveAgentTarget(ctx, a.AgentTarget, false)
	if err != nil {
		return "", err
	}
	if err := s.deps.Configuration.ValidateScheduleTodo(ctx, sessionID, a.TodoID); err != nil {
		return "", err
	}
	var push *string
	if a.Push != nil {
		p, err := pushArg(*a.Push)
		if err != nil {
			return "", err
		}
		push = &p
	}
	var inbox *string
	if a.Inbox != nil {
		m, err := inboxArg(*a.Inbox)
		if err != nil {
			return "", err
		}
		inbox = &m
	}
	var icon string
	if a.Icon != nil {
		if icon, err = iconArg(*a.Icon); err != nil {
			return "", err
		}
	}
	prompt := StripScheduleHeader(a.Prompt)
	if prompt == "" {
		return "", errors.New("prompt is required")
	}
	loc, now := s.deps.Location(ctx), s.deps.Clock.Now()
	timing, err := readToolTiming(a.At, a.Every, a.Cron, now, loc)
	if err != nil {
		return "", err
	}
	if !timing.given {
		return "", errors.New("at is required (or every / cron, for something that repeats)")
	}
	rule, every, at := timing.rule, timing.every, timing.at
	needsOwn := HasTaskModel(a.Launcher, a.Model, a.Effort)
	// A one-off ignores until, even a bad one. An interval task takes it; scheduleOwn applies it when this run is
	// rescheduling its own task (including a one-off this call turns into an interval).
	if out, id, ok, err := s.scheduleOwn(ctx, sessionID, a.Title, a.Prompt, prompt, a.At, at, every, rule, push, inbox, a.FreshEachRun, a.Until, a.Launcher, a.Model, a.Effort, a.TodoID, agentTarget, hasTarget); ok || err != nil {
		if err == nil && id != "" && agentTarget == nil {
			err = s.deps.Configuration.SetTaskModel(ctx, id, a.Launcher, a.Model, a.Effort)
		}
		return out, err
	}
	if err := ValidateNoAssistantModelWithAgentTarget(agentTarget, needsOwn); err != nil {
		return "", err
	}
	space, _ := s.deps.Conversations.SelfSpace(ctx, sessionID) // not listed: the assistant's own, as before the health space
	t := Task{ID: "fu_" + s.deps.NewID(4), Title: strings.TrimSpace(a.Title), Icon: icon, Prompt: prompt, Repeat: RepeatOnce, At: at.UTC(), Enabled: true,
		MachineID: machine, Space: space, CreatedBy: "assistant", CreatedAt: now.UTC()}
	if every > 0 || rule.Spec != nil {
		if rule.Spec != nil {
			t.Repeat, t.Cron, t.At = RepeatCron, rule.Expr, time.Time{}
			Rearm(Task{}, &t, now)
		} else {
			t.Repeat, t.EveryMinutes = RepeatInterval, every
		}
		end, hasUntil, clearUntil, err := schedcron.UntilIn(a.Until, now, loc)
		if err != nil {
			return "", err
		}
		applyUntil(&t, end, hasUntil, clearUntil) // null on a new task leaves it unset
		dropStaleUntil(&t, hasUntil, now)
		if err := checkUntil(&t, now); err != nil {
			return "", err
		}
	}
	if a.FreshEachRun != nil && t.Repeat != RepeatOnce {
		t.FreshEachRun = *a.FreshEachRun
	}
	if err := bindScheduleTodo(&t, a.TodoID); err != nil {
		return "", err
	}
	if !a.NewConversation && !t.FreshEachRun {
		t.SessionID = sessionID
	}
	if push != nil {
		t.Push = *push
	}
	if inbox != nil {
		t.Inbox = *inbox
	}
	if hasTarget && agentTarget != nil {
		if t.StartsFresh() && agentTarget.Mode == assistantwire.TargetModeReuseAgent {
			return "", i18n.Err("assistant-schedule.target_reuse_no_fresh")
		}
		s.applyAgentTargetToTask(Task{}, &t, agentTarget)
	}
	IsolateScheduledConversation(&t, s.mayBeMainNow(ctx))
	if t.AgentTarget == nil && needsOwn && t.SessionID != "" { // it would run on that conversation's launcher, not its own
		return "", ErrTaskModelNeedsOwnConversation
	}
	sc, err := s.lockedSchedule(ctx)
	if err != nil {
		return "", err
	}
	err = s.saveLocked(sc, change{tasks: append(slices.Clone(sc.tasks), t)})
	sc.mu.Unlock()
	if err != nil {
		return "", err
	}
	if t.AgentTarget == nil {
		if err := s.deps.Configuration.SetTaskModel(ctx, t.ID, a.Launcher, a.Model, a.Effort); err != nil {
			if !errors.Is(err, ErrTaskSelectionsOwner) {
				_, _ = s.DeleteTask(ctx, t.ID) // a task that cannot run with what was asked is not left behind
			}
			return "", err
		}
	}
	s.BroadcastSchedule()
	targetInfo := ""
	if t.AgentTarget != nil {
		targetInfo = ", " + s.deps.Configuration.DescribeAgentTarget(ctx, t)
	}
	if rule.Spec != nil {
		return fmt.Sprintf("Scheduled %s on %s, the first %s%s; %s. It repeats by itself: don't schedule the next run from a run.",
			t.ID, schedcron.Reply(rule, loc, now), schedcron.Until(at), targetInfo, pushText(t)) + stopsAt(t, loc), nil
	}
	if every > 0 {
		first := t.Next(now, loc)
		return fmt.Sprintf("Scheduled %s every %s, first at %s (%s)%s; %s. It repeats by itself: don't schedule the next run from a run.",
			t.ID, schedcron.EveryText(every), first.In(loc).Format("01-02 15:04 Mon"), schedcron.Until(first), targetInfo, pushText(t)) + stopsAt(t, loc), nil
	}
	return fmt.Sprintf("Scheduled %s for %s (%s)%s; %s.", t.ID, at.In(loc).Format("01-02 15:04 Mon"), schedcron.Until(at), targetInfo, pushText(t)), nil
}

// scheduleOwn handles a run scheduling its own next run ("finally use schedule_followup (at=30m, same prompt as this one)
// to schedule the next one"): the same task is kept, with the launcher and permission mode the user picked for it, instead of a new
// follow-up per run. A one-off rescheduled by a relative time becomes a task every that long; one that already
// repeats stays as it is (a changed prompt is taken). A task deleted while its run was going stays deleted: the run is
// told so, nothing is scheduled (#4792), unless this conversation deleted it itself (#9090). A one-off given a cron rule (`cron`, zero spec for none) runs on it from now on. ok is false when this conversation's latest run isn't one of the task's
// (rawPrompt is what was asked, before StripScheduleHeader), or the title and prompt are another task's.
func (s *Domain) scheduleOwn(ctx context.Context, sessionID, title, rawPrompt, prompt, atArg string, at time.Time, every int, cron schedcron.Rule, push, inbox *string, freshEachRun *bool, untilRaw json.RawMessage, launcher, model, effort, todoID *string, agentTarget *assistantwire.AgentTarget, hasTarget bool) (string, string, bool, error) {
	if sessionID == "" {
		return "", "", false, nil
	}
	loc, mayBeMain := s.deps.Location(ctx), s.mayBeMainNow(ctx)
	sc, err := s.lockedSchedule(ctx)
	if err != nil {
		return "", "", false, err
	}
	// Only the conversation's latest run identifies which task ran: an older run's task is not this one (#4792).
	last := -1
	for j := len(sc.runs) - 1; j >= 0 && last < 0; j-- {
		if sc.runs[j].SessionID == sessionID {
			last = j
		}
	}
	if last < 0 {
		sc.mu.Unlock()
		return "", "", false, nil
	}
	r := sc.runs[last]
	i := sc.indexLocked(r.RefID)
	if i < 0 {
		// Deleted while this run was going: its "schedule the next one" must not bring back what the user or another
		// conversation deleted (#4792). This conversation deleting it and asking for it again is a new task (#9090).
		by := sc.deletedBy[r.RefID].session
		sc.mu.Unlock()
		if s.ranRecently(r) && CopiesRun(r, title, rawPrompt) && by != sessionID {
			if by != "" {
				return i18n.T(i18n.En, "assistant-schedule.deleted_elsewhere_not_again", i18n.Args{"id": r.RefID, "name": r.Title}), "", true, nil
			}
			return i18n.T(i18n.En, "assistant-schedule.deleted_not_again", i18n.Args{"id": r.RefID, "name": r.Title}), "", true, nil
		}
		return "", "", false, nil
	}
	if !(SameText(title, sc.tasks[i].Title) || SameText(prompt, sc.tasks[i].Prompt)) {
		sc.mu.Unlock()
		return "", "", false, nil
	}
	id, sourceSession := sc.tasks[i].ID, sc.tasks[i].SessionID
	effectiveTarget := sc.tasks[i].AgentTarget
	if hasTarget {
		effectiveTarget = agentTarget
	}
	if err := ValidateNoAssistantModelWithAgentTarget(effectiveTarget, HasTaskModel(launcher, model, effort)); err != nil {
		sc.mu.Unlock()
		return "", id, true, err
	}
	if effectiveTarget == nil && HasTaskModel(launcher, model, effort) {
		// A model configuration is checked before the schedule changes (the model configuration reads the task list,
		// so the schedule lock is not held here).
		sc.mu.Unlock()
		if sourceSession != "" { // its runs keep that conversation's launcher
			return "", id, true, ErrTaskModelNeedsOwnConversation
		}
		if err := s.deps.Configuration.ValidateTaskModel(ctx, id, launcher, model, effort); err != nil {
			return "", id, true, err
		}
		sc.mu.Lock()
		if i = sc.indexLocked(id); i < 0 {
			sc.mu.Unlock()
			return "", "", false, nil
		}
	}
	tasks := slices.Clone(sc.tasks)
	t := &tasks[i]
	previous := *t
	if title = strings.TrimSpace(title); title != "" {
		t.Title = title
	}
	t.setLiteralPrompt(prompt)
	if push != nil { // left out: it keeps its push
		t.Push = *push
	}
	if inbox != nil { // left out: it keeps its setting
		t.Inbox = *inbox
	}
	var out string
	switch {
	case t.Repeat != RepeatOnce && !t.Enabled:
		out = fmt.Sprintf("%s"+scheduleLabel+" is a repeating task the user turned off; it stays off (they can turn it on in the app).", t.ID, t.Label())
	case t.Repeat != RepeatOnce:
		next := t.Next(s.deps.Clock.Now(), loc)
		out = fmt.Sprintf("%s"+scheduleLabel+" already repeats (%s); next run %s (%s). Kept its prompt up to date. Don't schedule its next run yourself.",
			t.ID, t.Label(), ruleText(*t, loc), next.In(loc).Format("01-02 15:04 Mon"), schedcron.Until(next))
	default:
		// Only within the app's range (CheckTask); a longer one stays a one-off.
		if d, ok := schedcron.Relative(atArg); every == 0 && cron.Spec == nil && ok && d >= MinEvery*time.Minute && d <= MaxEvery*time.Minute {
			every = int(d.Minutes())
		}
		t.At, t.Enabled = at.UTC(), true
		switch {
		case cron.Spec != nil:
			t.Repeat, t.Cron, t.At = RepeatCron, cron.Expr, time.Time{}
			Rearm(Task{}, t, s.deps.Clock.Now())
			out = fmt.Sprintf("%s"+scheduleLabel+" now runs by itself on %s; the user sees it in "+schedulePage+". "+
				"Don't schedule its next run from now on.", t.ID, t.Label(), schedcron.Reply(cron, loc, s.deps.Clock.Now()))
		case every > 0:
			t.Repeat, t.EveryMinutes = RepeatInterval, every
			next := t.Next(s.deps.Clock.Now(), loc)
			out = fmt.Sprintf("%s"+scheduleLabel+" now repeats every %s by itself (next %s, %s); the user sees it in "+schedulePage+". "+
				"Don't schedule its next run from now on.", t.ID, t.Label(), schedcron.EveryText(every), next.In(loc).Format("01-02 15:04 Mon"), schedcron.Until(next))
		default:
			Rearm(previous, t, s.deps.Clock.Now())
			out = fmt.Sprintf("Rescheduled %s"+scheduleLabel+" for %s (%s).", t.ID, t.Label(), at.In(loc).Format("01-02 15:04 Mon"), schedcron.Until(at))
		}
	}
	if freshEachRun != nil && t.Repeat != RepeatOnce {
		t.FreshEachRun = *freshEachRun
	}
	if hasTarget {
		s.applyAgentTargetToTask(previous, t, agentTarget)
	}
	if t.AgentTarget != nil && t.StartsFresh() && t.AgentTarget.Mode == assistantwire.TargetModeReuseAgent {
		sc.mu.Unlock()
		return "", t.ID, true, i18n.Err("assistant-schedule.target_reuse_no_fresh")
	}
	if err := bindScheduleTodo(t, todoID); err != nil {
		sc.mu.Unlock()
		return "", t.ID, true, err
	}
	IsolateScheduledConversation(t, mayBeMain)
	if err := s.deps.Configuration.CheckSourceRestore(ctx, previous, *t); err != nil {
		sc.mu.Unlock()
		return "", t.ID, true, err
	}
	// until applies only once the task is repeating. A one-off ignores it, including a bad value; checkUntil
	// clears it. Absent keeps the stored end time; null clears it. A past end time on an enabled task fails
	// before anything is saved.
	if t.Repeat != RepeatOnce {
		end, hasUntil, clearUntil, untilErr := schedcron.UntilIn(untilRaw, s.deps.Clock.Now(), loc)
		if untilErr != nil {
			sc.mu.Unlock()
			return "", t.ID, true, untilErr
		}
		applyUntil(t, end, hasUntil, clearUntil)
		dropStaleUntil(t, hasUntil, s.deps.Clock.Now())
	}
	if err := checkUntil(t, s.deps.Clock.Now()); err != nil {
		sc.mu.Unlock()
		return "", t.ID, true, err
	}
	t.keepSkipFrom(previous)
	out += stopsAt(*t, loc)
	err = s.saveLocked(sc, change{tasks: tasks})
	sc.mu.Unlock()
	if err != nil {
		return "", t.ID, true, err
	}
	s.BroadcastSchedule()
	return out, t.ID, true, nil
}

// ranRecently: the run started within the time its turn is followed (RunWatchTimeout), so the call can be its own end.
// A deleted task's run long ago is not; asking for the same thing again later is the user's call.
func (s *Domain) ranRecently(r ScheduleRun) bool {
	return r.At.IsZero() || s.deps.Clock.Now().Sub(r.At) < RunWatchTimeout
}

// CopiesRun: what was asked is that run's task again, by its title, or (no title) by the run's own message copied
// along (its first line "⏰ <name> (…)", TaskPrompt). Only the run's name is left of a deleted task, so a bare prompt
// without that line is taken as something new (#4792).
func CopiesRun(r ScheduleRun, title, rawPrompt string) bool {
	if r.Title == "" {
		return false
	}
	if strings.TrimSpace(title) != "" {
		return SameText(title, r.Title)
	}
	_, body := TaskPromptBody(strings.TrimSpace(rawPrompt))
	first, _, _ := strings.Cut(prompts.StripPersonaEnvelope(body), "\n")
	return scheduleHeader.MatchString(first) && (strings.HasPrefix(first, "⏰ "+r.Title+" (") || strings.HasPrefix(first, "⏰ "+r.Title+"（")) // i18n-ignore: match the header in older saved prompts
}

// TaskInSpace: task id is one of space's (a missing one is too: deleting it then says there is none).
func (s *Domain) TaskInSpace(ctx context.Context, id, space string) bool {
	sc, err := s.lockedSchedule(ctx)
	if err != nil {
		return true // DeleteTask reports it
	}
	defer sc.mu.Unlock()
	i := sc.indexLocked(id)
	return i < 0 || sc.tasks[i].Space == space
}

// DeleteTask removes a task (the app, or the hub undoing one it just made); false when there is none.
func (s *Domain) DeleteTask(ctx context.Context, id string) (bool, error) {
	return s.DeleteTaskFrom(ctx, id, "")
}

// DeleteTaskFrom is DeleteTask by conversation sessionID's schedule_cancel ("": not a
// conversation's), noting which conversation deleted it (deletedBy).
func (s *Domain) DeleteTaskFrom(ctx context.Context, id, sessionID string) (bool, error) {
	return s.deleteTaskMatching(ctx, id, sessionID, nil)
}

func (s *Domain) deleteTaskMatching(ctx context.Context, id, sessionID string, allowed func(Task) bool) (bool, error) {
	sc, err := s.lockedSchedule(ctx)
	if err != nil {
		return false, err
	}
	i := sc.indexLocked(id)
	if i >= 0 && allowed != nil && !allowed(sc.tasks[i]) {
		sc.mu.Unlock()
		return false, nil
	}
	if i >= 0 {
		tasks := slices.Delete(slices.Clone(sc.tasks), i, i+1)
		if err := s.saveLocked(sc, change{tasks: tasks}); err != nil {
			sc.mu.Unlock()
			return false, err
		}
		sc.noteDeletionLocked(id, sessionID, s.deps.Clock.Now())
	}
	delete(sc.waitTold, id)
	sc.mu.Unlock()
	if i >= 0 {
		s.deps.Configuration.ForgetTaskModel(ctx, id)
		s.BroadcastSchedule()
	}
	return i >= 0, nil
}

// noteDeletionLocked keeps who deleted task id (sessionID, "" when no conversation did), dropping what is older than
// RunWatchTimeout: a run that started before then is no longer told its task was deleted (ranRecently).
func (sc *schedule) noteDeletionLocked(id, sessionID string, now time.Time) {
	for k, d := range sc.deletedBy {
		if now.Sub(d.at) >= RunWatchTimeout {
			delete(sc.deletedBy, k)
		}
	}
	if sessionID == "" {
		delete(sc.deletedBy, id)
		return
	}
	if sc.deletedBy == nil {
		sc.deletedBy = map[string]taskDeletion{}
	}
	sc.deletedBy[id] = taskDeletion{session: sessionID, at: now}
}

// DescribeSchedule lists the tasks of space ("" the assistant's own, or a registered space): a conversation sees and changes only
// its own space's.
func (s *Domain) DescribeSchedule(ctx context.Context, space string) string {
	return s.describeScheduledTasks(ctx, func(t Task) bool { return t.Space == space })
}

func (s *Domain) describeScheduledTasks(ctx context.Context, allowed func(Task) bool) string {
	loc := s.deps.Location(ctx)
	now := s.deps.Clock.Now()
	sc, err := s.lockedSchedule(ctx)
	if err != nil {
		return err.Error()
	}
	tasks, active := slices.Clone(sc.tasks), activeRuns(sc.runs)
	sc.mu.Unlock()
	var b strings.Builder
	b.WriteString("Scheduled tasks (the user sees and edits them in " + schedulePage + "; permission mode is theirs to set; a launcher / model / effort is the task's own when it has one, Main chat's otherwise):\n")
	n := 0
	for _, t := range tasks {
		finished := t.Done()
		failedOrSkipped := t.LastStatus == RunFailed || t.LastStatus == RunSkipped
		expired := t.Repeat == RepeatOnce && t.At.Before(now.Add(-24*time.Hour)) && t.LastShown().Before(now.Add(-24*time.Hour))
		if expired || (finished && !failedOrSkipped) || !allowed(t) {
			continue
		}
		n++
		fmt.Fprintf(&b, "- %s "+scheduleLabel+": %s", t.ID, t.Label(), ruleText(t, loc))
		if !t.Enabled {
			b.WriteString(", off")
		} else if next := t.Next(now, loc); !next.IsZero() && t.Repeat != RepeatOnce {
			b.WriteString(", next " + next.In(loc).Format("01-02 15:04 Mon"))
		}
		switch {
		case t.AgentTarget != nil && s.deps.Conversations.SessionDeleted(ctx, t.AgentTarget.MachineID, t.AgentTarget.SessionID):
			b.WriteString(", target removed")
		case t.AgentTarget != nil:
			b.WriteString(", " + s.deps.Configuration.DescribeAgentTarget(ctx, t))
		case t.SessionID != "" && s.deps.Conversations.ConversationAvailable(ctx, t.MachineID, t.SessionID) == nil:
			b.WriteString(", into conversation " + textfmt.Short(t.SessionID))
		case t.RunSessionID != "" && s.deps.Conversations.ConversationAvailable(ctx, t.RunMachineID, t.RunSessionID) == nil:
			b.WriteString(", in its own conversation " + textfmt.Short(t.RunSessionID))
		case !finished:
			b.WriteString(", its own conversation starts on the next run")
		}
		if t.PushesOnlyAsked() {
			b.WriteString(", " + pushText(t))
		}
		if t.Inbox != InboxOff {
			b.WriteString(", " + inboxModeText(t))
		}
		if t.LastStatus != "" {
			fmt.Fprintf(&b, ", last run %s %s", t.LastShown().In(loc).Format("01-02 15:04"), t.LastStatus)
			if why := textfmt.OneLine(t.LastError); failedOrSkipped && why != "" {
				fmt.Fprintf(&b, " (%s)", why)
			}
		}
		switch r := active[t.ID]; {
		case r == nil:
		case !r.RetryAt.IsZero():
			b.WriteString(", retries at " + r.RetryAt.In(loc).Format("01-02 15:04"))
		default:
			b.WriteString(", running since " + r.At.In(loc).Format("01-02 15:04"))
		}
		if t.Repeat != RepeatOnce && !t.Until.IsZero() {
			b.WriteString(", until " + t.Until.In(loc).Format("2006-01-02 15:04"))
		}
		b.WriteString("\n")
	}
	if n == 0 {
		b.WriteString("- (none)\n")
	}
	return b.String()
}

// ForgetConversation is "New chat next time": the next run starts a new conversation (the old one stays in Chats).
func (s *Domain) ForgetConversation(ctx context.Context, id string) (Task, bool, error) {
	sc, err := s.lockedSchedule(ctx)
	if err != nil {
		return Task{}, false, err
	}
	i := sc.indexLocked(id)
	if i >= 0 {
		tasks := slices.Clone(sc.tasks)
		t := &tasks[i]
		t.RunMachineID, t.RunSessionID, t.RunLauncher = "", "", ""
		t.RunExecution, t.RunAgentSpec = nil, ""
		if err := s.saveLocked(sc, change{tasks: tasks}); err != nil {
			sc.mu.Unlock()
			return Task{}, false, err
		}
	}
	sc.mu.Unlock()
	if i < 0 {
		return Task{}, false, nil
	}
	s.BroadcastSchedule()
	go s.deps.Notifications.KeepScheduledSessions(context.WithoutCancel(ctx))
	t, ok := s.TaskView(ctx, id)
	return t, ok, nil
}

// activeRuns is each task's run that is starting, running or waiting for its retry.
func activeRuns(runs []ScheduleRun) map[string]*ScheduleRun {
	out := map[string]*ScheduleRun{}
	for _, r := range runs {
		if r.Phase == PhaseStarting || r.Phase == PhaseRunning || !r.RetryAt.IsZero() {
			run := r.Public()
			out[r.RefID] = &run
		}
	}
	return out
}

// TasksView is the list as the app sees it: next runs filled in (a cron task's next few too, and its expression in words
// in the request's language), one-offs that already ran and wait for no retry left out. Empty while the schedule can't be
// read: the routes check ScheduleReadable first.
func (s *Domain) TasksView(ctx context.Context) []Task {
	sc := s.loadSchedule(ctx)
	loc, lang := s.deps.Location(ctx), s.deps.RequestContextLanguage(ctx)
	now := s.deps.Clock.Now()
	sc.mu.Lock()
	tasks, active := slices.Clone(sc.tasks), activeRuns(sc.runs)
	sc.mu.Unlock()
	out := []Task{}
	for _, t := range tasks {
		t.ActiveRun = active[t.ID]
		if t.Done() && (t.ActiveRun == nil || t.ActiveRun.RetryAt.IsZero()) {
			continue
		}
		t.NextRun = t.Next(now, loc)
		if !t.skipMatches(loc) {
			t.clearSkip()
		}
		t.CanSkipNext = t.skippableOccurrence(t.NextRun, now)
		if !t.SkipNextAt.IsZero() {
			t.CanSkipNext = t.SkipNextAt.After(now)
		}
		t.SkipNextZone = "" // only the scheduler needs the zone in which the owner marked the skip
		if t.Repeat == RepeatCron {
			if r, err := schedcron.Parse(t.Cron); err == nil {
				t.CronText = r.Text(lang)
				t.NextRuns = t.nextRuns(now, loc, CronRuns)
			}
		}
		s.deps.Configuration.EnrichExecutionView(ctx, &t)
		// The apps show last_run with last_status: the time of the run that status is of, not of one still starting.
		t.LastRun, t.StatusRun = t.LastShown(), time.Time{}
		out = append(out, t)
	}
	return out
}

func (s *Domain) TaskView(ctx context.Context, id string) (Task, bool) {
	for _, t := range s.TasksView(ctx) {
		if t.ID == id {
			return t, true
		}
	}
	return Task{}, false
}

func (s *Domain) RegisterRoutes(handle func(string, http.HandlerFunc)) {
	handle("GET /api/v1/assistant/tasks", func(w http.ResponseWriter, r *http.Request) {
		if err := s.ScheduleReadable(r.Context()); err != nil {
			apierr.Write(w, http.StatusServiceUnavailable, err)
			return
		}
		tasks := s.TasksView(i18n.With(r.Context(), s.deps.RequestLanguage(r)))
		if !s.deps.FullRole(r) {
			for i := range tasks {
				tasks[i].CanSkipNext, tasks[i].SkipNextToken = false, ""
			}
		}
		apierr.WriteJSON(w, map[string]any{"tasks": tasks})
	})
	// A cron expression checked before it is saved: what it is in words and when it runs next, in the user's time zone;
	// 400 with what is wrong.
	handle("GET /api/v1/assistant/tasks/cron", func(w http.ResponseWriter, r *http.Request) {
		rule, err := schedcron.Parse(r.URL.Query().Get("cron"))
		if err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		loc := s.deps.Location(r.Context())
		apierr.WriteJSON(w, map[string]any{"cron": rule.Expr, "text": rule.Text(s.deps.RequestLanguage(r)), "timezone": loc.String(),
			"next_runs": rule.NextRuns(s.deps.Clock.Now(), loc, CronRuns)})
	})
	handle("POST /api/v1/assistant/tasks", func(w http.ResponseWriter, r *http.Request) {
		var raw map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		push, _, err := pushIn(raw)
		if err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		inbox, _, err := inboxIn(raw)
		if err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		icon, _, err := iconIn(raw)
		if err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		now := s.deps.Clock.Now()
		end, hasUntil, clearUntil, err := schedcron.UntilIn(raw["until"], now, s.deps.Location(r.Context()))
		if err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		runIf, err := parseRoutineCheck(raw["run_if"])
		if err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		rawAgentTarget, hasAgentTarget := raw["agent_target"]
		in, err := decodeTaskEdit(raw, Task{})
		if err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		t := EditTask(Task{ID: "task_" + s.deps.NewID(4), CreatedAt: now.UTC()}, in, now)
		if _, rich := raw["structured_prompt"]; rich {
			t.PromptSelections = true
		}
		t.SessionID, t.Push, t.Inbox, t.Icon, t.RunIf = "", push, inbox, icon, runIf
		if err := editTaskState(&t, in, raw, now); err != nil {
			writeTaskStateError(w, err)
			return
		}
		if err := s.applyTaskSpace(r, &t, raw); err != nil { // a track of its own (schedule_space.go)
			writeTaskSpaceError(w, err)
			return
		}
		if err := s.ApplyTaskAgentTarget(r.Context(), Task{}, &t, rawAgentTarget, hasAgentTarget); err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		applyUntil(&t, end, hasUntil, clearUntil)
		dropStaleUntil(&t, hasUntil, now)
		if err := CheckTask(&t, now); err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		Rearm(Task{}, &t, now)
		if err := s.ScheduleReadable(r.Context()); err != nil {
			apierr.Write(w, http.StatusServiceUnavailable, err)
			return
		}
		edit, err := s.deps.Configuration.PrepareEdit(r.Context(), Task{}, &t, raw, true)
		if err != nil {
			s.WriteTaskExecutionError(w, err)
			return
		}
		if err := s.commitTaskExecutionEdit(r.Context(), nil, t, edit); err != nil {
			s.writeTaskExecutionCommitError(w, err)
			return
		}
		s.BroadcastSchedule()
		v, _ := s.TaskView(i18n.With(r.Context(), s.deps.RequestLanguage(r)), t.ID)
		apierr.WriteJSON(w, map[string]any{"task": v})
	})
	handle("PUT /api/v1/assistant/tasks/{id}", func(w http.ResponseWriter, r *http.Request) {
		var raw map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		_, t, err := s.editTask(r.Context(), r.PathValue("id"), raw, func(t *Task) error {
			if err := s.applyTaskSpace(r, t, raw); err != nil { // moved to another track (schedule_space.go)
				return editStep{err, writeTaskSpaceError}
			}
			return nil
		})
		if err != nil {
			writeEditError(w, err)
			return
		}
		v, _ := s.TaskView(i18n.With(r.Context(), s.deps.RequestLanguage(r)), t.ID)
		apierr.WriteJSON(w, map[string]any{"task": v})
	})
	handle("DELETE /api/v1/assistant/tasks/{id}", s.deleteTaskRoute)
	handle("POST /api/v1/assistant/tasks/{id}/run", s.runTaskRoute)
	handle("POST /api/v1/assistant/tasks/{id}/skip-next", s.skipNextRoute)
	handle("DELETE /api/v1/assistant/tasks/{id}/skip-next", s.skipNextRoute)
	handle("POST /api/v1/assistant/tasks/{id}/fresh", func(w http.ResponseWriter, r *http.Request) {
		t, ok, err := s.ForgetConversation(r.Context(), r.PathValue("id"))
		if err != nil {
			apierr.Write(w, http.StatusServiceUnavailable, err)
			return
		}
		if !ok {
			apierr.Write(w, http.StatusNotFound, i18n.Err("assistant-schedule.gone"))
			return
		}
		apierr.WriteJSON(w, map[string]any{"task": t})
	})
	handle("GET /api/v1/assistant/runs", func(w http.ResponseWriter, r *http.Request) {
		sc, err := s.lockedSchedule(r.Context())
		if err != nil {
			apierr.Write(w, http.StatusServiceUnavailable, err)
			return
		}
		runs := make([]ScheduleRun, 0, len(sc.runs))
		for i := len(sc.runs) - 1; i >= 0; i-- { // newest first
			run := sc.runs[i].Public()
			if ref := r.URL.Query().Get("ref"); ref != "" && run.RefID != ref || run.Phase == PhaseStarting || run.Phase == phaseInterrupted {
				continue // one not sent yet is on its task (active_run)
			}
			runs = append(runs, run)
		}
		sc.mu.Unlock()
		apierr.WriteJSON(w, map[string]any{"runs": runs})
	})

}

func (s *Domain) deleteTaskRoute(w http.ResponseWriter, r *http.Request) {
	ok, err := s.DeleteTask(r.Context(), r.PathValue("id"))
	if err != nil {
		apierr.Write(w, http.StatusServiceUnavailable, err)
		return
	}
	if !ok {
		apierr.Write(w, http.StatusNotFound, i18n.Err("assistant-schedule.gone"))
		return
	}
	apierr.WriteJSON(w, map[string]any{"ok": true})
}

// runTaskRoute is "Run now": the task runs now; a one-off is then Done, a repeating one keeps its schedule.
func (s *Domain) runTaskRoute(w http.ResponseWriter, r *http.Request) {
	t, ok, err := s.ReadTask(r.Context(), r.PathValue("id"))
	if err != nil {
		apierr.Write(w, http.StatusServiceUnavailable, err)
		return
	}
	if !ok {
		apierr.Write(w, http.StatusNotFound, i18n.Err("assistant-schedule.gone"))
		return
	}
	now := s.deps.Clock.Now()
	sess, err := s.RunTask(t, now, now, true, false)
	if errors.Is(err, ErrScheduleSave) || errors.Is(err, ErrScheduleUnavailable) {
		apierr.Write(w, http.StatusServiceUnavailable, err)
		return
	}
	if errors.Is(err, ErrTaskBusy) {
		apierr.Write(w, http.StatusConflict, i18n.Err("assistant-schedule.busy_wait"))
		return
	}
	if err != nil {
		apierr.Call(w, err)
		return
	}
	apierr.WriteJSON(w, map[string]any{"session_id": sess.SessionID, "machine_id": sess.MachineID})
}
