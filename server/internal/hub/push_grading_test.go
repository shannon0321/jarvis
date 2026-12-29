package hub

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/hubstore"
)

// gradingStore is the in-memory settings store plus the device-table methods newPusher and setPrefs touch.
type gradingStore struct {
	settingsStore
}

func newGradingStore() *gradingStore {
	return &gradingStore{settingsStore: settingsStore{vals: map[string][]byte{}}}
}

func (s *gradingStore) Devices(context.Context) ([]hubstore.Device, error) { return nil, nil }
func (s *gradingStore) SetDevicePrefs(context.Context, string, string, json.RawMessage) error {
	return nil
}

func (s *deviceRows) Setting(context.Context, string, any) (bool, error) { return false, nil }
func (s *deviceRows) PutSetting(context.Context, string, any) error      { return nil }

// gradingHub is a pusher with one device and an in-memory settings store.
func gradingHub(t *testing.T) *Hub {
	t.Helper()
	store := newGradingStore()
	p := newPusher(nil, t.Logf)
	p.store = store
	if err := p.setPrefs("phone", NotifyPrefs{Input: true, Done: DoneAlways}); err != nil {
		t.Fatal(err)
	}
	h := &Hub{push: p}
	setGradingClock(h, time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC))
	return h
}

func setGradingClock(h *Hub, at time.Time) {
	var clock atomic.Int64
	clock.Store(at.UnixNano())
	h.push.now = func() time.Time { return time.Unix(0, clock.Load()).UTC() }
	gradingClocks.Store(h.push, &clock)
}

var gradingClocks sync.Map // *Pusher → *atomic.Int64

func moveGradingClock(h *Hub, at time.Time) {
	c, _ := gradingClocks.Load(h.push)
	c.(*atomic.Int64).Store(at.UnixNano())
}

// gradingAttempts counts the pushes the grading let through since it was called.
func gradingAttempts(h *Hub) func() int {
	h.push.gradingMu.Lock()
	base := h.push.gradingAllowed
	h.push.gradingMu.Unlock()
	return func() int {
		h.push.gradingMu.Lock()
		defer h.push.gradingMu.Unlock()
		return int(h.push.gradingAllowed - base)
	}
}

func gradingNotification(level, key, title string) assistantwire.Notification {
	return assistantwire.Notification{
		ID: "ntf_" + randomHex(8), Kind: assistantwire.NotifyPush, Subtitle: "Persona",
		Title: title, Body: "body of " + title, Level: level, RelatedKey: key,
	}
}

// With the switch off every push goes out, whatever level it carries: existing behavior is unchanged.
func TestPushGradingOffPushesEverything(t *testing.T) {
	h := gradingHub(t)
	attempts := gradingAttempts(h)
	for _, level := range []string{assistantwire.LevelP0, assistantwire.LevelP1, assistantwire.LevelP2} {
		if err := h.deliverPush(gradingNotification(level, "key-"+level, "card "+level)); err != nil {
			t.Fatal(err)
		}
	}
	if attempts() != 3 {
		t.Fatalf("got %d pushes with ln mode off, want 3", attempts())
	}
}

