package agy

import (
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

const taskPrefix = "Tool is running as a background task with task id:"

var (
	taskHandle    = lazyre.New(`^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}/task-[0-9]+$`)
	taskEnd       = lazyre.New(`(?i)^Task id "([^"\n]+)" (?:was )?(finished|failed|canceled|cancelled|killed|stopped)\b`)
	messageHeader = lazyre.New(`(?m)^\[Message\][^\n]*?\bsender=(\S+) [^\n]*?\bcontent=`)
	taskStillRuns = lazyre.New(`(?i)^background command is still running after [0-9]+s\b`)
	// agy words its restart notice with or without its subagents.
	restartNotice = lazyre.New(`All your (?:subagents and )?background tasks have been stopped due to server restart`)
)

func agyBackgroundNotice(text string) string {
	body, _ := resultText(text)
	rest, _ := strings.CutPrefix(strings.TrimSpace(body), taskPrefix)
	return strings.TrimSpace(rest)
}

// BackgroundResult extracts the native handle from a backgrounded tool reply.
func BackgroundResult(text string) string {
	id, _, _ := strings.Cut(agyBackgroundNotice(text), "\n")
	id = strings.TrimSpace(id)
	if taskHandle.MatchString(id) {
		return id
	}
	return ""
}

type launch struct {
	facet proto.TaskFacet
	call  string
	ended bool // its end or a restart notice was seen
	fired int
}

func taskCheckResult(it *proto.Item, call *mappedCall, tasks map[string]launch) {
	id := call.args.text("TaskId")
	task, known := tasks[id]
	if !known || task.ended || it.IsError {
		return
	}
	action := strings.ToLower(call.args.text("Action"))
	if action != "kill" && (action != "status" || it.Outcome.ExitCode == nil) {
		return
	}
	task.ended = true
	t := task.facet
	t.Status, t.ExitCode = proto.TaskStatusCompleted, it.Outcome.ExitCode
	if action == "kill" {
		t.Status = proto.TaskStatusCancelled
	} else if *t.ExitCode != 0 {
		t.Status = proto.TaskStatusFailed
	}
	task.facet = t
	tasks[id] = task
	it.Facets.Task = &t
	it.Facets.Tool.TaskID = id
}

func backgroundLaunch(h *Projection, s agyStep, call *mappedCall) *proto.TaskFacet {
	body := agyBackgroundNotice(s.backgroundStart)
	if body == "" {
		body = agyBackgroundNotice(s.Content)
	}
	id, details, _ := strings.Cut(body, "\n")
	id = strings.TrimSpace(id)
	if !taskHandle.MatchString(id) {
		return nil
	}
	t := &proto.TaskFacet{ID: id, Kind: proto.TaskKindShell, Status: proto.TaskStatusRunning}
	_, afterTitle, hasTitle := strings.Cut(details, "Task Description:")
	if hasTitle {
		title, _, _ := strings.Cut(afterTitle, "\nTask logs are available at:")
		t.Title = strings.TrimSpace(title)
	}
	if _, tail, ok := strings.Cut(details, "Task logs are available at:"); ok {
		uri, _, _ := strings.Cut(tail, "\n")
		// Exported paths do not authorize arbitrary file reads; only the native task's own log is attachable.
		name := filepath.Base(id)
		expected, err := filepath.Abs(filepath.Join(h.source.Root, "brain", h.source.Conversation, ".system_generated", "tasks", name+".log"))
		if err == nil && id == h.source.Conversation+"/"+name && agyImagePath(strings.TrimSpace(uri)) == expected {
			brain, err := h.source.open()
			if err == nil {
				defer brain.Close()
				entry, err := brain.Lstat(filepath.Join(".system_generated", "tasks", name+".log"))
				if os.IsNotExist(err) || err == nil && entry.Mode().IsRegular() {
					t.OutputFile = expected
				}
			}
		}
	}
	if call != nil {
		t.Command = call.args.text("CommandLine", "command")
		t.Title = cmp.Or(s.ToolSummary, s.ToolSummaryCamel, call.args.text("toolSummary", "ToolSummary"), t.Title)
		if call.args.flag("IsDaemon") {
			t.BackgroundKind = proto.BackgroundTaskKindDaemon
		}
	}
	return t
}

func scheduledTask(call *mappedCall, result *proto.Item, s agyStep, task *proto.TaskFacet) *proto.TaskFacet {
	t := &proto.TaskFacet{ID: call.callID, Kind: proto.TaskKindTimer, Status: proto.TaskStatusScheduled}
	if task != nil {
		t.ID = task.ID
	}
	var at time.Time
	if result != nil {
		at = nativeTime(s.CreatedAt)
	}
	t.Timer = timerSpec(call.args, at)
	t.Title = t.Timer.Prompt
	return t
}

// ScheduleSpec decodes the same native timer arguments from live and exported records.
func ScheduleSpec(raw json.RawMessage, at time.Time) *proto.TimerSpec {
	var args toolArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		var encoded string
		if json.Unmarshal(raw, &encoded) == nil {
			_ = json.Unmarshal([]byte(encoded), &args)
		}
	}
	return timerSpec(args, at)
}

