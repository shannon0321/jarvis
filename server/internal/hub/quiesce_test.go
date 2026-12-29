package hub

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/hubstore"
	"github.com/shannon0321/jarvis/server/internal/extwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/webpush"
)

func TestWriteQuiescerWaitsForInFlightWrites(t *testing.T) {
	var q writeQuiescer
	if !q.begin() {
		t.Fatal("a write was refused before any pause")
	}
	paused := make(chan error, 1)
	go func() { paused <- q.pause(context.Background()) }()
	select {
	case err := <-paused:
		t.Fatalf("pause returned with a write in flight: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	if q.begin() {
		t.Fatal("a write was admitted while paused")
	}
	q.end()
	select {
	case err := <-paused:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("pause did not return after the write finished")
	}
	q.resume()
	if !q.begin() {
		t.Fatal("writes did not resume")
	}
	q.end()
}

func TestWriteQuiescerPauseCanBeCancelled(t *testing.T) {
	var q writeQuiescer
	if !q.begin() {
		t.Fatal("a write was refused before any pause")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := q.pause(ctx); err == nil {
		t.Fatal("pause ignored its cancelled context")
	}
	q.end()
	q.resume()
}

func TestAssistantGatePausesAndResumes(t *testing.T) {
	var g assistantGate
	ctx := context.Background()
	if err := g.pause(ctx); err != nil {
		t.Fatal(err)
	}
	resumed := make(chan bool, 1)
	go func() { resumed <- g.waitResumed(ctx) }()
	select {
	case <-resumed:
		t.Fatal("the supervisor resumed while paused")
	case <-time.After(30 * time.Millisecond):
	}
	if g.register(make(chan struct{}), func() {}) {
		t.Fatal("a child was registered while paused")
	}
	g.start()
	select {
	case ok := <-resumed:
		if !ok {
			t.Fatal("the supervisor did not resume")
		}
	case <-time.After(time.Second):
		t.Fatal("resume did not wake the supervisor")
	}

	// A running child is stopped and pause waits for its exit.
	exit := make(chan struct{})
	cancelled := make(chan struct{})
	if !g.register(exit, func() { close(cancelled) }) {
		t.Fatal("a child was not registered")
	}
	done := make(chan error, 1)
	go func() { done <- g.pause(ctx) }()
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("pause did not cancel the child")
	}
	select {
	case err := <-done:
		t.Fatalf("pause returned before the child exited: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	if paused := g.unregister(); !paused {
		t.Fatal("the supervisor lost the pause")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	g.start()
}

// A report that arrived while a snapshot paused writes is written by the
// resume itself: the pending workers are only woken once writes are admitted.
func TestDevelopmentResumeWritesPendingExtReport(t *testing.T) {
	h := newTestHub(t)
	store := newMeshStore()
	h.store = store
	ctx := context.Background()
	if err := h.quiesce.pause(ctx); err != nil {
		t.Fatal(err)
	}
	defer h.quiesce.resume()
	want := extwire.Report{Features: []string{"fixture-report"}}
	h.queueExtReportSave(want)
	waitFor(t, "the paused report to stay pending", func() bool {
		h.ext.saveMu.Lock()
		defer h.ext.saveMu.Unlock()
		return h.ext.savePending != nil && !h.ext.saveRunning
	})
	h.resumeDevelopmentWriters()
	waitFor(t, "the pending report to be written after resume", func() bool {
		var got extwire.Report
		ok, err := store.Setting(ctx, extReportKey, &got)
		return err == nil && ok && slices.Equal(got.Features, want.Features)
	})
}

// A device session that ends while a snapshot paused writes keeps its end for
// the resume, and one that starts then records no row.
func TestDevelopmentPauseDefersDeviceSessionWrites(t *testing.T) {
	h := newTestHub(t)
	store := &deviceSessionWrites{meshStore: newMeshStore()}
	h.store = store
	ctx := context.Background()
	if err := h.quiesce.pause(ctx); err != nil {
		t.Fatal(err)
	}
	defer h.quiesce.resume()
	h.finishDeviceSession(7, time.Now(), "closed", 30)
	h.nodeWorkers.Wait()
	if store.finished != 0 {
		t.Fatal("a device session was finished while writes were paused")
	}
	// A connection that arrives now is served without a session row.
	r := httptest.NewRequest(http.MethodGet, "/api/v1/ws", nil)
	r = r.WithContext(context.WithValue(r.Context(), principalKey{}, principal{ID: "dev_fixture", Role: roleFull}))
	if c := h.deviceSessionConnected(r, &client{}); c != nil {
		t.Fatal("a device session was inserted while writes were paused")
	}
	if store.inserted != 0 {
		t.Fatal("a device session row was written while writes were paused")
	}
	h.resumeDevelopmentWriters()
	waitFor(t, "the deferred session end to be written", func() bool {
		store.mu.Lock()
		defer store.mu.Unlock()
		return store.finished == 1
	})
	if store.finishID != 7 || store.finishReason != "closed" {
		t.Fatalf("finish = %d %q", store.finishID, store.finishReason)
	}
}

// deviceSessionWrites counts the device-session writes that reach the store.
type deviceSessionWrites struct {
	*meshStore
	inserted, finished int
	finishID           int64
	finishReason       string
}

func (s *deviceSessionWrites) InsertDeviceSession(context.Context, hubstore.DeviceSession) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inserted++
	return int64(s.inserted), nil
}

func (s *deviceSessionWrites) FinishDeviceSession(_ context.Context, id int64, _ time.Time, reason string, _ int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.finished++
	s.finishID, s.finishReason = id, reason
	return nil
}

// Every route outside the apps' API that writes the hub's database is refused
// while a snapshot pauses writes: signing in (password and browser), trading a
// manager's install code, and the admin pages.
func TestDevelopmentPauseRefusesOuterWriteRoutes(t *testing.T) {
	h := newTestHub(t)
	h.store = newMeshStore()
	mux := http.NewServeMux()
	h.passwordLoginRoutes(mux)
	h.managerJoinRoutes(mux)
	setAdmin(h, AdminConfig{Access: accessAny})
	h.adminRoutes(mux, http.NotFoundHandler(), http.NotFoundHandler())
	ctx := context.Background()
	if err := h.quiesce.pause(ctx); err != nil {
		t.Fatal(err)
	}
	defer h.quiesce.resume()
	for _, path := range []string{
		"/api/v1/auth/password/finish",
		"/api/v1/bus/join",
		"/api/v1/admin/network/access",
	} {
		t.Run(path, func(t *testing.T) {
			method := http.MethodPost
			if strings.HasPrefix(path, "/api/v1/admin/") {
				method = http.MethodPut
			}
			r := httptest.NewRequest(method, path, strings.NewReader("{}"))
			r.Header.Set("Content-Type", "application/json")
			r.TLS = &tls.ConnectionState{} // not the plaintext refusal
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, r)
			if w.Code != http.StatusServiceUnavailable {
				t.Fatalf("%s -> %d: %s", path, w.Code, w.Body.String())
			}
		})
	}
}

// Finding #1: authentication still runs before quiesceGate (strangers get 401,
// not 503), authenticated requests skip TouchDeviceToken while paused, and an
// already-launched TouchDeviceToken finishes before pause returns.
func TestDevelopmentPauseSkipsAndWaitsForDeviceTokenTouch(t *testing.T) {
	h := newTestHub(t)
	tok := "jd_fixture_token_touch_test"
	store := &tokenTouchStore{
		meshStore: newMeshStore(),
		token:     &hubstore.DeviceToken{ID: "dev_touch", Name: "Phone", Kind: "phone", Role: roleFull},
		hash:      hashToken(tok),
	}
	h.store = store
	handler := h.auth(h.quiesceGate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))

	// Part A: while paused, strangers still get 401 (gate is after auth),
	// authenticated GET succeeds without calling TouchDeviceToken, and after
	// resume the next GET does touch the token.
	ctx := context.Background()
	if err := h.quiesce.pause(ctx); err != nil {
		t.Fatal(err)
	}
	// Stranger POST -> 401, not 503.
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/example", nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("stranger during pause -> %d, want 401", w.Code)
	}
	// Authenticated GET -> 200, no TouchDeviceToken write.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/example", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("authenticated GET during pause -> %d, want 200", w.Code)
	}
	waitNoWriteInFlight(t, h)
	if n := store.touches.Load(); n != 0 {
		t.Fatalf("TouchDeviceToken ran %d times while paused", n)
	}
	// Authenticated POST -> 503, still no TouchDeviceToken write.
	reqPost := httptest.NewRequest(http.MethodPost, "/api/v1/example", nil)
	reqPost.Header.Set("Authorization", "Bearer "+tok)
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, reqPost)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("authenticated POST during pause -> %d, want 503", w.Code)
	}
	waitNoWriteInFlight(t, h)
	if n := store.touches.Load(); n != 0 {
		t.Fatalf("TouchDeviceToken ran %d times after refused POST while paused", n)
	}

	// Part B: after resume, an authenticated GET launches TouchDeviceToken, and
	// a concurrent pause waits until that in-flight touch completes.
	h.quiesce.resume()
	started := make(chan struct{})
	release := make(chan struct{})
	store.onTouch = func() {
		close(started)
		<-release
	}
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/example", nil)
	req2.Header.Set("Authorization", "Bearer "+tok)
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, req2)
	if w.Code != http.StatusOK {
		t.Fatalf("GET after resume -> %d", w.Code)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("TouchDeviceToken did not run after resume")
	}
	paused := make(chan error, 1)
	go func() { paused <- h.quiesce.pause(ctx) }()
	select {
	case err := <-paused:
		t.Fatalf("pause returned while TouchDeviceToken was still in flight: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	close(release)
	select {
	case err := <-paused:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("pause did not return after TouchDeviceToken completed")
	}
	h.quiesce.resume()
}

type tokenTouchStore struct {
	*meshStore
	token   *hubstore.DeviceToken
	hash    string
	touches atomic.Int32
	onTouch func()
}

func (s *tokenTouchStore) DeviceTokenByHash(_ context.Context, hash string) (*hubstore.DeviceToken, error) {
	if hash == s.hash {
		cp := *s.token
		return &cp, nil
	}
	return nil, nil
}

func (s *tokenTouchStore) TouchDeviceToken(_ context.Context, _ string) error {
	s.touches.Add(1)
	if s.onTouch != nil {
		s.onTouch()
	}
	return nil
}

type bgWriteStore struct {
	*meshStore
	clientOpCleanups atomic.Int32
	settingMu        sync.Mutex
	settingCounts    map[string]int
}

func (s *bgWriteStore) settingWrites(key string) int {
	s.settingMu.Lock()
	defer s.settingMu.Unlock()
	return s.settingCounts[key]
}

func (s *bgWriteStore) PutSetting(ctx context.Context, key string, v any) error {
	s.settingMu.Lock()
	if s.settingCounts == nil {
		s.settingCounts = map[string]int{}
	}
	s.settingCounts[key]++
	s.settingMu.Unlock()
	return s.meshStore.PutSetting(ctx, key, v)
}

func (s *bgWriteStore) CleanupClientOps(context.Context, time.Time) error {
	s.clientOpCleanups.Add(1)
	return nil
}

// Finding #5 (extensions_link.go): deterministic interleavings between
// saveExtReports observing pause / popping savePending and resumeDevelopmentWriters.
func TestExtReportSaveResumeInterleaving(t *testing.T) {
	t.Run("resume between pop and beginOrDefer", func(t *testing.T) {
		h := newTestHub(t)
		store := newMeshStore()
		h.store = store
		ctx := context.Background()
		if err := h.quiesce.pause(ctx); err != nil {
			t.Fatal(err)
		}
		reached := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		h.ext.saveBeforeBegin = func() {
			once.Do(func() {
				close(reached)
				<-release
			})
		}
		want := extwire.Report{Features: []string{"race-before-begin"}}
		h.queueExtReportSave(want)
		select {
		case <-reached:
		case <-time.After(time.Second):
			t.Fatal("saveExtReports did not reach saveBeforeBegin")
		}
		// Resume runs while savePending is nil and saveRunning is true.
		h.resumeDevelopmentWriters()
		close(release)
		waitFor(t, "report persisted without another report arriving", func() bool {
			var got extwire.Report
			ok, err := store.Setting(ctx, extReportKey, &got)
			return err == nil && ok && slices.Equal(got.Features, want.Features)
		})
	})

	t.Run("resume racing with paused beginOrDefer handoff", func(t *testing.T) {
		h := newTestHub(t)
		store := newMeshStore()
		h.store = store
		ctx := context.Background()
		if err := h.quiesce.pause(ctx); err != nil {
			t.Fatal(err)
		}
		inDefer := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		h.quiesce.testOnPauseDefer = func() {
			once.Do(func() {
				close(inDefer)
				<-release
			})
		}
		want := extwire.Report{Features: []string{"race-in-defer"}}
		h.queueExtReportSave(want)
		select {
		case <-inDefer:
		case <-time.After(time.Second):
			t.Fatal("saveExtReports did not enter paused beginOrDefer")
		}
		// Start resume while saveExtReports has observed paused==true and has
		// not yet restored savePending / cleared saveRunning.
		resumeDone := startResume(t, h)
		close(release)
		select {
		case <-resumeDone:
		case <-time.After(time.Second):
			t.Fatal("resumeDevelopmentWriters did not finish")
		}
		waitFor(t, "report persisted after synchronized resume", func() bool {
			var got extwire.Report
			ok, err := store.Setting(ctx, extReportKey, &got)
			return err == nil && ok && slices.Equal(got.Features, want.Features)
		})
	})
}

// Finding #5 (devicesessions.go): deterministic interleavings between
// finishDeviceSession and resumeDevelopmentWriters, preserving FIFO order.
func TestDeviceSessionFinishResumeInterleavingAndOrder(t *testing.T) {
	for _, point := range []string{"after-append", "in-beginOrDefer", "after-refuse"} {
		t.Run(point, func(t *testing.T) {
			h := newTestHub(t)
			store := &orderedDeviceSessionWrites{meshStore: newMeshStore()}
			h.store = store
			ctx := context.Background()
			if err := h.quiesce.pause(ctx); err != nil {
				t.Fatal(err)
			}
			reached := make(chan struct{})
			release := make(chan struct{})
			var once sync.Once
			hook := func() {
				once.Do(func() {
					close(reached)
					<-release
				})
			}
			switch point {
			case "after-append":
				h.testAfterFinishAppend = hook
			case "in-beginOrDefer":
				h.quiesce.testOnPauseDefer = hook
			default:
				h.testAfterFinishRefuse = hook
			}

			finish1Done := make(chan struct{})
			go func() {
				h.finishDeviceSession(7, time.Now(), "first", 30)
				close(finish1Done)
			}()
			select {
			case <-reached:
			case <-time.After(time.Second):
				t.Fatalf("finishDeviceSession did not reach %s", point)
			}

			// Resume races right at the interleaving point, and a second session
			// ends right after resume starts.
			resumeDone := startResume(t, h)
			close(release)
			select {
			case <-finish1Done:
			case <-time.After(time.Second):
				t.Fatal("finishDeviceSession(7) did not return")
			}
			select {
			case <-resumeDone:
			case <-time.After(time.Second):
				t.Fatal("resumeDevelopmentWriters did not return")
			}

			h.finishDeviceSession(8, time.Now(), "second", 30)
			h.nodeWorkers.Wait()

			store.mu.Lock()
			got := slices.Clone(store.ids)
			store.mu.Unlock()
			if !slices.Equal(got, []int64{7, 8}) {
				t.Fatalf("finished session ids = %v, want [7 8]", got)
			}
		})
	}
}

type orderedDeviceSessionWrites struct {
	*meshStore
	ids []int64
}

func (s *orderedDeviceSessionWrites) FinishDeviceSession(_ context.Context, id int64, _ time.Time, _ string, _ int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ids = append(s.ids, id)
	return nil
}

type busSeenRecord struct {
	id    string
	where *hubstore.BusIdentity
}

type busSeenRecordingStore struct {
	managerStore
	seenMu  sync.Mutex
	records []busSeenRecord
	latest  map[string]*hubstore.BusIdentity
}

var _ managerStore = (*busSeenRecordingStore)(nil)

func (s *busSeenRecordingStore) BusIdentities(context.Context) ([]hubstore.BusIdentity, error) {
	return nil, nil
}
func (s *busSeenRecordingStore) SeeBusIdentity(_ context.Context, id string, where *hubstore.BusIdentity) error {
	var cp *hubstore.BusIdentity
	if where != nil {
		v := *where
		cp = &v
	}
	s.seenMu.Lock()
	defer s.seenMu.Unlock()
	if s.latest == nil {
		s.latest = map[string]*hubstore.BusIdentity{}
	}
	s.records = append(s.records, busSeenRecord{id: id, where: cp})
	s.latest[id] = cp
	return nil
}

// Bus roster updates (connect metadata and nil disconnects) deferred while paused
// are coalesced per identity and flushed on resume without regressing newer updates.
func TestDevelopmentPauseDefersBusSeenUpdates(t *testing.T) {
	h := newTestHub(t)
	store := &busSeenRecordingStore{}
	h.bus.idents = store
	ctx := context.Background()
	if err := h.quiesce.pause(ctx); err != nil {
		t.Fatal(err)
	}
	h.busSeen(ctx, "mgr-1", &hubstore.BusIdentity{Host: "host-a", Version: "1.0"})
	h.busSeen(ctx, "mgr-1", &hubstore.BusIdentity{Host: "host-b", Version: "2.0"})
	h.busSeen(ctx, "mgr-2", &hubstore.BusIdentity{Host: "host-c", Version: "1.0"})
	h.busSeen(ctx, "mgr-2", nil) // disconnect

	store.seenMu.Lock()
	pausedCount := len(store.records)
	store.seenMu.Unlock()
	if pausedCount != 0 {
		t.Fatalf("SeeBusIdentity called %d times while paused", pausedCount)
	}

	h.resumeDevelopmentWriters()
	waitFor(t, "deferred busSeen updates flushed", func() bool {
		store.seenMu.Lock()
		defer store.seenMu.Unlock()
		_, ok1 := store.latest["mgr-1"]
		_, ok2 := store.latest["mgr-2"]
		return ok1 && ok2
	})
	store.seenMu.Lock()
	got1 := store.latest["mgr-1"]
	got2 := store.latest["mgr-2"]
	store.seenMu.Unlock()
	if got1 == nil || got1.Host != "host-b" || got1.Version != "2.0" {
		t.Fatalf("mgr-1 persisted where = %+v, want host-b 2.0", got1)
	}
	if got2 != nil {
		t.Fatalf("mgr-2 persisted where = %+v, want nil disconnect", got2)
	}

	// Ordering race: a newer post-resume disconnect is never overwritten by a stale deferred connect.
	if err := h.quiesce.pause(ctx); err != nil {
		t.Fatal(err)
	}
	h.busSeen(ctx, "mgr-3", &hubstore.BusIdentity{Host: "stale-host"})
	h.bus.seenMu.Lock()
	entry := h.bus.seen["mgr-3"]
	h.bus.seenMu.Unlock()
	entry.mu.Lock()
	h.resumeDevelopmentWriters()
	newerDone := make(chan struct{})
	go func() {
		h.busSeen(ctx, "mgr-3", nil)
		close(newerDone)
	}()
	waitFor(t, "newer busSeen queued", func() bool {
		h.bus.seenMu.Lock()
		defer h.bus.seenMu.Unlock()
		return entry.gen >= 2
	})
	entry.mu.Unlock()
	select {
	case <-newerDone:
	case <-time.After(2 * time.Second):
		t.Fatal("newer busSeen did not finish")
	}
	h.nodeWorkers.Wait()
	store.seenMu.Lock()
	got3, ok3 := store.latest["mgr-3"]
	store.seenMu.Unlock()
	if !ok3 || got3 != nil {
		t.Fatalf("mgr-3 persisted where = %+v (ok=%v), want nil", got3, ok3)
	}
}

type busSeenCtxStore struct {
	managerStore
	mu       sync.Mutex
	latest   map[string]*hubstore.BusIdentity
	onSee    func(ctx context.Context, id string, where *hubstore.BusIdentity) error
	calls    int
	lastHost string
}

var _ managerStore = (*busSeenCtxStore)(nil)

func (s *busSeenCtxStore) BusIdentities(context.Context) ([]hubstore.BusIdentity, error) {
	return nil, nil
}

func (s *busSeenCtxStore) SeeBusIdentity(ctx context.Context, id string, where *hubstore.BusIdentity) error {
	if s.onSee != nil {
		if err := s.onSee(ctx, id, where); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var cp *hubstore.BusIdentity
	if where != nil {
		v := *where
		cp = &v
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.latest == nil {
		s.latest = map[string]*hubstore.BusIdentity{}
	}
	s.latest[id] = cp
	if cp != nil {
		s.lastHost = cp.Host
	} else {
		s.lastHost = ""
	}
	return nil
}

// Coalesced trailing busSeen updates must not inherit an earlier caller's
// canceled or nearly expired context; they run with a fresh bounded context so
// a reconnect queued behind a disconnect is never dropped.
func TestBusSeenCoalescedTrailingWriteUsesFreshContext(t *testing.T) {
	type callerTagKey struct{}
	for _, tc := range []string{"canceled-first-caller", "nearly-expired-first-caller"} {
		t.Run(tc, func(t *testing.T) {
			h := newTestHub(t)
			inFirst := make(chan struct{})
			releaseFirst := make(chan struct{})
			var firstOnce sync.Once
			var trailingInheritedCaller bool
			var trailingCtxErr error
			var trailingRemaining time.Duration
			var trailingSawDeadline bool

			store := &busSeenCtxStore{
				onSee: func(ctx context.Context, _ string, where *hubstore.BusIdentity) error {
					if where == nil {
						firstOnce.Do(func() {
							close(inFirst)
							<-releaseFirst
						})
						return ctx.Err()
					}
					trailingInheritedCaller = ctx.Value(callerTagKey{}) != nil
					trailingCtxErr = ctx.Err()
					if dl, ok := ctx.Deadline(); ok {
						trailingSawDeadline = true
						trailingRemaining = time.Until(dl)
					}
					return ctx.Err()
				},
			}
			h.bus.idents = store

			baseCtx := context.WithValue(context.Background(), callerTagKey{}, true)
			var firstCtx context.Context
			var cancelFirst context.CancelFunc
			if tc == "canceled-first-caller" {
				firstCtx, cancelFirst = context.WithCancel(baseCtx)
			} else {
				firstCtx, cancelFirst = context.WithTimeout(baseCtx, 250*time.Millisecond)
			}
			defer cancelFirst()

			firstDone := make(chan struct{})
			go func() {
				h.busSeen(firstCtx, "mgr-coal", nil)
				close(firstDone)
			}()
			select {
			case <-inFirst:
			case <-time.After(time.Second):
				t.Fatal("first busSeen write did not start")
			}

			secondDone := make(chan struct{})
			go func() {
				h.busSeen(context.Background(), "mgr-coal", &hubstore.BusIdentity{Host: "reconnected", Version: "2.0"})
				close(secondDone)
			}()
			waitFor(t, "second busSeen coalesced behind first write", func() bool {
				h.bus.seenMu.Lock()
				defer h.bus.seenMu.Unlock()
				e := h.bus.seen["mgr-coal"]
				return e != nil && e.gen >= 2
			})

			if tc == "canceled-first-caller" {
				cancelFirst()
			}
			close(releaseFirst)

			select {
			case <-firstDone:
			case <-time.After(2 * time.Second):
				t.Fatal("first busSeen did not return")
			}
			select {
			case <-secondDone:
			case <-time.After(2 * time.Second):
				t.Fatal("second busSeen did not return")
			}

			if trailingInheritedCaller {
				t.Fatal("coalesced trailing busSeen inherited first caller's context")
			}
			if trailingCtxErr != nil {
				t.Fatalf("coalesced trailing busSeen saw ctx.Err() = %v, want nil", trailingCtxErr)
			}
			if !trailingSawDeadline || trailingRemaining < time.Second {
				t.Fatalf("coalesced trailing busSeen deadline ok=%v remaining=%v, want fresh bounded timeout", trailingSawDeadline, trailingRemaining)
			}
			store.mu.Lock()
			got := store.latest["mgr-coal"]
			store.mu.Unlock()
			if got == nil || got.Host != "reconnected" || got.Version != "2.0" {
				t.Fatalf("persisted mgr-coal = %+v, want host=reconnected version=2.0", got)
			}
		})
	}
}

type hookedSettingsStore struct {
	*meshStore
	hookMu sync.Mutex
	onPut  func(key string, v any)
}

func (s *hookedSettingsStore) PutSetting(ctx context.Context, key string, v any) error {
	s.hookMu.Lock()
	fn := s.onPut
	s.hookMu.Unlock()
	if fn != nil {
		fn(key, v)
	}
	return s.meshStore.PutSetting(ctx, key, v)
}

// Deferred Codex inventory writes cannot overwrite a newer post-resume report.
func TestResumedCodexInventoryCannotOverwriteNewerReport(t *testing.T) {
	t.Run("newer report arrives while resumed write is in flight", func(t *testing.T) {
		h := newTestHub(t)
		store := &hookedSettingsStore{meshStore: newMeshStore()}
		h.store = store
		m := newMachine(h, MachineConfig{ID: "box"})
		oldRaw, _ := json.Marshal(proto.CodexConfig{LegacyHome: "/old-home"})
		newRaw, _ := json.Marshal(proto.CodexConfig{LegacyHome: "/new-home"})

		ctx := context.Background()
		if err := h.quiesce.pause(ctx); err != nil {
			t.Fatal(err)
		}
		m.rememberCodexInventory(oldRaw)

		inOldPut := make(chan struct{})
		releaseOld := make(chan struct{})
		var once sync.Once
		store.onPut = func(key string, v any) {
			if cfg, ok := v.(proto.CodexConfig); ok && cfg.LegacyHome == "/old-home" {
				once.Do(func() {
					close(inOldPut)
					<-releaseOld
				})
			}
		}

		h.resumeDevelopmentWriters()
		select {
		case <-inOldPut:
		case <-time.After(2 * time.Second):
			t.Fatal("resumed Codex inventory write did not start")
		}
		newerDone := make(chan struct{})
		go func() {
			m.rememberCodexInventory(newRaw)
			close(newerDone)
		}()
		waitFor(t, "newer Codex inventory queued", func() bool {
			h.codexPendingMu.Lock()
			defer h.codexPendingMu.Unlock()
			return h.codexPending["box"].gen >= 2
		})
		close(releaseOld)
		select {
		case <-newerDone:
		case <-time.After(2 * time.Second):
			t.Fatal("newer Codex inventory did not finish")
		}
		h.nodeWorkers.Wait()
		var got proto.CodexConfig
		if ok, err := store.Setting(ctx, codexInventoryKey("box"), &got); err != nil || !ok || got.LegacyHome != "/new-home" {
			t.Fatalf("stored Codex inventory = %+v (ok=%v err=%v), want /new-home", got, ok, err)
		}
	})

	t.Run("newer report arrives before resumed worker acquires write lock", func(t *testing.T) {
		h := newTestHub(t)
		store := &hookedSettingsStore{meshStore: newMeshStore()}
		h.store = store
		m := newMachine(h, MachineConfig{ID: "box"})
		oldRaw, _ := json.Marshal(proto.CodexConfig{LegacyHome: "/old-home"})
		newRaw, _ := json.Marshal(proto.CodexConfig{LegacyHome: "/new-home"})

		ctx := context.Background()
		if err := h.quiesce.pause(ctx); err != nil {
			t.Fatal(err)
		}
		m.rememberCodexInventory(oldRaw)
		h.codexPendingMu.Lock()
		entry := h.codexPending["box"]
		h.codexPendingMu.Unlock()

		entry.mu.Lock()
		h.resumeDevelopmentWriters()
		newerDone := make(chan struct{})
		go func() {
			m.rememberCodexInventory(newRaw)
			close(newerDone)
		}()
		waitFor(t, "newer Codex inventory queued", func() bool {
			h.codexPendingMu.Lock()
			defer h.codexPendingMu.Unlock()
			return entry.gen >= 2
		})
		entry.mu.Unlock()
		select {
		case <-newerDone:
		case <-time.After(2 * time.Second):
			t.Fatal("newer Codex inventory did not finish")
		}
		h.nodeWorkers.Wait()
		var got proto.CodexConfig
		if ok, err := store.Setting(ctx, codexInventoryKey("box"), &got); err != nil || !ok || got.LegacyHome != "/new-home" {
			t.Fatalf("stored Codex inventory = %+v (ok=%v err=%v), want /new-home", got, ok, err)
		}
	})
}

// Deferred assistant profile saves cannot overwrite a newer post-resume profile.
func TestResumedAssistantProfileCannotOverwriteNewerReport(t *testing.T) {
	t.Run("newer profile arrives while resumed write is in flight", func(t *testing.T) {
		h := newTestHub(t)
		store := &hookedSettingsStore{meshStore: newMeshStore()}
		h.store = store
		ctx := context.Background()
		if err := h.quiesce.pause(ctx); err != nil {
			t.Fatal(err)
		}
		h.keepAssistantProfile(ctx, &assistantwire.Profile{Timezone: "UTC", Main: "old-main"})

		inOldPut := make(chan struct{})
		releaseOld := make(chan struct{})
		var once sync.Once
		store.onPut = func(key string, v any) {
			if p, ok := v.(*assistantwire.Profile); ok && p.Main == "old-main" {
				once.Do(func() {
					close(inOldPut)
					<-releaseOld
				})
			}
		}

		h.resumeDevelopmentWriters()
		select {
		case <-inOldPut:
		case <-time.After(2 * time.Second):
			t.Fatal("resumed assistant profile write did not start")
		}
		newerDone := make(chan struct{})
		go func() {
			h.keepAssistantProfile(ctx, &assistantwire.Profile{Timezone: "Asia/Tokyo", Main: "new-main"})
			close(newerDone)
		}()
		waitFor(t, "newer assistant profile queued", func() bool {
			h.assistantProfileSave.mu.Lock()
			defer h.assistantProfileSave.mu.Unlock()
			return h.assistantProfileSave.gen >= 2
		})
		close(releaseOld)
		select {
		case <-newerDone:
		case <-time.After(2 * time.Second):
			t.Fatal("newer assistant profile did not finish")
		}
		h.nodeWorkers.Wait()
		var got assistantwire.Profile
		if ok, err := store.Setting(ctx, assistantProfileKey, &got); err != nil || !ok || got.Main != "new-main" || got.Timezone != "Asia/Tokyo" {
			t.Fatalf("stored assistant profile = %+v (ok=%v err=%v), want new-main/Asia/Tokyo", got, ok, err)
		}
	})

	t.Run("newer profile arrives before resumed worker acquires write lock", func(t *testing.T) {
		h := newTestHub(t)
		store := &hookedSettingsStore{meshStore: newMeshStore()}
		h.store = store
		ctx := context.Background()
		if err := h.quiesce.pause(ctx); err != nil {
			t.Fatal(err)
		}
		h.keepAssistantProfile(ctx, &assistantwire.Profile{Timezone: "UTC", Main: "old-main"})

		h.assistantProfileSave.writeMu.Lock()
		h.resumeDevelopmentWriters()
		newerDone := make(chan struct{})
		go func() {
			h.keepAssistantProfile(ctx, &assistantwire.Profile{Timezone: "Asia/Tokyo", Main: "new-main"})
			close(newerDone)
		}()
		waitFor(t, "newer assistant profile queued", func() bool {
			h.assistantProfileSave.mu.Lock()
			defer h.assistantProfileSave.mu.Unlock()
			return h.assistantProfileSave.gen >= 2
		})
		h.assistantProfileSave.writeMu.Unlock()
		select {
		case <-newerDone:
		case <-time.After(2 * time.Second):
			t.Fatal("newer assistant profile did not finish")
		}
		h.nodeWorkers.Wait()
		var got assistantwire.Profile
		if ok, err := store.Setting(ctx, assistantProfileKey, &got); err != nil || !ok || got.Main != "new-main" || got.Timezone != "Asia/Tokyo" {
			t.Fatalf("stored assistant profile = %+v (ok=%v err=%v), want new-main/Asia/Tokyo", got, ok, err)
		}
	})
}

// When the hub's first Web Push VAPID key has not yet been created and a
// background dispatch arrives during a snapshot pause, key creation and push
// delivery are deferred without noting a failure, then completed on resume.
func TestWebPushDefersFirstKeyCreationAndDispatchUntilResume(t *testing.T) {
	for _, raceResume := range []bool{false, true} {
		name := "pause-then-resume"
		if raceResume {
			name = "resume-racing-beginOrDefer"
		}
		t.Run(name, func(t *testing.T) {
			f := newFakePushService(t)
			h := webPushHub(t, f)
			store := &bgWriteStore{meshStore: newMeshStore()}
			h.store = store
			w := h.push.web
			w.store = store
			w.quiesce = &h.quiesce

			b := f.browser(t, "/push/first")
			sub := webSub{Device: "web-first", Endpoint: b.Sub.Endpoint, P256DH: b.Sub.P256DH, Auth: b.Sub.Auth}
			if err := w.subscribe(sub); err != nil {
				t.Fatal(err)
			}

			var sentMu sync.Mutex
			var sentErrs []error
			w.sent = func(_ string, _ int, err error) {
				sentMu.Lock()
				sentErrs = append(sentErrs, err)
				sentMu.Unlock()
			}

			ctx := context.Background()
			if err := h.quiesce.pause(ctx); err != nil {
				t.Fatal(err)
			}

			payload := []byte(`{"v":1,"kind":"alert","title":"Deferred first push"}`)
			msg := webpush.Message{TTL: webPushTTL, Urgency: webpush.UrgencyHigh}

			if raceResume {
				inDefer := make(chan struct{})
				release := make(chan struct{})
				var once sync.Once
				h.quiesce.testOnPauseDefer = func() {
					once.Do(func() {
						close(inDefer)
						<-release
					})
				}
				w.dispatch(sub, payload, msg)
				select {
				case <-inDefer:
				case <-time.After(time.Second):
					t.Fatal("webpush dispatch did not enter paused beginOrDefer")
				}
				resumeDone := startResume(t, h)
				close(release)
				select {
				case <-resumeDone:
				case <-time.After(time.Second):
					t.Fatal("resumeDevelopmentWriters did not finish")
				}
			} else {
				w.dispatch(sub, payload, msg)
				waitFor(t, "first push queued while paused", func() bool {
					w.mu.Lock()
					defer w.mu.Unlock()
					return len(w.pendingPushes) == 1
				})
				if store.settingWrites(webPushKeysSetting) != 0 {
					t.Fatal("VAPID key was written while paused")
				}
				if d := w.delivery(sub.Device); d.FailedAt != nil || d.Error != "" {
					t.Fatalf("paused deferral noted a delivery failure: %+v", d)
				}
				sentMu.Lock()
				if len(sentErrs) != 0 {
					sentMu.Unlock()
					t.Fatalf("paused deferral invoked sent callback: %v", sentErrs)
				}
				sentMu.Unlock()
				f.none(t)

				h.resumeDevelopmentWriters()
			}

			r := f.next(t)
			got := webOpened(t, b, r)
			if got["title"] != "Deferred first push" {
				t.Fatalf("delivered push = %v, want Deferred first push", got)
			}
			if store.settingWrites(webPushKeysSetting) != 1 {
				t.Fatalf("VAPID key setting writes = %d, want 1", store.settingWrites(webPushKeysSetting))
			}
			waitFor(t, "delivery noted as OK and sent callback invoked after resume", func() bool {
				d := w.delivery(sub.Device)
				sentMu.Lock()
				n := len(sentErrs)
				sentMu.Unlock()
				return d.OKAt != nil && d.FailedAt == nil && d.Error == "" && n >= 1
			})
			sentMu.Lock()
			if len(sentErrs) != 1 || sentErrs[0] != nil {
				sentMu.Unlock()
				t.Fatalf("sent callbacks = %v, want [nil]", sentErrs)
			}
			sentMu.Unlock()
		})
	}
}

// A newer Web Push dispatch arriving after quiesce.resume() admits writes, but
// before resumeWrites() replays an older deferred push for the same
// subscription, stays chained behind the deferred queue entry and delivers second.
func TestWebPushDeferredPushNotOvertakenByPostResumeDispatch(t *testing.T) {
	f := newFakePushService(t)
	h := webPushHub(t, f)
	store := &bgWriteStore{meshStore: newMeshStore()}
	h.store = store
	w := h.push.web
	w.store = store
	w.quiesce = &h.quiesce

	b := f.browser(t, "/push/order")
	sub := webSub{Device: "web-order", Endpoint: b.Sub.Endpoint, P256DH: b.Sub.P256DH, Auth: b.Sub.Auth}
	if err := w.subscribe(sub); err != nil {
		t.Fatal(err)
	}

	if err := h.quiesce.pause(context.Background()); err != nil {
		t.Fatal(err)
	}
	msg := webpush.Message{TTL: webPushTTL, Urgency: webpush.UrgencyHigh}
	w.dispatch(sub, []byte(`{"v":1,"kind":"alert","title":"First deferred"}`), msg)
	waitFor(t, "first push deferred while paused", func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return len(w.pendingPushes) == 1
	})

	// Resume the quiescer (admitting new writes) before resumeWrites replays the
	// deferred push, then dispatch a newer push to the same subscription.
	h.quiesce.resume()
	w.dispatch(sub, []byte(`{"v":1,"kind":"alert","title":"Second post-resume"}`), msg)
	// The newer push must remain queued behind the deferred push's open done channel.
	f.none(t)

	h.push.resumeWrites()

	first := webOpened(t, b, f.next(t))
	second := webOpened(t, b, f.next(t))
	if first["title"] != "First deferred" || second["title"] != "Second post-resume" {
		t.Fatalf("delivery order = [%v, %v], want [First deferred, Second post-resume]", first["title"], second["title"])
	}
	waitFor(t, "subscription queue tail cleaned up", func() bool {
		w.queueMu.Lock()
		defer w.queueMu.Unlock()
		return len(w.tails) == 0
	})
}

type blockingDeviceSessionStore struct {
	*meshStore
	mu            sync.Mutex
	ids           []int64
	active        int
	maxConcurrent int
	onFinish      func(id int64)
}

func (s *blockingDeviceSessionStore) FinishDeviceSession(_ context.Context, id int64, _ time.Time, _ string, _ int) error {
	s.mu.Lock()
	s.active++
	if s.active > s.maxConcurrent {
		s.maxConcurrent = s.active
	}
	s.mu.Unlock()
	if s.onFinish != nil {
		s.onFinish(id)
	}
	s.mu.Lock()
	s.ids = append(s.ids, id)
	s.active--
	s.mu.Unlock()
	return nil
}

// finishDeviceSession does not block disconnect callers behind slow DB writes:
// a burst of closes returns immediately while a single tracked worker flushes
// the queue in FIFO order, and a failed pause schedules resume asynchronously.
func TestFinishDeviceSessionIsNonBlockingAndSerialized(t *testing.T) {
	t.Run("burst disconnects return immediately and flush FIFO", func(t *testing.T) {
		h := newTestHub(t)
		entered := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		store := &blockingDeviceSessionStore{
			meshStore: newMeshStore(),
			onFinish: func(id int64) {
				if id == 1 {
					once.Do(func() {
						close(entered)
						<-release
					})
				}
			},
		}
		h.store = store

		burstDone := make(chan struct{})
		go func() {
			for id := int64(1); id <= 4; id++ {
				h.finishDeviceSession(id, time.Now(), "closed", 30)
			}
			close(burstDone)
		}()
		select {
		case <-burstDone:
		case <-time.After(200 * time.Millisecond):
			t.Fatal("finishDeviceSession burst blocked behind slow FinishDeviceSession")
		}
		select {
		case <-entered:
		case <-time.After(time.Second):
			t.Fatal("background flush worker did not start")
		}

		// Second schedule call while worker is running must not spawn another worker.
		h.scheduleDeviceSessionFinishes()
		close(release)
		h.nodeWorkers.Wait()

		store.mu.Lock()
		got := slices.Clone(store.ids)
		maxConc := store.maxConcurrent
		store.mu.Unlock()
		if !slices.Equal(got, []int64{1, 2, 3, 4}) {
			t.Fatalf("finished session ids = %v, want [1 2 3 4]", got)
		}
		if maxConc != 1 {
			t.Fatalf("max concurrent FinishDeviceSession = %d, want 1", maxConc)
		}
		h.deviceFinishesMu.Lock()
		running := h.deviceFinishesRunning
		queued := len(h.deviceFinishes)
		h.deviceFinishesMu.Unlock()
		if running || queued != 0 {
			t.Fatalf("after drain: running=%v queued=%d, want false/0", running, queued)
		}
	})

	t.Run("failed pause wakes single async flush without blocking resume", func(t *testing.T) {
		h := newTestHub(t)
		entered := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		store := &blockingDeviceSessionStore{
			meshStore: newMeshStore(),
			onFinish: func(id int64) {
				if id == 10 {
					once.Do(func() {
						close(entered)
						<-release
					})
				}
			},
		}
		h.store = store

		if !h.quiesce.begin() {
			t.Fatal("initial begin failed")
		}
		var endOnce sync.Once
		endInFlight := func() { endOnce.Do(h.quiesce.end) }
		defer endInFlight()
		pauseCtx, pauseCancel := context.WithCancel(context.Background())
		defer pauseCancel()
		pauseDone := make(chan error, 1)
		go func() { pauseDone <- h.pauseDevelopmentWriters(pauseCtx) }()
		waitFor(t, "quiesce paused", func() bool {
			h.quiesce.mu.Lock()
			defer h.quiesce.mu.Unlock()
			return h.quiesce.paused
		})

		h.finishDeviceSession(10, time.Now(), "closed", 30)
		h.finishDeviceSession(11, time.Now(), "closed", 30)
		h.nodeWorkers.Wait()

		// Wait for pauseDevelopmentWriters to observe cancellation before ending
		// the in-flight write so only ctx.Done can unblock writeQuiescer.pause.
		pauseCancel()
		select {
		case err := <-pauseDone:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("pauseDevelopmentWriters error = %v, want context.Canceled", err)
			}
		case <-time.After(200 * time.Millisecond):
			t.Fatal("failed pauseDevelopmentWriters blocked on device session flush")
		}
		endInFlight()

		select {
		case <-entered:
		case <-time.After(time.Second):
			t.Fatal("failed pause did not wake pending device session flush")
		}
		close(release)
		h.nodeWorkers.Wait()

		store.mu.Lock()
		got := slices.Clone(store.ids)
		maxConc := store.maxConcurrent
		store.mu.Unlock()
		if !slices.Equal(got, []int64{10, 11}) {
			t.Fatalf("finished session ids = %v, want [10 11]", got)
		}
		if maxConc != 1 {
			t.Fatalf("max concurrent FinishDeviceSession = %d, want 1", maxConc)
		}
	})
}

// waitNoWriteInFlight waits until no write holds a quiescer turn. A request starts its async write (the token touch)
// only under a turn it takes before it answers, so once none is in flight, any write the request started has run.
func waitNoWriteInFlight(t *testing.T, h *Hub) {
	t.Helper()
	waitFor(t, "no write in flight", func() bool {
		h.quiesce.mu.Lock()
		defer h.quiesce.mu.Unlock()
		return h.quiesce.inflight == 0
	})
}

// startResume runs resumeDevelopmentWriters on a goroutine of its own and returns once that goroutine has gone as far
// as it can while the test holds a writer: it returned, or it waits on a lock inside resumeDevelopmentWriters (the
// quiescer's, which the held writer keeps). That is the interleaving the race tests exercise.
func startResume(t *testing.T, h *Hub) <-chan struct{} {
	t.Helper()
	done := make(chan struct{})
	self := make(chan string, 1)
	go func() {
		self <- goroutineID()
		h.resumeDevelopmentWriters()
		close(done)
	}()
	id := <-self
	waitFor(t, "resume to return or wait on the held writer", func() bool {
		select {
		case <-done:
			return true
		default:
		}
		return goroutineWaitsOnLockIn(id, "resumeDevelopmentWriters")
	})
	return done
}

// goroutineID is the calling goroutine's "goroutine N" as its stack trace names it.
func goroutineID() string {
	buf := make([]byte, 64)
	header, _, _ := strings.Cut(string(buf[:runtime.Stack(buf, false)]), " [")
	return header
}

// goroutineWaitsOnLockIn reports whether goroutine id is parked on a mutex (or a semaphore) with fn on its stack.
func goroutineWaitsOnLockIn(id, fn string) bool {
	buf := make([]byte, 1<<16)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	for _, g := range strings.Split(string(buf), "\n\n") {
		header, stack, _ := strings.Cut(g, "\n")
		if !strings.HasPrefix(header, id+" [") || !strings.Contains(stack, fn) {
			continue
		}
		return strings.Contains(header, "Mutex") || strings.Contains(header, "semacquire")
	}
	return false
}
