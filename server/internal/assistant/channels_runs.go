package assistant

import (
	"context"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/inbox/channels"
	"github.com/shannon0321/jarvis/server/internal/channel"
)

// The turns channels wait on: one copy for every channel. A message from a channel
// starts a run; the assistant follows the conversation (the hub sends on its items and the text it writes, like an
// open chat in the app), shows progress where the channel can (a card it changes, "typing"), and when the turn
// ends sends its answer back through the channel's sink. The rules are channel.Run's; what reaches the chat app is
// the sink's.

// channelSink is how a channel's runs reach its chat app.
type channelSink interface {
	// answer sends a run's answer and note (into its progress message when there is one). final: the run is over
	// (its messages are marked done); quiet: there is nothing to say (a held run whose background work ended); end:
	// how a final one ended. An error: it did not go out and may when tried again (the same run, the same refs).
	answer(ctx context.Context, r *channel.Run, answer, note string, took time.Duration, final, quiet bool, end channel.End) error
}

// channelProgress is a sink that shows a run's progress in a message it changes (the Feishu bot's card).
type channelProgress interface {
	progress(ctx context.Context, r *channel.Run, took time.Duration, steps []string, live string)
	// folded: o went into a later run; its progress message says so.
	folded(ctx context.Context, o *channel.Run, owner *chanLive)
}

// channelTyping is a sink that shows "typing" while a run goes on.
type channelTyping interface {
	typing(ctx context.Context, on bool)
}

// chanLive is a run's live state, in memory only.
type chanLive struct {
	mu       chanMutex // held while its progress is being written
	steps    []string
	live     string
	dirty    bool
	updated  time.Time
	checked  time.Time // the answer was last read (while the turn was not seen to end, or the message not found)
	notFound bool      // the last read did not find the message in the conversation yet
	finished bool
	done     chan struct{}
	// stoppedCard is the successfully interrupted progress message; under mu, so redelivered presses act once.
	stoppedCard string
	// checking is held by checkChannelRun: the watch loop and a turn's end may both check at once, and two checks
	// would send the same answer twice.
	checking chanMutex
	failing  time.Time // its answer first failed to go out (answerAgain)
	// unsettled: the turn was first read as over without words at its end (its answer may not be written yet)
	unsettled  time.Time
	transcript channels.RunTranscript
}

// chanMutex is a mutex the watch loop can try without blocking.
type chanMutex chan struct{}

func newChanMutex() chanMutex { return make(chanMutex, 1) }
func (m chanMutex) Lock()     { m <- struct{}{} }
func (m chanMutex) Unlock()   { <-m }
func (m chanMutex) TryLock() bool {
	select {
	case m <- struct{}{}:
		return true
	default:
		return false
	}
}

// sinkFor is how channel id's runs reach it: nil when it has gone (a plugin uninstalled), an error when that can't be
// told now (the hub could not be asked).
func (s *Service) sinkFor(ctx context.Context, id string) (channelSink, error) {
	if id == channel.Feishu {
		return nil, nil
	}
	_, ok, err := s.pluginChannelNow(ctx, id)
	if err != nil || !ok {
		return nil, err
	}
	return extensionSink{s: s, id: id}, nil
}

// channelRuns are channel id's runs now (copies; "" is every channel's).
func (s *Service) channelRuns(id string) []channel.Run {
	c := &s.chans
	c.mu.Lock()
	defer c.mu.Unlock()
	s.loadChannelStateLocked(context.Background())
	return c.st.Runs.Snapshot(id)
}

// finishUnrelatedChannelRun ends a held run whose conversation now belongs to an ordinary user turn. Its original
// answer stands; no later answer or new quiet-ending card goes to the channel.
func (s *Service) finishUnrelatedChannelRun(id string) {
	r, _ := s.channelRunByID(id)
	if r == nil {
		return
	}
	s.finishChannelRun(r, &channel.Result{Quiet: true, End: channel.EndUnrelated})
}

// endHeldChannelRuns ends held runs on a conversation before an owner's own new message starts its turn. Channel
// messages fold their earlier runs before reaching this path, so only runs left held by another surface end here.
func (s *Service) endHeldChannelRuns(machine, session string) {
	s.chans.domain.EndHeldRuns(machine, session)
}

func (a channelDomainHost) HeldRuns(machine, session string) []string {
	var ids []string
	for _, snap := range a.s.channelRuns("") {
		if snap.Held && snap.MachineID == machine && snap.SessionID == session {
			ids = append(ids, snap.ID)
		}
	}
	return ids
}

