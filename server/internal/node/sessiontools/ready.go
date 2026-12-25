package sessiontools

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type Peer interface {
	Call(context.Context, string, any, any) error
}

// DiscoveryID lets a startup-caching runtime resolve declarations for an
// authenticated ticket before it owns the session. Calls still require ownership.
func DiscoveryID(session string, owned bool, caps assistantwire.DriverCapabilities) string {
	if owned || caps.SupportsManagedRole(assistantwire.ManagedRoleLeader) {
		return session
	}
	return ""
}

func CheckManagedRole(caps assistantwire.DriverCapabilities, role string) (assistantwire.DriverCapabilities, error) {
	if role != "" && !caps.SupportsManagedRole(role) {
		return caps, errors.New("the selected session driver does not support the managed role")
	}
	return caps, nil
}

func ManagedStartPayload(cwd, prompt string, deferFirst bool, session string, role *assistantwire.ManagedRoleStart,
	caps assistantwire.DriverCapabilities, epochs *Epochs) (map[string]any, error) {
	p := RuntimeStartPayload(cwd, prompt, deferFirst, caps)
	if role == nil {
		return p, nil
	}
	if _, err := CheckManagedRole(caps, role.Role); err != nil {
		return nil, err
	}
	if role.Role == "" || session == "" || session != role.LaunchID || !deferFirst || prompt != "" || role.Epoch < 0 {
		return nil, errors.New("managed starts require a reserved session and deferred input")
	}
	if caps.PrivateCache {
		if err := epochs.Activate(assistantwire.PrepareToolsRequest{SessionID: session, Epoch: role.Epoch}); err != nil {
			return nil, err
		}
	}
	p["managed_role"] = role
	return p, nil
}

// Prepare verifies both the native registration and the current Manager's
// supervisor tools. Neither a successful start nor a static catalog suffices.
func Prepare(ctx context.Context, driver, manager Peer, raw json.RawMessage, guest bool, caps assistantwire.DriverCapabilities, epochs *Epochs) (assistantwire.PrepareToolsResult, error) {
	var request assistantwire.PrepareToolsRequest
	var out assistantwire.PrepareToolsResult
	if err := json.Unmarshal(raw, &request); err != nil {
		return out, err
	}
	if request.SessionID == "" || request.LaunchID == "" || request.SpecRevision <= 0 {
		return out, errors.New("invalid session readiness request")
	}
	return prepare(ctx, driver, manager, request, guest, caps, epochs)
}

// SyncWake refreshes a private catalog only when its scoped epoch changed.
// Other adapters use the session ticket with current Manager authorization.
func SyncWake(ctx context.Context, driver, manager Peer, req assistantwire.PrepareToolsRequest, guest bool,
	caps assistantwire.DriverCapabilities, epochs *Epochs) error {
	if !caps.PrivateCache || !caps.SupportsManagedRole(req.Role) || epochs.Ready(req) {
		return nil
	}
	req.Refresh = true
	_, err := prepare(ctx, driver, manager, req, guest, caps, epochs)
	return err
}

func prepare(ctx context.Context, driver, manager Peer, request assistantwire.PrepareToolsRequest, guest bool,
	caps assistantwire.DriverCapabilities, epochs *Epochs) (assistantwire.PrepareToolsResult, error) {
	var out assistantwire.PrepareToolsResult
	if err := RequireSupervisorCatalog(ctx, manager, request.SessionID, guest); err != nil {
		return out, err
	}
	// Runtimes with private catalogs refresh them on activation. A session-owned
	// MCP connection keeps its ticket and the Manager checks its current role on every call.
	if caps.PrivateCache {
		if err := epochs.Activate(request); err != nil {
			return out, err
		}
	}
	if err := driver.Call(ctx, assistantwire.DeviceSessionPrepareTools, request, &out); err != nil {
		return out, err
	}
	if out.Reachable == "" {
		return out, errors.New("the driver did not confirm Persona tool registration")
	}
	if caps.PrivateCache {
		epochs.MarkReady(request)
	}
	return out, nil
}

func RuntimeStartPayload(cwd, prompt string, deferFirst bool, caps assistantwire.DriverCapabilities) map[string]any {
	params := map[string]any{"cwd": cwd, "prompt": prompt}
	if deferFirst {
		params["first_input_deferred"] = true
	}
	SetRuntimeRole(params, "", caps)
	return params
}

func SetRuntimeRole(params map[string]any, role string, caps assistantwire.DriverCapabilities) {
	if role != "" && caps.NativeCatalog {
		params["tool_role"] = role
	}
	if caps.PrivateCache {
		params["private_tool_cache"] = true
	}
}

// RequireSupervisorCatalog checks that the session has the supervisor's tools.
func RequireSupervisorCatalog(ctx context.Context, manager Peer, session string, guest bool) error {
	var current struct {
		Tools []proto.Tool `json:"tools"`
	}
	if err := manager.Call(ctx, "mcp.tools", map[string]any{"session_id": session, "guest": guest}, &current); err != nil {
		return err
	}
	for _, name := range []string{"todo_get", "agent_read", "report_to_supervisor", "task_review"} {
		if !slices.ContainsFunc(current.Tools, func(tool proto.Tool) bool { return tool.Name == name }) {
			return errors.New("the session has no authorized supervisor tool profile")
		}
	}
	return nil
}

// TerminalCapabilities applies to Persona-managed foreground terminal drivers.
// The command line can provide the full profile even when direct MCP declarations are limited.
func TerminalCapabilities(agent string) assistantwire.DriverCapabilities {
	switch agent {
	case "claude", "codex":
		return assistantwire.DriverCapabilities{SeparateFirstInput: true, ModelReadback: true}
	case "agy":
		if runtime.GOOS == "linux" {
			return assistantwire.DriverCapabilities{SeparateFirstInput: true, PrivateCache: true, ModelReadback: true}
		}
	}
	return assistantwire.DriverCapabilities{}
}

func PrepareTerminal(ctx context.Context, manager Peer, session *proto.Session, guest bool) (assistantwire.PrepareToolsResult, error) {
	if session == nil || !TerminalCapabilities(session.Agent).SeparateFirstInput {
		return assistantwire.PrepareToolsResult{}, errors.New("session driver cannot confirm tool readiness")
	}
	if err := RequireSupervisorCatalog(ctx, manager, session.SessionID, guest); err != nil {
		return assistantwire.PrepareToolsResult{}, err
	}
	return assistantwire.PrepareToolsResult{Reachable: "command_bridge", Model: session.Model, Effort: session.Effort}, nil
}

func RuntimeLaunchMethod(params map[string]any) string {
	if id, _ := params["resume_session_id"].(string); id != "" {
		return "session.resume"
	}
	return "session.start"
}

func RuntimeResumePayload(id, cwd, prompt, model, effort, message string, images []proto.Image) map[string]any {
	return map[string]any{"resume_session_id": id, "cwd": cwd, "prompt": prompt, "model": model, "effort": effort,
		"client_msg_id": message, "images": images}
}
