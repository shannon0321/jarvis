package assistant

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/bus"
	"github.com/shannon0321/jarvis/server/internal/channel"
)

// A run whose machine left the configuration ends like any other: the owner is told why, and the run is gone.
func TestChannelRunOnAMachineGoneIsAnswered(t *testing.T) {
	f := newFakeHub().withMachine()
	f.devices = []Device{{ID: "server", Name: "server", Online: true, Reachable: true}} // "box" is not configured any more
	f.devicesFull = true
	f.answerApp(AppChannels, ChannelsList, func(json.RawMessage) (any, error) {
		return map[string]any{"channels": []channel.View{{ID: "examplechat", Name: "Example Chat", Kind: channel.KindIM,
			Source: channel.SourcePlugin, Installed: true, Enabled: true, State: channel.StateConnected}}}, nil
	})
	var sent []map[string]any
	f.answerApp(AppChannels, ChannelsSend, func(p json.RawMessage) (any, error) {
		var m map[string]any
		_ = json.Unmarshal(p, &m)
		sent = append(sent, m)
		return map[string]any{}, nil
	})
	s := newTestService(t, f)
	r := goneRun(t, s)

	s.watchChannelRun(r)

	if len(sent) != 1 {
		t.Fatalf("sent %v", sent)
	}
	if text, _ := sent[0]["text"].(string); !strings.Contains(text, "不在 Persona 里") {
		t.Fatalf("text %q", text)
	}
	if run, _ := s.channelRunByID(r.ID); run != nil {
		t.Fatal("the run is still waiting")
	}
}

// goneRun is a plugin channel run on machine "box", waiting in the channels' state.
func goneRun(t *testing.T, s *Service) *channel.Run {
	t.Helper()
	r := &channel.Run{ID: "ex_om_m1", Channel: "examplechat", MachineID: "box", SessionID: "a1", ReplyTo: "om_m1", Label: "Claude",
		Started: time.Now()}
	s.chans.mu.Lock()
	s.loadChannelStateLocked(t.Context())
	s.chans.st.Runs = append(s.chans.st.Runs, r)
	s.chans.mu.Unlock()
	return r
}

// The note of a run whose machine was removed that does not get out the first time is tried again until it does.
func TestChannelRunOnAMachineGoneTriesAgain(t *testing.T) {
	old := channelGoneRetry
	channelGoneRetry = 10 * time.Millisecond
	t.Cleanup(func() { channelGoneRetry = old })
	f := newFakeHub().withMachine()
	f.devices, f.devicesFull = []Device{{ID: "server", Name: "server", Online: true, Reachable: true}}, true
	f.answerApp(AppChannels, ChannelsList, func(json.RawMessage) (any, error) {
		return map[string]any{"channels": []channel.View{{ID: "examplechat", Name: "Example Chat", Kind: channel.KindIM,
			Source: channel.SourcePlugin, Installed: true, Enabled: true, State: channel.StateConnected}}}, nil
	})
	tries := 0
	f.answerApp(AppChannels, ChannelsSend, func(json.RawMessage) (any, error) {
		tries++
		if tries == 1 {
			return nil, bus.ErrOffline // the hub's connection dropped: nothing went out
		}
		return map[string]any{}, nil
	})
	s := newTestService(t, f)
	r := goneRun(t, s)
	done := make(chan struct{})
	go func() { s.watchChannelRun(r); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the run was left waiting")
	}
	if tries != 2 {
		t.Fatalf("tries %d", tries)
	}
	if run, _ := s.channelRunByID(r.ID); run != nil {
		t.Fatal("the run is still waiting")
	}
}

// The computer of a chat's Agent has said nothing since the manager started, away or connected: its conversation is not
// gone, so the run waits, and the person in the chat is told once the time a run gets is over.
func TestChannelRunOnAComputerThatNeverListsEnds(t *testing.T) {
	for name, away := range map[string]bool{"away": true, "connected": false} {
		t.Run(name, func(t *testing.T) {
			f := newFakeHub().withMachine()
			f.devices = []Device{{ID: "server", Name: "server", Online: true, Reachable: true}, {ID: "box", Name: "box", Online: !away, Reachable: !away}}
			f.answerApp(AppChannels, ChannelsList, func(json.RawMessage) (any, error) {
				return map[string]any{"channels": []channel.View{{ID: "examplechat", Name: "Example Chat", Kind: channel.KindIM,
					Source: channel.SourcePlugin, Installed: true, Enabled: true, State: channel.StateConnected}}}, nil
			})
			sent := 0
			f.answerApp(AppChannels, ChannelsSend, func(json.RawMessage) (any, error) { sent++; return map[string]any{}, nil })
			s := newTestService(t, f)
			fd := newFleetDevs()
			fd.add("server", "server")
			box := fd.add("box", "box")
			box.away, box.unlisted = away, true
			s.devs = fd
			r := goneRun(t, s)
			now := r.Started
			s.chans.now = func() time.Time { return now }
			s.chans.mu.Lock()
			s.chans.live = map[string]*chanLive{r.ID: {mu: newChanMutex(), checking: newChanMutex(), done: make(chan struct{})}}
			s.chans.mu.Unlock()
			for _, at := range []struct {
				after time.Duration
				sent  int
			}{{channel.MissingAfter + time.Minute, 0}, {channel.RunMost + time.Minute, 1}} {
				now = r.Started.Add(at.after)
				s.checkChannelRun(r.ID)
				if run, _ := s.channelRunByID(r.ID); sent != at.sent || (run == nil) != (at.sent == 1) {
					t.Fatalf("+%s: the chat was told %d times, the run waits: %v; want told %d times", at.after, sent, run != nil, at.sent)
				}
			}
		})
	}
}
