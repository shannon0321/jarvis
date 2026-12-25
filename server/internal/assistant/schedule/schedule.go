package schedule

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule/schedcron"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

type Task struct {
	TodoID string `json:"todo_id,omitempty"`
	// FreshEachRun starts a separate conversation for each recurring run. The last
	// conversation is retained for run history and the existing busy check.
	FreshEachRun bool           `json:"fresh_each_run,omitempty"`
	StateNote    *TaskStateNote `json:"state_note,omitempty"`
	StateRunKey  string         `json:"-"`
	// RunID is set on the dispatched snapshot.
	RunID string `json:"-"`

	ID    string `json:"id"`
	Title string `json:"title"`
	// Icon is the task's mark in the apps' lists (icon.go icons); "" shows its repeat. Set by the templates, the
	// scheduling tools and the default routines; a body or tool call that leaves it out keeps it.
	Icon             string `json:"icon,omitempty"`
	Prompt           string `json:"prompt"`
	PromptSelections bool   `json:"prompt_selections,omitempty"` // owner-approved envelope, never copied from a client Task
	Repeat           string `json:"repeat"`                      // once / daily / interval / cron
	// At is the task's next run.
	At           time.Time `json:"at,omitempty"`
	Time         string    `json:"time,omitempty"`     // daily: "HH:MM" in the user's time zone
	Weekdays     []int     `json:"weekdays,omitempty"` // daily: 1 = Monday … 7 = Sunday; empty = every day
	EveryMinutes int       `json:"every_minutes,omitempty"`
	Cron         string    `json:"cron,omitempty"` // cron: "minute hour day-of-month month day-of-week" or an alias (schedule_cron.go)
	// Until is when a daily, interval or cron task stops, stored in UTC. Zero means unset and is omitted.
	// A one-off ignores it: CheckTask clears it, and the scheduler does not expire a one-off that still has one.
	Until   time.Time `json:"until,omitempty"`
	Enabled bool      `json:"enabled"`
	// Push controls direct Agent delivery (schedule_push.go): "" for each run, "asked" for a report or final reply.
	// Assistant routines use ordinary completion delivery. An update that omits the field keeps its saved value.
	Push string `json:"push,omitempty"`
	// Inbox is what of a run goes into the Inbox (inbox_post.go): "" nothing, "every" a row after every run.
	// Independent of Push. Set where the request has it; a client that leaves it out keeps it.
	Inbox string `json:"inbox,omitempty"`
	// Facts: the run's fixed part is worked out by Persona (briefing.go): what waits for the owner, what happened in the last
	// 12 hours and what is to be verified, listed in one Lark card and pushed as counts, while the model writes only a
	// sentence or two on top. On for the default morning and evening routines (a hub set up before gets it with their
	// current prompt, upgradeDefaultRoutines); an app that leaves it out of a change keeps it.
	Facts bool `json:"facts,omitempty"`
	// Report: a daily report (a dot's): its runs open with the north
	// star's lines. Set in the body of PUT /api/v1/assistant/tasks/{id}; a change
	// that leaves it out keeps it.
	Report bool          `json:"report,omitempty"`
	RunIf  *RoutineCheck `json:"run_if,omitempty"`
	// FactsText is the run's facts as the model is given them (briefing.go); set on the copy a run is made from, never stored.
	FactsText string `json:"-"`
	// The conversation it came from (on MachineID), runs go into it; empty = the task's own conversation.
	MachineID string `json:"machine_id,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	// The task's own conversation, set by the hub (2026-11-01: each run used to start a new one, so "compare with yesterday" had
	// nothing to compare with): the first run starts it on the assistant's machine with RunLauncher, later runs are
	// sent into it. Empty = the next run starts one (the app's "New chat next time"); so does a conversation that is gone or
	// can't be continued (another launcher or machine), and the new one is kept.
	RunMachineID string `json:"run_machine_id,omitempty"`
	RunSessionID string `json:"run_session_id,omitempty"`
	RunLauncher  string `json:"run_launcher,omitempty"`
	// AgentTarget binds a scheduled task directly to a coding Agent (reuse_agent or new_agent)
	// instead of waking a Persona Assistant conversation.
	AgentTarget  *assistantwire.AgentTarget `json:"agent_target,omitempty"`
	RunAgentSpec string                     `json:"run_agent_spec,omitempty"`

	RunExecution *TaskExecution `json:"run_execution,omitempty"`
	// ExecutionMachineID is independent of MachineID, which belongs to the source conversation.
	ExecutionMachineID string         `json:"execution_machine_id,omitempty"`
	Cwd                string         `json:"cwd,omitempty"`
	Execution          *TaskExecution `json:"execution,omitempty"` // resolved view, never trusted from clients
	ExecutionError     string         `json:"execution_error,omitempty"`
	// How claude runs, chosen in the app only (the assistant can't raise its own permissions): "" = the assistant's
	// launcher, Claude Code's default mode, the launcher's effort.
	Launcher       string `json:"launcher,omitempty"`
	Model          string `json:"model,omitempty"`
	ModelRevision  int64  `json:"model_revision,omitempty"`
	PermissionMode string `json:"permission_mode,omitempty"`
	Effort         string `json:"effort,omitempty"`
	// Space is the space of the conversation that set it up (e.g. "health"): a run that starts a conversation
	// starts it there. "" is the assistant's own.
	Space string `json:"space,omitempty"`
	// CreatedBy is "assistant" for tasks Persona set up from a conversation.
	CreatedBy string    `json:"created_by,omitempty"`
	CreatedAt time.Time `json:"created_at,omitempty"`
	// Set by the hub. DisabledAt is when Enabled last became false (or when a routine was created disabled). Zero on a
	// routine saved before this transition was recorded: briefings say the disable time was not recorded, never LastRun.
	DisabledAt time.Time `json:"disabled_at,omitempty"`
	// LastRun is when the latest run started (the scheduler's own mark, saved before the run goes); LastStatus and
	// LastError are set when a run is recorded. The views show them with their own run's time (lastShown).
	LastRun       time.Time `json:"last_run,omitempty"`
	LastSessionID string    `json:"last_session_id,omitempty"`
	LastStatus    string    `json:"last_status,omitempty"` // of the last run: ok / failed / skipped
	LastError     string    `json:"last_error,omitempty"`
	// StatusRun is when the run that LastStatus and LastError describe started; zero: LastRun's (a task stored before
	// it was kept). Stored, never sent: TasksView sends it as last_run (#10182).
	StatusRun time.Time `json:"status_run,omitzero"`
	NextRun   time.Time `json:"next_run,omitempty"`
	// ActiveRun is the run that is starting, running or waiting for its retry; the task view only.
	ActiveRun *ScheduleRun `json:"active_run,omitempty"`
	// SkipNextAt is an owner's pending skip of this exact occurrence. Calendar rules also save its zone.
	SkipNextAt    time.Time `json:"skip_next_at,omitzero"`
	SkipNextZone  string    `json:"skip_next_zone,omitempty"`
	SkipNextToken string    `json:"skip_next_token,omitempty"`
	CanSkipNext   bool      `json:"can_skip_next,omitempty"` // the task view only
	// A cron task's expression in words in the reader's language and its next runs; set on the view (TasksView), never stored.
	CronText string      `json:"cron_text,omitempty"`
	NextRuns []time.Time `json:"next_runs,omitempty"`
	// ArmedAt records the owner's schedule changes. A daily or cron run due before it was never missed (#3816).
	// For interval tasks it distinguishes an explicit start edit from the scheduler advancing At, and a one-off set to
	// another time while a run of it was going out is not used up by that run (recordRun).
	ArmedAt time.Time `json:"armed_at,omitempty"`
}

// DisabledTransition keeps the actual off/on transition. A zero old ID is a newly created routine; the POST route's
// old task already has its generated ID and CreatedAt=now, which is the same case. Legacy zero values stay zero.
func DisabledTransition(old Task, t *Task, now time.Time) {
	if t.Enabled {
		t.DisabledAt = time.Time{}
		return
	}
	created := old.ID == "" || (!old.CreatedAt.IsZero() && old.CreatedAt.Equal(now) && old.LastRun.IsZero())
	if old.Enabled || created {
		t.DisabledAt = now.UTC()
	}
}

// Rearm notes that t starts counting from now when it was just created, switched on, or its daily time, weekdays or
// cron expression changed (old: as it was; a new task's has no ID or is off). Without it the scheduler took the run due
// earlier today for one the hub missed while it was down, and recorded "Persona was down and missed the time" (#3816).
func Rearm(old Task, t *Task, now time.Time) {
	DisabledTransition(old, t, now)
	t.keepSkipFrom(old)
	if t.Repeat == RepeatOnce && t.Enabled && !t.At.Truncate(time.Millisecond).Equal(old.At.Truncate(time.Millisecond)) { // the app sends no finer time back
		t.ArmedAt = now.UTC()
	}
	if !t.Calendar() || !t.Enabled {
		return
	}
	if !old.Enabled || old.Repeat != t.Repeat || old.Time != t.Time || !slices.Equal(old.Weekdays, t.Weekdays) || old.Cron != t.Cron {
		// From the start of this minute: a task set at 10:05:20 for 10:05 (trying it out) still runs now.
		t.ArmedAt = now.UTC().Truncate(time.Minute).Add(-time.Nanosecond)
	}
}

const (
	RepeatOnce     = "once"
	RepeatDaily    = "daily"
	RepeatInterval = "interval"
	RepeatCron     = "cron"
)

// calendar: the task runs at times of day (daily, cron), not some time after the last run. Such a run missed by more
// than DailyCatchUp is skipped, and its message does not say how late it is.
func (t Task) Calendar() bool { return t.Repeat == RepeatDaily || t.Repeat == RepeatCron }

// MinEvery: an interval task runs at most this often (each run is a whole claude turn).
const MinEvery = schedcron.MinEvery

const CronRuns = schedcron.Runs

// MaxEvery: the longest interval, 7 days in minutes (CheckTask); anything rarer is a one-off or a daily task.
const MaxEvery = 7 * 24 * 60

// doneKeep: a once task that ran stays this long (hidden in the app), so a run re-scheduling itself keeps its
// settings (scheduleOwn).
const doneKeep = 24 * time.Hour

// kind is what the history calls it (the app's "Run history", from before tasks were one list).
func (t Task) Kind() string {
	if t.Repeat == RepeatOnce {
		return "followup"
	}
	return "routine"
}

// Label is how the task is called in what the assistant reads, titles and the snapshot (Chinese, as the prompts).
func (t Task) Label() string { return t.LabelIn(i18n.Default) }

// LabelIn uses the person's language for fallback names.
func (t Task) LabelIn(l i18n.Lang) string {
	if t.Title != "" {
		return t.Title
	}
	if t.Repeat == RepeatOnce {
		return i18n.T(l, "assistant-schedule.followup")
	}
	prefix, body := t.PromptParts()
	Label := textfmt.Clip(textfmt.OneLine(body), 30)
	if Label == "" && prefix != "" {
		return i18n.T(l, "assistant-schedule.task_label")
	}
	return Label
}

// Done: a once task that already ran.
func (t Task) Done() bool { return t.Repeat == RepeatOnce && !t.Enabled && !t.LastRun.IsZero() }

// started marks a run of t starting at now. LastRun moves at once, while the outcome stays the last run's until this
// one is recorded: StatusRun keeps that run's start, so no view shows this run's time with the last run's outcome
// (#10182). A run lost to a hub restart before it was recorded leaves it so: the last outcome with its own time.
func (t *Task) Started(now time.Time) {
	if t.StatusRun.IsZero() {
		t.StatusRun = t.LastRun // stored before StatusRun was kept: the outcome is LastRun's
	}
	t.LastRun = now.UTC()
}

// ended sets the outcome of the run at its start time: a record's own start (an automatic retry's is the retry's), so
// the outcome keeps its own run's time even when LastRun has moved to a run that ended without recording one, such as
// a Run now that never started its conversation. A zero of (a record without one) falls back to LastRun.
func (t *Task) ended(status, errText string, of time.Time) {
	if of.IsZero() {
		of = t.LastRun
	}
	t.LastStatus, t.LastError, t.StatusRun = status, errText, of.UTC()
}

// lastShown is when the run that LastStatus and LastError describe started, the time every view shows with them:
// StatusRun, which a newer run's start leaves alone until that run is recorded (or lost to a restart); LastRun for a
// task stored before StatusRun was kept, or one with no outcome yet.
func (t Task) LastShown() time.Time {
	if !t.StatusRun.IsZero() {
		return t.StatusRun
	}
	return t.LastRun
}

// Next returns the next occurrence after the given time (for a one-off or an interval, the time it is set to), or zero
// when the task is off or ends before it.
func (t Task) Next(after time.Time, loc *time.Location) time.Time {
	if !t.Enabled {
		return time.Time{}
	}
	at := t.At
	if t.Calendar() {
		at = t.occurrences(loc)(after)
	}
	if t.endedBy(at) {
		return time.Time{}
	}
	return at
}

// endedBy: a repeating task no longer runs at at, its end time included. A one-off has no end time.
func (t Task) endedBy(at time.Time) bool {
	return t.Repeat != RepeatOnce && !t.Until.IsZero() && !at.Before(t.Until)
}

// occurrences is the rule of a calendar task: the first occurrence strictly after a time, zero when there is none.
func (t Task) occurrences(loc *time.Location) func(after time.Time) time.Time {
	if t.Repeat == RepeatDaily {
		return func(after time.Time) time.Time { return NextRun(t, after, loc) }
	}
	rule, err := schedcron.Parse(t.Cron)
	if err != nil { // CheckTask refuses it; one stored before a stricter check never runs
		return func(time.Time) time.Time { return time.Time{} }
	}
	return func(after time.Time) time.Time { return rule.Next(after, loc) }
}

// calendarLookBack is how far back a missed calendar occurrence is still found (and then recorded as missed).
const calendarLookBack = 36 * time.Hour

// dueAt is the occurrence of an enabled task that is due at now, if one is. Several missed while the manager was down
// count once, as the latest of them. A calendar task owes what came after its last run and after it was
// switched on or retimed (#3816); one from before either was recorded is only looked back for two minutes (#664).
func (t Task) dueAt(now time.Time, loc *time.Location) (at time.Time, due bool) {
	if !t.Calendar() {
		return t.At, !t.At.After(now)
	}
	from := t.LastRun
	if t.ArmedAt.After(from) {
		from = t.ArmedAt
	}
	if from.IsZero() {
		from = now.Add(-2 * time.Minute)
	}
	if oldest := now.Add(-calendarLookBack); from.Before(oldest) {
		from = oldest
	}
	next := t.occurrences(loc)
	for n := next(from); !n.IsZero() && !n.After(now); n = next(n) {
		at, due = n, true
	}
	return at, due
}

// Routine and Followup are the lists from before 2026-10-31, read once to move them into tasks.
type Routine struct {
	ID            string    `json:"id"`
	Title         string    `json:"title"`
	Prompt        string    `json:"prompt"`
	Time          string    `json:"time"`
	Weekdays      []int     `json:"weekdays,omitempty"`
	Enabled       bool      `json:"enabled"`
	CreatedBy     string    `json:"created_by,omitempty"`
	LastRun       time.Time `json:"last_run,omitempty"`
	LastSessionID string    `json:"last_session_id,omitempty"`
	LastStatus    string    `json:"last_status,omitempty"`
	LastError     string    `json:"last_error,omitempty"`
	Facts         bool      `json:"facts,omitempty"`
}

type Followup struct {
	ID        string    `json:"id"`
	At        time.Time `json:"at"`
	Title     string    `json:"title,omitempty"`
	Prompt    string    `json:"prompt"`
	MachineID string    `json:"machine_id"`
	SessionID string    `json:"session_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// ScheduleRun is one entry of the history: a task that ran, failed to start, or was skipped.
type ScheduleRun struct {
	Conversation          string         `json:"conversation,omitempty"` // source / resumed / new
	ConversationReason    string         `json:"conversation_reason,omitempty"`
	TargetMode            string         `json:"target_mode,omitempty"` // reuse_agent / new_agent (omitted for Assistant runs)
	Execution             *TaskExecution `json:"execution,omitempty"`
	CompatibilityFallback string         `json:"compatibility_fallback,omitempty"`
	ID                    string         `json:"id"`
	Kind                  string         `json:"kind"`   // routine / followup (Task.kind)
	RefID                 string         `json:"ref_id"` // the task's id
	Title                 string         `json:"title"`
	Due                   time.Time      `json:"due"` // when it was meant to run (the tap for "Run now")
	At                    time.Time      `json:"at"`  // when it ran
	Status                string         `json:"status"`
	Error                 string         `json:"error,omitempty"`
	RunIfError            string         `json:"run_if_error,omitempty"`
	ConditionSkipped      bool           `json:"condition_skipped,omitempty"`
	OwnerSkipped          bool           `json:"owner_skipped,omitempty"`
	BusySkipped           bool           `json:"busy_skipped,omitempty"`
	Manual                bool           `json:"manual,omitempty"` // "Run now"
	MachineID             string         `json:"machine_id,omitempty"`
	SessionID             string         `json:"session_id,omitempty"`
	// Retried: this run is the automatic retry after a failure (so a retry that fails again does not retry forever).
	Retried bool `json:"retried,omitempty"`
	// DeliveryUnknown: the send may have reached the agent without a conversation receipt; it also cancels older retries.
	DeliveryUnknown bool `json:"delivery_unknown,omitempty"`
	// NotReady: skipped because a required computer or model was not ready, including temporary offline states.
	// It stays in the history but neither counts toward nor ends a failure streak (schedule_streak.go).
	NotReady bool `json:"not_ready,omitempty"`
	// StreakTold: this run made its task's streak of runs that did not go through long enough to tell the user, who
	// was told then (schedule_streak.go): the rest of that streak is not told again.
	StreakTold bool `json:"streak_told,omitempty"`
	// Ended: the task reached its end time and was turned off. Not a missed run: it does not count toward the
	// streak of runs that did not go through, and it ends that streak (schedule_streak.go).
	Ended bool `json:"ended,omitempty"`
	// StartedAt is when the scheduler started this run (the task's LastRun then; "Run now"'s tap): a run that finishes
	// after a newer one started is history only, it does not overwrite the newer one's status (RecordRun).
	StartedAt time.Time `json:"started_at,omitzero"`
	// Phase is where a run that has not settled yet stands (run.go); empty once Status is its outcome.
	Phase string `json:"phase,omitempty"`
	// RetryAt is when this failed run goes once more by itself.
	RetryAt time.Time `json:"retry_at,omitzero"`
	// Reported: the run's Agent already told the owner itself (report_to_supervisor).
	Reported bool `json:"reported,omitempty"`
	// State is the run's slot for the state it hands to the next one (state_note.go). Stored, never sent.
	State *RunState `json:"state,omitempty"`
	// Queued: its Agent was on a turn when the message went in, so it waited there to be read. Stored, never sent.
	Queued bool `json:"queued,omitempty"`
}

const (
	RunOK      = "ok"
	RunFailed  = "failed"
	RunSkipped = "skipped"
)

// MaxRuns: how much history is kept.
const MaxRuns = 200

const (
	TasksKey     = "assistant.tasks"
	RoutinesKey  = "assistant.routines"  // before 2026-10-31
	FollowupsKey = "assistant.followups" // before 2026-10-31
	RunsKey      = "assistant.runs"
	// BriefFallbacksKey is durable idempotency for model-failure facts cards, independent of the bounded run history.
	BriefFallbacksKey = "assistant.brief_fallbacks"
)

type schedule struct {
	mu     sync.Mutex
	loaded bool // false after a failed read: nothing is saved over what Postgres has, the next call reads again
	tasks  []Task
	runs   []ScheduleRun // newest last
	// briefFallbacks: routine+due receipts persisted before a fallback is sent, so retries and restarts cannot repeat it.
	briefFallbacks map[string]time.Time
	wake           chan struct{} // the list changed: ScheduleLoop recomputes when to wake up
	// resume: runs the manager before this one left open, taken over by the first RunDue (resumeRuns).
	resume []string
	// held: by task, until when its due run waits for the owner (RunDue, relay_presence.go runHold); in memory only.
	held map[string]time.Time
	// inflight: dispatches RunDue started that are not over yet.
	inflight sync.WaitGroup
	// waitTold: by task, the wait on the user its skip was pushed for (tellWaitingSkip, waitKey): a patrol every 30
	// minutes behind one card is pushed once. Another wait (the old turn answered, then stopped at a new card) is
	// news again; a skip that finds the conversation no longer waiting, a run going in, or the task deleted clears it.
	// In memory only: a hub restart pushes a wait once more.
	waitTold map[string]string
	// deletedBy: by deleted task, the conversation whose schedule_cancel deleted it, and when
	// (DeleteTaskFrom). That conversation's run asking for the task again is its own call, not the run bringing back
	// what the user or another conversation deleted (scheduleOwn, #9090). Kept for RunWatchTimeout, in memory only:
	// after a hub restart a deletion is taken as the user's, as before.
	deletedBy map[string]taskDeletion
}

// taskDeletion is who deleted a task: the conversation (session id) whose tool did, at that time.
type taskDeletion struct {
	session string
	at      time.Time
}

// missedRuns returns scheduled failures that have not been followed by a successful run.
// The caller must hold sc.mu. Runs are appended when they end, so compare start times
// across the whole history, using append order only to break equal-time ties.
func (sc *schedule) missedRuns(since time.Time) []ScheduleRun {
	var missed []ScheduleRun
	for i, r := range sc.runs {
		if r.At.Before(since) || (r.Status != RunFailed && r.Status != RunSkipped) || r.Manual || r.ConditionSkipped || r.OwnerSkipped || r.BusySkipped {
			continue
		}
		recovered := false
		for j, o := range sc.runs {
			if o.RefID == r.RefID && o.Status == RunOK && o.Phase == "" &&
				(o.At.After(r.At) || (o.At.Equal(r.At) && j > i)) {
				recovered = true
				break
			}
		}
		if !recovered {
			missed = append(missed, r)
		}
	}
	return missed
}

// DefaultRoutines are the tasks a new hub starts with, titled in l (the user edits them as their own afterwards).
func DefaultRoutines(l i18n.Lang) []Routine {
	weekdays := []int{1, 2, 3, 4, 5}
	return []Routine{
		{ID: "morning", Title: i18n.T(l, "assistant-schedule.morning"), Time: "09:00", Weekdays: weekdays, Enabled: true, Prompt: prompts.RenderMorningRoutine(), Facts: true},
		{ID: "evening", Title: i18n.T(l, "assistant-schedule.evening"), Time: "21:30", Weekdays: weekdays, Enabled: false, Prompt: prompts.RenderEveningRoutine(), Facts: true},
	}
}

// tasksFrom moves the old lists into one, ids, times and last runs kept.
func tasksFrom(routines []Routine, followups []Followup) []Task {
	out := make([]Task, 0, len(routines)+len(followups))
	for _, r := range routines {
		out = append(out, Task{ID: r.ID, Title: r.Title, Prompt: r.Prompt, Repeat: RepeatDaily, Time: r.Time, Weekdays: r.Weekdays,
			Enabled: r.Enabled, CreatedBy: r.CreatedBy, LastRun: r.LastRun, LastSessionID: r.LastSessionID, LastStatus: r.LastStatus,
			LastError: r.LastError, Facts: r.Facts, Icon: defaultRoutineIcons[r.ID]})
	}
	for _, f := range followups {
		out = append(out, Task{ID: f.ID, Title: f.Title, Prompt: StripScheduleHeader(f.Prompt), Repeat: RepeatOnce, At: f.At, Enabled: true,
			MachineID: f.MachineID, SessionID: f.SessionID, CreatedBy: "assistant", CreatedAt: f.CreatedAt})
	}
	return out
}

// ErrScheduleUnavailable: the scheduled tasks could not be read from the database yet.
var ErrScheduleUnavailable = i18n.Err("assistant-schedule.unavailable")

var ErrScheduleSave = i18n.Err("assistant-schedule.save_failed")

// loadSchedule reads the task list and the run history once. A failed read leaves the schedule unloaded, so the next
// call reads again and saveLocked writes nothing: saving the defaults then would overwrite the stored tasks.
func (s *Domain) loadSchedule(ctx context.Context) *schedule {
	sc := &s.state
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if sc.loaded {
		return sc
	}
	_ = s.restoreLocked(ctx, sc, s.deps.Store())
	return sc
}

// Restore reads a complete schedule before replacing the durable state in memory. The next RunDue takes over the runs
// it finds open.
func (s *Domain) Restore(ctx context.Context, store Store) error {
	sc := &s.state
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return s.restoreLocked(ctx, sc, store)
}

func (s *Domain) restoreLocked(ctx context.Context, sc *schedule, st Store) error {
	if st == nil {
		sc.loaded = true
		sc.tasks = tasksFrom(DefaultRoutines(s.deps.Language(ctx)), nil)
		sc.runs, sc.resume, sc.briefFallbacks = nil, nil, map[string]time.Time{}
		return nil
	}
	var tasks []Task
	ok, err := st.Setting(ctx, TasksKey, &tasks)
	if err != nil {
		s.deps.Logf("load tasks: %v", err)
		return err
	}
	if !ok || tasks == nil {
		// First start with one list: move the routines and follow-ups over, then empty the old follow-ups so an
		// older hub started again can't run them a second time.
		routines := DefaultRoutines(s.deps.Language(ctx))
		var rs []Routine
		ok, err := st.Setting(ctx, RoutinesKey, &rs)
		if err != nil {
			s.deps.Logf("load routines: %v", err)
			return err
		}
		if ok {
			routines = rs
		}
		var fs []Followup
		if _, err := st.Setting(ctx, FollowupsKey, &fs); err != nil {
			s.deps.Logf("load follow-ups: %v", err)
			return err
		}
		tasks = tasksFrom(routines, fs)
		if err := st.PutSetting(ctx, TasksKey, tasks); err != nil {
			s.deps.Logf("save tasks: %v", err)
			return err
		}
		if len(fs) > 0 {
			if err := st.PutSetting(ctx, FollowupsKey, []Followup{}); err != nil {
				s.deps.Logf("empty the old follow-ups: %v", err)
			}
		}
		s.deps.Logf("schedule: %d routines and %d follow-ups moved into one task list", len(routines), len(fs))
	}
	var runs []ScheduleRun
	if _, err := st.Setting(ctx, RunsKey, &runs); err != nil {
		s.deps.Logf("load schedule runs: %v", err)
		return err
	}
	var resume []string
	for i := range runs {
		if runs[i].Phase == PhaseStarting {
			runs[i].Phase = phaseInterrupted
		}
		if runs[i].Phase != "" || runs[i].State != nil {
			resume = append(resume, runs[i].ID)
		}
	}
	var briefFallbacks map[string]time.Time
	if _, err := st.Setting(ctx, BriefFallbacksKey, &briefFallbacks); err != nil {
		s.deps.Logf("load briefing fallback receipts: %v", err)
		return err
	}
	if briefFallbacks == nil {
		briefFallbacks = map[string]time.Time{}
	}
	sc.tasks, sc.runs, sc.resume, sc.briefFallbacks, sc.loaded = tasks, runs, resume, briefFallbacks, true
	upgraded := slices.Clone(sc.tasks)
	prompted, marked := upgradeDefaultRoutines(upgraded), markDefaultRoutines(upgraded)
	if prompted || marked {
		if err := s.saveTo(st, sc, change{tasks: upgraded}); err == nil {
			s.deps.Logf("schedule: the default morning / evening briefings brought up to date (prompts %t, icons %t)", prompted, marked)
		}
	}
	return nil
}

// upgradeDefaultRoutines gives the default daily tasks (morning, evening) the current default prompt when what they
// hold is byte for byte an earlier default: a hub set up before kept the old one for good, and with it the task's facts
// (the current default prompt writes only a summary on top of them). A prompt the user (or the assistant) changed in any
// way is left alone, and so is the task's facts setting.
func upgradeDefaultRoutines(tasks []Task) bool {
	changed := false
	for i := range tasks {
		t := &tasks[i]
		var cur string
		var former []string
		switch t.ID {
		case "morning":
			cur, former = prompts.RenderMorningRoutine(), FormerMorningRoutines()
		case "evening":
			cur, former = prompts.RenderEveningRoutine(), FormerEveningRoutines()
		default:
			continue
		}
		if t.Prompt != cur && slices.Contains(former, t.Prompt) {
			t.Prompt, t.Facts, changed = cur, true, true
		}
	}
	return changed
}

// lockedSchedule returns the schedule locked, or ErrScheduleUnavailable (and nothing locked) while it could not be
// read: a change made then would only live in memory and be lost on the next successful read, and a view of it would
// show no tasks at all. Writes fail (503 for the app, an error for the assistant's tools), the scheduler skips its turn.
func (s *Domain) lockedSchedule(ctx context.Context) (*schedule, error) {
	sc := s.loadSchedule(ctx)
	sc.mu.Lock()
	if !sc.loaded {
		sc.mu.Unlock()
		return nil, ErrScheduleUnavailable
	}
	return sc, nil
}

// ScheduleReadable is lockedSchedule for a view: nil once the schedule was read (it stays read).
func (s *Domain) ScheduleReadable(ctx context.Context) error {
	sc, err := s.lockedSchedule(ctx)
	if err == nil {
		sc.mu.Unlock()
	}
	return err
}

// change is what one save replaces: the task list, the history, and a document of another owner that has to go with
// them. A nil one stays as it is.
type change struct {
	tasks []Task
	runs  []ScheduleRun
	with  map[string]any
}

// saveLocked persists a change in one write before publishing it; sc.mu is held throughout. Callers making a reversible
// change pass clones, so a failed write leaves the live lists untouched. Outcomes already observed pass the live lists:
// a storage outage cannot undo work or hide its result.
func (s *Domain) saveLocked(sc *schedule, c change) error {
	if !sc.loaded {
		return ErrScheduleUnavailable
	}
	return s.saveTo(s.deps.Store(), sc, c)
}

func (s *Domain) saveTo(st Store, sc *schedule, c change) error {
	docs := map[string]any{}
	maps.Copy(docs, c.with)
	if c.tasks != nil {
		docs[TasksKey] = c.tasks
	}
	if c.runs != nil {
		docs[RunsKey] = c.runs
	}
	if st != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := putDocs(ctx, st, docs); err != nil {
			s.deps.Logf("save the schedule: %v", err)
			return ErrScheduleSave
		}
	}
	if c.tasks != nil {
		sc.tasks = c.tasks
	}
	if c.runs != nil {
		sc.runs = c.runs
	}
	return nil
}

