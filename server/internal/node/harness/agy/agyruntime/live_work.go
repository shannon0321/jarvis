package agyruntime

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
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

var subagentUUIDPattern = lazyre.New(`(?i)\b[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}\b`)

type subagentSpawn struct {
	callID    string
	name      string
	agentType string
	startedAt time.Time
	assigned  bool
}

type liveChild struct {
	id         string
	name       string
	agentType  string
	toolUseID  string
	startedAt  time.Time
	updatedAt  time.Time
	steps      int
	seenCalls  map[string]bool
	calls      map[string]*liveCall
	lastTool   *proto.WorkflowTool
	activity   string
	activityAt *time.Time
}

type liveActivity struct {
	id, doing string
	at        time.Time
}

// liveWork projects the background tasks, subagents and timers a session's
// tool calls start, until the transcript records their outcome.
type liveWork struct {
	seq           int
	items         []proto.Item
	latest        map[string]int
	reducer       *turnmodel.Reducer
	calls         map[string]*liveCall
	children      map[string]bool
	childStats    map[string]*liveChild
	subagentCalls map[string]*subagentSpawn
	pendingSpawns []string
	childSpawns   map[string]subagentSpawn
	running       []liveActivity
}

// liveCall is a tool call the CLI reported and has not finished.
type liveCall struct {
	name       string
	title      string
	kind       string
	input      json.RawMessage
	status     string
	startedAt  time.Time
	background bool
	receipt    turnmodel.MCPReceipt
	outputSeen bool
	timer      string // the timer this schedule call armed
}

