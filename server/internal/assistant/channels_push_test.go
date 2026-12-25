package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"
	"github.com/shannon0321/jarvis/server/internal/channel"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// channelPushService has two connected extension channels and one completed main-chat or scheduled-task turn.
func channelPushService(t *testing.T, main bool) (*Service, *fakeHub) {
	t.Helper()
	f := newFakeHub().withMachine()
	f.ownModels = true // These tests use no model or HTTP transport.
	f.hello.Locale = "en"
	f.settings = &Settings{MachineID: "server", Main: "s1"}
	if !main {
		f.settings.Main = "main"
	}
	f.setSessions("server", proto.Session{SessionID: "s1", Assistant: true})
	f.setItems(proto.Item{ID: "q1", Role: "user", Kind: proto.KindText, Text: "Check status"},
		proto.Item{ID: "a1", Role: "assistant", Kind: proto.KindText, Text: "The full answer"})
	f.answerApp(AppChannels, ChannelsList, func(json.RawMessage) (any, error) {
		var views []channel.View
		for _, id := range []string{"examplechat", "otherchat"} {
			views = append(views, channel.View{ID: id, Name: id, Source: channel.SourcePlugin, Kind: channel.KindIM,
				Installed: true, Enabled: true, State: channel.StateConnected, Capabilities: channel.Capabilities{Push: true}})
		}
		return map[string]any{"channels": views}, nil
	})
	f.answerApp(AppChannels, ChannelsSend, func(json.RawMessage) (any, error) { return map[string]any{}, nil })
	s := newTestService(t, f)
	s.chans.mu.Lock()
	s.loadChannelsLocked(context.Background())
	for _, id := range []string{"examplechat", "otherchat"} {
		s.channelPrefLocked(id).Features = map[string]bool{channel.FeaturePushes: true, channel.FeatureSync: true}
	}
	s.chans.mu.Unlock()
	if !main {
		setTasks(s, schedule.Task{ID: "task1", Title: "Status report", RunMachineID: "server", RunSessionID: "s1"})
	}
	return s, f
}

func TestExtensionSyncStillRunsWithPushesDisabled(t *testing.T) {
	s, f := channelPushService(t, true)
	s.chans.mu.Lock()
	s.channelPrefLocked("examplechat").Features[channel.FeaturePushes] = false
	s.chans.mu.Unlock()
	s.extensionMirror(context.Background(), "server", "s1")
	got := f.appParams(AppChannels, ChannelsSend)
	if len(got) != 2 {
		t.Fatalf("sync must still work with pushes disabled: %v", got)
	}
}

// Main links to an Agent's reply by the page's path. In a chat app that is no address, so the hub's goes in front there.
func TestAMirroredAnswerLinksWithTheHubsAddress(t *testing.T) {
	s, f := channelPushService(t, true)
	f.hello.PublicURL = "https://hub.example.com"
	f.setItems(proto.Item{ID: "q1", Role: "user", Kind: proto.KindText, Text: "Which design?"},
		proto.Item{ID: "a1", Role: "assistant", Kind: proto.KindText, Text: "Option B.\n\n[The design](/s/box/agent-1?at=m%230)"})
	s.extensionMirror(context.Background(), "server", "s1")
	sent := f.appParams(AppChannels, ChannelsSend)
	if len(sent) != 2 {
		t.Fatalf("the answer reached %d of 2 channels", len(sent))
	}
	for _, params := range sent {
		if got := string(mustJSON(params)); !strings.Contains(got, "[The design](https://hub.example.com/s/box/agent-1?at=m%230)") {
			t.Errorf("a channel got a link that leads nowhere: %s", got)
		}
	}
}