// putDocs writes docs in one transaction. A store without one writes the task list first: what it consumed must not
// run again.
func putDocs(ctx context.Context, st Store, docs map[string]any) error {
	if batch, ok := st.(interface {
		PutSettings(context.Context, map[string]any) error
	}); ok {
		return batch.PutSettings(ctx, docs)
	}
	if tasks, ok := docs[TasksKey]; ok {
		if err := st.PutSetting(ctx, TasksKey, tasks); err != nil {
			return err
		}
	}
	for key, doc := range docs {
		if key != TasksKey {
			if err := st.PutSetting(ctx, key, doc); err != nil {
				return err
			}
		}
	}
	return nil
}

func (sc *schedule) indexLocked(id string) int {
	return slices.IndexFunc(sc.tasks, func(t Task) bool { return t.ID == id })
}

// ScheduledTask is task id as the schedule holds it now.
func (s *Domain) ScheduledTask(ctx context.Context, id string) (Task, bool) {
	sc, err := s.lockedSchedule(ctx)
	if err != nil {
		return Task{}, false
	}
	defer sc.mu.Unlock()
	if i := sc.indexLocked(id); i >= 0 {
		return sc.tasks[i], true
	}
	return Task{}, false
}

func NextRun(t Task, after time.Time, loc *time.Location) time.Time {
	return schedcron.NextDaily(t.Time, t.Weekdays, after, loc)
}

