package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type testStore struct {
	Store
	page    proto.LifecyclePage
	cursor  proto.LifecycleBatchRequest
	fail    bool
	commits int
	last    proto.LifecycleBatch
}

func (s *testStore) LifecycleCursor(context.Context, string) (proto.LifecycleBatchRequest, error) {
	return s.cursor, nil
}

func (s *testStore) CommitLifecycle(_ context.Context, _ string, cursor proto.LifecycleBatchRequest, batch proto.LifecycleBatch, _ time.Time) error {
	if cursor != s.cursor {
		return errors.New("unexpected cursor")
	}
	if s.fail {
		return errors.New("fixture commit failure")
	}
	s.cursor = proto.LifecycleBatchRequest{Stream: batch.Stream, After: batch.First + int64(len(batch.Events)) - 1}
	s.commits++
	s.last = batch
	return nil
}

func (s *testStore) LifecyclePage(context.Context, string, string, string, int64, bool, int, time.Time) (proto.LifecyclePage, error) {
	return s.page, nil
}

func TestLifecycleRequestsReplayBeforeAcknowledgingAfterCommit(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	st := &testStore{fail: true}
	event := proto.LifecycleObservation{Session: "session", Kind: proto.LifecycleTurnFinished, At: at,
		Source: "codex", Ref: proto.LifecycleRef("turn"), Turn: proto.LifecycleRef("turn")}
	stream := proto.LifecycleRef("node stream")
	ready := 0
	d := New(Dependencies{
		Now:   func() time.Time { return at },
		Scope: func(context.Context, string, string) (string, bool, error) { return "", true, nil },
		Ready: func(_, _ string) { ready++ },
		Call: func(_ context.Context, machine, method string, req, out any) error {
			if machine != "machine" || method != nodeproto.LifecycleRead {
				t.Fatalf("unexpected request %q %q", machine, method)
			}
			cursor := req.(proto.LifecycleBatchRequest)
			r := out.(*proto.LifecycleBatch)
			*r = proto.LifecycleBatch{Stream: stream, First: 1, Events: []proto.LifecycleObservation{event}}
			if cursor.After == 1 {
				r.First, r.Events = 2, nil
			}
			return nil
		},
	})
	if err := d.pull(t.Context(), st, "machine"); err == nil || st.cursor.After != 0 || ready != 0 {
		t.Fatalf("failed commit acknowledged or invoked recovery: %v, %+v, %d", err, st.cursor, ready)
	}
	st.fail = false
	for range 2 {
		if err := d.pull(t.Context(), st, "machine"); err != nil {
			t.Fatal(err)
		}
	}
	if st.cursor.After != 1 || ready != 1 || st.commits != 1 {
		t.Fatalf("unexpected acknowledgement or recovery: %+v, %d, %d", st.cursor, ready, st.commits)
	}
}

func TestLifecycleRecoveryRejectsAStaleCloseWhileWaiting(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	st := &testStore{}
	d := New(Dependencies{Store: func() Store { return st }, Now: func() time.Time { return at }})
	push := func(kind, ref, confidence string, when time.Time) {
		st.page.Events = append([]proto.LifecycleEvent{{Confidence: confidence,
			LifecycleObservation: proto.LifecycleObservation{Session: "session", Kind: kind, At: when, Ref: ref}}}, st.page.Events...)
	}
	push(proto.LifecycleGap, "gap", "observed", at)
	if !d.MayUseClosingTranscript(t.Context(), "machine", "session", at) {
		t.Fatal("coverage gap displaced independently confirmed transcript")
	}
	push(proto.LifecycleWaitOpened, "ix", "confirmed", at.Add(time.Second))
	if d.MayUseClosingTranscript(t.Context(), "machine", "session", at) {
		t.Fatal("used a transcript that predates a pending wait")
	}
	push(proto.LifecycleWaitResolved, "ix", "confirmed", at.Add(2*time.Second))
	if !d.MayUseClosingTranscript(t.Context(), "machine", "session", at) {
		t.Fatal("resolved wait blocked recovery")
	}
	push(proto.LifecycleTurnStarted, "turn", "confirmed", at.Add(3*time.Second))
	if d.MayUseClosingTranscript(t.Context(), "machine", "session", at) {
		t.Fatal("used a transcript older than the confirmed turn start")
	}
}