func timerSpec(a toolArgs, at time.Time) *proto.TimerSpec {
	delay, cron := a.count("DurationSeconds"), a.text("CronExpression")
	t := &proto.TimerSpec{IntervalS: delay, Cron: cron, Condition: a.text("TimerCondition"), MaxRuns: a.count("MaxIterations"), Prompt: a.text("Prompt")}
	if delay > 0 {
		if cron == "" && t.MaxRuns == 0 && !a.flag("IsDaemon") && !strings.EqualFold(a.text("IsDaemon"), "true") {
			t.MaxRuns = 1
		}
		if !at.IsZero() && int64(delay) <= int64DurationSeconds {
			t.NextAt = at.Add(time.Duration(delay) * time.Second)
		}
	}
	return t
}

func TimerExpired(spec *proto.TimerSpec, now time.Time) bool {
	return spec != nil && spec.MaxRuns == 1 && spec.Cron == "" && !spec.NextAt.IsZero() && !now.Before(spec.NextAt)

}

const int64DurationSeconds = (1<<63 - 1) / int64(time.Second)

func addNotice(it *proto.Item, code, severity string, args map[string]string) {
	it.Facets.Notice = &proto.NoticeFacet{Code: code, Severity: severity, Args: args}
}

type systemEvent struct {
	code, text, severity string
	args                 map[string]string
	parent               string
	note                 *proto.TaskNote
	task                 *proto.TaskFacet
	subagent             *proto.SubagentFacet
	canWake              bool
	silent               bool
}

// childFinishedBefore checks the child's own native export when the parent's launch
// result cannot tell whether the child already finished.
func childFinishedBefore(source Ref, id string, at time.Time) bool {
	if id == source.Conversation || at.IsZero() {
		return false
	}
	brain, err := (Ref{source.Root, id}).open()
	if err != nil {
		return false
	}
	defer brain.Close()
	export, err := readNativeExport(brain, id, TranscriptPath, nil, false)
	if err != nil {
		return false
	}
	for i := len(export.fold.steps) - 1; i >= 0; i-- {
		step := export.fold.steps[i]
		stamp := nativeTime(step.CreatedAt)
		if stamp.IsZero() || stamp.After(at) {
			continue
		}
		switch step.Type {
		case "ERROR_MESSAGE":
			return true
		case "USER_INPUT", "GENERIC":
			return false
		case "PLANNER_RESPONSE":
			updated := nativeTime(step.UpdatedAt)
			if strings.TrimSpace(step.UpdatedAt) == "" {
				updated = stamp
			}
			return step.Status == "DONE" && len(step.ToolCalls) == 0 && !updated.IsZero() && !updated.After(at)
		}
	}
	return false
}

// stoppedByRestart closes native lifetimes and reports whether any known work was interrupted.
func stoppedByRestart(source Ref, at time.Time, tasks map[string]launch, subagents map[string]bool) bool {
	stopped := false
	for id := range subagents {
		stopped = !childFinishedBefore(source, id, at) || stopped
	}
	clear(subagents)
	for id, l := range tasks {
		spec := l.facet.Timer
		expired := spec != nil && spec.Cron == "" && spec.MaxRuns == 1 && !spec.NextAt.IsZero() && !at.Before(spec.NextAt)
		if !l.ended && !expired && (l.facet.Status == proto.TaskStatusRunning || l.facet.Status == proto.TaskStatusScheduled) {
			stopped = true
		}
		l.ended = true
		tasks[id] = l
	}
	return stopped
}