// applyUntil sets t.Until when the request carried the field. Absent does nothing; null clears it.
func applyUntil(t *Task, at time.Time, has, clear bool) {
	if !has {
		return
	}
	if clear {
		t.Until = time.Time{}
		return
	}
	t.Until = at.UTC()
}

// stopsAt is the reply suffix for a repeating task that has an end time. Empty when it does not, so the
// reply stays what it was.
func stopsAt(t Task, loc *time.Location) string {
	if t.Repeat == RepeatOnce || t.Until.IsZero() {
		return ""
	}
	return " Stops at " + t.Until.In(loc).Format("2006-01-02 15:04") + "."
}

// scheduleHeader is the first line of a run's message (TaskPrompt, prompts/assistant/task_run.md) and the notes under it. A patrol told to
// "schedule the next one with the same prompt" copies them along; they are dropped so they don't pile up.
var scheduleHeader = lazyre.New(`^(?:⏰[^\n]*\((?:a follow-up you scheduled|scheduled task[^\n)]*)\)|\(It was due at[^\n]*\)|\(Persona runs it again on time[^\n]*\)|\(It is time again[^\n]*\)|\(This task notifies the user only when you call notify_user[^\n]*\)|\(This task is set to put[^\n]*\)|` + legacyScheduleHeader + `)\s*`)

