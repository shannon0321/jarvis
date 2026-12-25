package hub

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
)

func TestExtensionAuthLanguageAndReplay(t *testing.T) {
	h := newTestHub(t)
	clients := map[i18n.Lang]*client{}
	h.clients = map[*client]struct{}{}
	for _, l := range []i18n.Lang{i18n.En, i18n.ZhHans} {
		c := &client{hub: h, out: make(chan []byte, 8), acceptLang: l}
		clients[l] = c
		addTestClient(h, c)
	}
	canonical := map[string]any{"type": "extension_auth", "extension": "example", "hub_auth_message": true,
		"auth": map[string]any{"title": "Author title", "state": "error", "message": "not answering"}}
	h.broadcast(canonical)
	read := func(c *client, l i18n.Lang) {
		t.Helper()
		select {
		case raw := <-c.out:
			var ev struct {
				Type  string                                 `json:"type"`
				Seq   int64                                  `json:"event_seq"`
				Owned *bool                                  `json:"hub_auth_message"`
				Auth  struct{ Title, State, Message string } `json:"auth"`
			}
			if err := json.Unmarshal(raw, &ev); err != nil {
				t.Fatal(err)
			}
			if ev.Type != "extension_auth" || ev.Seq != 1 || ev.Owned != nil || ev.Auth.Title != "Author title" || ev.Auth.Message != i18n.T(l, "extension-status.not_answering") {
				t.Fatalf("%s: %s", l, raw)
			}
		case <-time.After(time.Second):
			t.Fatal("auth event was not delivered")
		}
	}
	for l, c := range clients {
		read(c, l)
	}
	for _, l := range []i18n.Lang{i18n.En, i18n.ZhHans} {
		resumed := &client{hub: h, out: make(chan []byte, 8), acceptLang: l}
		h.mu.Lock()
		h.helloLocked(resumed, map[string]any{"type": "hello"}, h.events.stream, 0, true)
		h.mu.Unlock()
		<-resumed.out
		read(resumed, l)
	}
}
