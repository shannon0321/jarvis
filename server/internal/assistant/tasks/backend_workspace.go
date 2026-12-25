package tasks

import (
	"context"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/taskworkspace"
	"github.com/shannon0321/jarvis/server/internal/workspacenaming"
)

type BackendWorkspaceNodes interface {
	ManagerIdentity() string
	HasDevice(context.Context, string) bool
	WorkspaceCapability(context.Context, string) (string, error)
	CallWorkspace(context.Context, string, string, taskworkspace.Request) (taskworkspace.Record, error)
}

type BackendWorkspacePlans interface {
	WorkspaceNamingPlan(context.Context, string, string) (*workspacenaming.Plan, error)
}

type BackendWorkspaceStore interface {
	TaskWorkspace(context.Context, string, string) (*taskworkspace.Record, error)
	BeginTaskWorkspace(context.Context, string, string, string) (*taskworkspace.Record, error)
	MutateTaskWorkspace(context.Context, string, string, int64, string, string) (*taskworkspace.Record, error)
	SaveTaskWorkspaceResult(context.Context, string, string, int64, taskworkspace.Record) (*taskworkspace.Record, error)
}
type BackendWorkspaceInspection struct {
	Workspace   *taskworkspace.Record  `json:"workspace"`
	Observation *taskworkspace.Record  `json:"observation,omitempty"`
	Error       *taskworkspace.Problem `json:"error,omitempty"`
}

func (d *Domain) backendWorkspaceStore() (BackendWorkspaceStore, error) {
	st := d.backendStore()
	if st == nil {
		return nil, taskworkspace.Failure("store_unavailable", "manager", "", "", "")
	}
	return st, nil
}
func (d *Domain) backendWorkspace(ctx context.Context, id, op string) (BackendWorkspaceStore, *taskworkspace.Record, error) {
	st, err := d.backendWorkspaceStore()
	if err != nil {
		return nil, nil, err
	}
	r, err := st.TaskWorkspace(ctx, id, op)
	if err != nil {
		return st, nil, err
	}
	if r == nil {
		return st, nil, taskworkspace.Failure("not_found", "manager", op, "", "")
	}
	if r.Plan.Source.Manager != d.backendNodes.ManagerIdentity() {
		return st, nil, taskworkspace.Failure("identity_mismatch", "manager", op, "", "")
	}
	return st, r, nil
}
func (d *Domain) callBackend(ctx context.Context, method string, req taskworkspace.Request) (taskworkspace.Record, *taskworkspace.Problem) {
	callCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	result, err := d.backendNodes.CallWorkspace(callCtx, req.Plan.Source.MachineID, taskworkspace.MethodPrefix+method, req)
	if err != nil {
		return result, taskworkspace.Failure("operation_unknown", method, req.OperationID, "", req.Plan.RootPath)
	}
	if result.Error != nil && result.WorkspaceID == "" {
		return result, result.Error
	}
	return result, nil
}

