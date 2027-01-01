package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func streamingApps(r *Runtime, count int) []*companion {
	apps := make([]*companion, count)
	for i := range apps {
		s := r.newSession(Profile{Name: "codex"}, "/work")
		id := fmt.Sprintf("agent-%03d", i)
		s.row.SessionID, s.history, s.row.SourceThreadID = id, id, "thread"
		s.ready, s.watched = true, true
		s.startForegroundTurn("turn")
		s.items = []proto.Item{{Seq: 1, ID: "prompt", Role: "user", Kind: proto.KindText, Text: id}}
		s.process = &companion{r: r, primary: s, threads: map[string]*companionSession{"thread": s}}
		r.sessions[id] = s
		apps[i] = s.process
	}
	return apps
}

func streamingCompanions(t testing.TB, count int, observe rpc.EventHandler) (*rpc.Peer, []*companion) {
	r := NewRuntime(Config{Clock: clockFixture{}})
	apps := streamingApps(r, count)
	hostSide, runnerSide := net.Pipe()
	t.Cleanup(func() { hostSide.Close(); runnerSide.Close() })
	host, runner := rpc.New("host", hostSide), rpc.New("runner", runnerSide)
	r.Live(t.Context())
	r.attach(runner)
	runner.OnRequest = r.request
	host.OnEvent = observe
	go host.Serve(t.Context(), hostSide)
	go runner.Serve(t.Context(), runnerSide)
	r.mu.Lock()
	r.publishLocked()
	r.unlockAndSend()
	return host, apps
}

func (r *Runtime) progressTimer() *time.Timer {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.progress
}

func TestStreamingProgressSharesOneInventoryUntilATurnEnds(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		lists := make(chan []proto.Session, 3)
		host, apps := streamingCompanions(t, 2, func(method string, raw json.RawMessage) {
			if method == "runtime.sessions" {
				var list struct{ Sessions []proto.Session }
				if err := json.Unmarshal(raw, &list); err != nil {
					t.Error(err)
				}
				lists <- list.Sessions
			}
		})
		inventory := func() []proto.Session {
			t.Helper()
			synctest.Wait()
			if len(lists) != 1 {
				t.Fatalf("got %d inventories, want one", len(lists))
			}
			return <-lists
		}
		inventory()
		advance := func(d time.Duration) {
			<-time.After(d)
			synctest.Wait()
		}
		streamAnswer(apps[0], "first")
		var page struct{ Items []proto.Item }
		callFixture(t, t.Context(), host, "session.items", map[string]string{"session_id": "agent-000"}, &page)
		if len(page.Items) != 2 || page.Items[1].Text != "first" {
			t.Fatalf("read before inventory: %+v", page.Items)
		}
		advance(50 * time.Millisecond)
		timer := apps[0].r.progressTimer()
		streamAnswer(apps[1], "second")
		synctest.Wait()
		if timer == nil || apps[0].r.progressTimer() != timer || len(lists) != 0 {
			t.Fatalf("progress failed to share one timer (%d synchronous inventories)", len(lists))
		}
		advance(50 * time.Millisecond)
		if rows := inventory(); len(rows) != 2 || rows[0].LastText != "first" || rows[1].LastText != "second" {
			t.Fatalf("first window: %+v", rows)
		}
		streamAnswer(apps[1], "latest")
		advance(50 * time.Millisecond)
		if len(lists) != 0 {
			t.Fatal("the second stream left a redundant publication scheduled")
		}
		apps[0].event(Message{Method: "turn/completed", Params: json.RawMessage(`{"threadId":"thread","turn":{"id":"turn","status":"completed"}}`)})
		if rows := inventory(); len(rows) != 2 || rows[0].Status != proto.StatusIdle || rows[1].LastText != "latest" {
			t.Fatalf("turn completion did not publish pending progress immediately: %+v", rows)
		}
		advance(50 * time.Millisecond)
		if len(lists) != 0 {
			t.Fatal("already published progress was repeated")
		}
	})
}

