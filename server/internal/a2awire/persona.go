package a2awire

import (
	"strings"
	"time"
)

// Binding names how Persona reaches an agent. Every A2A exchange, inside the owner's machines or out of them, is one
// envelope of the unified engine (internal/a2aengine) carried by one binding.
type Binding string

// The bindings.
const (
	// BindingInternalRuntime is an Agent session on one of the owner's computers, reached through its node (the
	// existing a2a_send delivery: the node's socket, a steer into a running turn, the receipt it echoes).
	BindingInternalRuntime Binding = "internal-runtime"
	// BindingStandardA2A is a standard A2A v1.0 agent over HTTPS: JSON-RPC 2.0 or HTTP+JSON, with SSE streaming,
	// GetTask polling and CancelTask. Persona opens no public webhook for it.
	BindingStandardA2A Binding = "standard-a2a-v1"
	// BindingReversePullLease is an agent behind a firewall: it pulls its tasks from Persona under a lease with a
	// scoped credential holding a2a.lease:<peer_id>, renews the lease, and reports status and artifacts.
	BindingReversePullLease Binding = "reverse-pull-lease"
	// BindingPersonaPush is Persona's original persona.a2a.v1 HTTP push with callbacks, kept as it is.
	BindingPersonaPush Binding = "persona-push-v1"
)

// Bindings lists the bindings an external peer may use.
var Bindings = []Binding{BindingStandardA2A, BindingReversePullLease, BindingPersonaPush}

// Valid reports whether b is a binding an external peer may use.
func (b Binding) Valid() bool {
	return b == BindingStandardA2A || b == BindingReversePullLease || b == BindingPersonaPush
}

// TrustZone is how far Persona trusts an agent.
type TrustZone string

// The trust zones. Every part sent to a paired or external agent crosses the outbound red line (internal/dlp).
const (
	TrustOwner    TrustZone = "owner"    // the owner's own sessions
	TrustPaired   TrustZone = "paired"   // an agent the owner runs elsewhere, paired with Persona
	TrustExternal TrustZone = "external" // anyone else's agent
)

// Valid reports whether z is a trust zone an external peer may be in (never owner).
func (z TrustZone) Valid() bool { return z == TrustPaired || z == TrustExternal }

// Outbound reports whether what is sent to the zone must cross the outbound red line.
func (z TrustZone) Outbound() bool { return z != TrustOwner }

// AgentEntry is one agent as the engine knows it: its card (a projected one for a Persona session), the address
// the A2A tools use, the binding that reaches it and its trust zone.
type AgentEntry struct {
	Card      AgentCard `json:"card"`
	Address   string    `json:"address"`
	Binding   Binding   `json:"binding"`
	TrustZone TrustZone `json:"trust_zone"`
}

// Addresses in the A2A tools: "<machine_id>/<session_id>" (or a bare session id) for a Persona session,
// PeerPrefix + id for an external peer, TaskPrefix… for a task delegated to one, and fragments that point into
// either: "#skill:<skill id>" on a peer, "#artifact:<artifact id>" on a task.
const (
	PeerPrefix       = "peer:"
	TaskPrefix       = "xa2a_"
	SkillFragment    = "#skill:"
	ArtifactFragment = "#artifact:"
)

// Address is a parsed A2A tool address.
type Address struct {
	Peer     string // a peer's id (PeerPrefix)
	Task     string // a delegated task's id, with its prefix (TaskPrefix)
	Skill    string // a skill of Peer
	Artifact string // an artifact of Task
}

// ParseAddress reads an external address: peer:<id>, peer:<id>#skill:<sid>, xa2a_… or xa2a_…#artifact:<aid>. ok is
// false for anything else (a Persona session's address).
func ParseAddress(s string) (Address, bool) {
	switch {
	case strings.HasPrefix(s, PeerPrefix):
		id, skill, _ := strings.Cut(strings.TrimPrefix(s, PeerPrefix), SkillFragment)
		return Address{Peer: id, Skill: skill}, id != "" && !strings.Contains(id, "#")
	case strings.HasPrefix(s, TaskPrefix):
		id, artifact, _ := strings.Cut(s, ArtifactFragment)
		return Address{Task: id, Artifact: artifact}, len(id) > len(TaskPrefix) && !strings.Contains(id, "#")
	}
	return Address{}, false
}

// Persona's reverse-pull-lease binding: the routes a private agent calls with a scoped credential holding
// ScopeLeasePrefix + its peer id (extwire). It pulls tasks under a lease, renews the lease while it works, and
// reports each status change and its artifacts. A task the owner cancelled answers CancelRequested.

// LeasePullRequest asks for up to Max tasks (default 1, at most 10) held for LeaseSeconds (default 300, 30 to 3600).
type LeasePullRequest struct {
	Max          int `json:"max,omitempty"`
	LeaseSeconds int `json:"lease_seconds,omitempty"`
}

// LeaseGrant is one task handed to the agent: its A2A task (with the messages Persona sent, oldest first) and the
// lease that holds it.
type LeaseGrant struct {
	LeaseID        string    `json:"lease_id"`
	LeaseExpiresAt time.Time `json:"lease_expires_at"`
	Task           Task      `json:"task"`
	SkillHint      string    `json:"skill_hint,omitempty"`
}

// LeasePullResponse is what a pull answers.
type LeasePullResponse struct {
	Leases []LeaseGrant `json:"leases"`
}

// LeaseRenewRequest extends a lease.
type LeaseRenewRequest struct {
	LeaseID      string `json:"lease_id"`
	LeaseSeconds int    `json:"lease_seconds,omitempty"`
}

// LeaseRenewResponse is a renewed lease; CancelRequested says the owner withdrew the task: stop and report
// TASK_STATE_CANCELED.
type LeaseRenewResponse struct {
	LeaseExpiresAt  time.Time `json:"lease_expires_at"`
	CancelRequested bool      `json:"cancel_requested"`
}

// LeaseReportRequest reports a leased task's status and the artifacts produced so far (each replaces the artifact
// with its id, or appends to it with Append).
type LeaseReportRequest struct {
	LeaseID   string             `json:"lease_id"`
	Status    TaskStatusSnapshot `json:"status"`
	Artifacts []Artifact         `json:"artifacts,omitempty"`
	Append    bool               `json:"append,omitempty"`
}

// LeaseReportResponse is a recorded report.
type LeaseReportResponse struct {
	TaskID          string    `json:"task_id"`
	State           TaskState `json:"state"`
	CancelRequested bool      `json:"cancel_requested"`
}
