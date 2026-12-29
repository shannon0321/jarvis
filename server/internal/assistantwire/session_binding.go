package assistantwire

import (
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type FirstIntent struct {
	ID     string        `json:"id"`
	Text   string        `json:"text"`
	Images []proto.Image `json:"images,omitempty"`
}

type SessionBinding struct {
	LaunchID      string      `json:"launch_id"`
	Intent        FirstIntent `json:"intent"`
	Spec          ModelSpec   `json:"model_spec"`
	LogicalID     string      `json:"logical_id"`
	NativeID      string      `json:"native_id,omitempty"`
	TodoID        string      `json:"todo_id"`
	Machine       string      `json:"machine"`
	Cwd           string      `json:"cwd"`
	Role          string      `json:"role"`
	Automatic     bool        `json:"automatic,omitempty"`
	LegacyCatalog bool        `json:"legacy_catalog,omitempty"`
	State         string      `json:"state"`
	Reachable     string      `json:"reachable_via,omitempty"`
	Epoch         int         `json:"epoch"`
	PreparedAt    time.Time   `json:"prepared_at"`
}

const (
	SessionPrepared = "prepared"
	SessionReady    = "ready"
	SessionAccepted = "first_input_accepted"
	SessionClosed   = "closed"
)

const DeviceSessionPrepareTools = "session.prepare_tools"

type PrepareToolsRequest struct {
	SessionID        string `json:"session_id"`
	LaunchID         string `json:"launch_id"`
	Cwd              string `json:"cwd"`
	PrivateToolCache bool   `json:"private_tool_cache,omitempty"`
	Epoch            int    `json:"epoch"`
	SpecRevision     int    `json:"model_spec_revision"`
	Role             string `json:"role,omitempty"`
	Refresh          bool   `json:"refresh,omitempty"`
}

type PrepareToolsResult struct {
	Reachable string `json:"reachable_via"`
	Model     string `json:"model,omitempty"`
	Effort    string `json:"effort,omitempty"`
}

// ModelSpec is the launcher's selected execution configuration. Native
// readback can attest the effective values for the same revision.
type ModelSpec struct {
	Driver          string `json:"driver"`
	ModelID         string `json:"model_id,omitempty"`
	Effort          string `json:"effort,omitempty"`
	ProviderVariant string `json:"provider_variant,omitempty"`
	Provenance      string `json:"provenance"`
	Revision        int    `json:"revision"`
}

const DeviceDriverCapabilities = "session.driver_capabilities"

type DriverTarget struct {
	Launcher    string `json:"launcher"`
	Host        string `json:"host,omitempty"`
	AgentType   string `json:"agent_type,omitempty"`
	ManagedRole string `json:"role,omitempty"`
}

type DriverCapabilities struct {
	ManagedRoles       []string `json:"managed_roles,omitempty"`
	ManagedIDPrefix    string   `json:"managed_id_prefix,omitempty"`
	SeparateFirstInput bool     `json:"separate_first_input"`
	NativeCatalog      bool     `json:"native_catalog"`
	PrivateCache       bool     `json:"private_cache"`
	ModelReadback      bool     `json:"model_readback"`
	ResumeExisting     bool     `json:"resume_existing"`
}

const ManagedRoleLeader = "leader"

// ManagedSupervisorTools is the built-in Supervisor's native tool set.
func ManagedSupervisorTools() []string {
	return []string{"task_plan", "task_review", "agent_read", "agent_send", "todo_get", "interaction_answer", "ask_escalate", "report_to_supervisor"}
}

func (c DriverCapabilities) SupportsManagedRole(role string) bool {
	return slices.Contains(c.ManagedRoles, role)
}

// ManagedRoleStart reserves the identity whose catalog is discoverable during
// native startup. The Manager binds action authority before delivering input.
type ManagedRoleStart struct {
	Role     string `json:"role"`
	LaunchID string `json:"launch_id"`
	Epoch    int    `json:"epoch"`
}
