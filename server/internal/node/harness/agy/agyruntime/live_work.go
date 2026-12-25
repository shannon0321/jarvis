package agyruntime

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

type workEvent struct {
	item  proto.Item
	child *proto.SubagentFacet
	task  *proto.TaskFacet
}

// liveWork projects the background tasks, subagents and timers a session's
// tool calls start, until the transcript records their outcome.
type liveWork struct {
	seq      int
	items    []proto.Item
	latest   map[string]int
	reducer  *turnmodel.Reducer
	calls    map[string]*liveCall
	children map[string]bool
	role     string
}

// liveCall is a tool call the CLI reported and has not finished.
type liveCall struct {
	name       string
	input      json.RawMessage
	status     string
	background bool
	receipt    turnmodel.MCPReceipt
	outputSeen bool
	timer      string // the timer this schedule call armed
}

func (r *Runtime) liveLocked(id string) *liveWork {
	work := r.live[id]
	if work == nil {
		work = &liveWork{latest: make(map[string]int), reducer: turnmodel.NewReducer(), calls: make(map[string]*liveCall), children: make(map[string]bool)}
		r.live[id] = work
	}
	return work
}

// LiveItems returns controller-owned notices and lifecycle items.
func (r *Runtime) LiveItems(id string) []proto.Item {
	r.mu.Lock()
	defer r.mu.Unlock()
	if work := r.live[id]; work != nil {
		return slices.Clone(work.items)
	}
	return []proto.Item{}
}

// OverlayNotices returns only user-visible diagnostic notices that do not appear in the native transcript file.
func (r *Runtime) OverlayNotices(id string) []proto.Item {
	r.mu.Lock()
	defer r.mu.Unlock()
	work := r.live[id]
	if work == nil {
		return nil
	}
	var notices []proto.Item
	for _, item := range work.items {
		if item.Facets != nil && item.Facets.Notice != nil && item.Facets.Notice.Code == proto.NoticeCodeUnknownEvent {
			notices = append(notices, item)
		}
	}
	return notices
}

func (r *Runtime) reportUnhandled(id string, events []UnhandledEvent) {
	for _, event := range events {
		event.SessionID = id
		r.mu.Lock()
		r.liveLocked(id).append(event.Notice(time.Now().UTC()))
		r.mu.Unlock()
		if fn := r.cfg.OnUnhandledEvent; fn != nil {
			fn(event)
		}
	}
}

func (w *liveWork) append(item proto.Item) {
	w.seq++
	item.Seq = w.seq
	item.ID = fmt.Sprintf("agy-live#%d", item.Seq)
	w.items = append(w.items, item)
	w.reducer.Observe(item)
	if w.seq%liveTail == 0 && len(w.items) >= 2*liveTail {
		w.compact()
	}
}

// Native history owns the full record. Retain a tail of live notices and
// the latest state of every still active task, regardless of its age.
const liveTail = 256

func (w *liveWork) compact() {
	keys := make(map[int]string, len(w.latest))
	for key, i := range w.latest {
		keys[i] = key
	}
	latest := make(map[string]int)
	reducer := turnmodel.NewReducer()
	kept := make([]proto.Item, 0, liveTail)
	for i, item := range w.items {
		key := keys[i]
		if i < len(w.items)-liveTail {
			if key == "" {
				continue
			}
			task, child := item.Facets.Task, item.Facets.Subagent
			running := task != nil && (task.Status == proto.TaskStatusRunning || task.Status == proto.TaskStatusScheduled)
			if !running && (child == nil || child.Status != proto.SubagentStatusRunning) {
				continue
			}
		}
		if key != "" {
			latest[key] = len(kept)
		}
		kept = append(kept, item)
		reducer.Observe(item)
	}
	w.items, w.latest, w.reducer = kept, latest, reducer
}

