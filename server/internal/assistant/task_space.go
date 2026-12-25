package assistant

import (
	"context"
	"encoding/json"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/tasks"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Task workspaces (#4786). Only a top-level leader and its workers on classic herdr share one. The manager persists
// the intended label before dispatch and the node's actual workspace ID afterward. Other hosts and ordinary tasks keep
// their existing directory/workspace placement and never acquire this lifecycle.

const (
	taskSpacesKey        = "assistant.task_workspaces"
	deviceWorkspaceClose = "workspace.close"
	deviceTaskStart      = DeviceSessionStart
)

type taskSpaceWire struct {
	TaskID      string `json:"task_id"`
	WorkspaceID string `json:"workspace_id"`
	Label       string `json:"label"`
}

type taskSpaceReply struct {
	TaskWorkspace *taskSpaceWire `json:"task_workspace"`
	Session       proto.Session  `json:"session"`
}

type taskSpaceCall struct {
	root string
	held bool
}

type taskSpaceCallKey struct{}

func (s *Service) taskSpaceOf(ctx context.Context, root string) (tasks.HerdrWorkspace, bool) {
	return s.taskWorkflow.HerdrWorkspace(ctx, root)
}

func (s *Service) lockTaskSpace(root string) func() {
	return s.taskWorkflow.LockHerdrWorkspace(root)
}

func taskSpaceRoot(t PlanTask) string {
	switch {
	case t.Role == roleLeader && t.Parent == "":
		return t.TodoID
	case t.Parent != "":
		return t.Parent
	default:
		return ""
	}
}

func herdrTaskHost(params map[string]any) bool {
	host, _ := params["host"].(string)
	return host == "" || host == proto.EngineHerdr
}

// withTaskSpaceStart attaches a leader/worker start and holds its task's placement lock through the start, adoption,
// and response recording. A worker without a recorded leader workspace keeps the old placement (for example, a leader
// that predates this change); non-herdr leaders never lose their explicit workspace_id.
func (s *Service) withTaskSpaceStart(ctx context.Context, t PlanTask, m Device, params map[string]any) (context.Context, func(), error) {
	root := taskSpaceRoot(t)
	if t.backendWorkspace() || root == "" || !herdrTaskHost(params) {
		return ctx, func() {}, nil
	}
	space, unlock, err := s.taskWorkflow.PrepareHerdrStart(ctx, root, m.ID, t.Title, t.Role == roleLeader && t.Parent == "")
	if unlock == nil {
		return ctx, func() {}, err
	}
	params["task_id"] = root
	params["workspace_label"] = space.Label
	delete(params, "reopen_worktree_workspace")
	if space.ID != "" {
		params["workspace_id"] = space.ID
	} else {
		delete(params, "workspace_id")
	}
	return context.WithValue(ctx, taskSpaceCallKey{}, taskSpaceCall{root: root, held: true}), unlock, nil
}

// taskCheckoutOnly reports whether a new task checkout must not open a workspace of its own. A herdr leader and a
// worker with a recorded leader workspace use the shared task workspace; all other tasks retain worktree.create's UI.
func (s *Service) taskCheckoutOnly(ctx context.Context, t PlanTask) bool {
	root := taskSpaceRoot(t)
	if root == "" {
		return false
	}
	if _, ok := s.machineByName(ctx, t.Machine); !ok {
		return false
	}
	if t.Role == roleLeader && t.Parent == "" {
		return true
	}
	space, ok := s.taskSpaceOf(ctx, root)
	return ok && s.canonical(space.Machine) == s.canonical(t.Machine)
}

func taskSpaceRootFromContext(ctx context.Context) (string, bool) {
	call, _ := ctx.Value(taskSpaceCallKey{}).(taskSpaceCall)
	return call.root, call.held
}

// sessionTaskSpaceRoot finds the leader task whose agent this is. Done tasks remain eligible so an explicit resume
// reopens their recorded workspace; released or dismissed links no longer confer placement.
func (s *Service) sessionTaskSpaceRoot(ctx context.Context, machine, session string) string {
	if session == "" || !s.todosLoaded() {
		return ""
	}
	machine = s.canonical(machine)
	root := ""
	todoRead := s.todos.Read()
	for _, todo := range todoRead.Entries() {
		for _, agent := range todo.Agents {
			if agent.MachineID != machine || agent.SessionID != session || agent.ReleasedAt != nil || agent.DismissedAt != nil {
				continue
			}
			candidate := ""
			switch agent.Source {
			case sourceLeader:
				candidate = todo.ID
			case sourceWorker:
				candidate = agent.Via
			}
			if candidate != "" && (root == "" || todo.DoneAt == nil) {
				root = candidate
			}
		}
	}
	todoRead.Close()
	return root
}

// attachTaskSpaceResume carries the recorded placement through the shared call path used by rework and explicit
// continue. With a live ID no label is needed; after closure the retained label recreates the task workspace.
func (s *Service) attachTaskSpaceResume(ctx context.Context, machine, method string, params map[string]any) string {
	session, _ := params["session_id"].(string)
	if method == deviceTaskStart {
		session, _ = params["resume_session_id"].(string)
	}
	root := s.sessionTaskSpaceRoot(ctx, machine, session)
	space, ok := s.taskSpaceOf(ctx, root)
	if !ok || s.canonical(space.Machine) != s.canonical(machine) {
		return ""
	}
	params["task_id"] = root
	if space.ID != "" {
		params["workspace_id"] = space.ID
		delete(params, "workspace_label")
	} else {
		delete(params, "workspace_id")
		params["workspace_label"] = space.Label
	}
	if method == deviceTaskStart {
		params["tab_name"] = space.Label
	}
	return root
}

func (s *Service) noteTaskSpaceResult(ctx context.Context, root, machine string, raw json.RawMessage) {
	if root == "" || len(raw) == 0 {
		return
	}
	var reply taskSpaceReply
	if json.Unmarshal(raw, &reply) != nil {
		return
	}
	space, _ := s.taskSpaceOf(ctx, root)
	space.Machine = s.canonical(machine)
	if reply.TaskWorkspace != nil {
		space.ID = reply.TaskWorkspace.WorkspaceID
		if reply.TaskWorkspace.Label != "" {
			space.Label = reply.TaskWorkspace.Label
		}
	} else {
		space.ID = reply.Session.WorkspaceID
		var ownership struct {
			TaskID          string `json:"task_id"`
			TaskWorkspaceID string `json:"task_workspace_id"`
		}
		if space.ID == "" {
			return
		}
		if err := s.call(ctx, machine, "session.info", map[string]any{"session_id": reply.Session.SessionID}, &ownership); err != nil ||
			ownership.TaskID != root || ownership.TaskWorkspaceID != space.ID {
			return // a kept shell's current user workspace is not the task's recorded workspace
		}
	}
	if space.ID == "" || space.Label == "" {
		return
	}
	if err := s.taskWorkflow.RecordHerdrWorkspace(ctx, root, space); err != nil {
		s.logf("task %s: record workspace: %v", root, err)
	}
}

// taskSpacesSessionsChanged reconciles asynchronous starts and answers lost after a tab was created. A stopped row
// may fill an empty placeholder, but cannot overwrite a newer ID, so it cannot move placement back to an old workspace.
func (s *Service) taskSpacesSessionsChanged(ctx context.Context, d DeviceSessions) {
	for _, session := range d.Sessions {
		if session.WorkspaceID == "" {
			continue
		}
		root := s.sessionTaskSpaceRoot(ctx, d.MachineID, session.SessionID)
		space, ok := s.taskSpaceOf(ctx, root)
		if !ok || space.ID == session.WorkspaceID {
			continue
		}
		if space.ID != "" && (session.PaneID == "" || session.Status == proto.StatusOffline) {
			continue // an old stopped row cannot move a newer placement back to an earlier workspace
		}
		var ownership struct {
			TaskID          string `json:"task_id"`
			TaskWorkspaceID string `json:"task_workspace_id"`
		}
		if err := s.call(ctx, d.MachineID, "session.info", map[string]any{"session_id": session.SessionID}, &ownership); err != nil ||
			ownership.TaskID != root || ownership.TaskWorkspaceID != session.WorkspaceID {
			continue // a moved live row is not proof that the task owns its new user workspace
		}
		space.ID = session.WorkspaceID
		if err := s.taskWorkflow.RecordHerdrWorkspace(ctx, root, space); err != nil {
			s.logf("task %s: record workspace from sessions: %v", root, err)
		}
	}
}

type herdrTaskWorkspaces struct{ s *Service }

func (h herdrTaskWorkspaces) Load(ctx context.Context) (map[string]tasks.HerdrWorkspace, error) {
	spaces := map[string]tasks.HerdrWorkspace{}
	if store := h.s.store(); store != nil {
		_, err := store.Setting(ctx, taskSpacesKey, &spaces)
		return spaces, err
	}
	return spaces, nil
}

func (h herdrTaskWorkspaces) Save(ctx context.Context, spaces map[string]tasks.HerdrWorkspace) error {
	if store := h.s.store(); store != nil {
		return store.PutSetting(ctx, taskSpacesKey, spaces)
	}
	return nil
}

func (h herdrTaskWorkspaces) Canonical(machine string) string {
	return h.s.canonical(machine)
}

func (h herdrTaskWorkspaces) Reachability(ctx context.Context) map[string]bool {
	reachable := map[string]bool{}
	for _, device := range h.s.devices(ctx) {
		reachable[h.s.canonical(device.ID)] = device.Reachable
	}
	return reachable
}

func (h herdrTaskWorkspaces) Done(root string) bool {
	todo, known := h.s.todoNow(root)
	return known && todo.DoneAt != nil
}

func (h herdrTaskWorkspaces) Agents(root string) []tasks.HerdrWorkspaceAgent {
	var members []tasks.HerdrWorkspaceAgent
	todoReadhs := h.s.todos.Read()
	defer todoReadhs.Close()
	for _, todo := range todoReadhs.Entries() {
		for _, agent := range todo.Agents {
			belongs := agent.Source == sourceLeader && todo.ID == root || agent.Source == sourceWorker && agent.Via == root
			if belongs && agent.ReleasedAt == nil && agent.DismissedAt == nil {
				members = append(members, tasks.HerdrWorkspaceAgent{Machine: h.s.canonical(agent.MachineID), Session: agent.SessionID})
			}
		}
	}
	return members
}

func (h herdrTaskWorkspaces) Sessions(ctx context.Context, machine string) ([]proto.Session, error) {
	return h.s.sessions(ctx, machine)
}

func (h herdrTaskWorkspaces) Close(ctx context.Context, machine, root, workspace string) (bool, error) {
	var result struct {
		Closed bool `json:"closed"`
	}
	err := h.s.call(ctx, machine, deviceWorkspaceClose, map[string]any{"task_id": root, "workspace_id": workspace}, &result)
	return result.Closed, err
}

func (s *Service) closeDoneTaskSpaces(ctx context.Context, now time.Time, seen doneSeen) {
	if s.todosLoaded() {
		s.taskWorkflow.CloseHerdrWorkspaces(ctx, now, seen, taskCloseRetry)
	}
}
