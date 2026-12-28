package channels

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/channel"
)

// slowChat is a channel whose one conversation is still taking the message named slow until taken is closed.
type slowChat struct {
	Conversations
	Runs
	Asks
	mu    sync.Mutex
	seen  []string
	sent  []string
	runs  RunQueue
	slow  string
	taken chan struct{}
}

func (c *slowChat) LockReceipts()   { c.mu.Lock() }
func (c *slowChat) UnlockReceipts() { c.mu.Unlock() }
func (c *slowChat) UpdateReceipts(_ string, update func(uint64, []string) ([]string, func())) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if next, rollback := update(0, c.seen); rollback != nil {
		c.seen = next
	}
	return nil
}

func (*slowChat) ConnectedChannel(context.Context, string) (channel.View, bool) {
	return channel.View{ID: "example", Kind: channel.KindIM}, true
}
func (*slowChat) RouteMessage(context.Context, string, channel.Message) (Conversation, string, error) {
	return Conversation{MachineID: "server", SessionID: "main", Main: true}, "", nil
}
func (*slowChat) MessageProfile(context.Context) MessageProfile    { return MessageProfile{} }
func (*slowChat) LastSequence(context.Context, string, string) int { return 0 }
func (*slowChat) HasWaitingAsk(context.Context, string) bool       { return false }
func (*slowChat) TakeLateAnswer(string, string, bool) bool         { return false }
func (*slowChat) TrackRun(*channel.Run)                            {}
func (*slowChat) WatchRun(*channel.Run)                            {}
func (*slowChat) Connect(context.Context)                          {}
func (*slowChat) Folded(context.Context, *channel.Run)             {}
func (*slowChat) Typing(context.Context)                           {}
func (c *slowChat) InstallRun(r *channel.Run, _ *uint64) (RunActivation, []*channel.Run) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c, c.runs.Add(r, nil)
}

func (c *slowChat) SendOwnerMessage(_ context.Context, id string, _ uint64, m OwnerMessage) (bool, error) {
	c.mu.Lock()
	c.sent = append(c.sent, m.ClientID)
	c.mu.Unlock()
	if m.ClientID == channel.ClientMsgID(id, c.slow) {
		<-c.taken
	}
	return true, nil
}

// Messages without a thread go into the channel's own conversation: in the order they came, like those of one thread,
// so a later one neither reaches it first nor loses the reply to an earlier one.
func TestMessagesWithoutAThreadKeepTheirOrder(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := &slowChat{slow: "m1", taken: make(chan struct{})}
		take := sync.OnceFunc(func() { close(c.taken) })
		defer take()
		d := New(Dependencies{Receipts: c, Incoming: english{}, Conversations: c, Runs: c, Asks: c, Hooks: noHooks{}, Now: time.Now})
		var all []string
		for _, id := range []string{"m1", "m2", "m3"} {
			raw, _ := json.Marshal(channel.Message{ID: id, Text: "message " + id})
			if err := d.Receive(t.Context(), assistantwire.ChannelReceive{Channel: "example", Message: raw}); err != nil {
				t.Fatalf("%s was not acknowledged while the conversation was busy: %v", id, err)
			}
			all = append(all, channel.ClientMsgID("example", id))
			synctest.Wait()
		}
		if !slices.Equal(c.sent, all[:1]) {
			t.Fatalf("sent %v while the conversation was still taking the first message", c.sent)
		}
		take()
		synctest.Wait()
		if !slices.Equal(c.sent, all) {
			t.Fatalf("sent %v, want %v", c.sent, all)
		}
		if len(c.runs) != 1 || c.runs[0].ReplyTo != "m3" || len(c.runs[0].Folded) != 2 || len(d.receiving) != 0 {
			t.Fatalf("the answer goes to %+v; %d queues left", c.runs, len(d.receiving))
		}
	})
}
