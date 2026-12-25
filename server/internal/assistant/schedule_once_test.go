package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedagent"
	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// A one-off has no next time: whatever keeps it from going must not use it up, and one that may have gone must not go
// again.

// onceAgent is a manager in a synctest bubble with the Agent agent-1 on workbox, and the one-off fu_1 due for it at at.
func onceAgent(t *testing.T, status string, in time.Duration) (*Service, *fakeHub) {
	t.Helper()
	f, st := newFakeHub().withMachine(), &memStore{}
	s := New(Options{Hub: f, Store: func() Store { return st }, Logf: func(string, ...any) {}})
	s.turnPoll = time.Minute
	t.Cleanup(func() { time.Sleep(schedule.RunMaxWatch + time.Minute) }) // sleep-ok: virtual, the watch of a sent run ends
	onceAgentIs(f, status)
	setTasks(s, schedule.Task{ID: "fu_1", Title: "Tell the Agent to deploy", Prompt: "Deploy", Repeat: schedule.RepeatOnce, At: time.Now().Add(in),
		Enabled: true, AgentTarget: &assistantwire.AgentTarget{Mode: assistantwire.TargetModeReuseAgent, MachineID: "workbox", SessionID: "agent-1",
			IfBusy: assistantwire.AgentBusySkip}})
	return s, f
}

func onceAgentIs(f *fakeHub, status string) {
	state := proto.StateIdle
	if status == proto.StatusWorking {
		state = proto.StateWorking
	}
	f.setSessions("workbox", proto.Session{MachineID: "workbox", SessionID: "agent-1", Title: "Ops Bot", Agent: "agy", Cwd: "/repo/ops",
		Status: status, State: state})
}

func runDueAfter(t *testing.T, s *Service, waits ...time.Duration) {
	t.Helper()
	for _, d := range waits {
		time.Sleep(d) // sleep-ok: virtual
		s.sched.RunDue(t.Context(), time.Now())
		s.sched.WaitForDueRuns()
		synctest.Wait()
	}
}

// sendsTo counts the session.send calls for session, those the node refused included.
func (f *fakeHub) sendsTo(session string) (n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		var p struct {
			SessionID string `json:"session_id"`
		}
		if c.Method == DeviceSessionSend && json.Unmarshal(c.Params, &p) == nil && p.SessionID == session {
			n++
		}
	}
	return n
}

func TestAOneOffForABusyAgentWaitsBehindItsTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := onceAgent(t, proto.StatusWorking, 0)
		runDueAfter(t, s, 0)
		if n := f.sendsTo("agent-1"); n != 1 {
			t.Fatalf("sent %d times to an Agent at work, want 1: its node keeps it for the turn's end", n)
		}
	})
}

// "Run now" on a one-off set for tomorrow: when the run goes, or may have gone, the one-off is done with; when it does
// not go, tomorrow's still does. It was gone in either case, and the owner saw only that the run now had failed.
func TestRunNowEndsAOneOffOnlyWhenItWent(t *testing.T) {
	for name, tc := range map[string]struct {
		status string
		fail   error
		code   int
		stays  bool
	}{
		"its Agent is busy":       {proto.StatusWorking, nil, http.StatusConflict, true},
		"refused before it went":  {proto.StatusDone, &rpc.Error{Message: "no", Data: json.RawMessage(`{"delivered":"none"}`)}, http.StatusBadGateway, true},
		"it goes":                 {proto.StatusDone, nil, http.StatusOK, false},
		"typed and not confirmed": {proto.StatusDone, &rpc.Error{Message: "in the box", Data: json.RawMessage(`{"delivered":"unknown"}`)}, http.StatusBadGateway, false},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, f := onceAgent(t, tc.status, 24*time.Hour)
				f.failSend = tc.fail
				if r := request(s, "POST", "/api/v1/assistant/tasks/fu_1/run", "{}"); r.Code != tc.code {
					t.Fatalf("run now: %d %s, want %d", r.Code, r.Body.String(), tc.code)
				}
				if task, _ := taskByID(s, "fu_1"); task.Enabled != tc.stays {
					t.Fatalf("tomorrow's one-off is on: %v, want %v", task.Enabled, tc.stays)
				}
				if told := f.pushed(); len(told) != 0 {
					t.Fatalf("the app answered the owner, who was told by a push too: %+v", told)
				}
				before := f.sendsTo("agent-1")
				f.failSend = nil
				onceAgentIs(f, proto.StatusDone)
				runDueAfter(t, s, 24*time.Hour+time.Second)
				if went := f.sendsTo("agent-1") > before; went != tc.stays {
					t.Fatalf("it went tomorrow: %v, want %v", went, tc.stays)
				}
			})
		})
	}
}

