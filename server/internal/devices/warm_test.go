package devices

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Shown says whether a machine's list is its node's, and until when it is shown as before while its node is away
// (the assistant's direction sessions read it, #11458): no list yet on a connection is not an empty list, and the
// reconnect grace says when it ends.
func TestShownListedAndUntil(t *testing.T) {
	h := newTestDevices(t)
	m := newMachine(h, MachineConfig{ID: "box", Name: "box"})
	m.reconnectGrace = time.Hour // this machine's own; the test ends long before it
	h.addEntry(m)
	m.mu.Lock()
	m.online = true
	m.mu.Unlock()
	if s, ok := h.Shown("box"); !ok || s.Listed || !s.Until.IsZero() {
		t.Fatalf("connected with no list yet: %+v, %v", s, ok)
	}
	m.mu.Lock()
	m.sessions, m.sessionsListed = []proto.Session{}, true
	m.mu.Unlock()
	if s, _ := h.Shown("box"); !s.Listed || !s.Until.IsZero() {
		t.Fatalf("an empty list given: %+v", s)
	}
	m.detach(errors.New("node exited"), false)
	if s, _ := h.Shown("box"); !s.Listed || !s.Until.After(time.Now()) || !m.snapshot().Online {
		t.Fatalf("within the reconnect grace: %+v", s)
	}
	if _, ok := h.Shown("nobody"); ok {
		t.Fatal("a machine there is none of")
	}
}

// slowWarm is a store whose hand-over from the last manager takes a while to read, as megabytes of sessions do.
type slowWarm struct {
	*memStore
	reading chan struct{} // closed once it is being read
	read    chan struct{} // closed to let the read finish
}

func (s *slowWarm) TakeSetting(ctx context.Context, key string, out any) (bool, error) {
	if key == warmKey {
		close(s.reading)
		<-s.read
	}
	return s.memStore.TakeSetting(ctx, key, out)
}

// The hub answers a starting manager within moments, often while Run still reads what the last manager handed over. The
// computers it names start from that hand-over all the same: without it they had no sessions until their nodes had
// listed them, and for half a minute after every release nobody could tell a computer that lists nothing yet from one
// that runs nothing.
func TestComputersNamedWhileTheHandOverIsReadStartFromIt(t *testing.T) {
	st := &slowWarm{memStore: newMemStore(), reading: make(chan struct{}), read: make(chan struct{})}
	if err := st.PutSetting(t.Context(), warmKey, savedWarm{SavedAt: time.Now(), Machines: map[string]warmMachine{
		"box": {Sessions: []proto.Session{{SessionID: "s1", Status: proto.StatusWorking}}}}}); err != nil {
		t.Fatal(err)
	}
	d := New(Options{Hub: &fakeHost{}, Store: st})
	ctx, cancel := context.WithCancel(t.Context())
	stopped := make(chan struct{})
	go func() { defer close(stopped); _ = d.Run(ctx) }()
	defer func() { cancel(); <-stopped }()

	<-st.reading
	d.Configure(devicewire.Config{HubID: "hub-test", Machines: []json.RawMessage{linkEntryOf("box")}})
	close(st.read)
	<-d.ready
	list, ok := d.Sessions("box")
	if !ok || len(list) != 1 || list[0].SessionID != "s1" {
		t.Fatalf("sessions after the start = %+v, %v; want the one handed over", list, ok)
	}
	if shown, _ := d.Shown("box"); !shown.Listed || !shown.Until.After(time.Now()) {
		t.Fatalf("shown = %+v, want as before the restart for a while", shown)
	}
}

func TestTemporaryInventoryJoinsOnlyTheCurrentList(t *testing.T) {
	d := newTestDevices(t)
	m := newMachine(d, MachineConfig{ID: "box"})
	d.addEntry(m)
	m.online = true
	m.sessions = []proto.Session{} // the predecessor's warm display
	m.sessionsReady = make(chan struct{})
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := d.AwaitTemporaryInventory(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("accepted warm inventory: %v", err)
	}
	close(m.sessionsReady)
	if err := d.AwaitTemporaryInventory(t.Context()); err != nil || d.ReloadBlocker() == "" {
		t.Fatal("completion without a successful list authorized reload")
	}
	m.sessionsListed = true
	if why := d.ReloadBlocker(); why != "" {
		t.Fatalf("fresh empty list blocked: %s", why)
	}
}
