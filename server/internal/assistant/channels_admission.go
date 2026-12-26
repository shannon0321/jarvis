package assistant

import (
	"context"
	"encoding/json"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/inbox/channels"
	"github.com/shannon0321/jarvis/server/internal/channel"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

func (s *Service) channelGeneration(id string) uint64 {
	s.chans.mu.Lock()
	defer s.chans.mu.Unlock()
	return s.chans.generation[id]
}

func (s *Service) channelGenerationCurrent(id string, generation uint64) bool {
	return s.channelGeneration(id) == generation
}

type channelDomainHost struct{ s *Service }

func (s *Service) newChannelDomain() *channels.Domain {
	host := channelDomainHost{s}
	return channels.New(channels.Dependencies{Receipts: host, Incoming: host, Outbound: host, Conversations: host, Runs: host, Asks: host, Hooks: host, Now: time.Now})
}

func (a channelDomainHost) LockReceipts()   { a.s.chans.mu.Lock() }
func (a channelDomainHost) UnlockReceipts() { a.s.chans.mu.Unlock() }

func (a channelDomainHost) UpdateReceipts(id string, update func(uint64, []string) ([]string, func())) error {
	c := &a.s.chans
	c.mu.Lock()
	defer c.mu.Unlock()
	a.s.loadChannelStateLocked(context.Background())
	if !c.stLoaded {
		return channels.ErrUnread
	}
	previous, hadPrevious := c.st.Seen[id]
	next, rollback := update(c.generation[id], previous)
	if rollback == nil {
		return nil
	}
	c.st.Seen[id] = next
	if err := a.s.saveChannelStateLocked(); err != nil {
		if hadPrevious {
			c.st.Seen[id] = previous
		} else {
			delete(c.st.Seen, id)
		}
		rollback()
		return err
	}
	return nil
}

func (a channelDomainHost) Language(ctx context.Context) i18n.Lang { return a.s.botLang(ctx) }
func (a channelDomainHost) CurrentBinding(id string, generation uint64) bool {
	return a.s.channelGenerationCurrent(id, generation)
}

func (a channelDomainHost) RunCommand(ctx context.Context, id string, m channel.Message, text string, generation uint64) (bool, string) {
	return a.s.channelCommandInGeneration(ctx, id, m, text, generation)
}

func (a channelDomainHost) Tell(ctx context.Context, id, replyTo, text, kind string) error {
	return a.s.channelTell(ctx, id, replyTo, text, kind)
}

func (a channelDomainHost) Logf(format string, args ...any) { a.s.logf(format, args...) }

// Judge puts a channel message to the manager's lifecycle hooks, none while the owner's brake holds them all.
func (a channelDomainHost) Judge(ctx context.Context, in hookwire.Invocation, valid func(json.RawMessage) bool) (hookwire.Decision, string, error) {
	r, err := a.s.hooks(ctx).Run(ctx, in, valid)
	return r.Decision, r.RuleID, err
}
