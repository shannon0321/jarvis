package hub

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/coder/websocket"

	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// screenVideoConnect is GET …/screen/video/connect?pair=…: a binary WebSocket carrying the live-screen hardware video
// channel (#3954). It is the same gate as …/ports/5900/connect (a full device, cua or ego on for the Mac) and uses
// the same per-machine stream budget. It calls screen.dial instead of port.dial; the node binds the stream to the
// signed-in RFB stream carrying the same `pair`. The hub never parses the bytes.
//
// A refused dial is an HTTP status on the handshake (403 not signed in, 429 busy, 503 unavailable),
// which a browser can't read. With `refusals=close` (the web, #8320) the hub accepts the WebSocket instead and closes
// it at once with 4000 + that status and the node's code as the reason, so the page can say why it shows VNC.
func (h *Hub) screenVideoConnect(w http.ResponseWriter, r *http.Request, m *Machine) {
	if !h.screenAllowed(m) {
		writeErr(w, http.StatusForbidden, errors.New("this machine's screen is not shared"))
		return
	}
	pair := r.URL.Query().Get("pair")
	if pair == "" {
		writeErr(w, http.StatusBadRequest, errors.New("a pair is required"))
		return
	}
	mux := m.portStreams()
	if mux == nil {
		writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("%s: %w", m.name(), errOffline))
		return
	}
	if mux.Len() >= maxPortStreams {
		writeErr(w, http.StatusTooManyRequests, errors.New("too many connections to this machine"))
		return
	}
	r, untrack := h.trackRelayed(r)
	defer untrack()
	if err := r.Context().Err(); err != nil {
		callErr(w, err)
		return
	}
	id := hubStreamIDs.next("v")
	if err := mux.Open(id); err != nil {
		writeErr(w, http.StatusServiceUnavailable, err)
		return
	}
	dctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	dial := map[string]any{"id": id, "pair": pair}
	cursor := r.URL.Query().Get("cursor") == "1"
	method := "screen.dial"
	if cursor {
		method = devicewire.MethodScreenCursor
	} else if h.extReport().ScreenKeepAwake {
		dial["keep_awake"] = true
	}
	err := m.call(dctx, method, dial, nil)
	cancel()
	if err != nil {
		mux.Abort(id, err)
		var re *rpc.Error
		if errors.As(err, &re) {
			if status := screenRefusalStatus(re.Code); status != 0 {
				if r.URL.Query().Get("refusals") == "close" {
					refuseByClose(w, r, status, re.Code)
					return
				}
				writeErr(w, status, err) // the client falls back to RFB
				return
			}
		}
		callErr(w, err)
		return
	}
	h.bridgeStream(w, r, mux, id)
}

// screenRefusalStatus maps the node's refusal of a screen channel to its handshake status; 0 for any other error.
func screenRefusalStatus(code string) int {
	switch code {
	case "not_signed_in":
		return http.StatusForbidden
	case "busy":
		return http.StatusTooManyRequests
	case "video_unavailable":
		return http.StatusServiceUnavailable
	}
	return 0
}

// refuseByClose answers a refused dial for a browser: the WebSocket opens and closes at once with 4000 + status and
// the node's code as the reason (an application close code, which a page's onclose can read).
func refuseByClose(w http.ResponseWriter, r *http.Request, status int, code string) {
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true, Subprotocols: []string{"binary"}})
	if err != nil {
		return // Accept has answered the request itself
	}
	_ = c.Close(websocket.StatusCode(4000+status), code)
}

// screenPermission is POST …/screen/permission, the live screen's "Allow again": a relay of the node's
// screen.permission, which asks macOS once more whether Persona Screen may record the Mac's screen and answers the
// helper's status (proto.ScreenVideo). The same gate as the screen itself: a full device, cua or ego on for the Mac.
// It reads no body.
func (h *Hub) screenPermission(w http.ResponseWriter, r *http.Request, m *Machine) {
	if !h.screenAllowed(m) {
		writeErr(w, http.StatusForbidden, errors.New("this machine's screen is not shared"))
		return
	}
	args := i18n.Args{"name": m.name()}
	out, ok := h.callNode(w, r, m, proto.MethodScreenPermission, map[string]any{}, 30*time.Second, "hub-screen.permission_outdated", args,
		func(err error) bool {
			var re *rpc.Error
			if !errors.As(err, &re) || re.Code != "video_unavailable" {
				return false
			}
			writeErrCode(routeLanguageWriter{ResponseWriter: w, language: h.requestLang(r)}, http.StatusConflict, re.Code,
				i18n.Err("hub-screen.no_helper", args))
			return true
		})
	if !ok {
		return
	}
	writeRawJSON(w, out)
}
