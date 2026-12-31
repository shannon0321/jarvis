package hub

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/bus"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/extwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/memtrim"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// The apps' requests on the assistant's routes (assistantwire.Routes, assistant_link.go) are its to answer: the hub
// passes each on as the bus request http.request and writes back what the assistant answers, unchanged; what the
// assistant sends the apps over their WebSocket (ws.broadcast) goes to them unchanged.
//
//	http.request {method, path, query, header, body} → {status, header, body}
//	ws.broadcast {message}   (an event: message is a JSON object with a string "type": assistant_schedule…)
//
// header maps a name to its values; body is base64 (JSON []byte); status 0 is 200, and one outside 200-599 reaches the
// app as a 502. X-Persona-Role carries the role of the device that asked, as the hub's auth found it (any the app sent
// is replaced). forwardHTTP is the codec of the assistant's Handler.ServeHTTP over the bus, relayBroadcastFrom the
// hub's side of its Broadcast.

func init() { handleBusEvent(assistantwire.EventBroadcast, (*Hub).busBroadcast) }

// busHTTPLimit bounds a forwarded request's body (a message on the bus is at most 64 MiB, base64 included).
const busHTTPLimit = 32 << 20

// hopHeaders are not passed on either way: they are about one connection, not the request.
var hopHeaders = map[string]bool{"Connection": true, "Keep-Alive": true, "Te": true, "Trailer": true, "Transfer-Encoding": true,
	"Upgrade": true, "Proxy-Authorization": true, "Proxy-Connection": true, "Content-Length": true}

// forwardHTTP passes r on to manager id as http.request and writes its answer.
func (h *Hub) forwardHTTP(w http.ResponseWriter, r *http.Request, id string) {
	h.relayHTTP(w, r, id, false, false)
}

// forwardAdminHTTP is forwardHTTP for one of the admin UI's routes, with a signed-in admin session: the manager is
// told so (assistantwire.AdminHeader).
func (h *Hub) forwardAdminHTTP(w http.ResponseWriter, r *http.Request, id string) {
	h.relayHTTP(w, r, id, false, true)
}

// forwardSend is forwardHTTP for a request that sends something on (an inbox reply). When the link drops or the time
// runs out while the request is with the manager, it may have been done: 502 assistant_in_doubt, delivered "unknown"
// (assistant_offline says nothing went, which only a request that never reached it can say).
func (h *Hub) forwardSend(w http.ResponseWriter, r *http.Request, id string) {
	h.relayHTTP(w, r, id, true, false)
}

// errSendInDoubt is what forwardSend answers when it can't tell whether the request was done.
var errSendInDoubt = i18n.Err("hub-bus_forward.send_in_doubt")

func readRelayed(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	if r.URL.Path == assistantwire.KnowledgeMCPPath {
		if r.ContentLength > assistantwire.KnowledgeMCPMaxBody {
			return nil, &http.MaxBytesError{Limit: assistantwire.KnowledgeMCPMaxBody}
		}
		return bus.ReadRelayed(w, r, assistantwire.KnowledgeMCPMaxBody)
	}
	return bus.ReadRelayed(w, r, busHTTPLimit)
}

// httpParams is req as http.request's params, its body appended in base64 straight into the request's line. As a
// value, the encoder writes the body into a buffer of its own and copies it out, and the line's encoder copies it
// once more: three copies of a 22 MB upload, of 30 MB each, and the encoder's buffer kept for the next. The bytes are
// the ones rpc.Call writes for req as a value: the rest of it goes through the same encoder (rpc.Marshal), the body
// is its last field, and base64 has nothing to escape.
func httpParams(req assistantwire.HTTPRequest) any {
	body := req.Body
	if len(body) == 0 {
		return req
	}
	req.Body = nil
	head, err := rpc.Marshal(req)
	if err != nil {
		req.Body = body
		return req
	}
	head = head[:len(head)-1] // its closing brace; method and path are always there before the body
	const mid, tail = `,"body":"`, `"}`
	return rpc.Appended{
		Size: len(head) + len(mid) + base64.StdEncoding.EncodedLen(len(body)) + len(tail),
		Append: func(b []byte) []byte {
			b = append(append(b, head...), mid...)
			return append(base64.StdEncoding.AppendEncode(b, body), tail...)
		},
	}
}

