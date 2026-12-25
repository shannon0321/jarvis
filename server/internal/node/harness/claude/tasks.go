package claude

import (
	"cmp"
	"encoding/json"
	"encoding/xml"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

type nativeTask struct {
	TaskID      string `json:"task_id" xml:"task-id"`
	LegacyID    string `json:"id"`
	Kind        string `json:"kind"`
	ToolID      string `json:"tool_use_id" xml:"tool-use-id"`
	TaskType    string `json:"task_type" xml:"task-type"`
	AgentID     string `json:"agent_id" xml:"agent-id"`
	AgentType   string `json:"agent_type" xml:"agent-type"`
	Model       string `json:"model" xml:"model"`
	Status      string `json:"status" xml:"status"`
	Description string `json:"description" xml:"description"`
	Command     string `json:"command" xml:"command"`
	Summary     string `json:"summary" xml:"summary"`
	OutputFile  string `json:"output_file" xml:"output-file"`
	ExitCode    *int   `json:"exit_code" xml:"exit-code"`
	Patch       struct {
		Status string `json:"status"`
	} `json:"patch"`
}

type activeTool struct {
	id, activity string
	at           time.Time
}

func (d *decoder) startToolActivity(id, name string, input json.RawMessage) bool {
	if name == "" || name == transcript.HandbackTool {
		return false
	}
	act := transcript.Activity(name, input)
	if act == "" {
		return false
	}
	s := d.s
	now := d.cfg.Clock.Now().UTC()
	if id != "" {
		if i := slices.IndexFunc(s.activeTools, func(t activeTool) bool { return t.id == id }); i >= 0 {
			prev := s.activeTools[i]
			s.activeTools[i].activity = act
			if i == len(s.activeTools)-1 {
				changed := s.row.Activity != act || s.row.ActivityAt == nil
				s.row.Activity = act
				at := prev.at
				s.row.ActivityAt = &at
				return changed
			}
			return false
		}
	}
	run := activeTool{id: id, activity: act, at: now}
	s.activeTools = append(s.activeTools, run)
	changed := s.row.Activity != run.activity || s.row.ActivityAt == nil || !s.row.ActivityAt.Equal(run.at)
	s.row.Activity = run.activity
	at := run.at
	s.row.ActivityAt = &at
	return changed
}

func (d *decoder) finishToolActivity(id string) {
	s := d.s
	if id == "" || len(s.activeTools) == 0 {
		return
	}
	s.activeTools = slices.DeleteFunc(s.activeTools, func(t activeTool) bool { return t.id == id })
	if len(s.activeTools) == 0 {
		return
	}
	top := s.activeTools[len(s.activeTools)-1]
	s.row.Activity = top.activity
	at := top.at
	s.row.ActivityAt = &at
}

func (d *decoder) clearActivity() bool {
	s := d.s
	changed := s.row.Activity != "" || s.row.ActivityAt != nil
	s.activeTools = nil
	s.row.Activity, s.row.ActivityAt = "", nil
	return changed
}

type tool struct {
	name, kind, parent, description, agentType, model, command, target string
	background                                                         bool
	startedAt                                                          time.Time
	receiptTool                                                        string
	timer                                                              *idleTimer
}

func (d *decoder) toolUse(child string, b block, it *proto.Item) {
	var in struct {
		AgentType   string `json:"subagent_type"`
		Model       string `json:"model"`
		Name        string `json:"name"`
		Description string `json:"description"`
		Command     string `json:"command"`
		Background  bool   `json:"run_in_background"`
		Target      string `json:"task_id"`
		ShellID     string `json:"shell_id"`
	}
	_ = json.Unmarshal(b.Input, &in)
	call := tool{name: b.Name, parent: child, description: cmp.Or(in.Name, in.Description),
		agentType: in.AgentType, model: in.Model, command: in.Command, background: in.Background,
		target: cmp.Or(in.Target, in.ShellID), startedAt: d.cfg.Clock.Now()}
	if b.Type == "tool_use" && !b.synthetic && it.Model != "<synthetic>" {
		if b.ID != "" {
			call.timer = decodeIdleTimer(b.Name, b.Input)
		}
		call.receiptTool = turnmodel.WorkReceiptTool(b.Name, b.Input)
	}
	switch strings.ToLower(b.Name) {
	case "agent", "task", "dispatch_agent":
		call.kind = proto.TaskKindAgent
		d.upsertChild(b.ID, b.ID, call)
		it.Facets.Subagent = d.childFacet(b.ID, proto.SubagentRelationSpawn, proto.SubagentStatusRunning)
	case "bash":
		if in.Background {
			call.kind = proto.TaskKindShell
			it.Facets.Task = d.startTask(cmp.Or(d.tasks[b.ID], b.ID), b.ID, call, nativeTask{})
		}
	case "monitor":
		call.kind = proto.TaskKindMonitor
		it.Facets.Task = d.startTask(cmp.Or(d.tasks[b.ID], b.ID), b.ID, call, nativeTask{})
	}
	d.tools[b.ID] = call
	d.planEvent(child, it, nil)
	if child != "" {
		summary := transcript.Activity(b.Name, b.Input)
		d.updateChild(child, func(a *proto.Subagent) {
			a.Steps++
			a.LastTool = &proto.WorkflowTool{ID: b.ID, Name: b.Name, Summary: summary}
		})
	} else if !b.synthetic && it.Model != "<synthetic>" {
		d.startToolActivity(b.ID, b.Name, b.Input)
	}
}

func (d *decoder) toolResult(child, native string, b block, meta json.RawMessage) {
	if child == "" {
		d.finishToolActivity(b.ToolUseID)
	}
	call := d.tools[b.ToolUseID]
	if call.timer != nil && call.parent == child && !b.synthetic {
		if !b.IsError {
			call.timer.apply(d.w, d.cfg.Clock.Now())
		}
		call.timer = nil
		d.tools[b.ToolUseID] = call
	}
	status := proto.ToolStatusCompleted
	if b.IsError {
		status = proto.ToolStatusFailed
	}
	text := resultText(b.Content)
	f := &proto.ItemFacets{Tool: toolFacet(call.name, status),
		Native: &proto.NativeRef{Agent: "claude", Type: "tool_result", Name: call.name}}
	result := proto.Item{Kind: proto.KindToolResult, Role: "user", ToolUseID: b.ToolUseID, ToolName: call.name, Text: text, IsError: b.IsError, Facets: f}
	result.WorkReceipt = b.receipt
	if f.Tool.Kind == proto.ToolKindEdit || f.Tool.Kind == proto.ToolKindWrite {
		result.Outcome = transcript.ClaudeFileOutcome(text, b.IsError, meta)
	}
	var m struct {
		AgentID          string `json:"agentId"`
		TaskID           string `json:"taskId"`
		BackgroundTaskID string `json:"backgroundTaskId"`
		OutputFile       string `json:"outputFile"`
		Status           string `json:"status"`
		Async            bool   `json:"isAsync"`
	}
	_ = json.Unmarshal(meta, &m)
	if strings.EqualFold(call.name, "bash") || call.name == "" && m.BackgroundTaskID != "" {
		m.BackgroundTaskID = cmp.Or(m.BackgroundTaskID, transcript.ClaudeShellBackgroundID(text))
		if m.BackgroundTaskID != "" {
			call.kind = proto.TaskKindShell
		}
	}
	switch call.kind {
	case proto.TaskKindAgent:
		id := d.child(b.ToolUseID)
		if id == b.ToolUseID && m.AgentID != "" && d.s.items[id] == nil && !d.s.watches[id] {
			d.updateChild(id, func(a *proto.Subagent) { a.ID = m.AgentID; a.SessionID = d.s.row.SessionID + "@" + m.AgentID })
			id = m.AgentID
		}
		if m.AgentID != "" {
			d.tasks[m.AgentID] = id
		}
		if m.Async || m.Status == "async_launched" {
			d.updateChild(id, func(a *proto.Subagent) { a.Background = true })
			f.Subagent = d.childFacet(id, proto.SubagentRelationResult, proto.SubagentStatusRunning)
		} else {
			end := proto.SubagentStatusCompleted
			if b.IsError {
				end = proto.SubagentStatusFailed
			}
			d.finishChild(id, end, text)
			f.Subagent = d.childFacet(id, proto.SubagentRelationResult, end)
		}
	case proto.TaskKindShell, proto.TaskKindMonitor:
		id := cmp.Or(m.BackgroundTaskID, m.TaskID, d.tasks[b.ToolUseID], b.ToolUseID)
		if b.IsError && m.BackgroundTaskID == "" {
			f.Task = d.finishTask(id, b.ToolUseID, nativeTask{Status: proto.TaskStatusFailed, Summary: text})
		} else {
			f.Task = d.startTask(id, b.ToolUseID, call, nativeTask{OutputFile: m.OutputFile})
		}
	}
	if !b.IsError && call.target != "" {
		switch call.name {
		case "TaskStop", "StopTask", "KillShell", "KillBash":
			d.task(child, native, nativeTask{TaskID: call.target, Status: proto.TaskStatusCancelled})
		}
	}
	d.planEvent(child, &result, meta)
	d.append(d.s, child, native, result)
}

func toolFacet(name, status string) *proto.ToolFacet {
	facet := &proto.ToolFacet{Kind: turnmodel.KindOf(name), Name: name, Status: status}
	if server, name, ok := turnmodel.SplitMCP(name); ok {
		facet.Mcp = &proto.McpRef{Server: server, Tool: name}
	}
	return facet
}

func resultText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var list []block
	if json.Unmarshal(raw, &list) == nil {
		var texts []string
		for _, b := range list {
			if b.Text != "" {
				texts = append(texts, b.Text)
			}
		}
		if len(texts) > 0 {
			return strings.Join(texts, "\n")
		}
	}
	return string(raw)
}

