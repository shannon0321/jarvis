package assistant

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/channel"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// unrelatedAnswerService has a held plugin-channel run and an ordinary main-conversation turn, with extension mirror
// transports enabled. The old held run never owns the new question or its answer.
func unrelatedAnswerService(t *testing.T) (*Service, *fakeHub, *channel.Run, *chanLive) {
	t.Helper()
	s, f := channelPushService(t, true)
	r := &channel.Run{
		ID:        "ex_held",
		Channel:   "examplechat",
		MachineID: "server",
		SessionID: "s1",
		ReplyTo:   "om_m1",
		Base:      2,
		Held:      true,
		HeldAt:    time.Now().Add(-time.Minute),
		Started:   time.Now(),
	}
	p := &chanLive{mu: newChanMutex(), checking: newChanMutex(), done: make(chan struct{})}
	s.chans.mu.Lock()
	s.loadChannelStateLocked(context.Background())
	s.chans.st.Runs = append(s.chans.st.Runs, r)
	if s.chans.live == nil {
		s.chans.live = map[string]*chanLive{}
	}
	s.chans.live[r.ID] = p
	s.chans.mu.Unlock()
	f.setSessions("server", proto.Session{SessionID: "s1", Assistant: true, Status: proto.StatusDone,
		State: proto.StateIdle, LastText: "The new answer"})
	f.setItems(
		proto.Item{ID: "u3", Seq: 3, Role: "user", Kind: proto.KindText, Text: "The new question"},
		proto.Item{ID: "a4", Seq: 4, Role: "assistant", Kind: proto.KindText, Text: "The new answer"},
	)
	return s, f, r, p
}

func endUnrelatedAnswerRun(t *testing.T, s *Service, f *fakeHub, r *channel.Run, p *chanLive, via string) {
	t.Helper()
	ctx := context.Background()
	switch via {
	case "poll":
		s.checkChannelRun(r.ID)
	case "live items":
		s.SessionItems(ctx, SessionItems{MachineID: r.MachineID, SessionID: r.SessionID, Items: []proto.Item{
			{ID: "u3", Seq: 3, Role: "user", Kind: proto.KindText, Text: "The new question"},
			{ID: "a4", Seq: 4, Role: "assistant", Kind: proto.KindText, Text: "The new answer"},
		}})
	case "owner send":
		s.endHeldChannelRuns(r.MachineID, r.SessionID)
	default:
		t.Fatalf("unknown ending path %q", via)
	}
	if run, _ := s.channelRunByID(r.ID); run != nil {
		t.Fatal("the superseded held run is still live")
	}
	select {
	case <-p.done:
	default:
		t.Fatal("the superseded held run did not finish")
	}
	if sends := f.appParams(AppChannels, ChannelsSend); len(sends) != 0 {
		t.Fatalf("the old run sent a new answer or ending message: %v", sends)
	}
}

func TestUnrelatedChannelEndKeepsNextTurnMirrors(t *testing.T) {
	for _, via := range []string{"poll", "live items", "owner send"} {
		t.Run(via, func(t *testing.T) {
			s, f, r, p := unrelatedAnswerService(t)
			endUnrelatedAnswerRun(t, s, f, r, p, via)
			// No elapsed wait: this is inside the 30-second answered window, through the real completion entry.
			s.channelTurnEnded(context.Background(), r.MachineID, r.SessionID)
			if sends := f.appParams(AppChannels, ChannelsSend); len(sends) != 2 || !strings.Contains(fmt.Sprint(sends), "The new answer") {
				t.Errorf("new turn's extension mirrors = %v, want its answer in both channels", sends)
			}
		})
	}
}