func TestLifecycleRoutesRequireTheOwnerAndTheReferencedTodo(t *testing.T) {
	t.Parallel()
	st := &testStore{page: proto.LifecyclePage{Events: []proto.LifecycleEvent{}}}
	d := New(Dependencies{
		Store: func() Store { return st }, Now: time.Now,
		UserOnly: func(w http.ResponseWriter, r *http.Request) bool {
			if r.Header.Get("Role") == "owner" {
				return true
			}
			w.WriteHeader(http.StatusForbidden)
			return false
		},
		AllowTodo:    func(_ context.Context, id string) bool { return id == "allowed" },
		AllowSession: func(_ context.Context, machine, id string) bool { return machine == "machine" && id == "session" },
	})
	mux := http.NewServeMux()
	d.Register(func(pattern string, handler http.HandlerFunc) { mux.Handle(pattern, handler) })
	for _, c := range []struct {
		path, role string
		want       int
	}{
		{"/api/v1/todos/allowed/lifecycle", "extension", http.StatusForbidden},
		{"/api/v1/todos/absent/lifecycle", "owner", http.StatusNotFound},
		{"/api/v1/todos/allowed/lifecycle?after=1&before=2", "owner", http.StatusBadRequest},
		{"/api/v1/todos/allowed/lifecycle?after=5", "owner", http.StatusOK},
		{"/api/v1/sessions/machine/session/lifecycle", "owner", http.StatusOK},
	} {
		r := httptest.NewRequest(http.MethodGet, c.path, nil)
		r.Header.Set("Role", c.role)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("%s: status %d, want %d", c.path, w.Code, c.want)
		}
	}
}

func TestLifecycleKeepsKnownActivityClassesAndDropsUnknownOnes(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	turn := proto.LifecycleRef("turn")
	event := func(ref, activity string) proto.LifecycleObservation {
		return proto.LifecycleObservation{Session: "session", Kind: proto.LifecycleBackgroundStarted, At: at, Source: "inventory",
			Ref: proto.LifecycleRef(ref), Turn: turn, Activity: activity}
	}
	st := &testStore{}
	d := New(Dependencies{
		Now:   func() time.Time { return at },
		Scope: func(context.Context, string, string) (string, bool, error) { return "", true, nil },
		Call: func(_ context.Context, _, _ string, _, out any) error {
			*out.(*proto.LifecycleBatch) = proto.LifecycleBatch{Stream: proto.LifecycleRef("stream"), First: 1,
				Events: []proto.LifecycleObservation{event("a", "test"), event("b", "future_class"), event("c", "")}}
			return nil
		},
	})
	if err := d.pull(t.Context(), st, "machine"); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range st.last.Events {
		got = append(got, e.Activity)
		if e.Turn != turn {
			t.Fatalf("turn lost: %+v", e)
		}
	}
	if len(got) != 3 || got[0] != "test" || got[1] != "" || got[2] != "" {
		t.Fatalf("activity classes after validation: %q", got)
	}
}

func TestLifecycleAcceptsEveryClosedBackgroundOutcome(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	for _, outcome := range append([]string{""}, proto.LifecycleBackgroundOutcomes...) {
		b := proto.LifecycleBatch{Stream: proto.LifecycleRef("stream"), First: 1, Events: []proto.LifecycleObservation{{Session: "session",
			Kind: proto.LifecycleBackgroundEnded, At: at, Source: "inventory", Ref: proto.LifecycleRef("a"), Outcome: outcome}}}
		if !validBatch(b) {
			t.Errorf("outcome %q refused", outcome)
		}
	}
	b := proto.LifecycleBatch{Stream: proto.LifecycleRef("stream"), First: 1, Events: []proto.LifecycleObservation{{Session: "session",
		Kind: proto.LifecycleBackgroundEnded, At: at, Source: "inventory", Ref: proto.LifecycleRef("a"), Outcome: "surprise"}}}
	if validBatch(b) {
		t.Error("an outcome outside the closed set was accepted")
	}
}

type replayStore struct {
	mu sync.RWMutex
	Store
	cursors    map[string]proto.LifecycleBatchRequest
	writes     []string
	committing atomic.Bool
}

func (s *replayStore) PruneLifecycle(context.Context, time.Time) error { return nil }
func (s *replayStore) LifecycleCursor(_ context.Context, machine string) (proto.LifecycleBatchRequest, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cursors[machine], nil
}
func (s *replayStore) CommitLifecycle(_ context.Context, machine string, expected proto.LifecycleBatchRequest, batch proto.LifecycleBatch, _ time.Time) error {
	if s.committing.Swap(true) {
		return errors.New("overlapping writers")
	}
	defer s.committing.Store(false)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cursors[machine] != expected {
		return errors.New("stale cursor")
	}
	s.writes = append(s.writes, machine)
	s.cursors[machine] = proto.LifecycleBatchRequest{Stream: batch.Stream, After: max(expected.After, batch.First+int64(len(batch.Events))-1)}
	return nil
}