func (d *decoder) child(call string) string {
	for _, a := range d.s.row.Subagents {
		if a.ToolUseID == call || a.ID == call {
			return a.ID
		}
	}
	if id := d.tasks[call]; id != "" {
		return id
	}
	d.upsertChild(call, call, d.tools[call])
	return call
}

func (d *decoder) childFacet(id, relation, status string) *proto.SubagentFacet {
	for _, a := range d.s.row.Subagents {
		if a.ID == id {
			facet := &proto.SubagentFacet{ID: id, SessionID: a.SessionID, Name: a.Description, AgentType: a.Type,
				Model: a.Model, Relation: relation, Status: status}
			if relation == proto.SubagentRelationResult {
				facet.Summary = a.LastText
			}
			return facet
		}
	}
	return &proto.SubagentFacet{ID: id, Relation: relation, Status: status}
}

func (d *decoder) upsertChild(id, call string, t tool) {
	if slices.ContainsFunc(d.s.row.Subagents, func(a proto.Subagent) bool { return id == a.ID }) {
		return
	}
	now := d.cfg.Clock.Now()
	a := proto.Subagent{ID: id, SessionID: d.s.row.SessionID + "@" + id, Type: t.agentType, Description: t.description,
		ToolUseID: call, ParentID: t.parent, Background: t.background, Model: t.model, StartedAt: now, UpdatedAt: now,
		Running: true, Status: proto.StatusWorking}
	d.s.row.Subagents = append(d.s.row.Subagents, a)
}

