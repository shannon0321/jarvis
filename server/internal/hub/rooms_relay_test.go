package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/hubstore"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

const relayedRoomSync = "/api/v1/a2a/rooms/room_0123456789abcdef01234567/sync"

// A colleague's call waits at the manager until there is news. When the colleague leaves, the manager's wait ends too.
func TestTheManagerStopsWaitingWithTheColleague(t *testing.T) {
	h, srv, store := newBusHub(t)
	if err := store.CreateDeviceToken(t.Context(), hubstore.DeviceToken{ID: "dev_link", Role: roleScoped, Kind: "other", Name: "Link",
		Scopes: []string{"a2a.room:room_0123456789abcdef01234567"}}, hashToken("jd_link")); err != nil {
		t.Fatal(err)
	}
	waiting, stopped := make(chan string, 1), make(chan struct{})
	manager := dialRawBusWith(t, srv, busToken(t, h, assistantwire.AssistantID, "Friday"), func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		if method != assistantwire.MethodHTTP {
			return nil, &rpc.Error{Code: "no_such_thing", Message: method}
		}
		var req assistantwire.HTTPRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, err
		}
		waiting <- req.Path
		select {
		case <-ctx.Done():
			close(stopped)
		case <-time.After(time.Minute): // far over the test's own wait below
		}
		return assistantwire.HTTPResponse{}, nil
	})
	if err := manager.call(assistantwire.MethodHello, map[string]any{"id": assistantwire.AssistantID}, nil); err != nil {
		t.Fatal(err)
	}
	eventually(t, 5*time.Second, "the manager connected", func() bool { return h.busConnOf(assistantwire.AssistantID) != nil })

	ctx, leave := context.WithCancel(context.Background())
	defer leave()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+relayedRoomSync, strings.NewReader(`{"v":1,"wait":25}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer jd_link")
	left := make(chan struct{})
	go func() {
		defer close(left)
		if res, err := srv.Client().Do(req); err == nil {
			t.Errorf("answered %d before the caller left", res.StatusCode)
			_ = res.Body.Close()
		}
	}()
	select {
	case path := <-waiting:
		if path != relayedRoomSync {
			t.Fatalf("relayed %q", path)
		}
	case <-left:
		t.Fatal("the call never reached the manager")
	}
	// A waiting answer holds up no pause of the hub's writes.
	pause, done := context.WithTimeout(context.Background(), time.Second)
	defer done()
	if err := h.quiesce.pause(pause); err != nil {
		t.Errorf("a pause waits for the colleague's call: %v", err)
	}
	h.quiesce.resume()
	leave()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the manager still waits for a caller that left")
	}
	<-left
}

// The hub logs a request that took long, except one whose answer waits for news.
func TestAWaitingRouteIsNoSlowRequest(t *testing.T) {
	h := newTestHub(t)
	h.routes()
	sync := httptest.NewRequest(http.MethodPost, relayedRoomSync, nil)
	other := httptest.NewRequest(http.MethodPost, "/api/v1/rooms", nil)
	if h.slow(sync, time.Minute) || !h.slow(other, time.Minute) || h.slow(other, time.Second) {
		t.Fatal("a waiting answer and only that one is not slow however long it takes")
	}
}

// A colleague's app draws the face only when every app can: the hello names the pixel faces alone.
func TestTheHelloNamesOnlyAFaceEveryAppDraws(t *testing.T) {
	h := newTestHub(t)
	h.store = &settingsStore{vals: map[string][]byte{}}
	for _, c := range []struct{ chosen, named string }{
		{"persona-bob", "persona-bob"}, {"persona-cap", "persona-cap"}, {"persona", ""}, {"persona-mochi", ""}, {"their-own-picture", ""},
	} {
		if _, err := h.chooseLook(t.Context(), c.chosen, h.looks()); err != nil {
			t.Fatal(err)
		}
		hello, err := assistantLink{h}.Hello(t.Context())
		if err != nil || hello.AssistantLook != c.named {
			t.Fatalf("chose %s: the hello names %q (%v), want %q", c.chosen, hello.AssistantLook, err, c.named)
		}
	}
}
