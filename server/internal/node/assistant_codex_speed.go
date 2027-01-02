package node

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func (c *codexConn) loadSpeedModels(ctx context.Context) {
	call, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	models, err := codex.ReadModels(call, c.call)
	if err != nil {
		c.p.ownerOr(c.n).logf("assistant codex: model/list: %v", err)
		return
	}
	c.mu.Lock()
	c.models = models
	c.mu.Unlock()
}

func (c *codexConn) loadSpeedModelsAsync() {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		select {
		case <-c.p.exited:
			cancel()
		case <-done:
		}
	}()
	defer close(done)
	models, err := codex.ReadModels(ctx, c.call)
	if err != nil {
		if ctx.Err() == nil {
			c.p.ownerOr(c.n).logf("assistant codex: model/list: %v", err)
		}
		return
	}
	c.mu.Lock()
	c.models = models
	c.mu.Unlock()
	n := c.p.ownerOr(c.n)
	n.notifyCodex()
	n.notifySessionsSoon()
}

func (c *codexConn) speedRow(s *proto.Session) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s.ServiceTier = c.serviceTier
	tiers := c.models[firstNonEmpty(c.speedModel, s.Model)].Tiers
	if len(tiers) > 0 {
		s.ServiceTiers = append([]proto.ServiceTier{{ID: "default", Name: "Standard"}}, tiers...)
	}
}

func (c *codexConn) setSpeed(ctx context.Context, tier string) error {
	c.mu.Lock()
	loaded := c.models != nil
	c.mu.Unlock()
	if !loaded {
		c.loadSpeedModels(ctx)
	}
	c.mu.Lock()
	thread, revision := c.threadID, c.serviceTierRevision
	tiers := c.models[c.speedModel].Tiers
	c.mu.Unlock()
	if thread == "" || len(tiers) == 0 || tier != "default" && !slices.ContainsFunc(tiers, func(t proto.ServiceTier) bool { return t.ID == tier }) {
		return fmt.Errorf("this model does not advertise the requested Codex speed")
	}
	call, cancel := context.WithTimeout(ctx, codexEffortTimeout)
	defer cancel()
	if err := c.call(call, "thread/settings/update", map[string]any{"threadId": thread, "serviceTier": tier}, nil); err != nil {
		return fmt.Errorf("couldn't change Codex speed: %w", err)
	}
	c.mu.Lock()
	if c.serviceTierRevision == revision {
		c.serviceTier = tier
		c.serviceTierRevision++
	}
	c.mu.Unlock()
	c.p.ownerOr(c.n).notifyCodex()
	return nil
}