func systemEvents(source Ref, content string, at time.Time, tasks map[string]launch, subagents map[string]bool) []systemEvent {
	matches := messageHeader.FindAllStringSubmatchIndex(content, -1)
	var out []systemEvent
	if len(matches) == 0 {
		body := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(content), "<SYSTEM_MESSAGE>"))
		if strings.HasPrefix(body, "[Notice] ") && restartNotice.MatchString(body) {
			return []systemEvent{restartEvent(source, at, tasks, subagents)}
		}
	}
	for i, m := range matches {
		end := len(content)
		if i+1 < len(matches) {
			end = matches[i+1][0]
		}
		body := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(content[m[1]:end]), "</SYSTEM_MESSAGE>"))
		sender := content[m[2]:m[3]]
		e := systemEvent{text: transcript.BackgroundTaskUpdate, severity: proto.NoticeSeverityInfo}
		switch {
		case sender == "system" && restartNotice.MatchString(body):
			e = restartEvent(source, at, tasks, subagents)
		case taskStillRuns.MatchString(body):
			continue
		default:
			if end := taskEnd.FindStringSubmatch(body); end != nil && taskHandle.MatchString(end[1]) {
				known := tasks[end[1]]
				known.ended = true
				tasks[end[1]] = known
				status := proto.TaskStatusCancelled
				legacy := "killed"
				code := commandExit(body)
				switch strings.ToLower(end[2]) {
				case "finished":
					status, legacy = proto.TaskStatusCompleted, "completed"
					if code != nil && *code != 0 {
						status, legacy = proto.TaskStatusFailed, "failed"
					}
				case "failed":
					status, legacy = proto.TaskStatusFailed, "failed"
				}
				if status == proto.TaskStatusFailed {
					e.severity = proto.NoticeSeverityError
				}
				kind := proto.TaskKindShell
				if known.facet.Kind != "" {
					kind = known.facet.Kind
				}
				e.code, e.canWake, e.parent = proto.NoticeCodeTaskUpdate, true, known.call
				e.task = &proto.TaskFacet{ID: end[1], Kind: kind, Status: status, ExitCode: code, Title: known.facet.Title}
				detail := strings.TrimSpace(strings.TrimPrefix(body[len(end[0]):], " with result:"))
				e.note = &proto.TaskNote{Kind: proto.TaskKindShell, Status: legacy, TaskID: end[1], ToolUseID: known.call,
					Title: known.facet.Title, ExitCode: code, Detail: textfmt.Clip(detail, 2048)}
			} else if known, ok := tasks[sender]; ok && !known.ended && known.facet.Kind == proto.TaskKindTimer {
				e.code, e.canWake, e.parent = proto.NoticeCodeTimerFired, true, known.call
				prompt := known.facet.Title
				if prompt == "" {
					prompt = body
				}
				t := known.facet
				t.Status = proto.TaskStatusFired
				if spec := t.Timer; spec != nil && spec.IntervalS > 0 && int64(spec.IntervalS) <= int64DurationSeconds {
					t.Timer = new(*spec)
					t.Timer.NextAt = at.Add(time.Duration(spec.IntervalS) * time.Second)
				}
				known.fired++
				known.facet = t
				known.ended = t.Timer != nil && t.Timer.MaxRuns > 0 && known.fired >= t.Timer.MaxRuns
				tasks[sender] = known
				e.task = &t
				e.args = map[string]string{"prompt": prompt}
				e.note = &proto.TaskNote{Kind: "monitor", Status: "event", Title: prompt, TaskID: sender, ToolUseID: known.call}
			} else if childID := strings.ToLower(sender); subagents[childID] {
				delete(subagents, childID)
				e.code, e.canWake, e.text = proto.NoticeCodeTaskUpdate, true, ""
				e.subagent = &proto.SubagentFacet{ID: childID, SessionID: "agy-" + childID,
					Relation: proto.SubagentRelationResult, Status: proto.SubagentStatusCompleted}
				e.note = &proto.TaskNote{Kind: proto.TaskKindAgent, Status: "completed", TaskID: childID, Detail: textfmt.Clip(body, 2048)}
			} else {
				continue // Includes efficiency reminders, which are model-only context.
			}
		}
		out = append(out, e)
	}
	return out
}

func restartEvent(source Ref, at time.Time, tasks map[string]launch, subagents map[string]bool) systemEvent {
	return systemEvent{
		code: proto.NoticeCodeServerRestart, text: transcript.BackgroundTaskUpdate, severity: proto.NoticeSeverityWarning,
		silent: !stoppedByRestart(source, at, tasks, subagents),
	}
}