func (h *Hub) relayHTTP(w http.ResponseWriter, r *http.Request, id string, send, admin bool) {
	query := r.URL.RawQuery
	if r.URL.Path == assistantwire.KnowledgeMCPPath {
		if !h.managerCan(id, assistantwire.CapabilityKnowledgeMCP) {
			http.NotFound(w, r)
			return
		}
		// Manager selection is complete. The machine endpoint has no URL parameters.
		query = ""
	}
	body, err := readRelayed(w, r)
	if err != nil {
		writeBodyErr(w, err, err)
		return
	}
	defer memtrim.AfterLarge(len(body)) // a large upload's buffers go back to the system after it
	req := assistantwire.HTTPRequest{Method: r.Method, Path: r.URL.EscapedPath(), Query: query, Header: map[string][]string{}, Body: body}
	for k, v := range r.Header {
		if !hopHeaders[k] && k != "Authorization" && k != "Cookie" { // the hub's credentials stay with the hub
			req.Header[k] = v
		}
	}
	p := principalOf(r.Context())
	req.Header[assistantwire.RoleHeader] = []string{p.Role}
	delete(req.Header, assistantwire.ExtensionHeader) // only the hub says which extension asks
	delete(req.Header, assistantwire.AdminHeader)     // and whether an admin session asks
	delete(req.Header, assistantwire.DeviceNameHeader)
	if p.Name != "" { // and which device: the manager records who switched a model profile
		req.Header[assistantwire.DeviceNameHeader] = []string{p.Name}
	}
	req.Header[assistantwire.ScopesHeader] = slices.Clone(p.Scopes) // and the scopes it holds (a channel adapter's identity, extwire.ChannelAdapterScope)
	delete(req.Header, assistantwire.PersonHeader)
	if personSent(r.Context()) { // and whether a person's own app asks: what may change a held message (#10661)
		req.Header[assistantwire.PersonHeader] = []string{"1"}
	}
	if admin {
		req.Header[assistantwire.AdminHeader] = []string{"1"}
	}
	if p.Role == roleExtension && p.Extension != "" {
		req.Header[assistantwire.ExtensionHeader] = []string{p.Extension}
	}
	if r.Header.Get(proto.ConnectionHeader) == proto.FeatureConnectionApproval && !devicewire.IsOwnerAnswer(r.Context()) {
		if c := devicewire.CallerOf(h.captureHumanSubmission(r, "").Context()); c.Kind == "device" {
			req.Caller = &c
		}
	}
	req.ModeActor = modesActor(r.Context())
	req.OwnerAnswer = devicewire.IsOwnerAnswer(r.Context())
	if p.Role == roleScoped && p.ID != "" && len(p.Scopes) == 1 && extwire.DiscoverableDeviceScope(p.Scopes[0]) && !h.isDeviceRevoked(p.ID) {
		req.Scoped = &assistantwire.ScopedIdentity{Issuer: h.hubID(), ManagerID: id, ID: p.ID, Role: p.Role, Scopes: slices.Clone(p.Scopes)}
	}
	if caller := devicewire.CallerOf(r.Context()); req.OwnerAnswer && caller.Kind == "device" && r.Header.Get(proto.ConnectionHeader) == proto.FeatureConnectionApproval && proto.ExactConnectionDecision(body) {
		req.Decision = &assistantwire.DeviceDecision{Issuer: caller.Issuer, ManagerID: id, DeviceID: caller.CredentialID, InteractionID: r.PathValue("id")}
	}
	req.HandoffApprover = handoffApproverOf(r.Context()) // only the resolve route's gate sets it (secret_handoff.go)
	req.Human = humanStartOf(r.Context())                // only a new conversation's start sets it (assistant_link.go)
	req.ReplyInput = assistantwire.ReplyInputOf(r.Context())
	ctx := r.Context()
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
	}
	if h.waitingRoute(r) {
		ctx = rpc.Cancelable(ctx) // the manager stops waiting with its caller
	}
	var res assistantwire.HTTPResponse
	err = h.callHTTP(ctx, id, req, &res) // a large body on a stream of its own (bus_body_stream.go)
	if err != nil {
		var coded *rpc.Error
		switch {
		case send && (errors.Is(err, errBusDropped) || errors.Is(err, context.DeadlineExceeded)):
			body := errorBody(http.StatusBadGateway, assistantwire.CodeAssistantInDoubt, errSendInDoubt)
			body["error"] = i18n.Localize(errSendInDoubt, h.requestLang(r))
			body["delivered"], body["retryable"] = "unknown", false
			writeErrorBody(w, http.StatusBadGateway, body)
		case h.slot != nil && id == busAssistant && managerNotAdmitted(assistantwire.MethodHTTP, err):
			// A reserved child leaves with its slot. Nothing reached the
			// handler, so a fresh connection can cross the edge's hold.
			if op, ok := w.(*clientOpWriter); ok {
				op.reconnect = true
				writeErrCode(w, http.StatusServiceUnavailable, assistantwire.CodeAssistantOffline, errAssistantOffline)
				return
			}
			panic(http.ErrAbortHandler)
		case errors.Is(err, errBusOffline):
			writeErrCode(w, http.StatusServiceUnavailable, assistantwire.CodeAssistantOffline, errAssistantOffline)
		case errors.As(err, &coded):
			writeErrCode(w, http.StatusBadGateway, coded.Code, err)
		default:
			writeErr(w, http.StatusBadGateway, err)
		}
		return
	}
	if res.Status == 0 {
		res.Status = http.StatusOK
	}
	// A manager is third-party code: a status that is not a final HTTP status makes net/http panic (outside 100-999)
	// or leaves the app's connection unusable (1xx). The app gets a 502, none of the manager's header or body.
	if res.Status < http.StatusOK || res.Status > 599 {
		h.logf("bus: [%s] http.request %s %s: answered HTTP status %d, the app gets 502", id, r.Method, r.URL.Path, res.Status)
		writeErr(w, http.StatusBadGateway, fmt.Errorf("the manager answered HTTP status %d", res.Status))
		return
	}
	if err := h.acceptConversationDeletionReply(id, r, body, res); err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	if path, ok := strings.CutPrefix(r.URL.Path, "/api/v1/assistant/conversations/"); ok {
		sid, child, _ := strings.Cut(path, "/")
		if sid != "" && (r.Method != http.MethodDelete || child != "") {
			for _, m := range h.machinesNow() {
				if h.machineOwner(m.cfg.ID) == id {
					if _, known := m.session(sid); known {
						w = &conversationResponseWriter{ResponseWriter: w, machine: m, id: sid, header: w.Header().Clone()}
						break
					}
				}
			}
		}
	}
	for k, v := range res.Header {
		name := http.CanonicalHeaderKey(k)
		if name == assistantwire.KnowledgeSearchOutcomeHeader {
			if r.URL.Path == assistantwire.KnowledgeMCPPath && len(v) == 1 {
				h.logKnowledgeSearch(p, v[0])
			}
		} else if !hopHeaders[name] {
			w.Header()[name] = v
		}
	}
	if res.Status >= http.StatusBadRequest && strings.HasPrefix(r.URL.Path, "/api/v1/machines/") && strings.HasSuffix(r.URL.Path, "/deploy") {
		res.Body = localizedDeploymentError(h.requestLang(r), res.Body)
	}
	if strings.HasPrefix(r.URL.Path, "/api/v1/inbox") {
		if localized := i18n.InboxJSON(h.requestLang(r), res.Body); !bytes.Equal(localized, res.Body) {
			res.Body = localized
			w.Header().Del("Content-Length")
		}
	}
	w.WriteHeader(res.Status)
	_, _ = w.Write(res.Body)
}