// A send or a start whose outcome is not known is not tried again under another ID: it may have gone in.
func TestAScheduledSendThatMayHaveGoneIsNotRepeated(t *testing.T) {
	retry := []time.Duration{0, schedule.RunRetryDelay + time.Second}
	for name, lost := range map[string]error{
		"typed, not confirmed":          &rpc.Error{Message: "the prompt is still in the input box", Data: json.RawMessage(`{"delivered":"unknown"}`)},
		"its time ran out":              &rpc.Error{Code: devicewire.CodeDeadline, Message: "context deadline exceeded"},
		"Codex lost the reply":          &rpc.Error{Code: assistantwire.CodeDeliveryUnknown, Message: "RPC session.send failed (delivery_unknown)"},
		"older node, its runtime ended": &rpc.Error{Message: "codex: rpc: connection closed"},
		"older node, no answer in time": &rpc.Error{Message: "codex: context deadline exceeded"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, f := onceAgent(t, proto.StatusDone, 0)
				f.failSend = lost
				runDueAfter(t, s, retry...)
				if n := f.sendsTo("agent-1"); n != 1 {
					t.Fatalf("sent %d times, want 1", n)
				}
			})
			synctest.Test(t, func(t *testing.T) {
				s, f := onceAgent(t, proto.StatusDone, 0)
				f.failStart = lost
				task, _ := taskByID(s, "fu_1")
				task.AgentTarget = &assistantwire.AgentTarget{Mode: assistantwire.TargetModeNewAgent, MachineID: "workbox", Cwd: "/repo", Launcher: "claude"}
				setTasks(s, task)
				runDueAfter(t, s, retry...)
				if len(f.starts) != 1 {
					t.Fatalf("started %d Agents, want 1", len(f.starts))
				}
			})
		})
	}
	t.Run("refused before it went is tried once more", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s, f := onceAgent(t, proto.StatusDone, 0)
			f.failSend = &rpc.Error{Message: "no", Data: json.RawMessage(`{"delivered":"none"}`)}
			runDueAfter(t, s, retry...)
			if n := f.sendsTo("agent-1"); n != 2 {
				t.Fatalf("tried %d times, want the one retry", n)
			}
		})
	})
}

// The time the owner sets while a run of the one-off is going out stands: that run uses up only the time it was for.
func TestANewTimeSetWhileAOneOffIsSentStands(t *testing.T) {
	for name, tc := range map[string]struct {
		in  time.Duration // the one-off's own time, from now
		run func(t *testing.T, s *Service)
	}{
		"due":     {0, func(t *testing.T, s *Service) { runDueAfter(t, s, 0) }},
		"run now": {24 * time.Hour, func(_ *testing.T, s *Service) { request(s, "POST", "/api/v1/assistant/tasks/fu_1/run", "{}") }},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, f := onceAgent(t, proto.StatusDone, tc.in)
				later := time.Now().Add(48 * time.Hour).UTC().Truncate(time.Second)
				f.beforeSend = func() {
					time.Sleep(30 * time.Second) // sleep-ok: virtual
					if r := request(s, "PUT", "/api/v1/assistant/tasks/fu_1", fmt.Sprintf(`{"at":%q,"enabled":true}`, later.Format(time.RFC3339))); r.Code != http.StatusOK {
						t.Errorf("the owner's edit: %d %s", r.Code, r.Body.String())
					}
				}
				tc.run(t, s)
				if task, _ := taskByID(s, "fu_1"); !task.Enabled || !task.At.Equal(later) {
					t.Fatalf("once the message had gone: enabled %v at %s, want on at %s", task.Enabled, task.At, later)
				}
				runDueAfter(t, s, 48*time.Hour+time.Second)
				if n := f.sendsTo("agent-1"); n != 2 {
					t.Fatalf("sent %d times, want the first and the one at the owner's new time", n)
				}
				if task, _ := taskByID(s, "fu_1"); task.Enabled {
					t.Fatal("the one-off is still on after its new time")
				}
			})
		})
	}
}