func TestStalledInventoryAllowsTranscriptReadsAndKeepsSnapshotOrder(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := NewRuntime(Config{Clock: clockFixture{}})
		r.Live(t.Context())
		app := streamingApps(r, 1)[0]
		r.mu.Lock()
		r.publishLocked()
		r.unlockAndSend()

		type frame struct {
			Event  string
			Params struct {
				Sessions []proto.Session
				Items    []proto.Item
				Text     string
			}
		}
		var frames []frame
		release := make(chan struct{})
		peer := rpc.New("fixture", io.Discard)
		peer.LineFilter = func(line []byte) []byte {
			var f frame
			if err := json.Unmarshal(line, &f); err != nil {
				t.Error(err)
			}
			if len(frames) == 0 && f.Event != "runtime.sessions" {
				return line
			}
			frames = append(frames, f)
			<-release
			return line
		}
		r.attach(peer)
		streamAnswer(app, "first")
		<-time.After(100 * time.Millisecond)
		synctest.Wait()
		if len(frames) != 1 || frames[0].Event != "runtime.sessions" {
			close(release)
			t.Fatal("expected a stalled inventory")
		}
		read := func(count int) {
			t.Helper()
			if !r.mu.TryLock() {
				close(release)
				t.Fatal("stalled writer holds the transcript lock")
			}
			r.mu.Unlock()
			page, err := r.request(t.Context(), "session.items", json.RawMessage(`{"session_id":"agent-000"}`))
			if err != nil {
				close(release)
				t.Fatal(err)
			}
			items := page.(map[string]any)["items"].([]proto.Item)
			if len(items) != count || items[1].Text != "first" {
				t.Errorf("transcript during write: %+v", items)
			}
		}
		read(2)
		go app.event(Message{Method: "item/agentMessage/delta", Params: json.RawMessage(`{"threadId":"thread","turnId":"turn","itemId":"next","delta":"live"}`)})
		synctest.Wait()
		read(2)
		go app.event(Message{Method: "error", Params: json.RawMessage(`{"threadId":"thread","error":{"message":"second"}}`)})
		synctest.Wait()
		read(3)
		close(release)
		synctest.Wait()
		if len(frames) != 4 || len(frames[0].Params.Sessions) != 1 || frames[0].Params.Sessions[0].TurnError != "" ||
			frames[1].Event != "session.delta" || frames[1].Params.Text != "live" ||
			frames[2].Event != "session.items" || len(frames[2].Params.Items) != 1 || frames[2].Params.Items[0].Text != "second" ||
			frames[3].Event != "runtime.sessions" || len(frames[3].Params.Sessions) != 1 || frames[3].Params.Sessions[0].TurnError != "second" {
			t.Fatalf("out-of-order or overwritten frames: %+v", frames)
		}
	})
}

func TestLifecycleFlushStartsANewProgressWindow(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var sent []time.Duration
		start := time.Now()
		_, apps := streamingCompanions(t, 1, func(method string, _ json.RawMessage) {
			if method == "runtime.sessions" {
				sent = append(sent, time.Since(start))
			}
		})
		streamAnswer(apps[0], "first")
		<-time.After(20 * time.Millisecond)
		apps[0].event(Message{Method: "error", Params: json.RawMessage(`{"threadId":"thread","error":{"message":"retry"},"willRetry":true}`)})
		<-time.After(70 * time.Millisecond)
		streamAnswer(apps[0], "second")
		<-time.After(110 * time.Millisecond)
		synctest.Wait()
		if !slices.Equal(sent, []time.Duration{0, 20 * time.Millisecond, 190 * time.Millisecond}) {
			t.Fatalf("inventory times %v, want [0ms 20ms 190ms]", sent)
		}
	})
}

func TestStartingChildWithoutSummaryDoesNotSuppressProgress(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := NewRuntime(Config{Clock: clockFixture{}})
		r.Live(t.Context())
		r.attach(rpc.New("fixture", io.Discard))
		apps := streamingApps(r, 2)
		parent := apps[1].primary
		parent.ready = false
		delete(r.sessions, parent.row.SessionID)
		r.mu.Lock()
		r.publishLocked()
		r.unlockAndSend()
		apps[1].event(Message{Method: "thread/started", Params: json.RawMessage(`{"thread":{"id":"child","parentThreadId":"thread"}}`)})
		child := apps[1].threads["child"]
		if child == nil || !child.ready || child.summary != nil {
			t.Fatal("expected a ready child before its parent's first inventory")
		}
		streamAnswer(apps[0], "answer")
		<-time.After(100 * time.Millisecond)
		synctest.Wait()
		if child.summary == nil || apps[0].primary.summary == nil {
			t.Fatal("unpublished child prevented the first progress flush")
		}
	})
}

