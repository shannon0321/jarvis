package hub

import (
	"encoding/json"
	"math/rand/v2"
	"net/http"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/hub/itemview"
	"github.com/shannon0321/jarvis/server/internal/hub/userlang"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// clientMeta is what a client says about itself in client_hello.
// All access is protected by client.mu; identity here never replaces the authenticated device or role.
type clientMeta struct {
	DeviceID string          `json:"device_id"`
	Platform string          `json:"platform"`
	Version  string          `json:"version"`
	Build    json.RawMessage `json:"build"`
	// Locale: the interface language the client shows (zh-Hans / en / ja, AGENTS/protocol/i18n.md); kept when a later hello omits it.
	Locale string `json:"locale"`
	// Whether Locale follows the user's language or is the device's own, and the user's language chosen on it (userlang.Report).
	LocaleScope string `json:"locale_scope"`
	UserLocale  string `json:"user_locale"`
	OS          struct {
		Name    string `json:"name"`
		Version string `json:"version"`
		SDK     int    `json:"sdk"`
	} `json:"os"`
	features  map[string]bool
	heartbeat heartbeatConfig
	updates   chan heartbeatConfig
	done      <-chan struct{}
}

type heartbeatConfig struct {
	Interval    int `json:"interval"`
	PongTimeout int `json:"pong_timeout"`
	negotiated  bool
}

func defaultHeartbeat() heartbeatConfig {
	return heartbeatConfig{Interval: 20, PongTimeout: 15}
}

// featureCardRing: the client draws a ```persona-card of type ring (#3068). A client declares it in client_hello's
// features, or on a REST request in the X-Persona-Features header (comma-separated); a REST request without the
// header also counts when it matches a connection of the same device, platform and version that declared it.
//
// Every other client gets each ring rewritten on its way out (cardCompatItems): a ring the apps can draw becomes a
// persona-view of the same parts (ringReplacement), which every app has drawn since before #3068; one they cannot
// becomes Markdown (the title in bold, the parts against the goal, a "label: value unit" line per part, the note).
// Nothing is stored: the transcript keeps the ring, and a client that declares the feature later gets it whole.
const featureCardRing = "persona_card_ring"

// Clients that draw Markdown work reports keep the original text. Older cards strip the XML projection.
const featureMarkdownCloseout = "closeout.markdown.v1"

// featuresHeader is how a REST request declares what it can draw (the same names as client_hello's features).
const featuresHeader = "X-Persona-Features"

// requestWants reports whether a REST request's client declared feature: in its X-Persona-Features header, or on a
// connection of the same device, platform and version (requestHasElicitation's rule).
func (h *Hub) requestWants(r *http.Request, feature string) bool {
	if requestDeclares(r, feature) {
		return true
	}
	who, rc := principalOf(r.Context()), requestClientOf(r.Context())
	if rc.Platform == "" {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients {
		c.mu.Lock()
		matches := c.device == who.ID && c.meta.Platform == rc.Platform && c.meta.Version == rc.Version
		c.mu.Unlock()
		if matches && c.has(feature) {
			return true
		}
	}
	return false
}

// requestDeclares reports whether this request itself declares feature in its X-Persona-Features header.
func requestDeclares(r *http.Request, feature string) bool {
	for _, v := range r.Header.Values(featuresHeader) {
		for _, f := range strings.Split(v, ",") {
			if strings.TrimSpace(f) == feature {
				return true
			}
		}
	}
	return false
}

func (h *Hub) requestReader(r *http.Request) itemReaderForm {
	return itemReaderForm{h.requestLang(r), h.requestWants(r, featureCardRing), h.requestWants(r, featureMarkdownCloseout), h.requestWants(r, compat.Feature)}
}

func cardCompatItems(l i18n.Lang, ring, markdownCloseout bool, items []proto.Item) []proto.Item {
	return itemview.Compatible(l, ring, markdownCloseout, items)
}

func localizedItems(l i18n.Lang, items []proto.Item) []proto.Item {
	return itemview.Localize(l, items)
}

// has reports whether the client declared a capability in client_hello.
func (c *client) has(feature string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.meta.features[feature]
}

// wants reports whether the client asked for feature on the WebSocket URL (?features=) or in client_hello: the
// check for opt-in events (toSubscribersWith). The older capabilities keep their own (has, client.delta).
func (c *client) wants(feature string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.urlFeatures[feature] || c.meta.features[feature]
}

func (h *Hub) onClientHello(c *client, data []byte) {
	var msg struct {
		clientMeta
		Features  []string `json:"features"`
		Heartbeat *struct {
			Interval    *int `json:"interval"`
			PongTimeout *int `json:"pong_timeout"`
		} `json:"heartbeat"`
	}
	if json.Unmarshal(data, &msg) != nil {
		return
	}
	wasElicitation := c.has("elicitation")
	wasLang := c.lang()
	c.mu.Lock()
	hb := c.meta.heartbeat
	if hb.Interval == 0 {
		hb = defaultHeartbeat()
	}
	if msg.Heartbeat != nil {
		if msg.Heartbeat.Interval != nil {
			interval := max(10, min(900, *msg.Heartbeat.Interval))
			// Choose once per negotiation so the ack is the exact timer interval, in whole seconds.
			spread := min(interval-10, interval/10)
			hb.Interval = interval - rand.IntN(spread+1)
		}
		if msg.Heartbeat.PongTimeout != nil {
			hb.PongTimeout = max(5, min(60, *msg.Heartbeat.PongTimeout))
		}
		hb.negotiated = true
	}
	msg.features = make(map[string]bool, len(msg.Features))
	for _, f := range msg.Features {
		msg.features[f] = true
	}
	msg.heartbeat, msg.updates, msg.done = hb, c.meta.updates, c.meta.done
	if !i18n.Valid(i18n.Lang(msg.Locale)) {
		msg.Locale = c.meta.Locale
	}
	c.canonicalContracts.Store(msg.features[compat.Feature])
	c.meta = msg.clientMeta
	updates, done := c.meta.updates, c.meta.done
	c.mu.Unlock()
	// Last, after the cards it can now answer: the notify events kept while it had no ws_notify socket (notifyring.go).
	defer h.replayNotifyRing(c)
	go h.fleetClientsChanged() // its features (elicitation) count now (fleet_link.go)
	if c.role == roleFull && wasLang != c.lang() {
		c.sendJSON(map[string]any{"type": "machines", "machines": localizedMachines(c.lang(), h.machineList())})
	}
	if c.role == roleFull && c.hub != nil {
		// Its language, scope and choice may change the user's (userlang decides); an invalid one changes nothing. After
		// this connection's own status in its language: a change of the user's is told to every app ({type: "locale"})
		// after that, whether the hub saves it at once (no store) or from its writer.
		c.hub.noteUserLang(userlang.Report{Key: userlang.Key(c.device, msg.DeviceID), Lang: i18n.Lang(msg.Locale), Scope: msg.LocaleScope,
			Choice: i18n.Lang(msg.UserLocale)})
	}
	if !wasElicitation && c.has("elicitation") {
		defer h.sendPendingInteractions(c, true)
	}
	if updates == nil {
		c.helloAck(hb)
		return
	}
	select {
	case updates <- hb:
	case <-done:
	}
}

func (c *client) helloAck(hb heartbeatConfig) {
	c.sendJSON(map[string]any{"type": "client_hello_ack", "heartbeat": hb})
}

// onAppPing echoes a string id, including an empty string, without interpreting it.
func (h *Hub) onAppPing(c *client, data []byte) {
	var msg struct {
		ID *string `json:"id"`
	}
	if json.Unmarshal(data, &msg) != nil || msg.ID == nil {
		return
	}
	c.sendJSON(map[string]any{"type": "pong", "id": *msg.ID})
}
