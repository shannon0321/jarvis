package transcript

import (
	"bytes"
	"cmp"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

// Background tasks: Bash with run_in_background and subagents launched async answer with a task id right away
// ("Command running in background with ID: b85polnoj. Output is being written to: …" / "Async agent launched …
// agentId: …") and report back later with a <task-notification> carrying the same id. TaskStop / KillShell end them too.
// A workflow answers "Workflow launched in background. Task ID: w5k2nd1ap\nSummary: …\nTranscript dir: …\nScript file:
// …\nRun ID: wf_…"; a Monitor "Monitor started (task bqke1prjm, expires in 30m unless …)".
var (
	// agentId needs its colon: newer results first warn about "the agentId below", whose next word is not the id.
	bgIDRe     = lazyre.New(`(?:running in background with ID:?|agentId:|in background\. Task ID:?|Monitor started \(task:?)\s*([A-Za-z0-9_-]+)`)
	wfRunRe    = lazyre.New(`(?m)^Run ID:\s*(wf_[A-Za-z0-9_-]+)`)
	wfSumRe    = lazyre.New(`(?m)^Summary:\s*(.+)$`)
	wfScriptRe = lazyre.New(`(?m)^Script file:\s*(\S+\.js)\s*$`)
	wfDirRe    = lazyre.New(`(?m)^Transcript dir:\s*\S*/(wf_[A-Za-z0-9_-]+)\s*$`)
	wfNameRe   = lazyre.New("\\bname:\\s*['\"`]([^'\"`\\n]+)['\"`]")
	expiresRe  = lazyre.New(`expires in (\d+)(ms|s|m|h)\b`)
	wakeInRe   = lazyre.New(`Next wakeup scheduled for [^(]*\(in (\d+)s\)`)
	// A foreground command moved to the background, timed out ("Command did not complete within its 120s timeout and
	// was moved to the background (ID: b1). …") or by hand ("Command was manually backgrounded by user with ID:
	// bmk9rnfdz. Output is being written to: …"). Claude Code starts a line with the notice, alone or after the output
	// so far; the same words inside a line are the output quoting them (grep hits, a numbered Read, a test table), and
	// taking those for a launch kept a finished session Working for a day (#9091).
	bgShellRe  = lazyre.New(`(?m)^Command running in background with ID:?[ \t]*([A-Za-z0-9_-]+)`)
	bgMovedRe  = lazyre.New(`(?m)^Command\b[^\n]*?moved to the background \(ID: ([A-Za-z0-9_-]+)\)`)
	bgManualRe = lazyre.New(`(?m)^Command\b[^\n]*?manually backgrounded by user with ID:?[ \t]*([A-Za-z0-9_-]+)`)
	bgOutputRe = lazyre.New(`Output is being written to:\s*(\S+?)\.?(?:\s|$)`)
)

func (m *Meta) trackBackground(toolUseID, name string, raw json.RawMessage, ts time.Time) {
	var in struct {
		Command     string `json:"command"`
		Description string `json:"description"`
		TaskID      string `json:"task_id"`
		ShellID     string `json:"shell_id"`
		// ScheduleWakeup / CronCreate (the /loop skill)
		Delay     float64 `json:"delaySeconds"`
		Prompt    string  `json:"prompt"`
		Reason    string  `json:"reason"`
		Stop      bool    `json:"stop"`
		Cron      string  `json:"cron"`
		Recurring *bool   `json:"recurring"`
		// Workflow
		WorkflowName string `json:"name"`
		Script       string `json:"script"`
		ScriptPath   string `json:"scriptPath"`
	}
	_ = json.Unmarshal(raw, &in)
	switch name {
	case "ScheduleWakeup":
		if in.Stop {
			m.Loop = nil
			return
		}
		if m.loopPending == nil {
			m.loopPending = map[string]proto.LoopInfo{}
		}
		delay := min(time.Duration(in.Delay)*time.Second, time.Hour)
		m.loopPending[toolUseID] = proto.LoopInfo{Kind: "wakeup", Prompt: in.Prompt, Reason: in.Reason,
			IntervalSeconds: int(in.Delay), NextAt: ts.Add(delay)}
	case "CronCreate":
		if (in.Recurring != nil && !*in.Recurring) || onceCron(in.Cron) {
			return // a one-off reminder, not a loop
		}
		m.Loop = &proto.LoopInfo{Kind: "cron", Prompt: in.Prompt, Cron: in.Cron}
	case "CronDelete":
		if m.Loop != nil && m.Loop.Kind == "cron" {
			m.Loop = nil
		}
	case "Bash":
		m.pend(toolUseID, proto.BackgroundTask{Kind: "shell", Command: in.Command, Description: in.Description, StartedAt: ts})
	case "Agent", "Task":
		m.rememberAgentCall(toolUseID, in.Description)
		// Whether it went to the background shows in the result ("Async agent launched").
		m.pend(toolUseID, proto.BackgroundTask{Kind: "agent", Description: in.Description, StartedAt: ts})
	case "Monitor":
		m.pend(toolUseID, proto.BackgroundTask{Kind: "monitor", Command: in.Command, Description: in.Description, StartedAt: ts})
	case "Workflow":
		name := in.WorkflowName
		if mm := wfNameRe.FindStringSubmatch(in.Script); name == "" && mm != nil {
			name = mm[1]
		}
		if name == "" {
			name = scriptName(in.ScriptPath)
		}
		m.pend(toolUseID, proto.BackgroundTask{Kind: "workflow", Description: name, StartedAt: ts})
	case "TaskStop", "StopTask", "KillShell", "KillBash":
		// The call is only a request. Its result decides whether the task actually stopped.
		m.pend(toolUseID, proto.BackgroundTask{ID: cmp.Or(in.TaskID, in.ShellID), Kind: "stop"})
	}
}

// manualBackground is bgManualRe's match in a tool result, nil without one; the cheap check first keeps the regexp
// off every other result (TestToolUseResultNotCopied counts what parsing a line allocates).
func manualBackground(result string) []string {
	if !strings.Contains(result, "manually backgrounded") {
		return nil
	}
	return bgManualRe.FindStringSubmatch(result)
}

// ClaudeShellBackgroundID recognizes Claude's shell handoff receipts at the beginning of an output line.
func ClaudeShellBackgroundID(result string) string {
	for _, search := range []func(string) []string{bgShellRe.FindStringSubmatch, bgMovedRe.FindStringSubmatch, manualBackground} {
		if match := search(result); match != nil {
			return match[1]
		}
	}
	return ""
}

// onceCron reports a cron expression pinned to one date ("33 17 21 10 *": day of month and month both fixed).
func onceCron(expr string) bool {
	f := strings.Fields(expr)
	if len(f) < 5 {
		return false
	}
	_, errDay := strconv.Atoi(f[2])
	_, errMonth := strconv.Atoi(f[3])
	return errDay == nil && errMonth == nil
}

func (m *Meta) pend(toolUseID string, t proto.BackgroundTask) {
	if m.bgPending == nil {
		m.bgPending = map[string]proto.BackgroundTask{}
	}
	m.bgPending[toolUseID] = t
	m.noteBackgroundPending()
}

// BackgroundPending is the ids of background tool calls still waiting for their result, for readers that skip lines:
// a Stop result names only its call's id, not the tool. Callers must not change it.
func (m *Meta) BackgroundPending() [][]byte { return m.bgPendingIDs }

func (m *Meta) noteBackgroundPending() {
	m.bgPendingIDs = nil // a new slice: a copy of the Meta may hold the old one
	for id := range m.bgPending {
		m.bgPendingIDs = append(m.bgPendingIDs, []byte(id))
	}
}

func (m *Meta) backgroundStarted(toolUseID, result string, isError bool, ts time.Time, record ToolTaskEvidence) {
	if l, ok := m.loopPending[toolUseID]; ok {
		delete(m.loopPending, toolUseID)
		if !isError {
			if mm := wakeInRe.FindStringSubmatch(result); mm != nil { // "Next wakeup scheduled for 11:57:00 (in 1859s)"
				if n, err := strconv.Atoi(mm[1]); err == nil {
					l.NextAt = ts.Add(time.Duration(n) * time.Second)
				}
			}
			if m.Loop != nil && m.Loop.Kind == "wakeup" {
				l.Ticks = m.Loop.Ticks
			}
			l.Ticks++
			loop := l
			m.Loop = &loop
		}
		return
	}
	if record.ShellID == "" && !isError {
		record.ShellID = ClaudeShellBackgroundID(result)
	}
	t, ok := m.bgPending[toolUseID]
	if !ok && record.ShellID != "" {
		t, ok = proto.BackgroundTask{Kind: "shell"}, true
	}
	if !ok && !isError && workflowLaunch(result) {
		// A workflow's launch whose call was not read: the node's background scan skips lines over 64 KiB
		// (node/bgscan.go), and a call with its script inline is as long as the script (#6003). The result names the
		// task, the run and the script file, whose meta block has the name and phases.
		t, ok = proto.BackgroundTask{Kind: "workflow"}, true
	}
	if !ok {
		return
	}
	delete(m.bgPending, toolUseID)
	m.noteBackgroundPending()
	if t.Kind == "stop" {
		if !isError {
			m.finishBackground(t.ID, "stopped", nil, "", ts)
			m.workflowEnded(t.ID, proto.WorkflowKilled, ts)
			if call := m.taskCalls[t.ID]; call != "" {
				if agent, ok := m.agentCalls[call]; ok {
					agent.Status = "stopped"
					m.agentCalls[call] = agent
				}
			}
		}
		return
	}
	if isError {
		return
	}
	switch t.Kind {
	case "shell":
		t.ID = record.ShellID
		if t.ID == "" {
			return // A Bash result can quote a launch without being a launch receipt.
		}
	case "monitor":
		t.ID = record.MonitorID
	case "agent":
		if record.AgentAsync {
			t.ID = record.AgentID
		}
	}
	if t.ID == "" {
		if match := bgIDRe.FindStringSubmatch(result); match != nil {
			t.ID = match[1]
		}
	}
	if t.ID == "" {
		return // ran in the foreground after all, or failed to start
	}
	t.OutputFile = cmp.Or(record.ShellOutputFile, outputFile(result))
	if t.StartedAt.IsZero() {
		t.StartedAt = ts
	}
	switch t.Kind {
	case "monitor":
		if e := expiresRe.FindStringSubmatch(result); e != nil {
			n, _ := strconv.Atoi(e[1])
			unit := map[string]time.Duration{"ms": time.Millisecond, "s": time.Second, "m": time.Minute, "h": time.Hour}[e[2]]
			at := ts.Add(time.Duration(n) * unit)
			t.ExpiresAt = &at
		}
	case "workflow":
		m.workflowStarted(&t, toolUseID, result)
	}
	m.removeBackground(t.ID)
	m.Background = append(m.Background, t)
}

// wfLaunched starts the Workflow tool's result.
const wfLaunched = "Workflow launched in background. Task ID:"

// workflowLaunch reports a Workflow tool's result: its first words, and the run it names. A result that only quotes
// one (a command printing a transcript, a search) does not start with them.
func workflowLaunch(result string) bool {
	return strings.HasPrefix(result, wfLaunched) && (wfRunRe.MatchString(result) || wfDirRe.MatchString(result))
}

// workflowsKept: how many workflow runs a session's Meta remembers.
const workflowsKept = 8

// backgroundEndedKept bounds retained shell / Monitor outcomes independently of running tasks.
const backgroundEndedKept = turnmodel.BackgroundHistoryLimit

func (m *Meta) workflowStarted(t *proto.BackgroundTask, toolUseID, result string) {
	w := proto.Workflow{TaskID: t.ID, Name: t.Description, Status: proto.WorkflowRunning, Running: true, StartedAt: t.StartedAt,
		ToolUseID: toolUseID}
	if r := wfRunRe.FindStringSubmatch(result); r != nil {
		w.RunID = r[1]
	} else if r := wfDirRe.FindStringSubmatch(result); r != nil {
		w.RunID = r[1]
	}
	if r := wfSumRe.FindStringSubmatch(result); r != nil {
		w.Summary = strings.TrimSpace(r[1])
	}
	if r := wfScriptRe.FindStringSubmatch(result); r != nil && w.RunID != "" {
		if m.WorkflowScripts == nil {
			m.WorkflowScripts = map[string]string{}
		}
		m.WorkflowScripts[w.RunID] = r[1]
		if w.Name == "" {
			w.Name = scriptName(r[1])
		}
	}
	t.RunID = w.RunID
	if t.Description == "" {
		t.Description = cmp.Or(w.Name, w.Summary)
	}
	for i, o := range m.Workflows {
		if o.TaskID == w.TaskID {
			m.Workflows = append(m.Workflows[:i:i], m.Workflows[i+1:]...)
			break
		}
	}
	m.Workflows = append(m.Workflows, w)
	if n := len(m.Workflows) - workflowsKept; n > 0 {
		for _, o := range m.Workflows[:n] {
			delete(m.WorkflowScripts, o.RunID)
		}
		m.Workflows = append([]proto.Workflow(nil), m.Workflows[n:]...)
	}
}

// workflowEnded records that the workflow with task id ended with status (its notification, a TaskStop).
func (m *Meta) workflowEnded(id, status string, ts time.Time) {
	for i := range m.Workflows {
		w := &m.Workflows[i]
		if w.TaskID != id || !w.Running {
			continue
		}
		switch status {
		case proto.WorkflowFailed, proto.WorkflowKilled:
			status = strings.Clone(status) // a piece of the notification, which it would keep whole
		case "stopped":
			status = proto.WorkflowKilled
		default:
			status = proto.WorkflowCompleted
		}
		w.Status, w.Running, w.EndedAt = status, false, &ts
	}
}

// scriptName is a workflow's name from its script file: "<name>-wf_<run>.js" (a saved one: "<name>.js").
func scriptName(path string) string {
	base := strings.TrimSuffix(path[strings.LastIndexAny(path, "/\\")+1:], ".js")
	if i := strings.Index(base, "-wf_"); i > 0 {
		base = base[:i]
	}
	return base
}

func outputFile(result string) string {
	if o := bgOutputRe.FindStringSubmatch(result); o != nil {
		return o[1]
	}
	return ""
}

func (m *Meta) taskFinished(notification string, ts time.Time) {
	notes, _ := taskNotes(notification)
	for _, n := range notes {
		if n.Kind == "agent" && !agentTerminal(n.Status) {
			continue
		}
		if n.Status == "event" {
			for i := range m.Background {
				if m.Background[i].ID == n.TaskID && n.OutputFile != "" {
					m.Background[i].OutputFile = n.OutputFile
				}
			}
			continue
		}
		if n.TaskID != "" {
			m.finishBackground(n.TaskID, n.Status, n.ExitCode, n.OutputFile, ts)
			m.workflowEnded(n.TaskID, n.Status, ts)
		}
	}
}

func (m *Meta) finishBackground(id, status string, exitCode *int, output string, ts time.Time) {
	m.Background, m.BackgroundEnded = turnmodel.FinishBackground(m.Background, m.BackgroundEnded, id, status, exitCode, output, ts)
}

func (m *Meta) removeBackground(id string) {
	m.Background, m.BackgroundEnded = turnmodel.ForgetBackground(m.Background, m.BackgroundEnded, id)
}

// markWake flags a background task's notice that arrives as a user message: the agent was idle and the notice
// started a new turn (ones absorbed mid-turn come as queued_command attachments instead).
func markWake(items []proto.Item) {
	for i := range items {
		if items[i].Kind == proto.KindNotice || items[i].Kind == proto.KindToolResult && items[i].Task != nil {
			items[i].Wake = true
		}
	}
}

// BackgroundRolloutRecord selects background launches and follow-up command records for the incremental scanner.
func (m *Meta) BackgroundRolloutRecord(line []byte) bool {
	if bytes.Contains(line, []byte(`"type":"CommandExecution"`)) {
		return len(m.Background) > 0 || bytes.Contains(line, []byte(`"status":"backgrounded"`)) ||
			bytes.Contains(line, []byte(`"exit_code":null`))
	}
	return len(m.Background) > 0 && (bytes.Contains(line, []byte(`"type":"TerminalInteraction"`)) ||
		bytes.Contains(line, []byte(`"type":"TaskNotification"`)))
}

func isCodexBackground(item *codexItem) bool {
	return item.Status == "backgrounded" || item.Status == "completed" && item.ProcessID != "" && item.ExitCode == nil
}

func (m *Meta) codexCommandBackground(at time.Time, item *codexItem) {
	id := cmp.Or(item.ProcessID, item.ID)
	if id == "" {
		return
	}
	if isCodexBackground(item) {
		if slices.ContainsFunc(m.Background, func(task proto.BackgroundTask) bool { return task.ID == id }) {
			return
		}
		m.removeBackground(id)
		m.Background = append(m.Background, proto.BackgroundTask{ID: id, Kind: proto.TaskKindShell,
			Command: shellCommand(item.Command), Description: cmp.Or(item.Description, item.ToolSummary), StartedAt: at})
		return
	}
	if status := codexCommandEnd(item); status != "" {
		m.finishBackground(id, status, item.ExitCode, "", at)
	}
}

func codexCommandEnd(item *codexItem) string {
	switch item.Status {
	case "failed":
		return proto.TaskStatusFailed
	case "declined", "cancelled", "interrupted", "stopped":
		return proto.TaskStatusCancelled
	case "completed":
		return turnmodel.CommandExitStatus(item.ExitCode)
	default:
		if item.ExitCode != nil {
			return turnmodel.CommandExitStatus(item.ExitCode)
		}
		return ""
	}
}