// P0 always interrupts: the 12-hour check runs after the level, so no earlier push with the same key swallows what the
// owner must do or decide themself. Its key then keeps a lower-level push about the same thing quiet.
func TestQuietP0IsNeverSwallowedByTheSameKey(t *testing.T) {
	h := gradingHub(t)
	if err := h.push.setPushGrading(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	attempts := gradingAttempts(h)
	const pr = "https://example.test/pulls/12"
	for i := range 3 {
		if err := h.deliverPush(gradingNotification(assistantwire.LevelP0, pr, "decision "+string(rune('1'+i)))); err != nil {
			t.Fatal(err)
		}
	}
	if attempts() != 3 {
		t.Fatalf("got %d pushes for three P0 pushes with one key, want 3", attempts())
	}
	out, err := h.deliverPushFrom("", gradingNotification(assistantwire.LevelP2, pr, "background about the PR"))
	if err != nil {
		t.Fatal(err)
	}
	if attempts() != 3 || heldOf(out) != interceptReasonDedup {
		t.Fatalf("after the P0: %d pushes, held %q; want the P2 held as a repeat", attempts(), heldOf(out))
	}
}

// After the 12-hour window the same key may push again.
func TestPushGradingDedupWindowExpires(t *testing.T) {
	h := gradingHub(t)
	if err := h.push.setPushGrading(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	attempts := gradingAttempts(h)
	key := "todo:42"
	if err := h.deliverPush(gradingNotification(assistantwire.LevelP0, key, "first")); err != nil {
		t.Fatal(err)
	}
	base := h.push.now()
	moveGradingClock(h, base.Add(12*time.Hour+time.Minute))
	if err := h.deliverPush(gradingNotification(assistantwire.LevelP0, key, "second")); err != nil {
		t.Fatal(err)
	}
	if attempts() != 2 {
		t.Fatalf("got %d pushes across the 12-hour window, want 2", attempts())
	}
}

// P2 never alerts in ln mode.
func TestPushGradingP2IsSilent(t *testing.T) {
	h := gradingHub(t)
	if err := h.push.setPushGrading(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	attempts := gradingAttempts(h)
	out, err := h.deliverPushFrom("", gradingNotification(assistantwire.LevelP2, "subject-1", "background news"))
	if err != nil {
		t.Fatal(err)
	}
	if attempts() != 0 || heldOf(out) != interceptReasonP2 {
		t.Fatalf("a P2 push alerted %d times (held=%q), want 0 / %s", attempts(), heldOf(out), interceptReasonP2)
	}
}

// P1 is held for the briefing rather than alerting.
func TestPushGradingP1Held(t *testing.T) {
	h := gradingHub(t)
	if err := h.push.setPushGrading(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	attempts := gradingAttempts(h)
	out, err := h.deliverPushFrom("", gradingNotification(assistantwire.LevelP1, "p1-card", "card one"))
	if err != nil {
		t.Fatal(err)
	}
	if attempts() != 0 || heldOf(out) != interceptReasonP1 {
		t.Fatalf("P1 alerted %d times (held=%q), want 0 / %s", attempts(), heldOf(out), interceptReasonP1)
	}
}

// A push without an explicit level is derived from its kind: cards and decisions P0, finished turns P2, other
// assistant alerts P1.
func TestPushGradingLevelDerivedFromKind(t *testing.T) {
	cases := map[string]string{
		assistantwire.NotifyInput:  assistantwire.LevelP0,
		assistantwire.NotifyDecide: assistantwire.LevelP0,
		assistantwire.NotifyReply:  assistantwire.LevelP0,
		assistantwire.NotifyDone:   assistantwire.LevelP2,
		assistantwire.NotifyPush:   assistantwire.LevelP1,
	}
	for kind, want := range cases {
		if got := levelFor(kind, ""); got != want {
			t.Errorf("levelFor(%q) = %q, want %q", kind, got, want)
		}
		if got := levelFor(kind, assistantwire.LevelP0); got != assistantwire.LevelP0 {
			t.Errorf("an explicit level was overridden for kind %q: %q", kind, got)
		}
	}
}

// A decision is P0: it rings every time it is pushed, the same round's reminder too, and a new round (asked again).
func TestPushGradingDecisionRoundsRingAgain(t *testing.T) {
	h := gradingHub(t)
	if err := h.push.setPushGrading(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	attempts := gradingAttempts(h)
	todo := assistantwire.NotifyTodo{ID: "todo_1", AskedAt: time.Date(2026, 11, 14, 9, 0, 0, 0, time.UTC), Recommend: "ok"}
	h.notifyDecide("", "", "", "", "decide", "body", todo)
	h.notifyDecide("", "", "", "", "decide", "body", todo)
	todo.AskedAt = todo.AskedAt.Add(time.Hour)
	h.notifyDecide("", "", "", "", "decide again", "body", todo)
	if attempts() != 3 {
		t.Fatalf("got %d decision pushes, want 3 (P0 is never held as a repeat)", attempts())
	}
}

// Concurrent pushes with one key: every P0 passes, and every lower-level one racing them is held, never alerted.
func TestPushGradingDedupIsAtomic(t *testing.T) {
	h := gradingHub(t)
	if err := h.push.setPushGrading(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var p0, low atomic.Int32
	for i := range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			level := assistantwire.LevelP0
			if i%2 == 1 {
				level = assistantwire.LevelP2
			}
			if ok, _ := h.push.applyPushGrading(pushPolicy{level: level, relatedKey: "same"}); ok && level == assistantwire.LevelP0 {
				p0.Add(1)
			} else if ok {
				low.Add(1)
			}
		}()
	}
	wg.Wait()
	if p0.Load() != 16 || low.Load() != 0 {
		t.Fatalf("%d P0 and %d P2 passed, want 16 and 0", p0.Load(), low.Load())
	}
}

// Review fix: a background refresh that read the old value before a setPushGrading does not undo it.
func TestPushGradingStaleRefreshDoesNotUndoSet(t *testing.T) {
	h := gradingHub(t)
	p := h.push
	p.gradingMu.Lock()
	started := p.gradingVersion // a refresh starts and reads "off"
	p.gradingRefreshing = true
	p.gradingMu.Unlock()
	if err := p.setPushGrading(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	st := p.store.(*gradingStore)
	st.mu.Lock()
	st.vals[gradingSwitchSettingKey] = []byte("false") // what the slow read saw
	st.mu.Unlock()
	p.refreshPushGrading(started)
	if !p.pushGradingOn() {
		t.Fatal("a stale refresh turned the switch back off")
	}
}
