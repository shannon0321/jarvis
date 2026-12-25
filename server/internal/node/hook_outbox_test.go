package node

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// awayManager is a manager whose transport to node n a test takes away and gives back, within a synctest bubble: what
// a caller waits for it shows on the bubble's clock.
type awayManager struct {
	t    *testing.T
	n    *Node
	home string
	peer *rpc.Peer
	conn net.Conn // its end of the transport in use
	mu   sync.Mutex
	got  []string // the events it got, in order: the name, and what tells one from another
}

func newAwayManager(t *testing.T) *awayManager {
	t.Helper()
	n, home := testNode(t)
	n.panes, n.resumeWindow = map[string]string{}, resumeWindow
	m, c := net.Pipe()
	a := &awayManager{t: t, n: n, home: home, conn: m, peer: rpc.New("m", m)}
	a.peer.OnRequest = func(context.Context, string, json.RawMessage) (any, error) { return map[string]any{}, nil }
	a.peer.OnEvent = func(event string, params json.RawMessage) {
		var p struct {
			SessionID string `json:"session_id"`
			Event     string `json:"event"`
			Text      string `json:"text"`
		}
		_ = json.Unmarshal(params, &p)
		a.mu.Lock()
		a.got = append(a.got, event+" "+p.SessionID+p.Event+p.Text)
		a.mu.Unlock()
	}
	n.peer = rpc.New("n", c)
	for _, p := range []*rpc.Peer{a.peer, n.peer} {
		p.EnableLanes(nodeproto.ControlLane, nodeproto.BulkLane)
		p.EnableResume(resumeWindow)
	}
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan struct{}, 2)
	go func() { _ = n.peer.Serve(ctx, c); served <- struct{}{} }()
	go func() { _ = a.peer.Serve(ctx, m); served <- struct{}{} }()
	t.Cleanup(func() {
		cancel()
		a.peer.Close(rpc.ErrClosed)
		n.peer.Close(rpc.ErrClosed)
		_ = a.conn.Close()
		<-served
		<-served
	})
	if err := a.peer.UpgradeLanes(ctx); err != nil {
		t.Fatal(err)
	}
	synctest.Wait() // framed on both sides: only then does a lost transport not end the connection
	n.state.SetPersistence(n.persistState)
	return a
}

// leave takes the transport away; the node knows when it returns.
func (a *awayManager) leave() {
	a.t.Helper()
	_ = a.conn.Close()
	synctest.Wait()
	if !a.n.peer.Lost() {
		a.t.Fatal("the node does not know that the transport is lost")
	}
}

// comeBack resumes the connection on a new transport.
func (a *awayManager) comeBack() {
	a.t.Helper()
	synctest.Wait() // a manager resumes what it knows to be lost
	m, c := net.Pipe()
	a.conn = m
	go func() {
		first, rest, err := readFirstLine(c)
		if req, ok := rpc.ParseResume(first); err == nil && ok {
			err = a.n.peer.AcceptResume(req, rest, c)
		}
		if err != nil {
			a.t.Errorf("resume: %v", err)
		}
	}()
	if err := a.peer.Resume(a.t.Context(), m, m); err != nil {
		a.t.Fatal(err)
	}
	synctest.Wait()
}

func (a *awayManager) events() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.got)
}

// atOnce runs do and fails when it took any of the bubble's time.
func (a *awayManager) atOnce(what string, do func()) {
	a.t.Helper()
	start := time.Now()
	do()
	if d := time.Since(start); d != 0 {
		a.t.Errorf("%s waited %s for a manager that is away", what, d)
	}
}

const (
	hookedAgent = "11111111-2222-4333-8444-555555555555"
	besideAgent = "99999999-2222-4333-8444-555555555555"
)