// A completion can arrive before either the item event or the polling watch ended the old wait.
func TestUnrelatedChannelEndDiscoveredAtCompletion(t *testing.T) {
	for _, tc := range []struct {
		name    string
		pending bool
	}{
		{name: "no other pending run"},
		{name: "another pending run", pending: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f, r, p := unrelatedAnswerService(t)
			if tc.pending {
				s.chans.mu.Lock()
				s.chans.st.Runs = append(s.chans.st.Runs, &channel.Run{ID: "pending", Channel: "examplechat",
					MachineID: r.MachineID, SessionID: r.SessionID, Base: r.Base, Started: time.Now(), MsgIDs: []string{"not-delivered-yet"}})
				s.chans.live["pending"] = &chanLive{mu: newChanMutex(), checking: newChanMutex(), done: make(chan struct{})}
				s.chans.mu.Unlock()
			}
			s.channelTurnEnded(context.Background(), r.MachineID, r.SessionID)
			if run, _ := s.channelRunByID(r.ID); run != nil {
				t.Fatal("completion did not end the old held run")
			}
			select {
			case <-p.done:
			default:
				t.Fatal("the old held run did not finish")
			}
			wantSends := 2
			if tc.pending {
				wantSends = 0
				if run, _ := s.channelRunByID("pending"); run == nil {
					t.Fatal("completion removed the valid pending run")
				}
			}
			if sends := f.appParams(AppChannels, ChannelsSend); len(sends) != wantSends || wantSends > 0 && !strings.Contains(fmt.Sprint(sends), "The new answer") {
				t.Errorf("extension mirrors after checking ownership = %v, want %d", sends, wantSends)
			}
		})
	}
}

func TestChannelCompletionKeepsOtherRunEndings(t *testing.T) {
	for _, ending := range []string{"answer", "pending", "quiet", "recalled", "timeout"} {
		t.Run(ending, func(t *testing.T) {
			s, f, r, _ := unrelatedAnswerService(t)
			if ending == "answer" {
				f.setItems(
					proto.Item{ID: "u3", Seq: 3, Role: "user", Kind: proto.KindText, Text: "The question", ClientMsgID: "examplechat-m1"},
					proto.Item{ID: "a4", Seq: 4, Role: "assistant", Kind: proto.KindText, Text: "The owned answer"},
				)
				s.chans.mu.Lock()
				r.MsgIDs = []string{"examplechat-m1"}
				s.chans.mu.Unlock()
			}
			s.chans.mu.Lock()
			r.Held = false
			switch ending {
			case "pending":
				r.MsgIDs = []string{"not-delivered-yet"}
			case "quiet":
				r.Held, r.HeldAt = true, time.Now().Add(-channel.HeldIdleMost-time.Minute)
			case "recalled":
				r.Recalled = true
			case "timeout":
				r.Started = time.Now().Add(-channel.RunMost - time.Minute)
			}
			s.chans.mu.Unlock()
			if ending == "quiet" {
				f.setItems()
			}
			s.channelTurnEnded(context.Background(), r.MachineID, r.SessionID)
			wantSends := 1
			if ending == "pending" || ending == "recalled" || ending == "quiet" {
				wantSends = 0
			}
			if sends := f.appParams(AppChannels, ChannelsSend); len(sends) != wantSends {
				t.Errorf("owned ending sent %v, want %d run answers/endings", sends, wantSends)
			}
			if run, _ := s.channelRunByID(r.ID); (run != nil) != (ending == "pending") {
				t.Errorf("ending %s left run %+v", ending, run)
			}
		})
	}
}

func TestUnrelatedChannelEndPreservesMirrorScope(t *testing.T) {
	for _, scope := range []string{"sync disabled", "health", "ordinary non-main conversation"} {
		t.Run(scope, func(t *testing.T) {
			s, f, r, _ := unrelatedAnswerService(t)
			switch scope {
			case "sync disabled":
				s.chans.mu.Lock()
				for _, id := range []string{"examplechat", "otherchat"} {
					s.channelPrefLocked(id).Features[channel.FeatureSync] = false
				}
				s.chans.mu.Unlock()
			case "health":
				f.setSessions("server", proto.Session{SessionID: "s1", Assistant: true, Status: proto.StatusDone,
					Cwd: "/home/example/.persona/tracks/qa-private", LastText: "The new answer"})
			case "ordinary non-main conversation":
				setSettings(t, s, func(v *Settings) { v.Main = "another-main" })
			}
			s.channelTurnEnded(context.Background(), r.MachineID, r.SessionID)
			if sends := f.appParams(AppChannels, ChannelsSend); len(sends) != 0 {
				t.Errorf("extensions mirrored outside their scope: %v", sends)
			}
		})
	}
}