// Only a new time counts. The app sends a one-off's time back in milliseconds with whatever else it changes, and a tool's
// "in 24h" left nanoseconds on it; a one-off renamed while it is sent does not go a second time.
func TestAOneOffRenamedWhileItIsSentGoesOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := onceAgent(t, proto.StatusDone, 24*time.Hour+123456789*time.Nanosecond)
		f.beforeSend = func() {
			time.Sleep(5 * time.Second) // sleep-ok: virtual
			task, _ := taskByID(s, "fu_1")
			if r := request(s, "PUT", "/api/v1/assistant/tasks/fu_1", fmt.Sprintf(`{"title":"Deploy, please","at":%q,"enabled":true}`,
				task.At.UTC().Format("2006-01-02T15:04:05.000Z"))); r.Code != http.StatusOK {
				t.Errorf("rename: %d %s", r.Code, r.Body.String())
			}
		}
		request(s, "POST", "/api/v1/assistant/tasks/fu_1/run", "{}")
		runDueAfter(t, s, 24*time.Hour+time.Second)
		if n := f.sendsTo("agent-1"); n != 1 {
			t.Fatalf("sent %d times, want once", n)
		}
	})
}

// The conversation of a one-off sets it again itself (schedule_followup under the same title) while a run of it goes out:
// the time it was told stands.
func TestAOneOffSetAgainByItsConversationWhileItIsSentStands(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, st := newFakeHub().withMachine(), &memStore{}
		s := New(Options{Hub: f, Store: func() Store { return st }, Logf: func(string, ...any) {}})
		s.turnPoll = time.Minute
		t.Cleanup(func() { time.Sleep(schedule.RunMaxWatch + time.Minute) }) // sleep-ok: virtual, every watch ends
		f.known["conv1"] = true
		f.setSessions("server", proto.Session{SessionID: "conv1", MachineID: "server", Assistant: true, Status: proto.StatusIdle, State: proto.StateIdle, Cwd: "/home/me/.persona/assistant"})
		setTasks(s, schedule.Task{ID: "fu_1", Title: "Look at the release", Prompt: "Look at the release", Repeat: schedule.RepeatOnce, At: time.Now(),
			Enabled: true, MachineID: "server", SessionID: "conv1"})
		runDueAfter(t, s, 0) // from here on the conversation is known as its own
		again := func(in time.Duration) {
			t.Helper()
			if out, err := s.sched.ToolScheduleFollowup(t.Context(), "server", "conv1", json.RawMessage(fmt.Sprintf(`{"title":"Look at the release","prompt":"Look at the release","at":%q}`,
				time.Now().Add(in).UTC().Format(time.RFC3339)))); err != nil {
				t.Errorf("set again: %s %v", out, err)
			}
		}
		again(time.Hour)
		f.beforeAssistantSend = func() {
			time.Sleep(5 * time.Second) // sleep-ok: virtual, a runtime slow to answer
			again(2 * time.Hour)
		}
		runDueAfter(t, s, time.Hour+time.Second)
		if task, _ := taskByID(s, "fu_1"); !task.Enabled {
			t.Fatal("the time its conversation set was used up by the run before it")
		}
		before := f.sent()
		if runDueAfter(t, s, 2*time.Hour+time.Second); f.sent()-before != 1 {
			t.Fatalf("%d sends at the time it set, want one", f.sent()-before)
		}
	})
}

// The one-off's own time comes while a Run now of it is going out. It waits for what becomes of that one: refused, the
// one-off goes; gone, it is done.
func TestAOneOffDueWhileRunNowIsSentWaitsForIt(t *testing.T) {
	for name, tc := range map[string]struct {
		refusal error
		sends   int
	}{
		"refused": {&rpc.Error{Message: "no", Data: json.RawMessage(`{"delivered":"none"}`)}, 2},
		"gone":    {nil, 1},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, f := onceAgent(t, proto.StatusDone, 10*time.Second)
				f.failSend = tc.refusal
				f.beforeSend = func() {
					time.Sleep(20 * time.Second)                // sleep-ok: virtual
					beforeSend(f, func() { failSends(f, nil) }) // the one-off's own goes at the moment this one is refused
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				go s.sched.ScheduleLoop(ctx)
				request(s, "POST", "/api/v1/assistant/tasks/fu_1/run", "{}")
				time.Sleep(time.Hour) // sleep-ok: virtual
				synctest.Wait()
				if n := f.sendsTo("agent-1"); n != tc.sends {
					t.Fatalf("sent %d times, want %d", n, tc.sends)
				}
				if task, _ := taskByID(s, "fu_1"); task.Enabled {
					t.Fatal("the one-off is still on")
				}
			})
		})
	}
}