// An agent waits on each of its hooks, so none of them may wait for a manager that is away: not for its own event, not
// for the rules it asks the manager for, and not behind the state of another agent, which is written under a lock that
// every hook takes. One transport that broke made every agent on the computer stand still until the manager was back.
func TestNoHookWaitsForAManagerThatIsAway(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newAwayManager(t)
		m.n.managerHooks.Store(true)
		hook := func(event string) {
			in, _ := json.Marshal(map[string]any{"hook_event_name": event, "tool_name": "Bash", "session_id": hookedAgent, "cwd": m.home})
			if _, err := m.n.handleHook(t.Context(), sockRequest{Kind: "hook", Input: in, Pane: "w1:p1"}); err != nil {
				t.Error(err)
			}
		}
		hook("PreToolUse")
		m.leave()
		m.atOnce("another agent's state", func() { m.n.state.Put(besideAgent, sessions.Record{Cwd: m.home}) })
		m.atOnce("a hook", func() { hook("PostToolUse") })
		m.atOnce("the hook after it", func() { hook("Stop") })
		m.atOnce("a hook's rules", func() { m.n.hookRules(t.Context(), hookwire.Invocation{}) })
		m.atOnce("what a hook's rule sends", func() { m.n.emitHooks(t.Context(), hookwire.Invocation{}, nil) })
		m.atOnce("a conversation's text", func() { m.n.emitDelta(hookedAgent, "a word") })
		m.atOnce("the end of its text", func() { m.n.emitDelta(hookedAgent, "") })
		m.atOnce("the end of its status line", func() { m.n.pushLive(hookedAgent, nil) })
		before := len(m.events())
		time.Sleep(30 * time.Second)
		m.comeBack()
		// All of it, in the order it was told, but for the word: what comes after it is the whole text again.
		want := []string{"state.put " + besideAgent, "hook.event " + hookedAgent + "PostToolUse", "hook.event " + hookedAgent + "Stop",
			hookwire.MethodEmit + " ", "session.delta " + hookedAgent, "session.live " + hookedAgent}
		got := m.events()[before:]
		if slices.Sort(got); !slices.Equal(got, slices.Sorted(slices.Values(want))) {
			t.Fatalf("once it was back the manager got\n%q\nwant\n%q", got, want)
		}
	})
}

// What the transport breaks under is waited for no longer than tellWait, and the events before and after it keep their
// order.
func TestWhatTheNodeTellsKeepsItsOrderAcrossALostTransport(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newAwayManager(t)
		tell := func(event string) {
			start := time.Now()
			if m.n.tell(&m.n.out, event, map[string]any{}, nil); time.Since(start) > tellWait {
				t.Errorf("%s waited %s", event, time.Since(start))
			}
		}
		tell("one")
		_ = m.conn.Close() // and nobody knows yet
		tell("two")
		tell("three")
		m.comeBack()
		tell("four")
		synctest.Wait()
		if got, want := m.events(), []string{"one ", "two ", "three ", "four "}; !slices.Equal(got, want) {
			t.Fatalf("the manager got %q, want %q", got, want)
		}
	})
}

// A runner's connection has one reader, which takes what the runner says: its sessions' text, items and turns. Its
// calls, and its answers to the node's, come behind that, and with them the turns of every session it runs.
func TestARunnerIsHeardWhileTheManagerIsAway(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newAwayManager(t)
		m.n.streamText.Store(true)
		rh := NewRuntimeHost("fixture", filepath.Join(m.home, "runtime.sock"))
		rh.attach(m.n)
		host, side := net.Pipe()
		served := make(chan struct{}, 2)
		ctx, cancel := context.WithCancel(t.Context())
		go func() { rh.serve(ctx, host); served <- struct{}{} }()
		runner := rpc.New("r", side)
		runner.OnRequest = func(context.Context, string, json.RawMessage) (any, error) { return map[string]any{}, nil }
		go func() { _ = runner.Serve(ctx, side); served <- struct{}{} }()
		defer func() { cancel(); _ = side.Close(); <-served; <-served }()
		hello := func() {
			if err := runner.Call(ctx, "runtime.hello", map[string]any{"runtime": "toy", "agent": "toy", "instance": "toy-1"}, nil); err != nil {
				t.Error(err)
			}
		}
		say := func(event string, params any) {
			if err := runner.Notify(event, params); err != nil {
				t.Error(err)
			}
		}
		rows := func(status string) map[string]any {
			return map[string]any{"sessions": []proto.Session{{SessionID: "s1", Status: status, Agent: "toy"}}}
		}
		hello()
		say("runtime.sessions", rows(proto.StatusWorking))
		m.n.echoes.expect(echoRecord{SessionID: "s1", ClientMsgID: "c1", Text: "a message", SentAt: time.Now(), In: echoInRuntime})
		time.Sleep(time.Minute)
		before := len(m.events())
		m.leave()
		m.atOnce("a runner", func() {
			say("session.delta", proto.SessionTextDelta{SessionID: "s1", Text: "a word"})
			say("session.items", map[string]any{"session_id": "s1", "items": []proto.Item{
				{Seq: 1, ID: "line#0", Role: "user", Kind: proto.KindText, Text: "a message", TS: time.Now()},
			}})
			say("usage.report", map[string]any{"session_id": "s1", "request_id": "r1", "ts": time.Now(), "model": "m", "input": 1, "output": 1})
			synctest.Wait()
			go m.n.flushRuntimeUsage() // the meter's, every minute
			synctest.Wait()
			say("usage.report", map[string]any{"session_id": "s1", "request_id": "r2", "ts": time.Now(), "model": "m", "input": 1, "output": 1})
			say(proto.EventTurnEnded, proto.TurnBoundary{SessionID: "s1"})
			say("runtime.sessions", rows(proto.StatusIdle))
			hello()
		})
		time.Sleep(30 * time.Second)
		m.comeBack()
		time.Sleep(time.Minute)
		got := m.events()[before:]
		if said := []string{"session.items s1", proto.EventTurnEnded + " s1"}; !slices.Equal(slices.DeleteFunc(slices.Clone(got), func(e string) bool { return !slices.Contains(said, e) }), said) {
			t.Errorf("once it was back the manager got %q, want %q in this order", got, said)
		}
		if !slices.Contains(got, "session.echo s1"+"a message") {
			t.Errorf("once it was back the manager got %q, not which line the message sent before is", got)
		}
	})
}