// legacyScheduleHeader is the same in the Chinese the template rendered before: prompts copied along then still hold it.
// i18n-ignore: recognize the exact persisted schedule header on replay.
const legacyScheduleHeader = `⏰[^\n]*（[^\n]*(?:跟进|定时任务)[^\n]*）|（本该[^\n]*）|（(?:Persona|Persona) 会[^\n]*）|（又到时间了[^\n]*）|（这个任务只在你用 notify_user[^\n]*）|（没有变化就立即结束，不做长汇报。）|（Saved state from this scheduled task[^\n]*）|（At the end of this run, if the task state changed,[^\n]*）`

func StripScheduleHeader(p string) string {
	p = strings.TrimSpace(p)
	prefix, body := TaskPromptBody(p)
	body = prompts.StripPersonaEnvelope(body)
	if !scheduleHeader.MatchString(body) {
		return p
	}
	for {
		loc := scheduleHeader.FindStringIndex(body)
		if loc == nil {
			if prefix != "" {
				return strings.TrimSpace(prefix + "\n\n" + body)
			}
			return body
		}
		body = strings.TrimSpace(body[loc[1]:])
	}
}

// ruleText is the schedule in words, for the tools' replies and list_followups.
func ruleText(t Task, loc *time.Location) string {
	switch t.Repeat {
	case RepeatDaily:
		return schedcron.WeekdayText(t.Weekdays) + " " + t.Time
	case RepeatInterval:
		return "every " + schedcron.EveryText(t.EveryMinutes)
	case RepeatCron:
		if text := schedcron.TextOf(t.Cron, i18n.En); text != "" {
			return "cron `" + t.Cron + "` (" + text + ")"
		}
		return "cron `" + t.Cron + "`"
	}
	return "once at " + t.At.In(loc).Format("01-02 15:04 Mon")
}