// A one-off that waited behind its Agent's turn and was never read is told as failed, by the next manager too: its Agent
// was stopped, or its queue emptied. One whose conversation shows the message, cannot be read, or took it at once and has
// moved on far since, is not.
func TestAQueuedOneOffNobodyReadIsTold(t *testing.T) {
	for name, tc := range map[string]struct {
		atOnce  bool // the Agent was idle and took it, then went on for long
		restart bool
		read    bool          // the message is in the conversation, behind five later ones
		away    time.Duration // how long the conversation cannot be read
		tells   int
	}{
		"its Agent was stopped before it read it": {tells: 1},
		"and the manager restarted meanwhile":     {restart: true, tells: 1},
		"read long ago":                           {read: true},
		"its computer is away for the night":      {away: 8 * time.Hour, tells: 1},
		"its computer does not come back":         {away: 100 * time.Hour},
		"taken at once":                           {atOnce: true, restart: true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				st, start := &memStore{}, time.Now()
				agent := func(status string) proto.Session {
					return proto.Session{MachineID: "workbox", SessionID: "agent-1", Title: "Ops Bot", Agent: "agy", Cwd: "/repo/ops", Status: status, State: proto.StateWorking}
				}
				var s *Service
				manager := func(row proto.Session) *fakeHub {
					f := newFakeHub().withMachine()
					s = New(Options{Hub: f, Store: func() Store { return st }, Logf: func(string, ...any) {}})
					s.turnPoll = time.Minute
					f.setSessions("workbox", row)
					f.answerNode(DeviceSessionSend, func(string, json.RawMessage) (any, error) {
						return map[string]any{"ok": true, "queued": !tc.atOnce}, nil
					})
					f.answerNode(DeviceSessionItems, func(_ string, raw json.RawMessage) (any, error) {
						var p struct{ Turns int }
						_ = json.Unmarshal(raw, &p)
						if time.Since(start) < tc.away {
							return nil, errors.New("the computer is away")
						}
						_, runs := scheduleState(s)
						var items []proto.Item
						if tc.read && p.Turns > 5 {
							items = append(items, proto.Item{ID: "u1", Seq: 1, Role: "user", Kind: proto.KindText, Text: "Deploy", ClientMsgID: prompts.ScheduleDeliveryID(runs[0].ID)})
						}
						return map[string]any{"items": append(items, proto.Item{ID: "a9", Seq: 9, Role: "assistant", Kind: proto.KindText, Text: "Another answer"})}, nil
					})
					return f
				}
				hubs := []*fakeHub{manager(agent(proto.StatusWorking))}
				setTasks(s, schedule.Task{ID: "fu_1", Title: "Tell the Agent to deploy", Prompt: "Deploy", Repeat: schedule.RepeatOnce, At: time.Now(),
					Enabled: true, AgentTarget: &assistantwire.AgentTarget{Mode: assistantwire.TargetModeReuseAgent, MachineID: "workbox", SessionID: "agent-1"}})
				runDueAfter(t, s, 0)
				time.Sleep(time.Hour) // sleep-ok: virtual
				if tc.restart {
					hubs = append(hubs, manager(agent(proto.StatusWorking)))
					runDueAfter(t, s, 0)
				}
				stopped := agent(proto.StatusOffline)
				stopped.State, stopped.Capabilities = proto.StateIdle, &proto.SessionCapabilities{StopCause: proto.StopUser}
				for _, f := range hubs {
					f.setSessions("workbox", stopped)
				}
				time.Sleep(schedule.RunMaxWatch + time.Hour) // sleep-ok: virtual, every watch ends
				synctest.Wait()
				_, runs := scheduleState(s)
				if len(runs) != 1 || (runs[0].Status == schedule.RunFailed && runs[0].DeliveryUnknown) != (tc.tells == 1) || runs[0].Phase != "" {
					t.Fatalf("runs %+v", runs)
				}
				if got := hubs[len(hubs)-1].pushed(); len(got) != tc.tells {
					t.Fatalf("the owner was told %d times (%+v), want %d", len(got), got, tc.tells)
				}
			})
		})
	}
}