// tool applies a tool call update and reports whether the session's work changed.
func (w *liveWork) tool(u acp.SessionUpdate, now time.Time) (bool, proto.Item) {
	before := w.seq
	// A subagent's calls show that it runs; its commands and tools are its own.
	if child := childConversation(u.ToolCallID); child != "" {
		if !w.children[child] {
			w.children[child] = true
			w.record(workEvent{item: proto.Item{TS: now}, child: &proto.SubagentFacet{ID: child, SessionID: "agy-" + child,
				AgentType: w.role, Status: proto.SubagentStatusRunning, Relation: proto.SubagentRelationSpawn}})
		}
		return w.seq != before, proto.Item{}
	}
	call := w.calls[u.ToolCallID]
	if call == nil {
		call = &liveCall{}
		w.calls[u.ToolCallID] = call
		// A command that runs while the agent moves on was sent to the background.
		w.background(now, u.ToolCallID)
	}
	call.name = cmp.Or(u.Name, call.name)
	if len(u.RawInput) != 0 {
		call.input = u.RawInput
	}
	name := compat.CanonicalMCPToolName(call.name)
	tool := turnmodel.WorkReceiptTool(name, call.input)
	waitingForCall := call.name == "" || tool == "" && len(call.input) == 0 &&
		(name == "mcp__persona__persona_call" || name == "mcp__jarvis__persona_call")
	if len(u.RawOutput) != 0 && (waitingForCall || tool != "") {
		call.outputSeen = true
		var result turnmodel.MCPReceipt
		if json.Unmarshal(u.RawOutput, &result) == nil {
			call.receipt = result
		}
	}
	if u.Status != "" && (call.status != acp.ToolCompleted || u.Status == acp.ToolFailed) {
		call.status = u.Status
	}
	var input struct {
		Role          string   `json:"Role"`
		Action        string   `json:"Action"`
		Conversations []string `json:"ConversationIds"`
		Recipient     string   `json:"Recipient"`
	}
	_ = json.Unmarshal(call.input, &input)
	finished := call.status == acp.ToolCompleted || call.status == acp.ToolFailed
	switch call.name {
	case "invoke_subagent":
		w.role = cmp.Or(input.Role, w.role)
	case "schedule":
		// The call runs for as long as its timer does: it ends when the timer fires or is cancelled.
		switch handle := agy.BackgroundResult(toolText(u)); {
		case call.timer == "" && len(call.input) != 0 && (handle != "" || call.status == acp.ToolInProgress):
			call.timer = cmp.Or(handle, u.ToolCallID)
			w.schedule(call.timer, call.input, now, now)
		case finished && handle == "":
			w.endTimer(call.timer, proto.TaskStatusCompleted, now)
		}
	case "send_message":
		if isUUID(input.Recipient) && call.status == acp.ToolCompleted {
			w.record(workEvent{item: proto.Item{TS: now}, child: &proto.SubagentFacet{
				ID: input.Recipient, SessionID: "agy-" + input.Recipient, Relation: proto.SubagentRelationMessageTo}})
		}
	case "manage_subagents":
		if strings.EqualFold(input.Action, "kill") && call.status == acp.ToolCompleted {
			for _, id := range input.Conversations {
				if isUUID(id) {
					delete(w.children, id)
					w.record(workEvent{item: proto.Item{TS: now}, child: &proto.SubagentFacet{ID: id, SessionID: "agy-" + id,
						Relation: proto.SubagentRelationCancel, Status: proto.SubagentStatusCancelled}})
				}
			}
		}
	case "run_command":
		if finished && call.background {
			task := w.command(u.ToolCallID, call)
			task.Status, task.ExitCode = proto.TaskStatusCompleted, commandExit(u.RawOutput)
			if call.status == acp.ToolFailed || task.ExitCode != nil && *task.ExitCode != 0 {
				task.Status = proto.TaskStatusFailed
			}
			w.record(workEvent{item: proto.Item{TS: now, Text: strings.Clone(textfmt.Clip(toolText(u), 4096))}, task: &task})
		}
	}
	var receipt proto.Item
	if call.status == acp.ToolCompleted && u.ToolCallID != "" {
		// Native history keeps only successful receipts (receiptItems): a refusal's code is not recorded here.
		if value := call.receipt.ForTool(tool); value != nil && !call.receipt.IsError {
			receipt = proto.Item{TS: now, ToolUseID: u.ToolCallID, ToolName: name, ToolInput: call.input, WorkReceipt: value}
		}
		if waitingForCall && call.receipt.HasWorkReceipt() || tool != "" && !call.outputSeen {
			// ACP can send the declaration, terminal status, and output in separate updates.
			finished = false
		}
	}
	if finished {
		delete(w.calls, u.ToolCallID)
	}
	w.expireTimers(now)
	return w.seq != before, receipt
}