func SameText(a, b string) bool {
	return a != "" && textfmt.OneLine(StripScheduleHeader(a)) == textfmt.OneLine(StripScheduleHeader(b))
}

var LauncherName = lazyre.New(`^[A-Za-z_][A-Za-z0-9_-]*$`)

// CheckTask validates what the app or a tool set and tidies it (weekdays sorted, every day = none); the messages
// are for the app.
func CheckTask(t *Task, now time.Time) error {
	t.Title, t.Prompt = strings.TrimSpace(t.Title), strings.TrimSpace(t.Prompt)
	if t.Prompt == "" {
		return i18n.Err("assistant-schedule.prompt_empty")
	}
	if t.Repeat != RepeatCron {
		t.Cron = ""
	}
	switch t.Repeat {
	case RepeatDaily:
		if !schedcron.HHMM.MatchString(t.Time) {
			return i18n.Err("assistant-schedule.time_format", i18n.Args{"time": strconv.Quote(t.Time)})
		}
		if t.Title == "" {
			return i18n.Err("assistant-schedule.daily_title")
		}
		var days []int
		for _, d := range t.Weekdays {
			if d < 1 || d > 7 {
				return fmt.Errorf("weekday %d: use 1 = Monday … 7 = Sunday", d)
			}
			if !slices.Contains(days, d) {
				days = append(days, d)
			}
		}
		sort.Ints(days)
		if len(days) == 7 {
			days = nil
		}
		t.Weekdays, t.At, t.EveryMinutes = days, time.Time{}, 0
	case RepeatInterval:
		if t.EveryMinutes < MinEvery || t.EveryMinutes > MaxEvery {
			return i18n.Err("assistant-schedule.interval_range", i18n.Args{"min": MinEvery})
		}
		if t.At.IsZero() {
			t.At = now.Add(time.Duration(t.EveryMinutes) * time.Minute)
		}
		t.Time, t.Weekdays = "", nil
	case RepeatOnce:
		if t.At.IsZero() {
			return i18n.Err("assistant-schedule.pick_time")
		}
		if t.Enabled && t.At.Before(now.Add(-time.Minute)) {
			return i18n.Err("assistant-schedule.time_passed")
		}
		t.Time, t.Weekdays, t.EveryMinutes = "", nil, 0
	case RepeatCron:
		r, err := schedcron.Parse(t.Cron)
		if err != nil {
			return err
		}
		t.Cron, t.Time, t.Weekdays, t.At, t.EveryMinutes = r.Expr, "", nil, time.Time{}, 0
	default:
		return fmt.Errorf("unknown repeat %q (once / daily / interval / cron)", t.Repeat)
	}
	if err := checkPush(t.Push); err != nil {
		return err
	}
	if err := checkInbox(t.Inbox); err != nil {
		return err
	}
	if t.Launcher != "" && !LauncherName.MatchString(t.Launcher) {
		return i18n.Err("assistant-schedule.bad_launcher", i18n.Args{"launcher": strconv.Quote(t.Launcher)})
	}
	if t.PermissionMode != "" && !slices.Contains(proto.PermissionModes, t.PermissionMode) {
		return i18n.Err("assistant-schedule.bad_permission_mode", i18n.Args{"mode": strconv.Quote(t.PermissionMode)})
	}
	if !modelcatalog.LevelWord(t.Effort) { // the launcher is asked where its computer is known (validateModel)
		return i18n.Err("assistant-schedule.bad_effort", i18n.Args{"effort": strconv.Quote(t.Effort)})
	}
	return checkUntil(t, now)
}