func TestLifecycleSlowNodeDoesNotDelayHealthyReplay(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		st := &replayStore{cursors: make(map[string]proto.LifecycleBatchRequest)}
		ticks := make(chan time.Time)
		start := time.Now()
		var slow, fast, ready, failures atomic.Int32
		d := New(Dependencies{
			Store:  func() Store { return st },
			Nodes:  func() []string { return []string{"slow", "fast", "slow"} },
			Ticker: func(time.Duration) (<-chan time.Time, func()) { return ticks, func() {} },
			Now:    time.Now,
			Logf:   func(_ string, _ ...any) { failures.Add(1) },
			Ready:  func(_, _ string) { ready.Add(1) },
			Scope:  func(context.Context, string, string) (string, bool, error) { return "", true, nil },
			Call: func(ctx context.Context, machine, method string, req, out any) error {
				cursor := req.(proto.LifecycleBatchRequest)
				first := cursor.After + 1
				count := 1
				if machine == "slow" {
					switch slow.Add(1) {
					case 1:
						<-ctx.Done()
						return ctx.Err()
					case 2:
						return errors.New("offline")
					}
				} else {
					switch fast.Add(1) {
					case 1:
						count = proto.LifecycleBatchSize
					case 2:
						if cursor.After != proto.LifecycleBatchSize {
							return errors.New("second batch preceded commit")
						}
					case 3:
						first = 1 // stale duplicate after the newer batch
					}
				}
				b := out.(*proto.LifecycleBatch)
				b.Stream, b.First = proto.LifecycleRef(machine), first
				for i := range count {
					ref := proto.LifecycleRef(fmt.Sprint(first + int64(i)))
					b.Events = append(b.Events, proto.LifecycleObservation{Session: "session", Kind: proto.LifecycleTurnFinished, At: time.Now(), Source: "hook", Ref: ref})
				}
				return nil
			},
		})
		go d.Run(ctx)
		synctest.Wait()
		if delay := time.Since(start); delay >= 100*time.Millisecond || fast.Load() != 2 || ready.Load() != 2 || slow.Load() != 1 {
			t.Fatalf("healthy delay %s calls fast=%d slow=%d ready=%d", delay, fast.Load(), slow.Load(), ready.Load())
		}
		tick := func() { ticks <- time.Now(); synctest.Wait() }
		tick()
		if ready.Load() != 2 || st.cursors["fast"].After != proto.LifecycleBatchSize+1 || slow.Load() != 1 {
			t.Fatal("replayed an old batch or overlapped a pull")
		}
		<-time.After(2 * time.Second) // synctest's virtual clock
		synctest.Wait()
		tick()
		if failures.Load() != 2 || st.cursors["slow"].After != 0 {
			t.Fatal("timeout or offline request acknowledged")
		}
		tick()
		if slow.Load() != 3 || st.cursors["slow"].After != 1 || st.cursors["fast"].After != proto.LifecycleBatchSize+3 || ready.Load() != 5 || failures.Load() != 2 {
			t.Fatalf("cursors=%v writes=%v ready=%d failures=%d", st.cursors, st.writes, ready.Load(), failures.Load())
		}
		cancel()
		synctest.Wait()
	})
}

func TestLifecycleDrainsBacklogWithoutAnotherTick(t *testing.T) {
	t.Parallel()
	st := &testStore{}
	event := proto.LifecycleObservation{Session: "s", Ref: proto.LifecycleRef("ref"), Source: "inventory", Kind: proto.LifecycleSessionStarted, At: time.Now()}
	remaining := 9*proto.LifecycleBatchSize + 1
	d := New(Dependencies{
		Now:   time.Now,
		Scope: func(context.Context, string, string) (string, bool, error) { return "", true, nil },
		Call: func(_ context.Context, _, _ string, req, out any) error {
			cursor := req.(proto.LifecycleBatchRequest)
			n := min(remaining, proto.LifecycleBatchSize)
			remaining -= n
			events := make([]proto.LifecycleObservation, n)
			for i := range events {
				events[i] = event
			}
			*out.(*proto.LifecycleBatch) = proto.LifecycleBatch{Stream: proto.LifecycleRef("stream"), First: cursor.After + 1, Events: events}
			return nil
		},
	})
	if err := d.pull(t.Context(), st, "node"); err != nil || remaining != 0 || st.commits != 10 {
		t.Fatalf("remaining=%d commits=%d err=%v", remaining, st.commits, err)
	}
	remaining = (maxDrainBatches + 1) * proto.LifecycleBatchSize
	if err := d.pull(t.Context(), st, "node"); err != nil || remaining != proto.LifecycleBatchSize {
		t.Fatalf("unbounded drain: remaining=%d err=%v", remaining, err)
	}
}
