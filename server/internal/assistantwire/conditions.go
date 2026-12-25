package assistantwire

import (
	"github.com/shannon0321/jarvis/server/internal/proto"
	"slices"
	"time"
)

type TaskConditions struct {
	Watches []WatchSummary `json:"watches,omitempty"`
	Leases  []LeaseSummary `json:"leases,omitempty"`
}

type WatchSummary struct {
	ID          string    `json:"id"`
	Kind        string    `json:"kind"`
	State       string    `json:"state"`
	Observation string    `json:"observation,omitempty"`
	StateHash   string    `json:"state_hash,omitempty"`
	Deadline    time.Time `json:"deadline"`
}

type ResourceRequest = proto.ResourceRequest

type LeaseSummary struct {
	ID        string    `json:"id"`
	Key       string    `json:"key"`
	Mode      string    `json:"mode"`
	State     string    `json:"state"`
	SessionID string    `json:"session_id"`
	TodoID    string    `json:"todo_id,omitempty"`
	ExpiresAt time.Time `json:"expires_at,omitzero"`
	Position  int       `json:"position,omitempty"`
	Fence     uint64    `json:"fence,omitempty"`
}

var ConditionTools = []string{
	"watch_register", "watch_list", "watch_cancel",
	"lease_acquire", "lease_renew", "lease_release", "lease_list",
}

func IsConditionTool(name string) bool { return slices.Contains(ConditionTools, name) }

const ConditionCallback = "/api/v1/assistant/conditions/callback"
const ConditionCallbackMaxBody = 128 << 10

func init() {
	Routes = append(Routes, "POST "+ConditionCallback)
}
