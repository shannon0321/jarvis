package supervision

import (
	"strings"
	"time"
)

// TaskQueue persists a deferred start in the plan across manager upgrades.
type TaskQueue struct {
	// Reason is the last gate refusal rendered in the owner's language, shown on the task's card while it waits.
	Reason string `json:"reason"`
	// Key distinguishes prerequisite, gateway and runner waits.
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
	Retry     bool         `json:"retry,omitempty"`
	Claimed   bool         `json:"claimed,omitempty"`
	ClaimedAt time.Time    `json:"claimed_at,omitzero"` // when the launch it is claimed for began
	Blockers  []string     `json:"blockers,omitempty"`
	AwaySince time.Time    `json:"away_since,omitzero"` // nothing blocks it but the computer of its Agent, away since then
	Gateway   *GatewayWait `json:"gateway_wait,omitempty"`
}

type GatewayWait struct {
	Pool     GatewayQuotaPool `json:"pool"`
	Launcher string           `json:"launcher"`
	Since    time.Time        `json:"since"`
	Deadline time.Time        `json:"deadline"`
}

const (
	RequestGateKey         = "request_prerequisites"
	WorkspaceQueueKey      = "workspace_occupied"
	GatewayWaitKey         = "assistant-tasks.gateway_quota_wait"
	DrainingKey            = "rpc-errors.draining"
	AdmissionQueueInterval = 90 * time.Second
)

// DrainRetry starts a fresh retry budget after a different wait, including
// queues persisted by managers that still enforced concurrency limits.
func DrainRetry(now time.Time, reason string, retry bool, before *TaskQueue) TaskQueue {
	q := TaskQueue{Reason: reason, Key: DrainingKey, Attempt: 1, QueuedAt: now, NextAt: now.Add(AdmissionQueueInterval), Retry: retry}
	if before != nil {
		q.Gateway = before.Gateway
		if before.Key == DrainingKey {
			q.QueuedAt, q.Attempt = before.QueuedAt, before.Attempt+1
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