func TestUnrelatedChannelEndPreservesAnsweredMarkers(t *testing.T) {
	s, f, r, p := unrelatedAnswerService(t)
	now := time.Now()
	prior := now.Add(-time.Minute)
	s.chans.mu.Lock()
	s.chans.now = func() time.Time { return now }
	s.chans.answered = map[[2]string]time.Time{
		{r.MachineID, r.SessionID}:     prior,
		{"server", "other-session"}:    now,
		{"other-machine", r.SessionID}: now,
	}
	s.chans.mu.Unlock()
	endUnrelatedAnswerRun(t, s, f, r, p, "owner send")
	s.chans.mu.Lock()
	got := s.chans.answered[[2]string{r.MachineID, r.SessionID}]
	s.chans.mu.Unlock()
	if !got.Equal(prior) {
		t.Errorf("silent end refreshed an earlier answer: got %v, want %v", got, prior)
	}
	ctx := context.Background()
	if s.channelAnswered(ctx, r.MachineID, r.SessionID) {
		t.Error("an expired answer now suppresses the new turn")
	}
	if !s.channelAnswered(ctx, "server", "other-session") || !s.channelAnswered(ctx, "other-machine", r.SessionID) {
		t.Error("ending a held run erased another conversation's real answer")
	}
	// A real answer still contributes the marker and keeps its normal completion/mirror deduplication.
	ctrl := &channel.Run{ID: "ex_ctrl", Channel: "examplechat", MachineID: "server", SessionID: "s1", ReplyTo: "om_ctrl", Started: time.Now()}
	s.chans.mu.Lock()
	s.chans.st.Runs = append(s.chans.st.Runs, ctrl)
	s.chans.live[ctrl.ID] = &chanLive{mu: newChanMutex(), checking: newChanMutex(), done: make(chan struct{})}
	s.chans.mu.Unlock()
	s.finishChannelRun(ctrl, &channel.Result{Answer: "An answer delivered to the channel"})
	if !s.channelAnswered(ctx, ctrl.MachineID, ctrl.SessionID) {
		t.Fatal("a delivered answer lost its suppression marker")
	}
	before := len(f.appParams(AppChannels, ChannelsSend))
	if before != 1 || !strings.Contains(fmt.Sprint(f.appParams(AppChannels, ChannelsSend)), "An answer delivered to the channel") {
		t.Fatal("the control answer did not reach the fake channel transport")
	}
	s.channelTurnEnded(ctx, ctrl.MachineID, ctrl.SessionID)
	if len(f.appParams(AppChannels, ChannelsSend)) != before {
		t.Fatal("a delivered answer was mirrored again")
	}
}

func TestUnrelatedChannelEndKeepsCompletionPush(t *testing.T) {
	for _, delivered := range []bool{false, true} {
		t.Run(fmt.Sprintf("delivered=%v", delivered), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, f, r, p := unrelatedAnswerService(t)
				d := newFleetDevs()
				d.add("server", "Example computer")
				s.devs = d
				ft := &fleetTest{t: t, s: s, d: d, f: f}
				t.Cleanup(func() {
					s.fleet.q.Close()
				})
				f.mu.Lock()
				f.hello.Notify = assistantwire.NotifyTimings{DoneDelayMS: 100, LongTurnMS: 60_000}
				f.mu.Unlock()
				if delivered {
					s.finishChannelRun(r, &channel.Result{Answer: "An answer delivered to the channel"})
					if sends := f.appParams(AppChannels, ChannelsSend); len(sends) != 1 || !strings.Contains(fmt.Sprint(sends), "An answer delivered to the channel") {
						t.Fatalf("the control answer was not delivered: %v", sends)
					}
				} else {
					endUnrelatedAnswerRun(t, s, f, r, p, "owner send")
				}
				synctest.Wait() // the real channelsChanged publication carries ChannelsReport to the fleet
				work := proto.Session{SessionID: "s1", Title: "Example task", Agent: "claude", Status: proto.StatusWorking, UpdatedAt: time.Now()}
				ft.event("server", "hook.event", map[string]any{"session_id": "s1", "event": "UserPromptSubmit"})
				ft.sessions("server", work)
				synctest.Wait()
				done := work
				done.Status, done.LastText = proto.StatusDone, "The new answer"
				ft.sessions("server", done)
				synctest.Wait()
				<-time.After(100 * time.Millisecond)
				synctest.Wait()
				got := ft.pushesOf(assistantwire.NotifyDone, 0, 0)
				want := 1
				if delivered {
					want = 0
				}
				if len(got) != want {
					t.Fatalf("completion pushes = %+v, want %d", got, want)
				}
				if want == 1 && (got[0].SessionID != "s1" || got[0].Body != "The new answer") {
					t.Fatalf("wrong turn's completion: %+v", got)
				}
			})
		})
	}
}
