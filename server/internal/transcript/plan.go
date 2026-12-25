package transcript

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The agent's plan: Claude Code keeps a task list, the TodoWrite list (each call writes
// the whole list) or, with the newer task tools, items TaskCreate adds and TaskUpdate edits by id (TaskList reads
// them all back). Meta.Plan counts the latest list. The list is rebuilt from the calls' successful results the way
// the transcript view folds them (foldTaskSnapshots), so a call that failed changes nothing.

// planTools are the tools whose results change the plan.
var planTools = map[string]bool{"TodoWrite": true, "TaskCreate": true, "TaskUpdate": true, "TaskList": true}

// PlanMarkers let selective readers find calls. Results hold their call ID instead of a tool name.
var PlanMarkers = [][]byte{[]byte(`"name":"TodoWrite"`), []byte(`"name":"TaskCreate"`), []byte(`"name":"TaskUpdate"`),
	[]byte(`"name":"TaskList"`)}

// PlanRolloutRecord identifies native plan calls, their results and turn boundaries.
func (m *Meta) PlanRolloutRecord(line []byte) bool {
	return bytes.Contains(line, []byte(`"name":"update_plan"`)) || len(m.rolloutCalls) > 0 &&
		(bytes.Contains(line, []byte(`"type":"task_started"`)) || bytes.Contains(line, []byte(`"source":"agent"`)) ||
			bytes.Contains(line, []byte(`"type":"function_call_output"`)))
}

// planCurrentLen (runes): the step in progress is one line on a task card and in the snapshot.
const planCurrentLen = 120

// planItem is one item of the plan; activeForm is what the agent says while it works on it ("Running the tests").
type planItem struct {
	id, subject, activeForm, status string
}

// PlanTracker projects successful native plan calls into ordered plan updates.
type PlanTracker struct {
	Plan        *proto.PlanInfo
	planItems   []planItem
	planUses    map[string]proto.Item
	planPending [][]byte
}

// IsPlanTool reports whether the tool belongs to the native checklist protocol.
func IsPlanTool(name string) bool { return planTools[name] }

// Observe matches a plan call to its result and applies the accepted change.
func (m *PlanTracker) Observe(it proto.Item, task json.RawMessage) *proto.PlanFacet {
	if it.ToolUseID == "" {
		return nil
	}
	switch {
	case it.Kind == proto.KindToolUse && planTools[it.ToolName]:
		if m.planUses == nil {
			m.planUses = map[string]proto.Item{}
		}
		if len(m.planUses) >= planPendingMax { // calls whose results never came (an interrupted turn)
			clear(m.planUses)
		}
		m.planUses[it.ToolUseID] = it
		m.pendingIDs()
	case it.Kind == proto.KindToolResult:
		use, ok := m.planUses[it.ToolUseID]
		if !ok {
			return nil
		}
		delete(m.planUses, it.ToolUseID)
		m.pendingIDs()
		at := it.TS
		if at.IsZero() {
			at = use.TS
		}
		if use.ToolName == "TaskCreate" && taskObject(task).str("id") != nil {
			record, _ := json.Marshal(map[string]json.RawMessage{"task": task})
			it.Text = string(record)
		}
		var activeForm *string
		if use.ToolName == "TaskCreate" || use.ToolName == "TaskUpdate" {
			if s := taskObject(use.ToolInput).str("activeForm"); s != nil {
				activeForm = s
			}
		}
		var facet *proto.PlanFacet
		for _, snap := range foldTaskSnapshots([]proto.Item{it}, map[string]proto.Item{it.ToolUseID: use}) {
			m.applyPlan(snap, activeForm)
			facet = m.planFacet()
		}
		m.countPlan(at)
		return facet
	}
	return nil
}

func (m *PlanTracker) planFacet() *proto.PlanFacet {
	entries := make([]proto.PlanEntry, 0, len(m.planItems))
	for _, p := range m.planItems {
		entries = append(entries, p.entry())
	}
	return &proto.PlanFacet{Mode: proto.TurnPlanModeReplace, Entries: entries}
}