// A runtime's outbox goes on from one connection of the manager to the next, and its sender may still be on the last
// one's events: each goes to the manager it was told to.
func TestWhatIsToldToTheNextManagerNeverGoesToTheLast(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		last, next := newAwayManager(t), newAwayManager(t)
		var o outbox
		last.leave()
		last.n.tell(&o, "to the last", map[string]any{}, nil)
		told := make(chan struct{})
		go func() { next.n.tell(&o, "to the next", map[string]any{}, nil); close(told) }()
		synctest.Wait()
		last.n.peer.Close(errReplaced) // the resident node does, for the next connection (attach.go)
		<-told
		synctest.Wait()
		if got := next.events(); !slices.Equal(got, []string{"to the next "}) {
			t.Fatalf("the next manager got %q", got)
		}
	})
}

// A launcher switch may end while the manager is away, on a connection the manager never takes back. What it wrote is
// the next connection's to send: it was the switch's when it was written, whatever is over by the time the connection is.
func TestASwitchThatEndedWhileTheManagerWasAwayKeepsItsRecord(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		last := newAwayManager(t)
		next, _ := testNode(t)
		share := last.n.switches()
		next.share.Store(share)
		if !share.begin(hookedAgent, proto.Session{SessionID: hookedAgent}) {
			t.Fatal("no switch began")
		}
		last.leave()
		last.atOnce("the switch's record", func() { last.n.state.Put(hookedAgent, sessions.Record{Launcher: "new"}) })
		last.n.state.Put(besideAgent, sessions.Record{Launcher: "none of its business"})
		share.end(hookedAgent)
		time.Sleep(resumeWindow + time.Second)
		if err := last.n.peer.Err(); err == nil {
			t.Fatal("the connection outlived its window")
		}
		last.n.out.wait(time.Second)
		share.leave(last.n)
		share.receive(next)
		if v, ok := next.state.Get(hookedAgent); !ok || v.Launcher != "new" {
			t.Fatalf("the next connection has %+v (%v) of the switch", v, ok)
		}
		if _, ok := next.state.Get(besideAgent); ok {
			t.Fatal("a record that is no switch's went with it")
		}
	})
}

// A hook event the connection never wrote is the spool's.
func TestAnEventThatWasNeverWrittenSaysWhy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newAwayManager(t)
		m.leave()
		var why error
		e := m.n.tell(&m.n.out, "never", map[string]any{}, func(err error) { why = err })
		<-e.done
		if !errors.Is(why, rpc.ErrNotSent) {
			t.Fatalf("not written for %v, want %v", why, rpc.ErrNotSent)
		}
		m.atOnce("an event after the connection ended", func() {
			m.n.tell(&m.n.out, "late", map[string]any{}, func(err error) { why = err })
		})
	})
}