func TestInterruptRetiresAnExpiredProgressCallbackBeforePublishingIdle(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"turn", "recovery"} {
		t.Run(phase, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := NewRuntime(Config{Clock: clockFixture{}})
				r.Live(t.Context())
				app := streamingApps(r, 1)[0]
				app.ctx = t.Context()
				app.wire = BindWire(func([]byte) error { return io.EOF }, nil, nil)
				s := app.primary
				s.liveInputTurn, s.liveTurn = s.turn, proto.LiveAnchor{Turn: 1}
				peer := rpc.New("fixture", io.Discard)
				release := make(chan struct{})
				var events []string
				peer.LineFilter = func(line []byte) []byte {
					<-release
					var frame struct {
						Event  string
						Params struct{ Sessions []proto.Session }
					}
					if err := json.Unmarshal(line, &frame); err != nil {
						t.Error(err)
					}
					events = append(events, frame.Event)
					if rows := frame.Params.Sessions; frame.Event == "runtime.sessions" &&
						(len(rows) != 1 || rows[0].Status != proto.StatusIdle || !rows[0].TurnInterrupted) {
						t.Error("inventory missed the interrupt")
					}
					return line
				}
				r.attach(peer)
				app.event(Message{Method: "thread/status/changed", Params: json.RawMessage(`{"threadId":"thread","status":"active"}`)})
				timer := r.progressTimer()
				// Input cancellation runs under mu. Advance to the deadline there,
				// so the timer has fired but its callback cannot commit yet.
				s.inputRPC = &companionInput{cancel: func() {
					<-time.After(100 * time.Millisecond)
					if timer.Stop() {
						t.Error("progress callback had not fired")
					}
				}}
				if phase == "recovery" {
					s.recovery = &activeRecovery{failedTurn: s.turn, cancel: func() {}}
					s.turn = ""
				}
				ack, err := r.request(t.Context(), "session.interrupt", json.RawMessage(`{"session_id":"agent-000"}`))
				if err != nil || !ack.(map[string]bool)["settled"] {
					t.Errorf("interrupt acknowledgment: %v, %v", ack, err)
				}
				r.mu.Lock()
				if r.progress != nil || r.sent == nil {
					t.Error("interrupt acknowledged before retiring progress and reserving the terminal batch")
				}
				r.mu.Unlock()
				close(release)
				synctest.Wait()
				if !slices.Equal(events, []string{proto.EventTurnEnded, "session.delta", "runtime.sessions"}) {
					t.Fatalf("interrupt events: %v", events)
				}
			})
		})
	}
}

func TestLifecycleStopsPendingProgress(t *testing.T) {
	t.Parallel()
	for _, edge := range []string{"turn/started", "turn/completed", "error", "exit", "session.close", "session.interrupt", "shutdown"} {
		t.Run(edge, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := NewRuntime(Config{Clock: clockFixture{}})
				life, cancel := context.WithCancel(t.Context())
				defer cancel()
				r.Live(life)
				var lists int
				peer := rpc.New("fixture", io.Discard)
				peer.LineFilter = func(line []byte) []byte {
					var frame struct{ Event string }
					if err := json.Unmarshal(line, &frame); err != nil {
						t.Error(err)
					}
					if frame.Event == "runtime.sessions" {
						lists++
					}
					return line
				}
				r.attach(peer)
				app := streamingApps(r, 1)[0]
				streamAnswer(app, "pending")
				timer := r.progressTimer()
				want := 1
				switch edge {
				case "exit":
					app.ended(false)
				case "session.close", "session.interrupt":
					app.ctx, app.cancel = context.WithCancel(life)
					app.stream, _ = newAppFixture(t)
					app.wire = BindWire(func([]byte) error { return io.EOF }, nil, nil)
					if _, err := r.request(life, edge, json.RawMessage(`{"session_id":"agent-000"}`)); err != nil {
						t.Fatal(err)
					}
				case "shutdown":
					cancel()
					want = 0
				default:
					app.event(Message{Method: edge, Params: json.RawMessage(`{"threadId":"thread","turn":{"id":"turn","status":"completed"}}`)})
				}
				synctest.Wait()
				if timer == nil || r.progressTimer() != nil || timer.Stop() || lists != want {
					t.Fatalf("%s left a pending timer or sent %d inventories, want %d", edge, lists, want)
				}
				<-time.After(100 * time.Millisecond)
				synctest.Wait()
				if lists != want || edge == "shutdown" && app.primary.summary != nil {
					t.Fatal("progress flushed after " + edge)
				}
			})
		})
	}
}

