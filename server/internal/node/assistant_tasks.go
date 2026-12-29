package node

import (
	"context"
	"encoding/json"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/assistantrt"
)

func (p *assistantProc) recordBackgroundTasks(raw json.RawMessage) ([]string, error) {
	tasks, err := assistantrt.DecodeClaudeTasks(raw)
	if err != nil {
		p.invalidateUpdateTasks()
		return nil, err
	}
	p.mu.Lock()
	// A probe confirming an empty inventory is not activity. Finishing
	// real work starts a fresh idle interval for its follow-up.
	if p.inventory.HasTasks() || len(tasks) > 0 {
		p.lastActive = time.Now()
	}
	p.inventory.Report(tasks)
	p.mu.Unlock()
	return tasks, nil
}

func (p *assistantProc) invalidateUpdateTasks() {
	p.mu.Lock()
	p.inventory.Invalidate()
	p.mu.Unlock()
}

func (p *assistantProc) syncClaudeTasks(ctx context.Context) {
	if p.stdin != nil && p.alive() {
		assistantrt.SyncClaudeTasks(ctx, p, time.Now, time.Sleep)
	}
}

func (p *assistantProc) TaskEvidence() (bool, uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.inventory.Evidence()
}

func (p *assistantProc) InitializeTasks(ctx context.Context) error {
	return p.control(ctx, map[string]any{"subtype": "initialize"})
}
