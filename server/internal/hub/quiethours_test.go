package hub

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestQuietHoursWindow(t *testing.T) {
	tokyo, err := time.LoadLocation("Asia/Tokyo")
	if err != nil {
		t.Skip("no tzdata:", err)
	}
	at := func(hh, mm int) time.Time { return time.Date(2026, 11, 6, hh, mm, 0, 0, time.UTC) }
	for _, tc := range []struct {
		name string
		q    QuietHours
		t    time.Time
		loc  *time.Location
		want bool
	}{
		{"off", QuietHours{Start: "00:00", End: "23:59"}, at(12, 0), time.UTC, false},
		{"same day inside", QuietHours{Enabled: true, Start: "13:00", End: "15:00"}, at(14, 0), time.UTC, true},
		{"same day end is outside", QuietHours{Enabled: true, Start: "13:00", End: "15:00"}, at(15, 0), time.UTC, false},
		{"start is inside", QuietHours{Enabled: true, Start: "13:00", End: "15:00"}, at(13, 0), time.UTC, true},
		{"across midnight, late", QuietHours{Enabled: true, Start: "23:00", End: "07:00"}, at(23, 30), time.UTC, true},
		{"across midnight, early", QuietHours{Enabled: true, Start: "23:00", End: "07:00"}, at(6, 59), time.UTC, true},
		{"across midnight, day", QuietHours{Enabled: true, Start: "23:00", End: "07:00"}, at(12, 0), time.UTC, false},
		{"start equals end is no window", QuietHours{Enabled: true, Start: "07:00", End: "07:00"}, at(7, 0), time.UTC, false},
		// 15:00 UTC is 00:00 in Tokyo.
		{"the fallback zone", QuietHours{Enabled: true, Start: "23:00", End: "07:00"}, at(15, 0), tokyo, true},
		{"its own zone over the fallback", QuietHours{Enabled: true, Start: "23:00", End: "07:00", TZ: "UTC"}, at(15, 0), tokyo, false},
		// No zone at all reads UTC, whatever the machine's zone is (#5878).
		{"no zone at all, inside in UTC", QuietHours{Enabled: true, Start: "13:00", End: "15:00"}, at(14, 0), nil, true},
		{"no zone at all, outside in UTC", QuietHours{Enabled: true, Start: "13:00", End: "15:00"}, at(16, 0), nil, false},
		{"bad times", QuietHours{Enabled: true, Start: "25:00", End: "07:00"}, at(1, 0), time.UTC, false},
	} {
		if got := tc.q.activeAt(tc.t, tc.loc); got != tc.want {
			t.Errorf("%s: activeAt = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestQuietHoursValidate(t *testing.T) {
	for _, q := range []QuietHours{
		{},
		{Start: "23:00", End: "07:00"},
		{Enabled: true, Start: "00:00", End: "23:59", TZ: "UTC"},
	} {
		if err := q.validate(); err != nil {
			t.Errorf("%+v: %v", q, err)
		}
	}
	for _, q := range []QuietHours{
		{Start: "", End: "07:00"},
		{Enabled: true},
		{Start: "7:00", End: "08:00"},
		{Start: "24:00", End: "08:00"},
		{Start: "23:60", End: "08:00"},
		{Start: "23:00", End: "08:00", TZ: "Not/AZone"},
	} {
		if q.validate() == nil {
			t.Errorf("%+v passed", q)
		}
	}
}

// The prefs API carries quiet hours: off before any are set, a bad window refused, a good one stored.
func TestQuietHoursPrefsAPI(t *testing.T) {
	h := newTestHub(t)
	mux := h.routes()
	code, got := call(t, mux, "GET", "/api/v1/devices/phone-q/prefs", h.cfg.Token, "")
	if code != 200 {
		t.Fatal(code, got)
	}
	if q, _ := got["quiet"].(map[string]any); q["enabled"] != false || q["start"] != "" || q["end"] != "" {
		t.Fatalf("default quiet = %v", got["quiet"])
	}
	if code, _ := call(t, mux, "PUT", "/api/v1/devices/phone-q/prefs", h.cfg.Token, `{"quiet":{"enabled":true,"start":"9pm","end":"07:00"}}`); code != 400 {
		t.Fatalf("a bad window: %d", code)
	}
	if code, _ := call(t, mux, "PUT", "/api/v1/devices/phone-q/prefs", h.cfg.Token, `{"quiet":{"enabled":true,"start":"22:30","end":"06:45","tz":"UTC"}}`); code != 200 {
		t.Fatalf("a good window: %d", code)
	}
	// Only quiet was sent: the rest stays as it was.
	if p := h.push.prefs("phone-q"); p.Quiet != (QuietHours{Enabled: true, Start: "22:30", End: "06:45", TZ: "UTC"}) || !p.Input || p.Done != DoneLong {
		t.Fatalf("stored prefs = %+v", p)
	}
}

// A window stored before it was checked comes back off.
func TestQuietHoursStoredBadWindowIsOff(t *testing.T) {
	p := devicePrefs(json.RawMessage(`{"quiet":{"enabled":true,"start":"late","end":"07:00"}}`))
	if p.Quiet != (QuietHours{}) {
		t.Fatalf("quiet = %+v", p.Quiet)
	}
}

// On the WebSocket: the finished one is not sent inside the window, the card is marked quiet.
func TestQuietHoursWS(t *testing.T) {
	c := &client{device: "test-device", out: make(chan []byte, 8)}
	h := &Hub{clients: map[*client]struct{}{c: {}}, push: newPusher(nil, t.Logf)}
	h.push.now = func() time.Time { return time.Date(2026, 11, 6, 23, 30, 0, 0, time.UTC) }
	h.onClientMessage(context.Background(), c, []byte(`{"type":"client_hello","features":["ws_notify"]}`))
	<-c.out // client_hello_ack
	if err := h.push.setPrefs(c.device, NotifyPrefs{Input: true, Done: DoneAlways,
		Quiet: QuietHours{Enabled: true, Start: "23:00", End: "07:00", TZ: "UTC"}}); err != nil {
		t.Fatal(err)
	}
	next := func() map[string]any {
		t.Helper()
		select {
		case raw := <-c.out:
			var m map[string]any
			_ = json.Unmarshal(raw, &m)
			return m
		default:
			return nil
		}
	}
	h.notifyDone(assistantwire.AssistantID, "done", "m", "box", "s", "finished", "", pushWants{Kind: "done", Took: time.Hour, Long: time.Minute})
	if m := next(); m != nil {
		t.Fatalf("finished inside the window: %v", m)
	}
	h.notifyInteraction(assistantwire.AssistantID, proto.Interaction{ID: "ix1", MachineID: "m", SessionID: "s", Kind: proto.IxQuestion, Summary: "pick"}, "box", false)
	if m := next(); m["kind"] != "interaction" || m["quiet"] != true {
		t.Fatalf("card inside the window: %v", m)
	}
	h.notifyDone(assistantwire.AssistantID, "assistant", "", "Persona", "s", "reminder", "now", pushWants{})
	if m := next(); m["kind"] != "assistant" || m["quiet"] != nil {
		t.Fatalf("reminder inside the window: %v", m)
	}
}