func (d *decoder) updateChild(id string, update func(*proto.Subagent)) {
	for i, a := range d.s.row.Subagents {
		if a.ID == id {
			update(&a)
			a.UpdatedAt = d.cfg.Clock.Now()
			d.s.row.Subagents[i] = a
			return
		}
	}
}

func (d *decoder) finishChild(id, status, text string) {
	d.flush(id)
	d.delta(id, "answer", "")
	d.updateChild(id, func(a *proto.Subagent) {
		a.Running, a.Status = false, proto.SubagentStatusCompleted
		if status == proto.SubagentStatusFailed {
			a.Status = "failed"
		} else if status == proto.SubagentStatusCancelled {
			a.Status = "stopped"
		}
		a.LastText = cmp.Or(text, a.LastText)
	})
}

func (d *decoder) startTask(id, call string, t tool, n nativeTask) *proto.TaskFacet {
	if id == "" {
		return nil
	}
	if old := d.tasks[call]; old != "" && old != id {
		d.s.row.Background = slices.DeleteFunc(d.s.row.Background, func(task proto.BackgroundTask) bool { return task.ID == old })
	}
	if call != "" {
		d.tasks[call] = id
	}
	row := &d.s.row
	task := proto.BackgroundTask{ID: id, Kind: cmp.Or(t.kind, proto.TaskKindShell), Description: cmp.Or(t.description, n.Description),
		Command: cmp.Or(t.command, n.Command), OutputFile: n.OutputFile, StartedAt: t.startedAt,
		CanStop: d.s.overviewControl && id != call && t.kind == proto.TaskKindShell}
	if task.StartedAt.IsZero() {
		task.StartedAt = d.cfg.Clock.Now()
	}
	if i := slices.IndexFunc(row.Background, func(t proto.BackgroundTask) bool { return t.ID == id }); i >= 0 {
		prior := row.Background[i]
		task.StartedAt = prior.StartedAt
		task.Description = cmp.Or(task.Description, prior.Description)
		task.Command = cmp.Or(task.Command, prior.Command)
		task.OutputFile = cmp.Or(task.OutputFile, prior.OutputFile)
		row.Background[i] = task
	} else if !slices.ContainsFunc(row.BackgroundEnded(), func(t proto.BackgroundTask) bool { return t.ID == id }) {
		row.Background = append(row.Background, task)
	}
	return taskFacet(task, proto.TaskStatusRunning)
}