// checkUntil is the end-time rule. A one-off drops it. An enabled daily or interval task cannot be saved
// with an end time more than a minute ago (the same grace as a one-off's at). A disabled task may keep a past one.
func checkUntil(t *Task, now time.Time) error {
	if t.Repeat == RepeatOnce {
		t.Until = time.Time{}
		return nil
	}
	if t.Until.IsZero() {
		return nil
	}
	t.Until = t.Until.UTC()
	if t.Enabled && t.Until.Before(now.Add(-time.Minute)) {
		return i18n.Err("assistant-schedule.until_passed")
	}
	return nil
}

// dropStaleUntil forgets an end time that has already passed when this save did not mention it. The list switch and a
// client that does not know the field omit until; keeping a past one would make turning the task back on fail.
// An explicit past end time is still refused by checkUntil.
func dropStaleUntil(t *Task, sent bool, now time.Time) {
	if sent || !t.Enabled || t.Repeat == RepeatOnce || t.Until.IsZero() {
		return
	}
	if t.Until.Before(now.Add(-time.Minute)) {
		t.Until = time.Time{}
	}
}

// ScheduleLoop starts due tasks. It sleeps until the next one is due (at most scheduleIdle, so a time zone change is
// picked up) and wakes early when the list changes; the old 20-second poll ran follow-ups up to 20 seconds late
// (measured: 21 s on 2026-10-30).
func (s *Domain) ScheduleLoop(ctx context.Context) {
	wake := s.state.wakeup()
	for {
		now := s.deps.Clock.Now()
		wait := scheduleIdle
		// A mesh member's tasks wait while the center runs the group's. Nothing here moves a past
		// one-off or interval task on, so its time stays past: a member only checks again at the idle wake-up (or
		// when the list changes), not every 50 ms.
		if !s.deps.Dispatch.Standby(ctx) {
			s.RunDue(ctx, now)
			if next := s.NextDue(ctx, now); !next.IsZero() && next.Sub(now) < wait {
				wait = max(next.Sub(now), 50*time.Millisecond)
				if !next.After(now) {
					wait = time.Second // RunDue moves a due task on; one still past could not run (its list was not read): retry, not spin
				}
			}
		}
		t := s.deps.Clock.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-wake:
			t.Stop()
		case <-t.Done():
		}
	}
}

const scheduleIdle = 30 * time.Second

func (sc *schedule) wakeup() chan struct{} {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if sc.wake == nil {
		sc.wake = make(chan struct{}, 1)
	}
	return sc.wake
}

// NextDue is the earliest moment the scheduler has something to do: an occurrence, a retry or an end time. Zero when
// nothing is scheduled.
func (s *Domain) NextDue(ctx context.Context, now time.Time) time.Time {
	loc := s.deps.Location(ctx)
	sc, err := s.lockedSchedule(ctx)
	if err != nil {
		return time.Time{} // read again on the next idle wake-up
	}
	defer sc.mu.Unlock()
	var next time.Time
	consider := func(at time.Time) {
		if !at.IsZero() && (next.IsZero() || at.Before(next)) {
			next = at
		}
	}
	for _, t := range sc.tasks {
		if until, ok := sc.held[t.ID]; ok && until.After(now) {
			consider(until) // held for the owner (RunDue): looked at again when the hold ends
		} else {
			consider(t.Next(now, loc))
		}
		if t.skipMatches(loc) {
			consider(t.SkipNextAt) // consume even if the conversation is held; retry if the durable write failed
		}
		if t.Enabled && t.Repeat != RepeatOnce {
			consider(t.Until)
		}
	}
	for _, r := range sc.runs {
		consider(r.RetryAt)
	}
	return next
}

