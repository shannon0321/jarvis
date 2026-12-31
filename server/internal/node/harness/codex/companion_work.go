package codex

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

func (t nativeThread) parentID() string {
	if id := cmp.Or(t.ParentIDV2, t.ParentID); id != "" {
		return id
	}
	type parent struct {
		ID    string `json:"parent_thread_id"`
		IDV2  string `json:"parentThreadId"`
		Spawn *struct {
			ID string `json:"parent_thread_id"`
		} `json:"thread_spawn"`
	}
	var source struct {
		SubAgent *parent `json:"subAgent"`
	}
	_ = json.Unmarshal(t.Source, &source)
	if x := source.SubAgent; x != nil {
		if x.Spawn != nil {
			return x.Spawn.ID
		}
		return cmp.Or(x.ID, x.IDV2)
	}
	return ""
}

func (p *companion) collaborationLocked(s *companionSession, turn string, item nativeItem) {
	ids := append([]string(nil), item.Receivers...)
	if item.ChildID != "" && !slices.Contains(ids, item.ChildID) {
		ids = append(ids, item.ChildID)
	}
	for id := range item.AgentStates {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	tool := strings.NewReplacer("_", "", "-", "").Replace(strings.ToLower(cmp.Or(item.Tool, item.Kind)))
	for _, id := range ids {
		state := item.AgentStates[id]
		status := state.Status
		if status == "" {
			switch tool {
			case "spawnagent", "started":
				status = "running"
				if item.Status == "failed" {
					status = "errored"
				}
			case "closeagent", "interrupted":
				if item.Status != "inProgress" {
					status = "shutdown"
				}
			case "completed":
				status = "completed"
			}
		}
		if status != "" {
			p.childLocked(s, id, item.AgentName, item.AgentRole, item.Model, status, state.Message, turn)
		}
		if tool == "sendinput" || tool == "interacted" {
			p.r.upsertLocked(s, -1, p.subagentItem(id, p.threads[id], turn, proto.SubagentRelationMessageTo, "", ""))
		}
	}
}

func (p *companion) childStatusLocked(child *companionSession, status, message, turn string) {
	if parent := p.r.sessions[child.row.ParentSessionID]; parent != nil {
		p.childLocked(parent, child.row.SourceThreadID, "", "", "", status, message, turn)
	}
}

func (p *companion) childLocked(parent *companionSession, id, name, role, model, status, message, turn string) {
	if id == "" || id == parent.row.SourceThreadID {
		return
	}
	r := p.r
	at := r.cfg.Clock.Now().UTC()
	child := p.threads[id]
	if child == nil {
		child = r.newSession(Profile{Name: parent.row.Launcher}, parent.row.Cwd)
		child.row.SessionID = parent.row.SessionID + "@" + id
		child.history = child.row.SessionID
		child.row.SourceThreadID, child.row.IsSubagent, child.row.CanFork = id, true, false
		child.row.ParentSessionID, child.row.ParentThreadID = parent.row.SessionID, parent.row.SourceThreadID
		child.row.RootSessionID = cmp.Or(parent.row.RootSessionID, parent.row.SessionID)
		if parent.row.PermissionMode == harnesspolicy.ModeReadOnly {
			child.row.PermissionMode = harnesspolicy.ModeReadOnly
		}
		child.row.Capabilities = &proto.SessionCapabilities{Read: true}
		child.row.SetStartedAt(at)
		child.ready, child.process = true, p
		p.threads[id], r.sessions[child.row.SessionID] = child, child
	} else if child.row.StartedAt().IsZero() {
		child.row.SetStartedAt(at)
	}
	child.row.Title = cmp.Or(name, child.row.Title, role)
	child.row.Model = cmp.Or(model, child.row.Model)
	child.row.LastText = cmp.Or(message, child.row.LastText)
	child.row.UpdatedAt = at
	canonical, display, running := proto.SubagentStatusRunning, "working", true
	switch {
	case r.bridge.IsFinishSignal(status) || status == "idle":
		canonical, display, running = proto.SubagentStatusCompleted, proto.SubagentStatusCompleted, false
	case status == "errored" || status == "failed" || status == "notFound" || status == "systemError":
		canonical, display, running = proto.SubagentStatusFailed, "failed", false
	case status == "shutdown" || status == "interrupted" || status == "cancelled":
		canonical, display, running = proto.SubagentStatusCancelled, "done", false
	}
	switch {
	case running:
		child.row.Status = proto.StatusWorking
	case child.turn != "" || child.recovery != nil:
		// The child's own turn remains authoritative until it ends.
	case status == "idle" && child.row.Status == proto.StatusDone:
		// Availability can follow the native completion receipt.
	default:
		child.row.Status = r.bridge.FinishedTurn(status, canonical == proto.SubagentStatusCompleted)
	}
	atIndex := slices.IndexFunc(parent.row.Subagents, func(a proto.Subagent) bool { return a.ID == id })
	a := proto.Subagent{ID: id, SessionID: child.row.SessionID, Type: role, Description: child.row.Title,
		Model: child.row.Model, Running: running, Background: true, Status: display, LastText: child.row.LastText,
		StartedAt: at, UpdatedAt: at}
	before := ""
	if atIndex < 0 {
		parent.row.Subagents = append(slices.Clone(parent.row.Subagents), a)
		r.upsertLocked(parent, -1, p.subagentItem(id, child, turn, proto.SubagentRelationSpawn, proto.SubagentStatusRunning, ""))
	} else {
		previous := parent.row.Subagents[atIndex]
		before, a.StartedAt, a.Type = previous.Status, previous.StartedAt, cmp.Or(a.Type, previous.Type)
		parent.row.Subagents = slices.Clone(parent.row.Subagents)
		parent.row.Subagents[atIndex] = a
	}
	if !running && before != display {
		r.upsertLocked(parent, -1, p.subagentItem(id, child, turn, proto.SubagentRelationResult, canonical, message))
	}
}

func (p *companion) subagentItem(id string, child *companionSession, turn, relation, status, text string) proto.Item {
	facet := &proto.SubagentFacet{ID: id, Relation: relation, Status: status, Summary: text}
	if child != nil {
		facet.SessionID, facet.Name, facet.Model = child.row.SessionID, child.row.Title, child.row.Model
	}
	return proto.Item{TS: p.r.cfg.Clock.Now().UTC(), Role: "assistant", Kind: proto.KindNotice, Text: text,
		Facets: &proto.ItemFacets{TurnID: turn, Subagent: facet}}
}

// turnTools is what a thread's current turn is at.
type turnTools struct {
	turn    string
	asked   bool      // a message came in it: no task's report began it
	running []toolRun // its calls that are not over, in the order they began
}

type toolRun struct {
	id, doing string
	at        time.Time
}

// toolsOf starts turn's bookkeeping unless it is under way: nothing runs, no message has come, and the row says
// nothing of the turn before. The CLI can name a turn in its items before turn/started.
func (s *companionSession) toolsOf(turn string) {
	if s.tools.turn == turn {
		return
	}
	s.toolsOver()
	s.tools.turn, s.row.WokeByTask = turn, false
}

// toolsOver: the turn is over, or gone, and the row says nothing of what it was at.
func (s *companionSession) toolsOver() {
	s.tools = turnTools{}
	s.row.Activity, s.row.ActivityAt = "", nil
}

// itemWork follows an item of the current turn as it starts or ends: whether a task's report began the turn
// (WokeByTask: a compatible app-server wakes an idle thread with one), what its latest tool call does (Activity), and the phase that
// leaves it in ("": the item says none). The calls of a step run side by side, so the turn is at a tool until the last
// of them ends.
func (s *companionSession) itemWork(item nativeItem, started bool, now time.Time) string {
	switch item.Type {
	case "userMessage":
		s.tools.asked, s.row.WokeByTask = true, false
	case "taskNotification":
		s.row.WokeByTask = s.row.WokeByTask || !s.tools.asked
	case "agentMessage":
		s.row.Activity, s.row.ActivityAt = "", nil // its words are what it does now
	}
	phase := itemPhase(item.Type, started)
	if itemPhase(item.Type, true) != proto.TurnPhaseExecuting {
		return phase
	}
	s.tools.running = slices.DeleteFunc(s.tools.running, func(run toolRun) bool { return run.id == item.ID })
	if started && !item.Background {
		s.tools.running = append(s.tools.running, toolRun{item.ID, toolLine(item), now})
	}
	if len(s.tools.running) == 0 {
		return proto.TurnPhaseThinking
	}
	run := s.tools.running[len(s.tools.running)-1]
	s.row.Activity, s.row.ActivityAt = run.doing, &run.at
	return proto.TurnPhaseExecuting
}

// toolLine says what a tool item does, in transcript.Activity's words.
func toolLine(item nativeItem) string {
	name, input := cmp.Or(item.Tool, item.Type), map[string]string{}
	var detail struct {
		Path          string `json:"path"`
		FilePath      string `json:"filePath"`
		FilePathSnake string `json:"file_path"`
		Changes       []struct {
			Path string `json:"path"`
		} `json:"changes"`
		Query  string `json:"query"`
		Action *struct {
			Queries []string `json:"queries"`
		} `json:"action"`
		Prompt  string `json:"prompt"`
		Message string `json:"message"`
	}
	if len(item.Raw) != 0 {
		_ = json.Unmarshal(item.Raw, &detail)
	}
	switch item.Type {
	case "commandExecution":
		argv := shellArgv(item.Command)
		name, input = "shell", map[string]string{"command": argv[len(argv)-1], "description": cmp.Or(item.Description, item.ToolSummary)}
	case "sleep":
		name = "sleep"
	case "fileChange":
		name = "Edit"
		filePath := cmp.Or(detail.Path, detail.FilePath, detail.FilePathSnake)
		for _, change := range detail.Changes {
			if change.Path != "" {
				filePath = change.Path
				break
			}
		}
		if filePath != "" {
			input["file_path"] = filePath
		}
	case "webSearch":
		name = "WebSearch"
		query := strings.TrimSpace(detail.Query)
		if query == "" && detail.Action != nil {
			for _, q := range detail.Action.Queries {
				if q = strings.TrimSpace(q); q != "" {
					query = q
					break
				}
			}
		}
		if query != "" {
			input["query"] = query
		}
	case "collabAgentToolCall":
		if strings.EqualFold(item.Tool, "wait") {
			name = "wait_agent"
		} else {
			name = "Task"
			if desc := cmp.Or(item.Description, item.ToolSummary, item.AgentName, item.AgentRole, detail.Prompt, detail.Message); desc != "" {
				input["description"] = desc
			}
		}
	}
	raw, _ := json.Marshal(input)
	return transcript.Activity(name, raw)
}

func (p *companion) backgroundLocked(s *companionSession, id, itemID, command, summary, status string, exit *int, turn string) {
	i := slices.IndexFunc(s.row.Background, func(t proto.BackgroundTask) bool { return t.ID == id })
	ended := s.row.BackgroundEnded()
	alreadyEnded := slices.IndexFunc(ended, func(t proto.BackgroundTask) bool { return t.ID == id })
	stopped := status == "declined" || status == "cancelled" || status == "interrupted" || status == "stopped"
	complete := status != "backgrounded" && (exit != nil || status == "completed" || status == "failed" || stopped)
	if i < 0 && (alreadyEnded >= 0 || complete) {
		return
	}
	now := p.r.cfg.Clock.Now().UTC()
	task := proto.BackgroundTask{ID: id, Kind: proto.TaskKindShell, Command: command, Description: summary, StartedAt: now}
	if i >= 0 {
		task = s.row.Background[i]
		task.Command = cmp.Or(command, task.Command)
	} else if !complete {
		s.processIDs[id] = itemID
		s.row.Background = append(slices.Clone(s.row.Background), task)
	}
	facet := &proto.TaskFacet{ID: id, Kind: proto.TaskKindShell, Status: proto.TaskStatusRunning, Title: task.Description,
		Command: task.Command, ExitCode: exit}
	if complete {
		facet.Status = proto.TaskStatusCompleted
		if stopped {
			facet.Status = proto.TaskStatusCancelled
		} else if (exit != nil && *exit != 0) || status == "failed" {
			facet.Status = proto.TaskStatusFailed
		}
		if i >= 0 {
			s.row.Background = slices.Delete(slices.Clone(s.row.Background), i, i+1)
		}
		task.Status, task.EndedAt, task.ExitCode = facet.Status, &now, exit
		ended = append(slices.Clone(ended), task)
		s.row.SetBackgroundEnded(ended[max(0, len(ended)-8):])
		delete(s.processIDs, id)
	} else if i >= 0 {
		return
	}
	r := p.r
	s.row.BackgroundWorking = len(s.row.Background) > 0
	r.upsertLocked(s, -1, proto.Item{TS: now, Role: "system", Kind: proto.KindNotice, Text: summary,
		ToolUseID: itemID, Facets: &proto.ItemFacets{TurnID: turn, Task: facet}})
}
