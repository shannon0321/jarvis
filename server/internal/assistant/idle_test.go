package assistant

import (
	"context"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// The manager is idle unless its own work is going on: one of its conversations on a turn (or their machine not
// answering), a request of the hub's being answered, a hub event not handled, a scheduled task's message or a
// channel's answer going out. Another agent's turn on a computer is not its own work.
func TestManagerIdle(t *testing.T) {
	f := newFakeHub().withMachine()
	s := newTestService(t, f)
	b := &BusHub{}
	ext := &fakeServing{}
	ctx := context.Background()
	var resident bool
	residentNode := func(id string) bool { return id == "server" && resident }
	sessions := func(list ...proto.Session) {
		f.mu.Lock()
		f.sessions = map[string][]proto.Session{"server": list}
		f.mu.Unlock()
	}
	busy := func(want string) {
		t.Helper()
		ok, why := b.Idle(ctx, s, ext, residentNode)
		if want == "" && !ok {
			t.Fatalf("not idle: %s", why)
		}
		if want != "" && (ok || !strings.Contains(why, want)) {
			t.Fatalf("idle %v (%q), want busy with %q", ok, why, want)
		}
	}
	sessions(proto.Session{SessionID: "a1", Assistant: true}, proto.Session{SessionID: "x1", Status: proto.StatusWorking})
	busy("")

	sessions(proto.Session{SessionID: "a1", Assistant: true, Status: proto.StatusWorking})
	busy("a1 is on a turn")
	sessions(proto.Session{SessionID: "a1", Assistant: true, Starting: true})
	busy("a1 is on a turn")
	sessions(proto.Session{SessionID: "a1", Assistant: true, Compaction: &proto.Compaction{State: proto.CompactionRunning}})
	busy("a1 is on a turn")
	agent := proto.Session{SessionID: "x1", SourceKind: proto.SourceRuntime, StartedByPersona: true, Status: proto.StatusBlocked}
	sessions(agent)
	busy("x1 is still active")
	resident = true
	sessions(agent, proto.Session{SessionID: "a1", Assistant: true, Status: proto.StatusWorking})
	busy("")
	s.nodeAnswering.Add(1)
	busy("request(s) of the computers'")
	s.nodeAnswering.Add(-1)
	resident = false
	sessions(proto.Session{SessionID: "a1", Assistant: true})

	f.mu.Lock()
	f.sessionsFail["server"] = 1
	f.mu.Unlock()
	busy("does not answer")
	busy("")

	b.answering.Add(1)
	busy("request(s) of the hub's")
	b.answering.Add(-1)
	s.nodeAnswering.Add(1)
	busy("request(s) of the computers'")
	s.nodeAnswering.Add(-1)
	ext.n.Store(1)
	busy("stream(s) of the extensions'")
	ext.n.Store(0)
	b.pending.Add(2)
	busy("2 event(s)")
	b.pending.Add(-2)

	going := schedule.ScheduleRun{ID: "r1", RefID: "t1", Phase: schedule.PhaseStarting, Status: schedule.RunOK}
	s.sched.RecordRun(going)
	busy("scheduled task")
	s.sched.UpdateRun(going, schedule.RunOK, "")

	s.chans.mu.Lock()
	s.chans.answering = map[string]bool{"r1": true}
	s.chans.mu.Unlock()
	busy("channel's answer")
	s.chans.mu.Lock()
	delete(s.chans.answering, "r1")
	s.chans.mu.Unlock()
	s.work.mu.Lock()
	s.work.init()
	s.work.triaging[[2]string{"server", "x1"}] = true
	s.work.mu.Unlock()
	busy("finished turn is being looked at")
	s.work.mu.Lock()
	delete(s.work.triaging, [2]string{"server", "x1"})
	s.work.mu.Unlock()
	busy("")
	if b.Idle(ctx, s, nil, residentNode); !waitsOnPerson("interaction.create") || !waitsOnPerson("computer.elicit") || waitsOnPerson("mcp.call") {
		t.Fatal("waitsOnPerson")
	}

	// No machine for its conversations: none of them can be on a turn.
	if ok, why := newTestService(t, newFakeHub()).idle(ctx, residentNode); !ok {
		t.Fatalf("no machine: %s", why)
	}
}

type fakeServing struct{ n atomic.Int64 }

func (f *fakeServing) Serving() int64 { return f.n.Load() }

// A completed handler still holds the manager while the hub has not read the reply.
func TestManagerReloadWaitsForReplyWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &BusHub{svc: New(Options{Hub: newFakeHub()}), helloed: make(chan struct{})}
		close(b.helloed)
		input, send := io.Pipe()
		reply, output := io.Pipe()
		defer send.Close()
		defer reply.Close()
		peer := rpc.New("s", output)
		peer.TrackReplies = true
		peer.OnRequest = b.answer
		go peer.Serve(t.Context(), input)
		if _, err := io.WriteString(send, `{"id":"h1","method":"http.request","params":{"method":"GET","path":"/"}}`+"\n"); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if b.answering.Load() != 1 {
			t.Fatal("released the request before writing its reply")
		}
		if _, err := reply.Read(make([]byte, 4096)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if b.answering.Load() != 0 {
			t.Fatal("still answering after the reply was written")
		}
	})
}
