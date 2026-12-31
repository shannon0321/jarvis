package hub

import (
	"net/http"
	"time"
)

// gate runs before authentication on every /api/ request: requests are refused here for how they arrive (plaintext
// from the internet, too many failed tokens) rather than for who sent them (AGENTS/protocol/protocol.md 1.4).
func (h *Hub) gate(next http.Handler) http.Handler {
	if h.cfg.Security.AllowPublicPlaintext {
		h.logf("WARNING: security.allow_public_plaintext is enabled; public API traffic can expose credentials")
	}
	h.checkPlainPeers()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil && !h.cfg.Security.AllowPublicPlaintext && h.sourceOf(r) == sourcePublic && !h.plainPeerRequest(r) {
			h.noteGatewayPlaintext(r)
			h.securityError(w, r, http.StatusForbidden, "tls_required", 0)
			return
		}
		if h.slot != nil {
			ready := !h.slot.Standby || h.isMember() || h.cfg.Assistant.External || h.admittedManager(r.Context()) != nil
			if h.stopping.Load() {
				moveToServingSlot(w, r)
				return
			}
			if !ready {
				retryAfter(w, time.Second)
				writeErrCode(w, http.StatusServiceUnavailable, "assistant_offline", errAssistantOffline)
				return
			}
			if !longLived(r) && !h.waitingRoute(r) {
				if !h.foreground.begin() {
					moveToServingSlot(w, r)
					return
				}
				defer h.foreground.end()
			}
		}
		next.ServeHTTP(w, r)
	})
}

// moveToServingSlot handles a request on a reused connection that crossed
// the edge hold. Nothing was dispatched. Preserve method and body on reconnect.
func moveToServingSlot(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Connection", "close")
	w.Header().Set("Location", r.URL.RequestURI())
	w.WriteHeader(http.StatusTemporaryRedirect)
}

// noteGatewayPlaintext throttles diagnostics for refused plaintext from the container gateway.
func (h *Hub) noteGatewayPlaintext(r *http.Request) {
	if _, ok := forwardedOf(r); ok {
		return // a member judged it
	}
	ip := remoteIP(r)
	if !ip.IsValid() || !h.adminGateway(ip) {
		return
	}
	h.admin.mu.Lock()
	log := h.admin.apiGatewayLogged.IsZero() || time.Since(h.admin.apiGatewayLogged) > 10*time.Minute
	if log {
		h.admin.apiGatewayLogged = time.Now()
	}
	h.admin.mu.Unlock()
	if log {
		h.logf("api: plaintext from %s, this container's gateway (port mapping hides the real source), refused with "+
			"tls_required; an SSH tunnel or reverse proxy on this host needs it in security.trusted_cidrs, with the hub's "+
			"ports published on 127.0.0.1 only (AGENTS/operations/config.md)", ip)
	}
}
