package supervision

import (
	"strings"
	"time"
)

// TaskQueue records a plan task waiting for an admission-gate retry. It is serialized inside the plan's task blob, so
// a hub restart resumes the wait: the loop reads NextAt back and retries when it is due.
type TaskQueue struct {
	// Reason is the last gate refusal rendered in the owner's language, shown on the task's card while it waits.
	Reason string `json:"reason"`
	// Key is the refusal's stable i18n key (admission_load, admission_stale…), empty when it cannot be resolved.
	Key string `json:"key,omitempty"`
	// Attempt is how many refusals this queueing stretch has seen.
	Attempt int `json:"attempt"`
	// QueuedAt is when the first refusal of this stretch happened.
	QueuedAt time.Time `json:"queued_at"`
	// NextAt is when the queue loop may start the task again.
	NextAt time.Time `json:"next_at"`
	// Retry: the start this record holds was itself a retry, so
	// its first failure was told already. The queue loop starts it again as the same kind of start; a first start
	// that waited here and then fails is told as a first start's failure would be.
	Retry     bool           `json:"retry,omitempty"`
	Claimed   bool           `json:"claimed,omitempty"`
	ClaimedAt time.Time      `json:"claimed_at,omitzero"` // when the launch it is claimed for began
	Blockers  []string       `json:"blockers,omitempty"`
	Gateway   *GatewayWait   `json:"gateway_wait,omitempty"`
	Workspace *WorkspaceWait `json:"workspace_wait,omitempty"`
}

type GatewayWait struct {
	Pool     GatewayQuotaPool `json:"pool"`
	Launcher string           `json:"launcher"`
	Since    time.Time        `json:"since"`
	Deadline time.Time        `json:"deadline"`
}

type WorkspaceWait struct {
	Machine    string `json:"machine"`
	Path       string `json:"path"`
	OwnerID    string `json:"owner_id,omitempty"`
	OwnerTitle string `json:"owner_title,omitempty"`
}

const (
	RequestGateKey         = "request_prerequisites"
	WorkspaceQueueKey      = "workspace_occupied"
	GatewayWaitKey         = "assistant-tasks.gateway_quota_wait"
	AdmissionGroupFullKey  = "assistant-tasks.admission_launcher_group_full"
	AdmissionQueueInterval = 90 * time.Second
)

func AdmissionQueueEntry(now time.Time, reason, key string, retry bool, before *TaskQueue) TaskQueue {
	q := TaskQueue{Reason: reason, Key: key, Attempt: 1, QueuedAt: now, NextAt: now.Add(AdmissionQueueInterval), Retry: retry}
	if before != nil && before.Key != RequestGateKey && before.Key != WorkspaceQueueKey {
		q.QueuedAt, q.Attempt, q.Retry, q.Gateway = before.QueuedAt, before.Attempt+1, before.Retry, before.Gateway
		if before.Key == GatewayWaitKey || before.Key == AdmissionGroupFullKey && key != AdmissionGroupFullKey {
			q.QueuedAt, q.Attempt = now, 1
		}
	}
	return q
}

// GatewayQuotaPool is an explicit operator assertion about the shared account
// pool behind the named launchers in a group. Gateway IDs and provider names
// must agree with usage.gateway_accounts. Nothing is inferred from the engine.
type GatewayQuotaPool struct {
	Source   string `json:"source"`
	Provider string `json:"provider"`
}

func (p GatewayQuotaPool) Valid() bool {
	return len(p.Source) <= 128 && p.Source != "" && strings.TrimSpace(p.Source) == p.Source &&
		strings.IndexFunc(p.Source, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.')
		}) < 0 && (p.Provider == "claude" || p.Provider == "codex")
}