func (d *decoder) finishTask(id, call string, n nativeTask) *proto.TaskFacet {
	row := &d.s.row
	t := proto.BackgroundTask{ID: id, Kind: cmp.Or(d.tools[call].kind, proto.TaskKindShell)}
	ended := slices.Clone(row.BackgroundEnded())
	if i := slices.IndexFunc(ended, func(t proto.BackgroundTask) bool { return t.ID == id }); i >= 0 {
		t = ended[i]
		ended = slices.Delete(ended, i, i+1)
	}
	if i := slices.IndexFunc(row.Background, func(t proto.BackgroundTask) bool { return t.ID == id || t.ID == call }); i >= 0 {
		t = row.Background[i]
		row.Background = slices.Delete(row.Background, i, i+1)
	}
	t.ID, t.CanStop = id, false
	if t.EndedAt == nil {
		now := d.cfg.Clock.Now()
		t.Status, t.EndedAt = taskStatus(n.Status), &now
	}
	t.OutputFile, t.Description = cmp.Or(n.OutputFile, t.OutputFile), cmp.Or(t.Description, n.Description)
	if n.ExitCode != nil {
		t.ExitCode = n.ExitCode
	}
	if t.Status == proto.TaskStatusCompleted && t.ExitCode != nil && *t.ExitCode != 0 {
		t.Status = proto.TaskStatusFailed
	}
	ended = append(ended, t)
	row.SetBackgroundEnded(ended[max(0, len(ended)-100):])
	return taskFacet(t, t.Status)
}

func taskFacet(t proto.BackgroundTask, status string) *proto.TaskFacet {
	return &proto.TaskFacet{ID: t.ID, Kind: t.Kind, Status: status, Title: t.Description,
		Command: t.Command, OutputFile: t.OutputFile, ExitCode: t.ExitCode}
}

func taskStatus(status string) string {
	switch status {
	case "success", "completed", "finished", "ended":
		return proto.TaskStatusCompleted
	case "error", "failed", "timeout", "timed_out":
		return proto.TaskStatusFailed
	case "cancelled", "canceled", "stopped", "killed":
		return proto.TaskStatusCancelled
	default:
		return status
	}
}

func (d *decoder) task(child, native string, n nativeTask) {
	d.updateTask(child, native, n, false)
}