// PrepareBackendWorkspace consumes an already saved naming plan. It never
// starts an Engine, edits a legacy workspace or changes the task's business stage.
func (d *Domain) PrepareBackendWorkspace(ctx context.Context, id, op string) (*taskworkspace.Record, error) {
	st, err := d.backendWorkspaceStore()
	if err != nil {
		return nil, err
	}
	naming := d.backendNaming()
	if naming == nil {
		return nil, taskworkspace.Failure("store_unavailable", "plan", op, "", "")
	}
	plan, err := naming.WorkspaceNamingPlan(ctx, id, op)
	if err != nil {
		return nil, err
	}
	if plan == nil {
		return nil, taskworkspace.Failure("not_found", "plan", op, "", "")
	}
	if !d.backendNodes.HasDevice(ctx, plan.Source.MachineID) {
		return nil, taskworkspace.Failure("node_unavailable", "plan", op, "", "")
	}
	probeCtx, cancelProbe := context.WithTimeout(ctx, 15*time.Second)
	supported, err := d.backendNodes.WorkspaceCapability(probeCtx, plan.Source.MachineID)
	cancelProbe()
	if err != nil {
		code := "node_unavailable"
		if strings.Contains(err.Error(), "unknown method task.workspace.") {
			code = "unsupported"
		}
		return nil, taskworkspace.Failure(code, "capability", op, "", "")
	}
	if supported != taskworkspace.Capability {
		return nil, taskworkspace.Failure("unsupported", "capability", op, "", "")
	}
	current, err := st.TaskWorkspace(ctx, id, "")
	if err != nil {
		return nil, err
	}
	if current != nil && current.State == "cancelled" && current.NodeOperationID == "" {
		settled, err := d.CancelBackendWorkspace(ctx, id, current.OperationID)
		if err != nil {
			return settled, err
		}
		if settled.Error != nil && !(settled.Error.Code == "operation_conflict" && settled.NodeOperationID != "") {
			return settled, nil
		}
	}
	r, err := st.BeginTaskWorkspace(ctx, id, op, d.backendNodes.ManagerIdentity())
	if err != nil {
		return nil, err
	}
	if r.State == "cancelled" || r.State == "removed" {
		return r, nil
	}
	if !d.backendNodes.HasDevice(ctx, r.Plan.Source.MachineID) {
		return r, taskworkspace.Failure("node_unavailable", "prepare", r.OperationID, "", "")
	}
	if r.PreviousOperationID != "" {
		observed, inspectErr := d.callBackend(ctx, "inspect", r.Request())
		// A conflict echoes the requested operation and digest. Only the Node's
		// recorded owner identifies a correction it has already adopted.
		adopted := inspectErr == nil && observed.NodeOperationID == r.OperationID && observed.OperationID == r.OperationID && observed.InputDigest == r.InputDigest
		if !adopted {
			prior, err := st.TaskWorkspace(ctx, id, r.PreviousOperationID)
			if err != nil {
				return r, err
			}
			if prior == nil {
				return r, taskworkspace.Failure("operation_conflict", "prepare", op, "", "")
			}
			old, problem := d.callBackend(ctx, "cancel", prior.Request())
			if problem != nil {
				return r, problem
			}
			if old.Error != nil {
				return r, old.Error
			}
		}
	}
	result, problem := d.callBackend(ctx, "prepare", r.Request())
	if problem != nil {
		result = *r
		result.Error = problem
	}
	if result.Error != nil && result.Error.Code == "operation_busy" {
		r.Error = result.Error
		return r, nil
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return st.SaveTaskWorkspaceResult(saveCtx, id, r.OperationID, r.Revision, result)
}

// InspectBackendWorkspace preserves the distinction between persisted business
// state and live Node observations, including an unavailable or unknown outcome.
func (d *Domain) InspectBackendWorkspace(ctx context.Context, id, op string) (BackendWorkspaceInspection, error) {
	_, r, err := d.backendWorkspace(ctx, id, op)
	if err != nil {
		return BackendWorkspaceInspection{}, err
	}
	view := BackendWorkspaceInspection{Workspace: r}
	result, problem := d.callBackend(ctx, "inspect", r.Request())
	if problem != nil {
		view.Error = problem
		return view, nil
	}
	view.Observation = &result
	return view, nil
}
func (d *Domain) CancelBackendWorkspace(ctx context.Context, id, op string) (*taskworkspace.Record, error) {
	st, r, err := d.backendWorkspace(ctx, id, op)
	if err != nil {
		return r, err
	}
	r, err = st.MutateTaskWorkspace(ctx, id, r.OperationID, 0, "cancel", "")
	if err != nil {
		return r, err
	}
	observation, problem := d.callBackend(ctx, "cancel", r.Request())
	if problem != nil {
		r.Error = problem
	} else {
		r.Error = observation.Error
		if observation.NodeOperationID != "" {
			r.NodeOperationID = observation.NodeOperationID
			saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			return st.SaveTaskWorkspaceResult(saveCtx, id, r.OperationID, r.Revision, *r)
		}
	}
	return r, nil
}

// AcquireBackendWorkspace and CheckBackendWorkspaceUse are T4's admission
// boundary. Keep the use until the session has stopped; unknown calls retain it.
func (d *Domain) AcquireBackendWorkspace(ctx context.Context, id, op, use string) (*taskworkspace.Record, error) {
	st, r, err := d.backendWorkspace(ctx, id, op)
	if err != nil {
		return r, err
	}
	r, err = st.MutateTaskWorkspace(ctx, id, r.OperationID, r.Revision, "acquire", use)
	if err != nil {
		return r, err
	}
	req := r.Request()
	req.UseID = use
	result, problem := d.callBackend(ctx, "acquire", req)
	if problem != nil {
		return r, problem
	}
	if result.Error != nil {
		return r, result.Error
	}
	if result.OperationID != r.OperationID || result.WorkspaceID != r.WorkspaceID || result.InputDigest != r.InputDigest || result.State != "ready" || result.Plan.Digest != r.Plan.Digest || workspacenaming.CheckPlan(result.Plan) != nil || taskworkspace.ValidateReady(result) != nil {
		return r, taskworkspace.Failure("result_mismatch", "acquire", r.OperationID, "", r.Plan.RootPath)
	}
	return d.CheckBackendWorkspaceUse(ctx, id, r.OperationID, use)
}
func (d *Domain) CheckBackendWorkspaceUse(ctx context.Context, id, op, use string) (*taskworkspace.Record, error) {
	st, err := d.backendWorkspaceStore()
	if err != nil {
		return nil, err
	}
	return st.MutateTaskWorkspace(ctx, id, op, 0, "check", use)
}
func (d *Domain) ReleaseBackendWorkspace(ctx context.Context, id, op, use string) (*taskworkspace.Record, error) {
	st, r, err := d.backendWorkspace(ctx, id, op)
	if err != nil {
		return r, err
	}
	req := r.Request()
	req.UseID = use
	result, problem := d.callBackend(ctx, "release", req)
	if problem != nil {
		return r, problem
	}
	if result.Error != nil {
		return r, result.Error
	}
	return st.MutateTaskWorkspace(ctx, id, r.OperationID, r.Revision, "release", use)
}

// BackendWorkspaceRecord returns the persisted record, which may not exist before admission prepares it.
func (d *Domain) BackendWorkspaceRecord(ctx context.Context, todo, operation string) (*taskworkspace.Record, error) {
	store, err := d.backendWorkspaceStore()
	if err != nil {
		return nil, err
	}
	return store.TaskWorkspace(ctx, todo, operation)
}