func (p planItem) entry() proto.PlanEntry {
	return proto.PlanEntry{ID: p.id, Title: p.subject, ActiveForm: p.activeForm, Status: p.status}
}

// PlanPending is the ids of plan tool calls still waiting for their result (nil when none is), for readers that skip
// lines: the result line holds its call's id. Callers must not change it.
func (m *PlanTracker) PlanPending() [][]byte { return m.planPending }

// planPendingMax bounds the calls waiting for a result.
const planPendingMax = 16

func (m *PlanTracker) pendingIDs() {
	m.planPending = nil // a new slice: a copy of the Meta may hold the old one
	for id := range m.planUses {
		m.planPending = append(m.planPending, []byte(id))
	}
}

// applyPlan applies one result to the list, as the clients rebuild a folded run's tasks: TodoWrite replaces the todo
// items, TaskList the task items; a field a result leaves out keeps its earlier value; a deleted task goes.
func (m *PlanTracker) applyPlan(snap proto.FoldTaskSnapshot, activeForm *string) {
	m.planItems = slices.Clone(m.planItems) // a copy of the Meta may hold the old list
	switch snap.Replace {
	case "todo":
		m.planItems = dropItems(m.planItems, func(p planItem) bool { return strings.HasPrefix(p.id, "todo:") })
	case "task":
		keep := map[string]bool{}
		for _, e := range snap.Entries {
			keep[e.ID] = true
		}
		m.planItems = dropItems(m.planItems, func(p planItem) bool { return strings.HasPrefix(p.id, "task:") && !keep[p.id] })
	}
	for _, e := range snap.Entries {
		i := -1
		for j, p := range m.planItems {
			if p.id == e.ID {
				i = j
				break
			}
		}
		if e.Status != nil && *e.Status == "deleted" {
			if i >= 0 {
				m.planItems = append(m.planItems[:i], m.planItems[i+1:]...)
			}
			continue
		}
		var next planItem
		if i >= 0 {
			next = m.planItems[i]
		}
		next.id = e.ID
		// TaskList's text lines add the owner and blockers after the subject: an item already known keeps its own.
		if e.Subject != nil && (snap.Replace != "task" || i < 0) {
			next.subject = *e.Subject
		}
		switch {
		case strings.HasPrefix(e.ID, "todo:"): // a todo's description is its activeForm
			next.activeForm = ""
			if e.Description != nil {
				next.activeForm = *e.Description
			}
		case activeForm != nil:
			next.activeForm = *activeForm
		}
		switch {
		case e.Status != nil:
			next.status = *e.Status
		case i < 0:
			next.status = snap.FallbackStatus
		}
		if i >= 0 {
			m.planItems[i] = next
		} else {
			m.planItems = append(m.planItems, next)
		}
	}
}

func dropItems(items []planItem, drop func(planItem) bool) []planItem {
	out := items[:0]
	for _, p := range items {
		if !drop(p) {
			out = append(out, p)
		}
	}
	return out
}

// countPlan sets Meta.Plan from the list: nil when it is empty, and a new At only when what it shows changes.
func (m *PlanTracker) countPlan(at time.Time) {
	if len(m.planItems) == 0 {
		m.Plan = nil
		return
	}
	next := proto.PlanInfo{Total: len(m.planItems)}
	for _, p := range m.planItems {
		switch p.status {
		case "completed":
			next.Done++
		case "in_progress":
			if next.Current == "" {
				next.Current = planLine(p)
			}
		}
	}
	if was := m.Plan; was != nil && was.Done == next.Done && was.Total == next.Total && was.Current == next.Current {
		return
	}
	next.At = at
	m.Plan = &next
}

// planLine is an item in progress on one line: its activeForm, else its subject.
func planLine(p planItem) string {
	s := strings.TrimSpace(p.activeForm)
	if s == "" {
		s = strings.TrimSpace(p.subject)
	}
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	if r := []rune(s); len(r) > planCurrentLen {
		return string(r[:planCurrentLen-1]) + "…"
	}
	return s
}