func (a channelDomainHost) FinishUnrelatedRun(id string) { a.s.finishUnrelatedChannelRun(id) }

func (a channelDomainHost) InstallRun(r *channel.Run, generation *uint64) (channels.RunActivation, []*channel.Run) {
	s := a.s
	c := &s.chans
	c.mu.Lock()
	defer c.mu.Unlock()
	s.loadChannelStateLocked(context.Background())
	if generation != nil && c.generation[r.Channel] != *generation {
		return nil, nil
	}
	folded := c.st.Runs.Add(r, c.answering)
	activation := &channelRunActivation{s: s, channelID: r.Channel}
	for _, old := range folded {
		if p := c.live[old.ID]; p != nil {
			if activation.previous == nil {
				activation.previous = map[string]*chanLive{}
			}
			activation.previous[old.ID] = p
			delete(c.live, old.ID)
		}
	}
	s.saveChannelStateLocked()
	return activation, folded
}

type channelRunActivation struct {
	s         *Service
	channelID string
	previous  map[string]*chanLive
	sink      channelSink
}

func (a *channelRunActivation) Connect(ctx context.Context) {
	a.sink, _ = a.s.sinkFor(ctx, a.channelID)
}

func (a *channelRunActivation) Folded(ctx context.Context, old *channel.Run) {
	progress := a.previous[old.ID]
	if progress != nil {
		progress.mu.Lock()
		if progress.finished {
			progress.mu.Unlock()
			return // its answer reached the sink before this activation
		}
		progress.finished = true
		close(progress.done)
		progress.mu.Unlock()
	}
	if sink, ok := a.sink.(channelProgress); ok {
		sink.folded(ctx, old, progress)
	}
}

func (a *channelRunActivation) Typing(ctx context.Context) {
	if sink, ok := a.sink.(channelTyping); ok {
		sink.typing(ctx, true)
	}
}

func (a channelDomainHost) TrackRun(r *channel.Run) {
	a.s.noteChannelConversation(r.Channel, r.MachineID, r.SessionID)
	a.s.channelsChanged()
}

func (a channelDomainHost) WatchRun(r *channel.Run) { a.s.watchChannelRun(r) }

func (s *Service) channelRunByID(id string) (*channel.Run, *chanLive) {
	c := &s.chans
	c.mu.Lock()
	defer c.mu.Unlock()
	if r := c.st.Runs.Find(id); r != nil {
		return r, c.live[id]
	}
	return nil, nil
}

// sweepChannelRuns makes sure every run has its watcher (one lost to a restart).
func (s *Service) sweepChannelRuns() { s.chans.domain.ResumeRuns() }

func (a channelDomainHost) UnwatchedRuns() []*channel.Run {
	s := a.s
	c := &s.chans
	c.mu.Lock()
	defer c.mu.Unlock()
	s.loadChannelStateLocked(context.Background())
	var lost []*channel.Run
	for _, r := range c.st.Runs {
		if c.live[r.ID] == nil {
			lost = append(lost, r)
		}
	}
	return lost
}

func (a channelDomainHost) RunSinkReady(ctx context.Context, id string) bool {
	return a.s.sinkReady(ctx, id)
}

// sinkReady: channel id can be answered now (the Feishu bot is connected and paired; a plugin's is there).
func (s *Service) sinkReady(ctx context.Context, id string) bool {
	if id == channel.Feishu {
		return false
	}
	_, ok := s.pluginChannel(ctx, id)
	return ok
}

// forgetChannelTurns drops what channel id waits on (unbound).
func (s *Service) forgetChannelTurns(id string) error {
	c := &s.chans
	c.mu.Lock()
	s.loadChannelStateLocked(context.Background())
	if !c.stLoaded {
		c.mu.Unlock()
		return channels.ErrUnread
	}
	if c.generation == nil {
		c.generation = map[string]uint64{}
	}
	c.generation[id]++
	c.askHistory.Forget(id)
	c.list = nil
	c.st.Runs.RemoveChannel(id)
	c.st.Asks = slices.DeleteFunc(c.st.Asks, func(a *channel.Ask) bool { return a.Channel == id })
	err := s.saveChannelStateLocked()
	c.mu.Unlock()
	s.channelsChanged()
	return err
}

// channelWaiting is how many answers and questions channel id waits on.
func (s *Service) channelWaiting(id string) channel.Waiting {
	c := &s.chans
	c.mu.Lock()
	defer c.mu.Unlock()
	s.loadChannelStateLocked(context.Background())
	return c.st.Runs.Waiting(id, c.st.Asks)
}
