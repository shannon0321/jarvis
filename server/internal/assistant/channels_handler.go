package assistant

import (
	"context"
	"errors"
	"time"

	"github.com/shannon0321/jarvis/server/internal/channel"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ---- what the hub hands the channels (Handler) ----

// ChannelUnbound synchronously clears pending state before the connector's lifecycle request reports success.
func (s *Service) ChannelUnbound(_ context.Context, p ChannelUnbound) error {
	if p.Channel == "" {
		return badRequest(errors.New("a channel without an id"))
	}
	return s.forgetChannelTurns(p.Channel)
}

// ChannelNoted is channels.noted: a channel's message went into a conversation through the apps' routes.
func (s *Service) ChannelNoted(_ context.Context, p ChannelNoted) {
	s.noteChannelConversation(p.Channel, p.MachineID, p.SessionID)
	s.channelsChanged()
}

// InteractionAnnounced is interaction.announced: a new card goes to the Feishu bot (as a card) and to the plugin
// channels that ask in text, when they drive its conversation (or take every agent's).
func (s *Service) InteractionAnnounced(_ context.Context, p InteractionAnnounced) {
	c := &s.chans
	c.mu.Lock()
	if c.announced == nil {
		c.announced = map[string]bool{}
	}
	c.announced[p.Interaction.ID] = true
	c.mu.Unlock()
	go s.channelInteraction(p.Interaction)
	go s.taskAsks(p.Interaction)
}

// heldAnnounced notes card id as announced without telling the channels: an escalation push tiering
// holds back (ask_route.go ringAsks) is the Needs you list's, and the channels' catch-up must not post it after all.
func (s *Service) heldAnnounced(id string) {
	c := &s.chans
	c.mu.Lock()
	if c.announced == nil {
		c.announced = map[string]bool{}
	}
	c.announced[id] = true
	c.mu.Unlock()
}

// InteractionEnded is interaction.ended: a card is over: the text ask stops waiting.
func (s *Service) InteractionEnded(_ context.Context, p InteractionEnded) {
	c := &s.chans
	c.mu.Lock()
	delete(c.announced, p.Interaction.ID)
	now := time.Now()
	for id, at := range c.ended {
		if now.Sub(at) > 10*time.Minute {
			delete(c.ended, id)
		}
	}
	if c.ended == nil {
		c.ended = map[string]time.Time{}
	}
	c.ended[p.Interaction.ID] = now
	c.mu.Unlock()
	// Taken back because the user wrote in the conversation: what they write next is not a late answer to it.
	inChat := p.Resolution != nil && p.Resolution.Dismiss && p.Resolution.Reason == proto.DismissedInChat && p.Resolution.AnsweredBy == ""
	s.channelInteractionEnded(p.Interaction, inChat)
}

func (s *Service) channelsPushed(machine, session, title, body string) {
	go s.channelPush(machine, session, title, body)
}

// interactionEnded: the card ended (interaction.ended came) — maybe while it was being sent to a channel.
func (s *Service) interactionEnded(id string) bool {
	c := &s.chans
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.ended[id]
	return ok
}

// channelsReconnected: a new connection to the hub (manager.hello): the conversations the runs follow are followed
// again (the hub forgot them), the runs left without a watcher are watched again.
func (s *Service) channelsReconnected(ctx context.Context) {
	c := &s.chans
	c.mu.Lock()
	var keys [][2]string
	for k, n := range c.follows {
		if n > 0 {
			keys = append(keys, k)
		}
	}
	c.mu.Unlock()
	for _, k := range keys {
		s.askFollow(ctx, k[0], k[1]) // a failure is asked again by the run's watcher
	}
	s.forgetChannelList()
	go s.sweepChannelRuns()
	s.channelsCatchUp(ctx)
}

// channelsCatchUp takes what came and went while the assistant was not connected: a card that came meanwhile goes to
// the channels as a new one would, one that ended meanwhile is closed (its Feishu card says "Ended", its text ask
// stops waiting). The first connection of this process only notes what is pending: a card asked before it started may
// have gone out already.
func (s *Service) channelsCatchUp(ctx context.Context) {
	var res struct {
		Interactions []proto.Interaction `json:"interactions"`
	}
	if err := s.call(ctx, DeviceAll, DeviceInteractionsList, map[string]any{}, &res); err != nil {
		s.logf("channels: the cards waiting now: %v", err)
		return
	}
	pending := map[string]bool{}
	c := &s.chans
	c.mu.Lock()
	first := !c.connected
	c.connected = true
	if c.announced == nil {
		c.announced = map[string]bool{}
	}
	var missed []proto.Interaction
	for _, ix := range res.Interactions {
		pending[ix.ID] = true
		if !c.announced[ix.ID] {
			c.announced[ix.ID] = true
			if !first {
				missed = append(missed, ix)
			}
		}
	}
	for id := range c.announced {
		if !pending[id] {
			delete(c.announced, id)
		}
	}
	var gone []*channel.Ask
	if c.stLoaded {
		for _, a := range c.st.Asks {
			if !pending[a.ID] {
				gone = append(gone, a)
			}
		}
	}
	c.mu.Unlock()
	quiet := map[[2]string]bool{} // a quiet task's agent asks only in the main conversation, never in a channel (#1731)
	if len(missed) > 0 {
		if r := s.todoReport(ctx); r != nil {
			for _, q := range r.Quiet {
				quiet[[2]string{q.MachineID, q.SessionID}] = true
			}
		}
	}
	for _, ix := range missed {
		if !quiet[[2]string{ix.MachineID, ix.SessionID}] && !s.inboxWorker(ctx, ix.MachineID, ix.SessionID) {
			s.InteractionAnnounced(ctx, InteractionAnnounced{Interaction: ix})
		}
	}
	for _, a := range gone {
		s.channelInteractionDone(proto.Interaction{ID: a.ID})
	}
}

// ChannelReceive admits an owner's channel message for asynchronous processing.
func (s *Service) ChannelReceive(ctx context.Context, p ChannelReceive) error {
	return s.chans.domain.Receive(ctx, p)
}
