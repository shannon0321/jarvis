package cuadriver

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type fakeClock struct {
	mu     sync.Mutex
	at     time.Time
	timers []*fakeTimer
}

type fakeTimer struct {
	at      time.Time
	f       func()
	stopped bool
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *fakeClock) AfterFunc(d time.Duration, f func()) func() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeTimer{at: c.at.Add(d), f: f}
	c.timers = append(c.timers, t)
	return func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		was := !t.stopped
		t.stopped = true
		return was
	}
}

// advance moves the clock and runs the timers due, in the caller's goroutine.
func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.at = c.at.Add(d)
	var due []*fakeTimer
	for _, t := range c.timers {
		if !t.stopped && !t.at.After(c.at) {
			t.stopped = true
			due = append(due, t)
		}
	}
	c.mu.Unlock()
	for _, t := range due {
		t.f()
	}
}

type fakeDriver struct{ ended []string }

func (d *fakeDriver) EndSession(_ context.Context, label string) error {
	d.ended = append(d.ended, label)
	return nil
}

func fixture() (*Registry, *fakeDriver, *fakeClock) {
	driver := &fakeDriver{}
	clock := &fakeClock{at: time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)}
	return New(Dependencies{Driver: driver, Clock: clock}), driver, clock
}

func label(name string) json.RawMessage { return json.RawMessage(`{"session":"` + name + `"}`) }

func TestAFailedOwnerTurnEndsItsDriverSessionAfterTheGraceAndFreesTheLabel(t *testing.T) {
	t.Parallel()
	r, driver, clock := fixture()
	if why := r.Call("worker-a", "start_session", label("checkout")); why != "" {
		t.Fatal(why)
	}
	if why := r.Call("worker-b", "start_session", label("checkout")); !strings.Contains(why, "another agent session") {
		t.Fatalf("a second owner took a held label: %q", why)
	}
	if why := r.Call("worker-b", "end_session", label("checkout")); why == "" {
		t.Fatal("a second owner ended a held label")
	}
	r.Observe([]proto.Session{{SessionID: "worker-a", Status: proto.StatusIdle, TurnError: "upstream inline media budget exceeded"}})
	clock.advance(DefaultGrace - time.Second)
	if len(driver.ended) != 0 {
		t.Fatalf("ended inside the grace: %v", driver.ended)
	}
	clock.advance(time.Second)
	if !slices.Equal(driver.ended, []string{"checkout"}) {
		t.Fatalf("driver sessions ended: %v", driver.ended)
	}
	if why := r.Call("worker-b", "start_session", label("checkout")); why != "" {
		t.Fatalf("the freed label was refused: %q", why)
	}
}

func TestATurnResumedWithinTheGraceKeepsTheDriverSession(t *testing.T) {
	t.Parallel()
	r, driver, clock := fixture()
	r.Call("worker-a", "start_session", label("checkout"))
	r.Observe([]proto.Session{{SessionID: "worker-a", Status: proto.StatusIdle, TurnError: "503 service unavailable"}})
	clock.advance(DefaultGrace / 2)
	r.Observe([]proto.Session{{SessionID: "worker-a", Status: proto.StatusWorking}})
	clock.advance(DefaultGrace)
	if len(driver.ended) != 0 {
		t.Fatalf("a resumed owner lost its driver session: %v", driver.ended)
	}
	// Its session going away later still ends it.
	r.Observe(nil)
	clock.advance(DefaultGrace)
	if !slices.Equal(driver.ended, []string{"checkout"}) {
		t.Fatalf("an ended owner kept its driver session: %v", driver.ended)
	}
}

func TestAnOwnerEndingItsSessionAndAnIdleLabelReleaseIt(t *testing.T) {
	t.Parallel()
	r, driver, clock := fixture()
	r.Call("worker-a", "start_session", label("one"))
	if why := r.Call("worker-a", "end_session", label("one")); why != "" {
		t.Fatal(why)
	}
	if why := r.Call("worker-b", "start_session", label("one")); why != "" {
		t.Fatalf("a label its owner ended stayed held: %q", why)
	}
	r.Call("worker-a", "start_session", label("two"))
	clock.advance(DriverIdle)
	if why := r.Call("worker-b", "start_session", label("two")); why != "" {
		t.Fatalf("a label the driver has ended by itself stayed held: %q", why)
	}
	if why := r.Call("worker-a", "click", nil); why != "" || len(driver.ended) != 0 {
		t.Fatalf("an unlabelled call: %q, ended %v", why, driver.ended)
	}
	var none *Registry
	if why := none.Call("worker-a", "start_session", label("x")); why != "" {
		t.Fatal("a node without a registry refused a call")
	}
	none.Observe(nil)
}

// An owner whose turn failed can run again on the next connection, which this registry does not see: closing it with
// its connection leaves the driver session alone.
func TestAClosedRegistryEndsNoSession(t *testing.T) {
	r, driver, clock := fixture()
	if why := r.Call("owner", "start_session", json.RawMessage(`{"session":"desk"}`)); why != "" {
		t.Fatal(why)
	}
	r.Observe(nil) // the owner is gone from the list: the grace runs
	r.Close()
	r.Call("owner", "start_session", json.RawMessage(`{"session":"late"}`))
	r.Observe(nil)
	clock.advance(2 * DefaultGrace)
	if len(driver.ended) != 0 {
		t.Fatalf("ended %v after its connection was gone", driver.ended)
	}
}