func (h *Hub) logKnowledgeSearch(p principal, outcome string) {
	hits, err := strconv.Atoi(outcome)
	reason := "none"
	if err != nil || hits < 0 {
		hits = 0
		switch outcome {
		case "invalid_arguments", "busy", "cancelled", "timeout", "search_failed":
			reason = outcome
		default:
			return
		}
	}
	caller := "hub"
	if p.ID != "" {
		caller = proto.SendTraceID(p.ID)
	}
	h.logf("knowledge_search caller=%s hits=%d error_reason=%s", caller, hits, reason)
}

// busBroadcast is ws.broadcast from a manager.
func (h *Hub) busBroadcast(c *busConn, params json.RawMessage) {
	var p struct {
		Message json.RawMessage `json:"message"`
	}
	err := json.Unmarshal(params, &p)
	if err == nil {
		err = h.relayBroadcastFrom(c.managerID(), p.Message)
	}
	if err != nil {
		h.logf("bus: [%s] ws.broadcast: %v", c.ident.ID, err)
	}
}

// toFullWanting sends a feature event to subscribed full devices.
func (h *Hub) toFullWanting(feature string, b []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients {
		if c.role == roleFull && c.wants(feature) {
			c.queue(b)
		}
	}
}

// waitingRoute reports that r's answer waits until there is news (assistantwire.WaitingRoutes).
func (h *Hub) waitingRoute(r *http.Request) bool {
	if h.apiMux == nil {
		return false
	}
	_, pattern := h.apiMux.Handler(r)
	return slices.Contains(assistantwire.WaitingRoutes, pattern)
}