func (d *decoder) updateTask(child, native string, n nativeTask, progress bool) {
	call := d.tools[n.ToolID]
	if n.ToolID == "" {
		for id, task := range d.tasks {
			if task == n.TaskID && d.tools[id].name != "" {
				n.ToolID, call = id, d.tools[id]
				break
			}
		}
	}
	if n.ExitCode == nil {
		if _, tail, ok := strings.Cut(n.Summary, "exit code "); ok {
			code, _, _ := strings.Cut(tail, ")")
			if number, err := strconv.Atoi(strings.TrimSpace(code)); err == nil {
				n.ExitCode = &number
			}
		}
	}
	id := cmp.Or(n.TaskID, n.AgentID, n.ToolID)
	if id == "" {
		if !progress {
			d.mark(child, "system", "task_notification")
		}
		return
	}
	kind := cmp.Or(call.kind, proto.TaskKindShell)
	switch n.TaskType {
	case "local_agent", "agent", "subagent", "remote_agent":
		kind = proto.TaskKindAgent
	case "local_bash", "shell", "bash":
		kind = proto.TaskKindShell
	case "monitor", "local_monitor":
		kind = proto.TaskKindMonitor
	case "local_workflow", "workflow":
		kind = proto.TaskKindWorkflow
	}
	for _, a := range d.s.row.Subagents {
		if a.ID == id || d.tasks[id] == a.ID {
			kind = proto.TaskKindAgent
			break
		}
	}
	f := &proto.ItemFacets{Notice: &proto.NoticeFacet{Code: proto.NoticeCodeTaskUpdate, Severity: proto.NoticeSeverityInfo},
		Native: &proto.NativeRef{Agent: "claude", Type: "task_notification"}}
	status := taskStatus(n.Status)
	switch kind {
	case proto.TaskKindAgent:
		agentID := cmp.Or(d.tasks[id], n.AgentID, id)
		if n.ToolID != "" {
			agentID = d.child(n.ToolID)
		}
		d.tasks[id] = agentID
		d.upsertChild(agentID, n.ToolID, call)
		d.updateChild(agentID, func(a *proto.Subagent) {
			a.Background = true
			a.Type, a.Description, a.Model = cmp.Or(n.AgentType, a.Type), cmp.Or(n.Description, a.Description), cmp.Or(n.Model, a.Model)
		})
		relation, phase := proto.SubagentRelationSpawn, proto.SubagentStatusRunning
		switch status {
		case proto.TaskStatusCompleted, proto.TaskStatusFailed, proto.TaskStatusCancelled:
			relation, phase = proto.SubagentRelationResult, status
			d.finishChild(agentID, phase, n.Summary)
		case proto.TaskStatusWaiting:
			phase = proto.SubagentStatusWaiting
		}
		f.Subagent = d.childFacet(agentID, relation, phase)
	default:
		call.kind = kind
		switch status {
		case proto.TaskStatusCompleted, proto.TaskStatusFailed, proto.TaskStatusCancelled:
			f.Task = d.finishTask(id, n.ToolID, n)
		default:
			f.Task = d.startTask(id, n.ToolID, call, n)
			f.Task.Status = cmp.Or(status, proto.TaskStatusRunning)
		}
	}
	if progress && status != proto.TaskStatusCompleted && status != proto.TaskStatusFailed && status != proto.TaskStatusCancelled {
		return // Progress updates the inventory above; only lifecycle events occupy the transcript.
	}
	d.append(d.s, child, native, proto.Item{Kind: proto.KindNotice, Role: "system", Text: n.Summary, Facets: f})
}

func (d *decoder) taskXML(child, native, text string) bool {
	const start, end = "<task-notification>", "</task-notification>"
	found := false
	for {
		_, rest, ok := strings.Cut(text, start)
		if !ok {
			return found
		}
		body, tail, ok := strings.Cut(rest, end)
		if !ok {
			return found
		}
		var n nativeTask
		if xml.Unmarshal([]byte(start+body+end), &n) == nil && n.TaskID != "" {
			d.task(child, native, n)
			found = true
		}
		text = tail
	}
}

func (d *decoder) inventory(tasks []nativeTask) {
	active := make(map[string]bool, len(tasks))
	for _, n := range tasks {
		id := cmp.Or(n.TaskID, n.LegacyID)
		if id == "" {
			continue
		}
		start := d.tools[n.ToolID]
		switch cmp.Or(n.TaskType, n.Kind) {
		case "local_bash", "bash", proto.TaskKindShell:

			start.kind = proto.TaskKindShell
		case "local_agent", "remote_agent", "subagent", proto.TaskKindAgent:
			start.kind = proto.TaskKindAgent
		case "local_monitor", proto.TaskKindMonitor:
			start.kind = proto.TaskKindMonitor
		case "local_workflow", proto.TaskKindWorkflow:
			start.kind = proto.TaskKindWorkflow
		}
		active[id] = true
		d.startTask(id, n.ToolID, start, n)
	}
	d.s.row.Background = slices.DeleteFunc(d.s.row.Background, func(task proto.BackgroundTask) bool { return !active[task.ID] })
}