// DailyCatchUp is how late a calendar task still runs (the hub was down at its time); later it is skipped and recorded.
const DailyCatchUp = 30 * time.Minute

var (
	errMissed = i18n.Err("assistant-schedule.missed")
	errEnded  = i18n.Err("assistant-schedule.until")
)

// RunDue is the one place scheduled work starts: what is due at now, and the retries whose time has come. The tasks it
// consumes and the runs it admits are saved in one write before anything is sent, so a failed save leaves the batch due
// and a restart neither repeats an occurrence nor loses it unseen.
func (s *Domain) RunDue(ctx context.Context, now time.Time) {
	loc := s.deps.Location(ctx)
	present := s.deps.Dispatch.OwnerPresence(now) // read before schedule.mu
	sc, err := s.lockedSchedule(ctx)
	if err != nil {
		return // this turn is skipped: a task run now could not be marked as run
	}
	if resume := sc.resume; len(resume) > 0 {
		sc.resume = nil
		sc.mu.Unlock()
		s.resumeRuns(ctx, resume)
		if sc, err = s.lockedSchedule(ctx); err != nil {
			return
		}
	}
	type sending struct {
		t   Task
		run ScheduleRun
	}
	type telling struct {
		t   Task
		n   int
		run ScheduleRun
	}
	var due []sending
	var told []telling
	changed := false
	tasks, runs := slices.Clone(sc.tasks), slices.Clone(sc.runs)
	record := func(run ScheduleRun) {
		runs, changed = putRun(runs, run), true
		i := runIndex(runs, run.ID)
		if t, n, tell := sc.tellStreak(runs, i); tell {
			told = append(told, telling{t, n, runs[i]})
		}
	}
	skip := func(t *Task, at time.Time, why error) ScheduleRun {
		run := s.skipped(s.newRun(*t, at, now, false, false), why)
		run.At = now.UTC()
		t.ended(RunSkipped, run.Error, now)
		return run
	}
	admit := func(t *Task, at time.Time, retried bool) {
		if startingRun(runs, t.ID) {
			record(skip(t, at, ErrTaskBusy))
			return
		}
		run := s.newRun(*t, at, now, false, retried)
		record(run)
		due = append(due, sending{*t, run})
	}

	held := map[string]time.Time{}
	for i := range tasks {
		t := &tasks[i]
		if !t.SkipNextAt.IsZero() {
			switch {
			case !t.skipMatches(loc):
				t.clearSkip()
				changed = true
			case !t.SkipNextAt.After(now):
				record(t.ConsumeOwnerSkip(s.deps.Language(ctx), "run_"+s.deps.NewID(4)))
			}
		}
		if !t.Enabled {
			continue
		}
		// End time reached: turn it off and record a skip. Do not run, and do not move At.
		if t.endedBy(now) {
			t.Enabled, t.DisabledAt = false, now.UTC()
			t.Started(now)
			run := skip(t, t.Until, errEnded)
			run.Ended = true
			record(run)
			continue
		}
		at, owed := t.dueAt(now, loc)
		if !owed {
			continue
		}
		if t.Repeat == RepeatOnce && startingRun(runs, t.ID) {
			held[t.ID] = now.Add(scheduleIdle) // a Run now is going out: it stays due until that one has gone, or has not
			continue
		}
		// A run that goes into a conversation the owner is talking in waits (relay_presence.go runHold): it stays due,
		// nothing of it is consumed or recorded, and NextDue looks again when the hold ends. One that is only looked
		// back for two minutes (dueAt) would be lost by waiting.
		if anchored := !t.Calendar() || !t.LastRun.IsZero() || !t.ArmedAt.IsZero(); anchored {
			if h := s.deps.Dispatch.RunHold(present, *t, at, now); h > 0 {
				held[t.ID] = now.Add(h)
				continue
			}
		}
		t.Started(now)
		switch t.Repeat {
		case RepeatOnce:
			t.Enabled = false
		case RepeatInterval:
			every := time.Duration(t.EveryMinutes) * time.Minute
			if t.At = t.At.Add(every); !t.At.After(now) {
				t.At = now.Add(every).UTC() // missed several: once now, then on from here
			}
		}
		if t.Calendar() && now.Sub(at) >= DailyCatchUp { // rather than a stale morning briefing at noon
			record(skip(t, at, errMissed))
			continue
		}
		admit(t, at, false)
	}
	sc.held = held

	var retries []ScheduleRun
	for i := range runs {
		if at := runs[i].RetryAt; !at.IsZero() && !at.After(now) {
			retries = append(retries, runs[i])
			runs[i].RetryAt, changed = time.Time{}, true
		}
	}
	for _, failed := range retries {
		i := slices.IndexFunc(tasks, func(t Task) bool { return t.ID == failed.RefID })
		var cur Task
		if i >= 0 {
			cur = tasks[i]
		}
		if why := retryCancelled(cur, i >= 0, failed, runs, now); why != "" {
			s.deps.Logf("task %s: %s since its run failed; not retried", failed.RefID, why)
			continue
		}
		at := now
		if cur.Facts || cur.Report {
			at = failed.Due // the fallback receipt of a briefing is of its occurrence
		}
		admit(&tasks[i], at, true)
	}

	// A one-off that ran a day ago is only history now.
	kept := slices.DeleteFunc(tasks, func(t Task) bool { return t.Done() && now.Sub(t.LastRun) > doneKeep })
	changed = changed || len(kept) < len(sc.tasks)
	if changed {
		err = s.saveLocked(sc, change{tasks: kept, runs: runs})
	}
	sc.mu.Unlock()
	if !changed || err != nil {
		return // a failed save consumed nothing of this batch: it stays due for the next turn
	}
	s.BroadcastSchedule()
	for _, n := range told {
		s.deps.Dispatch.PushStreak(n.t, n.n, n.run)
	}
	for _, d := range due {
		sc.inflight.Add(1)
		go func() {
			defer sc.inflight.Done()
			_, _ = s.dispatch(d.t, d.run)
		}()
	}
}

// TaskMessageSource is the source in front of a run's message.
func TaskMessageSource(t Task) *proto.MessageSource {
	kind := proto.SourcePatrol
	if t.Repeat == RepeatOnce {
		kind = proto.SourceFollowup
	}
	origin := proto.MessageOrigin{Kind: "schedule", Transport: "direct", Visibility: "normal", Notify: "normal"}
	if t.PushesOnlyAsked() {
		origin.Notify = "silent"
	}
	return &proto.MessageSource{Kind: kind, Origin: origin, ConversationID: t.SessionID, Title: t.Label(), ScheduleRunID: t.RunID}
}