// Run now is answered in the app. When the manager stops while the message goes out, nobody is left to answer: the next
// one says what became of it, for the one-off is used up.
func TestARunNowCutOffByARestartIsTold(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := &memStore{}
		on := func() (*Service, *fakeHub) {
			f := newFakeHub().withMachine()
			s := New(Options{Hub: f, Store: func() Store { return st }, Logf: func(string, ...any) {}})
			s.turnPoll = time.Minute
			onceAgentIs(f, proto.StatusDone)
			return s, f
		}
		s, f := on()
		setTasks(s, schedule.Task{ID: "fu_1", Title: "Tell the Agent to deploy", Prompt: "Deploy", Repeat: schedule.RepeatOnce, At: time.Now().Add(24 * time.Hour),
			Enabled: true, AgentTarget: &assistantwire.AgentTarget{Mode: assistantwire.TargetModeReuseAgent, MachineID: "workbox", SessionID: "agent-1"}})
		release, done := make(chan struct{}), make(chan struct{})
		f.beforeSend = func() { <-release }
		go func() { defer close(done); request(s, "POST", "/api/v1/assistant/tasks/fu_1/run", "{}") }()
		synctest.Wait()

		next, hub := on() // the next manager, on the same database
		runDueAfter(t, next, time.Second, 24*time.Hour)
		if n, told := hub.sendsTo("agent-1"), hub.pushed(); n != 0 || len(told) != 1 {
			t.Fatalf("sent %d times and told %d times (%+v); want it not repeated, and told once", n, len(told), told)
		}
		close(release)
		<-done
		time.Sleep(schedule.RunMaxWatch + time.Minute) // sleep-ok: virtual, the watch of the first manager's run ends
	})
}

// A routine that starts anew each time keeps to one Agent as well when its computer cannot say what the last one does.
func TestAFreshRoutineStartsNoSecondAgentBesideAnUnknownOne(t *testing.T) {
	testARoutineOnAnUnlistedComputer(t, true)
}

// A routine keeps its own Agent when its computer cannot say yet what it runs: that run fails and says why, and no
// second Agent takes the first one's place.
func TestARoutineKeepsItsAgentOnAComputerThatHasNotListedYet(t *testing.T) {
	testARoutineOnAnUnlistedComputer(t, false)
}

func testARoutineOnAnUnlistedComputer(t *testing.T, fresh bool) {
	t.Helper()
	f, st := newFakeHub().withMachine(), &memStore{}
	f.setSessions("box") // connected
	s := New(Options{Hub: f, Store: func() Store { return st }, Logf: func(string, ...any) {}})
	fd := newFleetDevs()
	fd.add("server", "server")
	fd.add("box", "box").unlisted = true
	s.devs = fd
	target := &assistantwire.AgentTarget{Mode: assistantwire.TargetModeNewAgent, MachineID: "box", Cwd: "/repo", Launcher: "claude", IfBusy: assistantwire.AgentBusySkip}
	at := time.Now()
	setTasks(s, schedule.Task{ID: "patrol", Title: "Patrol", Prompt: "Look", Repeat: schedule.RepeatInterval, EveryMinutes: 30, At: at, Enabled: true,
		FreshEachRun: fresh, AgentTarget: target, RunMachineID: "box", RunSessionID: "its-agent", RunAgentSpec: schedagent.SpecFingerprint(target, "")})
	s.sched.RunDue(t.Context(), at)
	s.sched.WaitForDueRuns()
	_, runs := scheduleState(s)
	if task, _ := taskByID(s, "patrol"); task.RunSessionID != "its-agent" || len(f.starts) != 0 || len(runs) != 1 || runs[0].Status != schedule.RunFailed {
		t.Fatalf("its Agent is now %q, %d started, runs %+v; want the run failed and its Agent kept", task.RunSessionID, len(f.starts), runs)
	}
}
