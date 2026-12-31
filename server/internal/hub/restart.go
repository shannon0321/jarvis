package hub

import (
	"context"
	"encoding/json"
	"github.com/shannon0321/jarvis/server/internal/hub/liveframes"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"time"
)

const restartBackIn = 3 * time.Second

// beginStop runs once, when the stop is asked for, before the hub's context ends.
func (h *Hub) beginStop() {
	if h.stopping.Swap(true) {
		return
	}
	// Retire idle connections before the restart notice creates new reads.
	// Active handlers keep their connections until they finish.
	h.public.mu.RLock()
	servers := h.public.serving
	h.public.mu.RUnlock()
	for _, srv := range servers {
		srv.SetKeepAlivesEnabled(false)
	}
	b, _ := json.Marshal(map[string]any{"type": "hub_restarting", "back_in_ms": restartBackIn.Milliseconds()})
	h.mu.Lock()
	clients := make([]*client, 0, len(h.clients))
	for c := range h.clients {
		c.queue(b)
		clients = append(clients, c)
	}
	h.mu.Unlock()
	// Let it reach them before the close frame does (stopWebSockets), briefly: a suspended phone never reads it.
	for deadline := time.Now().Add(300 * time.Millisecond); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		pending := false
		for _, c := range clients {
			if len(c.out) > 0 {
				pending = true
				break
			}
		}
		if !pending {
			break
		}
	}
	if h.slot != nil {
		// Bus replies belong to these handlers. Keep the bus until they
		// finish, including a resident handover longer than a shutdown step.
		if err := h.foreground.pause(h.shutdown.start()); err != nil {
			h.logf("foreground drain: %v", err)
			return
		}
	}
	h.shutdown.step(h, "manager replies", h.drainManagerReplies)
	h.shutdown.step(h, "machine handover", func(ctx context.Context) error {
		h.saveDevicesWarm(ctx)
		h.saveMachineEntries(ctx)
		return nil
	})
}

func (h *Hub) publishLiveDelta(machineID string, delta proto.SessionTextDelta) {
	key := [2]string{machineID, delta.SessionID}
	h.liveTextMu.Lock()
	defer h.liveTextMu.Unlock()
	if h.conversationDeleted(machineID, delta.SessionID) || h.liveInputs[key].Supersedes(delta, h.deltas[key]) {
		return
	}
	if final, ok := h.liveBatches.BeforeClear(key, delta); ok {
		h.deliverDelta(key, final, h.clientSnapshot(nil))
	}
	if deferred, ticket := h.liveBatches.Offer(key, h.deltas[key], delta); ticket != nil {
		time.AfterFunc(liveframes.TextBatchDelay, func() { h.flushLiveDelta(key, ticket) })
	} else if !deferred {
		h.deliverDelta(key, delta, h.clientSnapshot(nil))
	}
}

func (h *Hub) flushLiveDelta(key [2]string, ticket *liveframes.TextBatch) {
	h.liveTextMu.Lock()
	defer h.liveTextMu.Unlock()
	if delta, ok := h.liveBatches.Take(key, ticket); ok && !h.conversationDeleted(key[0], key[1]) && !h.liveInputs[key].Supersedes(delta, h.deltas[key]) {
		h.deliverDelta(key, delta, h.clientSnapshot(nil))
	}
}

func (h *Hub) deliverDelta(key [2]string, delta proto.SessionTextDelta, clients []*client) {
	updated, forms := liveframes.Replace(h.deltas, key, h.liveInputs[key].Bind(delta))
	h.deltas = updated
	if forms != nil {
		for _, c := range clients {
			c.deliverLive(forms, key, delta.Text, true)
		}
	}
}

func (h *Hub) retireBeforeInput(key [2]string, items []proto.Item, clients []*client) {
	h.liveTextMu.Lock()
	defer h.liveTextMu.Unlock()
	if delta, fenced := h.liveInputs.Advance(h.deltas, key, items); fenced {
		delete(h.liveBatches, key)
		h.deliverDelta(key, delta, clients)
	}
}

func (c *client) deliverLive(forms *liveframes.Observation, key [2]string, text string, subscribed bool) {
	c.mu.Lock()
	if subscribed && !c.subs[key] || forms.Thinking() && !c.urlFeatures[proto.FeatureSessionThinkingStream] {
		c.mu.Unlock()
		return
	}
	before := c.textBases[key]
	c.mu.Unlock()

	frames := forms.Frames(c.urlFeatures[proto.FeatureSessionStream], before)
	c.mu.Lock()
	defer c.mu.Unlock()
	if subscribed && (!c.subs[key] || c.textBases[key] != before) {
		return
	}
	for _, frame := range frames {
		if !c.queue(frame) {
			return
		}
	}
	if !c.urlFeatures[proto.FeatureSessionStream] {
		return
	}
	if text == "" {
		delete(c.textBases, key)
		return
	}
	if c.textBases == nil {
		c.textBases = map[[2]string]string{}
	}
	c.textBases[key] = text
}

func (h *Hub) sendLiveText(c *client, machineID, sessionID string) {
	if h.conversationDeleted(machineID, sessionID) {
		return
	}
	key := [2]string{machineID, sessionID}
	h.liveTextMu.Lock()
	defer h.liveTextMu.Unlock()
	if delta := h.deltas[key]; h.liveInputs[key].Replay(delta) {
		c.mu.Lock()
		delete(c.textBases, key)
		c.mu.Unlock()
		c.deliverLive(liveframes.FromDelta(machineID, "", delta), key, delta.Text, false)
	}
}

func (h *Hub) forgetLiveText(machineID string) {
	h.liveTextMu.Lock()
	defer h.liveTextMu.Unlock()
	h.liveBatches.Forget(machineID)
	h.liveInputs.Forget(machineID, h.deltas, func(k [2]string) {
		forms := liveframes.New(k[0], k[1], "", "")
		for _, c := range h.clientSnapshot(nil) {
			c.deliverLive(forms, k, "", true)
		}
	})
}
