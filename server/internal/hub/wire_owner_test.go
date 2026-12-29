package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/owner"
)

// wireOwner pins the owner's name, team, photo and colour: PUT /api/v1/assistant/owner's answer and the assistant_owner event
// as the hub passes it on for another manager than the assistant it starts, each from its producer.
func wireOwner(t *testing.T, add wireAdder) {
	t.Helper()
	h := newTestHub(t)
	app := &client{out: make(chan []byte, 4)}
	addTestClient(h, app)
	mux := http.NewServeMux()
	var events []json.RawMessage
	store := &settingsStore{vals: map[string][]byte{}}
	owner.New(owner.Dependencies{
		Store:      func() owner.Store { return store },
		Configured: func(context.Context) string { return "Alice" },
		Event: func(_ context.Context, ev map[string]any) {
			raw, _ := json.Marshal(ev) // as the assistant's Service.event sends it
			events = append(events, raw)
		},
		Handle: func(pattern string, fn http.HandlerFunc) { mux.HandleFunc(pattern, fn) },
	})
	// A 64 px square JPEG's header is all the server reads of a photo.
	const photo = "data:image/jpeg;base64,/9j/2wCEABsSFBcUERsXFhceHBsgKEIrKCUlKFE6PTBCYFVlZF9VXVtqeJmBanGQc1tdhbWGkJ6jq62rZ4C8ybqmx5moq6QBHB4eKCMoTisrTqRuXW6kpKSkpKSkpKSkpKSkpKSkpKSkpKSkpKSkpKSkpKSkpKSkpKSkpKSkpKSkpKSkpKSkpP/AAAsIAEAAQAEBEQD/xADSAAABBQEBAQEBAQAAAAAAAAAAAQIDBAUGBwgJCgsQAAIBAwMCBAMFBQQEAAABfQECAwAEEQUSITFBBhNRYQcicRQygZGhCCNCscEVUtHwJDNicoIJChYXGBkaJSYnKCkqNDU2Nzg5OkNERUZHSElKU1RVVldYWVpjZGVmZ2hpanN0dXZ3eHl6g4SFhoeIiYqSk5SVlpeYmZqio6Slpqeoqaqys7S1tre4ubrCw8TFxsfIycrS09TV1tfY2drh4uPk5ebn6Onq8fLz9PX29/j5+v/aAAgBAQAAPwDmaKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKK/9k="
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/assistant/owner", strings.NewReader(`{"name":"Alice","team":"Order storage","photo":"`+photo+`","assistant_photo":"`+photo+`"}`)))
	add("owner", "assistant_owner_saved", "The owner as saved: the name in effect, the team, both photos, the colour the person and the assistant share, and that a name was chosen.", "owner",
		wireBody(t, w, http.StatusOK), map[string]any{"/name": "Alice", "/team": "Order storage", "/chosen": true, "/photo": photo},
		"server/internal/assistant/owner/domain.go: Domain.put", "server/internal/assistantwire/owner.go: Owner")
	if len(events) != 1 {
		t.Fatalf("assistant_owner events: %d", len(events))
	}
	if err := h.relayBroadcastFrom("m-abc123", events[0]); err != nil {
		t.Fatal(err)
	}
	add("owner", "assistant_owner_event", "The owner changed: the whole owner, so that the page reads nothing again, with the manager it is about.", "event",
		wireReceive(t, app), map[string]any{"/type": "assistant_owner", "/owner/name": "Alice", "/owner/team": "Order storage", "/manager": "m-abc123"},
		"server/internal/assistant/owner/domain.go: Domain.Set", "server/internal/hub/bus_broadcast.go: relayBroadcastFrom")
}
