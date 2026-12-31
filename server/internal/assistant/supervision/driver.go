package supervision

import (
	"context"
	"errors"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// AgentDriver is the Manager's versioned boundary for a managed conversation.
// Driver-specific invocations remain behind the Node methods.
type AgentDriver interface {
	Capabilities(context.Context, assistantwire.DriverTarget) (assistantwire.DriverCapabilities, error)
	Prepare(context.Context, map[string]any, any) error
	BindNative(context.Context, string) (proto.Session, error)
	ActivateTools(context.Context, assistantwire.PrepareToolsRequest) (assistantwire.PrepareToolsResult, error)
	ApplyModel(context.Context, string, assistantwire.ModelSpec) (proto.Session, error)
	Deliver(context.Context, string, map[string]any) error
	InspectReceipt(context.Context, string, string) (proto.SessionEchoState, error)
	Resume(context.Context, map[string]any, any) error
	Stop(context.Context, string) error
}

type DeviceDriver struct {
	Call func(context.Context, string, any, any) error
}

var _ AgentDriver = DeviceDriver{}

func RoleTarget(params map[string]any, role string) assistantwire.DriverTarget {
	launcher, _ := params["launcher"].(string)
	host, _ := params["host"].(string)
	agent, _ := params["agent_type"].(string)
	return assistantwire.DriverTarget{Launcher: launcher, Host: host, AgentType: agent, ManagedRole: role}
}

func (d DeviceDriver) Capabilities(ctx context.Context, target assistantwire.DriverTarget) (assistantwire.DriverCapabilities, error) {
	var result assistantwire.DriverCapabilities
	err := d.Call(ctx, assistantwire.DeviceDriverCapabilities, target, &result)
	return result, err
}

func (d DeviceDriver) Prepare(ctx context.Context, params map[string]any, result any) error {
	return d.Call(ctx, assistantwire.DeviceSessionStart, params, result)
}

func (d DeviceDriver) BindNative(ctx context.Context, id string) (proto.Session, error) {
	var result proto.Session
	err := d.Call(ctx, "session.info", map[string]string{"session_id": id}, &result)
	return result, err
}

func (d DeviceDriver) ActivateTools(ctx context.Context, request assistantwire.PrepareToolsRequest) (assistantwire.PrepareToolsResult, error) {
	var result assistantwire.PrepareToolsResult
	err := d.Call(ctx, assistantwire.DeviceSessionPrepareTools, request, &result)
	return result, err
}

func (d DeviceDriver) ApplyModel(ctx context.Context, id string, spec assistantwire.ModelSpec) (proto.Session, error) {
	if err := d.Call(ctx, "session.modes", map[string]string{"session_id": id, "model": spec.ModelID, "effort": spec.Effort}, nil); err != nil {
		return proto.Session{}, err
	}
	return d.BindNative(ctx, id)
}

var ErrAwaitingApplication = errors.New("supervisor input awaits native application")

func (d DeviceDriver) Deliver(ctx context.Context, method string, params map[string]any) error {
	var result struct {
		Queued bool               `json:"queued"`
		Held   bool               `json:"held_for_interaction"`
		Input  proto.InputReceipt `json:"input_receipt"`
	}
	if err := d.Call(ctx, method, params, &result); err != nil {
		return err
	}
	if result.Queued || result.Held || result.Input.State != "" && result.Input.State != proto.InputVisible {
		return ErrAwaitingApplication
	}
	return nil
}

func (d DeviceDriver) InspectReceipt(ctx context.Context, id, message string) (proto.SessionEchoState, error) {
	var status proto.SessionEchoStatus
	err := d.Call(ctx, proto.MethodSessionEchoStatus, proto.SessionEchoParams{SessionID: id, ClientMsgID: message}, &status)
	return status.State, err
}

func (d DeviceDriver) Resume(ctx context.Context, params map[string]any, result any) error {
	return d.Call(ctx, assistantwire.DeviceSessionStart, params, result)
}

func (d DeviceDriver) Stop(ctx context.Context, id string) error {
	return d.Call(ctx, "session.stop", map[string]string{"session_id": id}, nil)
}

// Redeliver sends a message again whose earlier try was not confirmed, unless the session already has it.
func Redeliver(ctx context.Context, d AgentDriver, method string, params map[string]any) error {
	session, _ := params["session_id"].(string)
	message, _ := params["client_msg_id"].(string)
	if observed, err := d.InspectReceipt(ctx, session, message); err == nil && observed == proto.EchoSeen {
		return nil
	}
	return DeliverWithReceipt(ctx, d, method, params)
}

// DeliverWithReceipt reconciles a lost reply with the current native receipt.
// Only the Node's atomic send-unseen path can retry a proven missing message.
func DeliverWithReceipt(ctx context.Context, d AgentDriver, method string, params map[string]any) error {
	err := d.Deliver(ctx, method, params)
	if err == nil || errors.Is(err, ErrAwaitingApplication) || method != assistantwire.DeviceSessionSendOnce && method != assistantwire.DeviceSessionSend {
		return err
	}
	session, _ := params["session_id"].(string)
	message, _ := params["client_msg_id"].(string)
	if message == "" {
		return err
	}
	observed, inspectErr := d.InspectReceipt(ctx, session, message)
	if inspectErr != nil {
		return err
	}
	switch observed {
	case proto.EchoSeen:
		return nil
	case proto.EchoKnownUnseen:
		return d.Deliver(ctx, proto.MethodSessionSendUnseen, params)
	default:
		return err
	}
}