// TaskPrompt is what the conversation gets: a ⏰ line saying what this is, how late when the hub was down, and for a
// repeating one that it repeats by itself (so the run doesn't schedule the next one too). continued: it goes into the
// task's own conversation, which has had all that (and the knowledge-base hint) already; it is told the earlier
// runs are above instead. The task's prompt is always there: it may have been edited, or compacted away.
func TaskPrompt(t Task, due, now time.Time, loc *time.Location, manual, continued bool) string {
	prefix, body := t.PromptParts()
	r := prompts.TaskRun{Label: t.Label(), TodoID: t.TodoID, Once: t.Repeat == RepeatOnce, Interval: t.Repeat == RepeatInterval, Due: due.In(loc),
		Prompt: body, Continued: continued, InboxEvery: t.Inbox == InboxEvery, Facts: t.FactsText, State: TaskStatePrompt(t)}
	if r.Interval {
		r.Every = schedcron.EveryText(t.EveryMinutes)
	}
	if late := now.Sub(due); !manual && !t.Calendar() && late > 2*time.Minute {
		r.Late = schedcron.HumanDuration(late)
	}
	if prefix != "" {
		return prefix + "\n\n" + prompts.RenderTaskRun(r)
	}
	return prompts.RenderTaskRun(r)
}

// Lateness for the log: "0.4s".
func Lateness(due, at time.Time) string {
	return at.Sub(due).Round(100 * time.Millisecond).String()
}

// BroadcastSchedule: the list changed. The scheduler re-reads it, the apps are told (event assistant_schedule) and
// the hub gets the tasks in the snapshot.
func (s *Domain) BroadcastSchedule() {
	select { // the scheduler re-reads the list
	case s.state.wakeup() <- struct{}{}:
	default:
	}
	ctx := context.Background()
	s.deps.Notifications.ScheduleChanged(ctx)
}

// TaskViews are the schedule entries sent to clients; nil while the schedule can't be read.
func (s *Domain) TaskViews(ctx context.Context) []assistantwire.TaskView {
	loc, now := s.deps.Location(ctx), s.deps.Clock.Now()
	sc, err := s.lockedSchedule(ctx)
	if err != nil {
		return nil
	}
	defer sc.mu.Unlock()
	out := make([]assistantwire.TaskView, 0, len(sc.tasks))
	for _, t := range sc.tasks {
		at := t.At
		if t.Repeat == RepeatInterval || t.Repeat == RepeatCron {
			at = t.Next(now, loc)
		}
		out = append(out, assistantwire.TaskView{ID: t.ID, Label: t.Label(), Repeat: t.Repeat, Enabled: t.Enabled, At: at, EveryMinutes: t.EveryMinutes,
			MachineID: t.MachineID, ExecutionMachineID: t.ExecutionMachineID, RunMachineID: t.RunMachineID, RunSessionID: t.RunSessionID,
			Push: t.Push, AgentTarget: t.AgentTarget.ConfigOnly()})
	}
	return out
}

// Clients that omit cron may represent an existing cron task as a one-off.
// Keep its saved rule in both input discovery and the eventual edit.
func KeepLegacyCronRule(saved Task, draft *Task, hasCron bool) {
	if !hasCron && saved.Repeat == RepeatCron {
		draft.Repeat, draft.Cron, draft.At = saved.Repeat, saved.Cron, saved.At
		draft.Time, draft.Weekdays, draft.EveryMinutes = "", nil, 0
	}
}

// decodeTaskEdit reads only client-editable fields. Server state and fields
// with their own parsers (such as a relative until) never enter this draft.
func decodeTaskEdit(raw map[string]json.RawMessage, old Task) (Task, error) {
	in := Task{
		Title: old.Title, Prompt: old.Prompt, Repeat: old.Repeat, Enabled: old.Enabled,
		At: old.At, Time: old.Time, Weekdays: slices.Clone(old.Weekdays), EveryMinutes: old.EveryMinutes,
		Cron: old.Cron, PermissionMode: old.PermissionMode, SessionID: old.SessionID,
	}
	if err := readStructuredTaskPrompt(raw, &in); err != nil {
		return Task{}, err
	}
	fields := map[string]any{
		"title": &in.Title, "prompt": &in.Prompt, "repeat": &in.Repeat, "enabled": &in.Enabled,
		"at": &in.At, "time": &in.Time, "weekdays": &in.Weekdays, "every_minutes": &in.EveryMinutes,
		"cron": &in.Cron, "permission_mode": &in.PermissionMode, "session_id": &in.SessionID,
		"fresh_each_run": &in.FreshEachRun,
	}
	// Preserve the sorted precedence of case variants. A present null clears
	// a value, while an absent key retains the saved value.
	for _, name := range slices.Sorted(maps.Keys(raw)) {
		if dst := fields[strings.ToLower(name)]; dst != nil {
			if err := jsonv2.Unmarshal(raw[name], dst); err != nil {
				return Task{}, err
			}
		}
	}
	return in, nil
}

// EditTask applies what the app changed (the hub's own fields and where runs go are kept; SessionID can only be
// cleared, to run in a new conversation each time). Push and Until are kept: the routes set them only when the
// body has them. A missing Until unmarshals as zero and would wipe a stored end time; null clears it.
func EditTask(old, in Task, now time.Time) Task {
	t := old
	t.Title, t.Repeat, t.Enabled = in.Title, in.Repeat, in.Enabled
	// An old client may echo the approved prompt when saving metadata. Any
	// replacement is literal unless the owner uses the structured route.
	if in.Prompt != old.Prompt {
		t.setLiteralPrompt(in.Prompt)
	}
	t.Time, t.Weekdays, t.EveryMinutes, t.Cron = in.Time, in.Weekdays, in.EveryMinutes, in.Cron
	t.PermissionMode = in.PermissionMode
	t.Launcher, t.Model, t.Effort = "", "", ""
	DisabledTransition(old, &t, now)
	if in.SessionID == "" {
		t.SessionID = ""
	}
	switch t.Repeat {
	case RepeatOnce:
		t.At = in.At
	case RepeatInterval:
		// The next run stays unless the rule changed (or the app picked a start); then one interval from now.
		every := time.Duration(t.EveryMinutes) * time.Minute
		switch {
		case !in.At.IsZero() && in.At.After(now) && !in.At.Equal(old.At) && in.At.Before(now.Add(every)):
			t.At = in.At
			t.ArmedAt = now.UTC()
		case old.Repeat != RepeatInterval || old.EveryMinutes != t.EveryMinutes || !old.At.After(now) || (!old.Enabled && t.Enabled):
			t.At = now.Add(every)
		}
	}
	return t
}

func bindScheduleTodo(t *Task, id *string) error {
	if id == nil {
		return nil
	}
	value := strings.TrimSpace(*id)
	if value != "" && t.Repeat == RepeatOnce {
		return errors.New("todo_id progress tracking requires a recurring schedule")
	}
	if t.TodoID != value {
		t.TodoID = value
	}
	return nil
}