// background marks the commands still running, other than except, as
// background tasks and reports whether any was.
func (w *liveWork) background(now time.Time, except string) bool {
	before := w.seq
	for _, id := range slices.Sorted(func(yield func(string) bool) {
		for id := range w.calls {
			if !yield(id) {
				return
			}
		}
	}) {
		call := w.calls[id]
		if id == except || call.background || call.name != "run_command" || call.status != acp.ToolInProgress {
			continue
		}
		call.background = true
		task := w.command(id, call)
		task.Status = proto.TaskStatusRunning
		w.record(workEvent{item: proto.Item{TS: now}, task: &task})
	}
	return w.seq != before
}

// holdsPrompt reports that all the CLI still runs is behind the agent: timers
// and background commands. It keeps a prompt open for them after its reply.
func (w *liveWork) holdsPrompt() bool {
	held := false
	for _, call := range w.calls {
		if call.status == acp.ToolCompleted || call.status == acp.ToolFailed {
			continue
		}
		if call.name != "schedule" && !call.background {
			return false
		}
		held = true
	}
	return held && len(w.children) == 0
}

func (w *liveWork) command(id string, call *liveCall) proto.TaskFacet {
	var input struct {
		Command string `json:"CommandLine"`
		Summary string `json:"toolSummary"`
	}
	_ = json.Unmarshal(call.input, &input)
	return proto.TaskFacet{ID: id, Kind: proto.TaskKindShell, Command: strings.Clone(textfmt.Clip(input.Command, 4096)), Title: strings.Clone(textfmt.Clip(input.Summary, 240))}
}

// settle applies a prompt's end: subagents it waited for are done, commands
// it left running keep running as background tasks, and a cancelled prompt
// stops both.
func (w *liveWork) settle(now time.Time, cancelled bool) bool {
	before := w.seq
	if cancelled {
		for _, id := range slices.Sorted(func(yield func(string) bool) {
			for id := range w.calls {
				if !yield(id) {
					return
				}
			}
		}) {
			call := w.calls[id]
			if call.name == "run_command" && call.background {
				task := w.command(id, call)
				task.Status = proto.TaskStatusCancelled
				w.record(workEvent{item: proto.Item{TS: now}, task: &task})
			}
		}
		for _, timer := range w.reducer.Snapshot().Timers {
			w.endTimer(timer.ID, proto.TaskStatusCancelled, now)
		}
		clear(w.calls)
	} else {
		w.background(now, "")
	}
	for _, child := range slices.Sorted(func(yield func(string) bool) {
		for id := range w.children {
			if !yield(id) {
				return
			}
		}
	}) {
		status, relation := proto.SubagentStatusCompleted, proto.SubagentRelationResult
		if cancelled {
			status, relation = proto.SubagentStatusCancelled, proto.SubagentRelationCancel
		}
		w.record(workEvent{item: proto.Item{TS: now}, child: &proto.SubagentFacet{ID: child, SessionID: "agy-" + child, Status: status, Relation: relation}})
	}
	clear(w.children)
	w.expireTimers(now)
	return w.seq != before
}