func streamAnswer(p *companion, answer string) {
	p.event(Message{Method: "thread/status/changed", Params: json.RawMessage(`{"threadId":"thread","status":"active"}`)})
	p.event(Message{Method: "item/agentMessage/delta", Params: json.RawMessage(`{"threadId":"thread","turnId":"turn","itemId":"answer","delta":"a"}`)})
	p.event(Message{Method: "item/completed", Params: json.RawMessage(fmt.Sprintf(`{"threadId":"thread","turnId":"turn","item":{"type":"agentMessage","id":"answer","text":%q}}`, answer))})
}

// BenchmarkTranscriptDuring100Streams shares the runner connection between
// inventory updates, watched items, live text and interactive history calls.
func BenchmarkTranscriptDuring100Streams(b *testing.B) {
	const streamsPerBurst = 100
	var lists, items, deltas atomic.Int64
	complete := make(chan string, 1)
	last := "initial"
	host, apps := streamingCompanions(b, streamsPerBurst, func(method string, raw json.RawMessage) {
		switch method {
		case "session.items":
			items.Add(1)
		case "session.delta":
			deltas.Add(1)
		case "runtime.sessions":
			var list struct{ Sessions []proto.Session }
			if err := json.Unmarshal(raw, &list); err != nil || len(list.Sessions) != streamsPerBurst {
				b.Errorf("inventory: %d rows, %v", len(list.Sessions), err)
				return
			}
			lists.Add(1)
			answer := list.Sessions[0].LastText
			if answer == last {
				return
			}
			for i := range list.Sessions {
				if list.Sessions[i].LastText != answer {
					return
				}
			}
			last = answer
			complete <- answer
		}
	})
	<-complete
	lists.Store(0)
	var times []time.Duration
	for b.Loop() {
		answer := fmt.Sprintf("answer-%d", len(times))
		var streams, ready, reads sync.WaitGroup
		ready.Add(len(apps))
		start := make(chan struct{})
		for _, app := range apps {
			streams.Go(func() {
				ready.Done()
				<-start
				streamAnswer(app, answer)
			})
		}
		ready.Wait()
		close(start)
		latency := make([]time.Duration, len(apps))
		for i, app := range apps {
			reads.Go(func() {
				id := app.primary.history
				var page struct{ Items []proto.Item }
				at := time.Now()
				err := host.Call(b.Context(), "session.items", map[string]any{"session_id": id, "turns": 1}, &page)
				latency[i] = time.Since(at)
				if err != nil || len(page.Items) == 0 || page.Items[0].Text != id {
					b.Errorf("history %s: %d items, %v", id, len(page.Items), err)
				}
			})
		}
		reads.Wait()
		streams.Wait()
		if got := <-complete; got != answer {
			b.Fatalf("final inventory contains %q, want %q", got, answer)
		}
		times = append(times, latency...)
	}
	slices.Sort(times)
	b.ReportMetric(float64(times[len(times)/2].Microseconds())/1000, "ms/p50")
	b.ReportMetric(float64(times[(len(times)*95-1)/100].Microseconds())/1000, "ms/p95")
	b.ReportMetric(float64(lists.Load())/float64(b.N), "lists/op")
	if got, want := items.Load(), int64(len(times)); got != want || deltas.Load() != 2*want {
		b.Fatalf("got %d items, %d deltas for %d answers", got, deltas.Load(), want)
	}
}