func (r *Runtime) liveLocked(id string) *liveWork {
	work := r.live[id]
	if work == nil {
		work = &liveWork{
			latest:        make(map[string]int),
			reducer:       turnmodel.NewReducer(),
			calls:         make(map[string]*liveCall),
			children:      make(map[string]bool),
			childStats:    make(map[string]*liveChild),
			subagentCalls: make(map[string]*subagentSpawn),
			childSpawns:   make(map[string]subagentSpawn),
		}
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

type toolUpdateResult struct {
	changed     bool
	liveChanged bool
	receipt     proto.Item
	activitySet bool
	activity    string
	activityAt  time.Time
}

func (w *liveWork) childTool(child string, u acp.SessionUpdate, now time.Time) (bool, bool) {
	before := w.seq
	liveChanged := false
	c := w.childStats[child]
	if c == nil {
		sp, ok := w.childSpawns[child]
		if !ok {
			for _, callID := range w.pendingSpawns {
				if candidate := w.subagentCalls[callID]; candidate != nil && !candidate.assigned {
					candidate.assigned = true
					sp, ok = *candidate, true
					break
				}
			}
		}
		startedAt := now
		if ok && !sp.startedAt.IsZero() {
			startedAt = sp.startedAt
		}
		c = &liveChild{
			id:        child,
			name:      sp.name,
			agentType: sp.agentType,
			toolUseID: sp.callID,
			startedAt: startedAt,
			updatedAt: now,
			seenCalls: make(map[string]bool),
			calls:     make(map[string]*liveCall),
		}
		w.childStats[child] = c
		liveChanged = true
	}
	if !w.children[child] {
		w.children[child] = true
		w.record(workEvent{item: proto.Item{TS: c.startedAt}, child: &proto.SubagentFacet{
			ID: child, SessionID: "agy-" + child, Name: c.name, AgentType: c.agentType,
			Status: proto.SubagentStatusRunning, Relation: proto.SubagentRelationSpawn,
		}})
	}
	call := c.calls[u.ToolCallID]
	if call == nil {
		call = &liveCall{startedAt: now}
		c.calls[u.ToolCallID] = call
	}
	call.name = cmp.Or(u.Name, call.name)
	if u.Title != nil && *u.Title != "" {
		call.title = *u.Title
	}
	call.kind = cmp.Or(u.ToolKind, call.kind)
	if len(u.RawInput) != 0 {
		call.input = u.RawInput
	}
	if u.Status != "" {
		call.status = u.Status
	}
	if u.ToolCallID != "" && !c.seenCalls[u.ToolCallID] {
		c.seenCalls[u.ToolCallID] = true
		c.steps++
		liveChanged = true
	}
	summary := agy.ToolActivity(call.name, call.input, call.title, call.kind)
	toolName := cmp.Or(call.name, call.kind, call.title)
	if toolName != "" || summary != "" {
		next := proto.WorkflowTool{ID: u.ToolCallID, Name: toolName, Summary: summary}
		if c.lastTool == nil || *c.lastTool != next {
			c.lastTool = &next
			liveChanged = true
		}
	}
	if summary != "" && (c.activity != summary || c.activityAt == nil || !c.activityAt.Equal(call.startedAt)) {
		c.activity = summary
		at := call.startedAt
		c.activityAt = &at
		liveChanged = true
	}
	c.updatedAt = now
	if call.status == acp.ToolCompleted || call.status == acp.ToolFailed {
		delete(c.calls, u.ToolCallID)
	}
	return w.seq != before, liveChanged
}

func (w *liveWork) clearRunning() {
	w.running = nil
}

func (w *liveWork) bindSubagentOutput(spawn *subagentSpawn, u acp.SessionUpdate, finished bool, now time.Time) bool {
	if spawn == nil {
		return false
	}
	seen := make(map[string]bool)
	var ids []string
	for _, source := range []string{toolText(u), string(u.RawOutput)} {
		for _, match := range subagentUUIDPattern.FindAllString(source, -1) {
			cid := strings.ToLower(match)
			if cid == "" || cid == strings.ToLower(u.ToolCallID) || seen[cid] {
				continue
			}
			seen[cid] = true
			ids = append(ids, cid)
		}
	}
	liveChanged := false
	for _, cid := range ids {
		spawn.assigned = true
		w.childSpawns[cid] = *spawn
		if c := w.childStats[cid]; c != nil {
			changedName := false
			if spawn.name != "" && c.name != spawn.name {
				c.name = spawn.name
				changedName = true
			}
			if spawn.agentType != "" && c.agentType != spawn.agentType {
				c.agentType = spawn.agentType
				changedName = true
			}
			c.toolUseID = cmp.Or(spawn.callID, c.toolUseID)
			if changedName {
				liveChanged = true
				if w.children[cid] {
					w.record(workEvent{item: proto.Item{TS: now}, child: &proto.SubagentFacet{
						ID: cid, SessionID: "agy-" + cid, Name: c.name, AgentType: c.agentType,
						Status: proto.SubagentStatusRunning, Relation: proto.SubagentRelationSpawn,
					}})
				}
			}
		} else if finished {
			startedAt := spawn.startedAt
			if startedAt.IsZero() {
				startedAt = now
			}
			c = &liveChild{
				id:        cid,
				name:      spawn.name,
				agentType: spawn.agentType,
				toolUseID: spawn.callID,
				startedAt: startedAt,
				updatedAt: now,
				seenCalls: make(map[string]bool),
				calls:     make(map[string]*liveCall),
			}
			w.childStats[cid] = c
			w.children[cid] = true
			w.record(workEvent{item: proto.Item{TS: startedAt}, child: &proto.SubagentFacet{
				ID: cid, SessionID: "agy-" + cid, Name: c.name, AgentType: c.agentType,
				Status: proto.SubagentStatusRunning, Relation: proto.SubagentRelationSpawn,
			}})
			liveChanged = true
		}
	}
	return liveChanged
}

// tool applies a tool call update and reports whether the session's work changed.
func (w *liveWork) tool(u acp.SessionUpdate, now time.Time) toolUpdateResult {
	before := w.seq
	// A subagent's calls show that it runs; its commands and tools are its own.
	if child := childConversation(u.ToolCallID); child != "" {
		changed, liveChanged := w.childTool(child, u, now)
		return toolUpdateResult{changed: changed, liveChanged: liveChanged}
	}
	call := w.calls[u.ToolCallID]
	if call == nil {
		call = &liveCall{startedAt: now}
		w.calls[u.ToolCallID] = call
		// A command that runs while the agent moves on was sent to the background.
		w.background(now, u.ToolCallID)
	}
	call.name = cmp.Or(u.Name, call.name)
	if u.Title != nil && *u.Title != "" {
		call.title = *u.Title
	}
	call.kind = cmp.Or(u.ToolKind, call.kind)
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
		TypeName      string   `json:"TypeName"`
		ToolSummary   string   `json:"toolSummary"`
		Action        string   `json:"Action"`
		Conversations []string `json:"ConversationIds"`
		Recipient     string   `json:"Recipient"`
	}
	_ = json.Unmarshal(call.input, &input)
	finished := call.status == acp.ToolCompleted || call.status == acp.ToolFailed
	liveChanged := false
	switch call.name {
	case "invoke_subagent":
		spawn := w.subagentCalls[u.ToolCallID]
		if spawn == nil {
			spawn = &subagentSpawn{callID: u.ToolCallID, startedAt: call.startedAt}
			w.subagentCalls[u.ToolCallID] = spawn
			w.pendingSpawns = append(w.pendingSpawns, u.ToolCallID)
		}
		spawn.name = cmp.Or(input.Role, input.ToolSummary, spawn.name)
		spawn.agentType = cmp.Or(input.TypeName, spawn.agentType)
		if w.bindSubagentOutput(spawn, u, finished && call.status == acp.ToolCompleted, now) {
			liveChanged = true
		}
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
	res := toolUpdateResult{liveChanged: liveChanged}
	if !call.background && call.name != "schedule" {
		doing := agy.ToolActivity(call.name, call.input, call.title, call.kind)
		if !finished {
			if doing != "" {
				if idx := slices.IndexFunc(w.running, func(a liveActivity) bool { return a.id == u.ToolCallID }); idx >= 0 {
					w.running[idx].doing = doing
				} else {
					w.running = append(w.running, liveActivity{id: u.ToolCallID, doing: doing, at: call.startedAt})
				}
				top := w.running[len(w.running)-1]
				res.activitySet, res.activity, res.activityAt = true, top.doing, top.at
			}
		} else {
			had := slices.IndexFunc(w.running, func(a liveActivity) bool { return a.id == u.ToolCallID }) >= 0
			w.running = slices.DeleteFunc(w.running, func(a liveActivity) bool { return a.id == u.ToolCallID })
			if len(w.running) > 0 {
				top := w.running[len(w.running)-1]
				res.activitySet, res.activity, res.activityAt = true, top.doing, top.at
			} else if !had && doing != "" {
				res.activitySet, res.activity, res.activityAt = true, doing, call.startedAt
			}
		}
	}
	if call.status == acp.ToolCompleted && u.ToolCallID != "" {
		// Native history keeps only successful receipts (receiptItems): a refusal's code is not recorded here.
		if value := call.receipt.ForTool(tool); value != nil && !call.receipt.IsError {
			res.receipt = proto.Item{TS: now, ToolUseID: u.ToolCallID, ToolName: name, ToolInput: call.input, WorkReceipt: value}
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
	res.changed = w.seq != before
	return res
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
		w.running = slices.DeleteFunc(w.running, func(a liveActivity) bool { return a.id == id })
		task := w.command(id, call)
		task.Status = proto.TaskStatusRunning
		w.record(workEvent{item: proto.Item{TS: now}, task: &task})
	}
	return w.seq != before
}

// runsInFront reports that one of calls, a model step's that are not over, holds the agent: it is neither a timer nor
// a command sent to the background. A subagent's call, which w does not keep, holds it too.
func (w *liveWork) runsInFront(calls map[string]bool) bool {
	for id := range calls {
		if call := w.calls[id]; call == nil || call.name != "schedule" && !call.background {
			return true
		}
	}
	return false
}

// behind reports a call that runs behind the agent, whose end starts work of the CLI's own: a timer, or a command
// sent to the background.
func (w *liveWork) behind(id string) bool {
	call := w.calls[id]
	return call != nil && (call.name == "schedule" || call.background)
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
		for id, call := range w.calls {
			// A finished prompt has no foreground work. Keep terminal calls for late receipts.
			if !call.background && call.name != "schedule" && call.status != acp.ToolCompleted {
				delete(w.calls, id)
			}
		}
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
	clear(w.subagentCalls)
	clear(w.childSpawns)
	w.pendingSpawns = nil
	w.running = nil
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
	for i := range parent.Subagents {
		agent := &parent.Subagents[i]
		if live := w.childStats[agent.ID]; live != nil {
			agent.Description = cmp.Or(live.name, agent.Description)
			agent.Type = cmp.Or(live.agentType, agent.Type)
			agent.ToolUseID = cmp.Or(live.toolUseID, agent.ToolUseID)
			if agent.StartedAt.IsZero() && !live.startedAt.IsZero() {
				agent.StartedAt = live.startedAt
			}
			if live.updatedAt.After(agent.UpdatedAt) {
				agent.UpdatedAt = live.updatedAt
			}
			if live.steps > agent.Steps {
				agent.Steps = live.steps
			}
			if live.lastTool != nil {
				lt := *live.lastTool
				agent.LastTool = &lt
			}
		}
	}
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
		if (*proto.Session)(&child.sessionRow).StartedAt().IsZero() && !agent.StartedAt.IsZero() {
			child.SetStartedAt(agent.StartedAt)
		}
		child.IsSubagent, child.ParentSessionID = true, parent.SessionID
		child.RootSessionID = cmp.Or(parent.RootSessionID, parent.SessionID)
		child.UpdatedAt, child.Title = agent.UpdatedAt, cmp.Or(agent.Description, child.Title)
		if agent.Running {
			child.Status = proto.StatusWorking
			if live := w.childStats[agent.ID]; live != nil && live.activity != "" {
				child.Activity = live.activity
				if live.activityAt != nil {
					at := *live.activityAt
					child.ActivityAt = &at
				}
			}
		} else {
			child.Status = proto.StatusIdle
			child.Activity, child.ActivityAt = "", nil
		}
		r.sessions[id] = child
	}
}