func toolText(u acp.SessionUpdate) string {
	var parts []string
	for _, content := range u.ToolContent() {
		if content.Content != nil && content.Content.Type == "text" {
			parts = append(parts, content.Content.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func commandExit(raw json.RawMessage) *int {
	var output struct {
		Exit *int `json:"exit_code"`
	}
	if json.Unmarshal(raw, &output) != nil {
		return nil
	}
	return output.Exit
}

func (w *liveWork) timer(id string) *proto.TaskFacet {
	if at, seen := w.latest["task:"+id]; seen {
		if task := w.items[at].Facets.Task; task.Kind == proto.TaskKindTimer {
			return task
		}
	}
	return nil
}

func (w *liveWork) schedule(id string, args json.RawMessage, at, now time.Time) {
	if id == "" || w.timer(id) != nil {
		return
	}
	spec := agy.ScheduleSpec(args, at)
	if agy.TimerExpired(spec, now) {
		return
	}
	w.record(workEvent{item: proto.Item{TS: at}, task: &proto.TaskFacet{
		ID: id, Kind: proto.TaskKindTimer, Status: proto.TaskStatusScheduled, Timer: spec, Title: spec.Prompt}})
}

func (w *liveWork) endTimer(id, status string, now time.Time) {
	if timer := w.timer(id); timer != nil && timer.Status == proto.TaskStatusScheduled {
		ended := *timer
		ended.Status = status
		w.record(workEvent{item: proto.Item{TS: now}, task: &ended})
	}
}

func (w *liveWork) expireTimers(now time.Time) {
	for _, timer := range w.reducer.Snapshot().Timers {
		if agy.TimerExpired(timer.Timer, now) {
			timer.Status = proto.TaskStatusCompleted
			w.record(workEvent{item: proto.Item{TS: now}, task: &timer})
		}
	}
}

func (r *Runtime) expireTimers(now time.Time) {
	r.mu.Lock()
	dirty := false
	for id, s := range r.sessions {
		if w := r.live[id]; w != nil {
			items := w.seq
			w.expireTimers(now)
			if w.seq != items {
				r.applyWorkLocked(&s, w)
				r.sessions[id] = s
				dirty = true
			}
		}
	}
	if dirty {
		if err := r.saveInventoryLocked(); err != nil {
			r.cfg.Logf("agy: save expired timers: %v", err)
		}
	}
	r.mu.Unlock()
	if dirty {
		r.publish()
	}
}

func (w *liveWork) record(event workEvent) {
	item := event.item
	item.Role, item.Kind = "system", proto.KindNotice
	if item.Facets == nil {
		item.Facets = &proto.ItemFacets{}
	}
	f := item.Facets
	f.Subagent, f.Task = event.child, event.task
	var key string
	if event.task != nil {
		task := event.task
		key = "task:" + task.ID
		if at, seen := w.latest[key]; seen {
			previous := w.items[at].Facets.Task
			if previous.Status != proto.TaskStatusRunning && task.Status == proto.TaskStatusRunning {
				return
			}
			task.Title, task.Command = cmp.Or(task.Title, previous.Title), cmp.Or(task.Command, previous.Command)
			if task.ExitCode == nil {
				task.ExitCode = previous.ExitCode
			}
			if task.Status == previous.Status && task.Title == previous.Title && task.Command == previous.Command &&
				sameExit(task.ExitCode, previous.ExitCode) {
				return
			}
		}
	} else {
		child := event.child
		key = "child:" + child.ID
		if child.Status == "" {
			key += ":" + child.Relation + ":" + item.TS.Format(time.RFC3339Nano)
		}
		if at, seen := w.latest[key]; seen {
			previous := w.items[at].Facets.Subagent
			if child.Status == proto.SubagentStatusRunning && previous.Status != proto.SubagentStatusRunning {
				return
			}
			child.Name, child.AgentType = cmp.Or(child.Name, previous.Name), cmp.Or(child.AgentType, previous.AgentType)
			if child.Status == previous.Status && child.Name == previous.Name && child.AgentType == previous.AgentType &&
				(item.Text == "" || item.Text == w.items[at].Text) {
				return
			}
		}
	}
	w.latest[key] = len(w.items)
	w.append(item)
}

func sameExit(a, b *int) bool {
	return a == b || a != nil && b != nil && *a == *b
}

func (r *Runtime) applyWorkLocked(current *row, w *liveWork) {
	snapshot := w.reducer.Snapshot()
	parent := (*proto.Session)(&current.sessionRow)
	snapshot.ApplyTimers(parent)
	parent.Background = slices.DeleteFunc(snapshot.Background, func(task proto.BackgroundTask) bool { return w.timer(task.ID) != nil })
	parent.SetBackgroundEnded(snapshot.BackgroundEnded)
	parent.Subagents = snapshot.Subagents
	parent.BackgroundWorking = len(parent.Background) > 0
	for _, agent := range parent.Subagents {
		id := agent.SessionID
		if id == "" {
			continue
		}
		child, exists := r.sessions[id]
		if !exists {
			child = row{sessionRow: sessionRow{SessionID: id, Agent: "agy", SourceKind: proto.SourceRuntime,
				SourceInstanceID: "agy", Cwd: current.Cwd, Launcher: current.Launcher},
				nativeRow: nativeRow{Conversation: agent.ID, discovered: true}}
		}
		child.IsSubagent, child.ParentSessionID = true, parent.SessionID
		child.RootSessionID = cmp.Or(parent.RootSessionID, parent.SessionID)
		child.UpdatedAt, child.Title = agent.UpdatedAt, cmp.Or(agent.Description, child.Title)
		child.Status = proto.StatusIdle
		if agent.Running {
			child.Status = proto.StatusWorking
		}
		r.sessions[id] = child
	}
}
