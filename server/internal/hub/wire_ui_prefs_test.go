package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/uiprefs"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// wireUIPrefs pins the browser preferences (the default manager's GET /api/v1/ui/prefs and its ui_prefs event, as the hub
// passes it on) and the hub's locale event, each from its producer.
func wireUIPrefs(t *testing.T, add wireAdder) {
	t.Helper()
	h := newTestHub(t)
	app := &client{out: make(chan []byte, 4)}
	addTestClient(h, app)
	mux := http.NewServeMux()
	var events []json.RawMessage
	store := &settingsStore{vals: map[string][]byte{}}
	uiprefs.New(uiprefs.Dependencies{
		Store: func() uiprefs.Store { return store },
		Event: func(_ context.Context, ev map[string]any) {
			raw, _ := json.Marshal(ev) // as the assistant's Service.event sends it
			events = append(events, raw)
		},
		Handle: func(pattern string, fn http.HandlerFunc) { mux.HandleFunc(pattern, fn) },
		Now:    func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) },
	})
	call := func(method, body string) json.RawMessage {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, "/api/v1/ui/prefs", strings.NewReader(body)))
		return wireBody(t, w, http.StatusOK)
	}
	call("PUT", `{"revision":0,"prefs":{"theme":"dark","terminal":{"font_size":15,"cursor_style":"bar"},"diff":{"mode":"split"},`+
		`"model_favorites":{"agent":[{"uid":"fav-1","provider":"example","model":"example-large","effort":"high","speed":"ultrafast"}]}}}`)
	add("ui_prefs", "ui_prefs_document", "The browser preferences every app follows: one document with a revision; a field left out is each app's default.", "ui_prefs",
		call("GET", ""), map[string]any{"/revision": 1, "/prefs/theme": "dark", "/prefs/terminal/font_size": 15, "/prefs/model_favorites/assistant": []any{}, "/prefs/model_favorites/agent/0/speed": "ultrafast"},
		"server/internal/assistant/uiprefs/domain.go: Domain.getPrefs", "server/internal/assistantwire/ui_prefs.go: UIPrefsDoc")
	if len(events) != 1 {
		t.Fatalf("ui_prefs events: %d", len(events))
	}
	if err := h.relayBroadcastFrom(assistantwire.AssistantID, events[0]); err != nil {
		t.Fatal(err)
	}
	add("ui_prefs", "ui_prefs_event", "A change of the browser preferences, the whole document at its new revision, as the hub passes the manager's event on.", "event",
		wireReceive(t, app), map[string]any{"/type": "ui_prefs", "/revision": 1, "/prefs/diff/mode": "split"},
		"server/internal/assistant/uiprefs/domain.go: Domain.update", "server/internal/hub/bus_broadcast.go: relayBroadcastFrom")
	h.userLangChanged(i18n.En)
	add("ui_prefs", "locale_event", "The user's language changed; apps that follow the account switch to it.", "event",
		wireReceive(t, app), map[string]any{"/type": "locale", "/locale": "en"}, "server/internal/hub/locale.go: Hub.userLangChanged")
}
