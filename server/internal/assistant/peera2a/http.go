package peera2a

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

const maxBody = 128 << 10

// RegisterRoutes mounts the peers' routes (assistantwire peer_a2a.go) onto handle: the owner's registry and task
// records, and the peers' callback, which a scoped credential holding a2a.callback may call.
func (d *Domain) RegisterRoutes(handle func(string, http.HandlerFunc)) {
	owner := func(fn http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !assistantwire.FullRole(r) {
				writeErr(w, newError(http.StatusForbidden, CodeForbidden, "this credential cannot manage external peers"))
				return
			}
			fn(w, r)
		}
	}
	handle(assistantwire.A2APeersRoute, owner(func(w http.ResponseWriter, r *http.Request) {
		list, err := d.Peers(r.Context())
		reply(w, map[string]any{"peers": list}, err)
	}))
	handle(assistantwire.A2APeerCreateRoute, owner(func(w http.ResponseWriter, r *http.Request) {
		var in PeerRequest
		if !decode(w, r, &in) {
			return
		}
		out, err := d.CreatePeer(r.Context(), in)
		if err == nil {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(out)
			return
		}
		reply(w, out, err)
	}))
	handle(assistantwire.A2APeerUpdateRoute, owner(func(w http.ResponseWriter, r *http.Request) {
		var in PeerRequest
		if !decode(w, r, &in) {
			return
		}
		out, err := d.UpdatePeer(r.Context(), r.PathValue("id"), in)
		reply(w, out, err)
	}))
	handle(assistantwire.A2APeerDeleteRoute, owner(func(w http.ResponseWriter, r *http.Request) {
		if err := d.DeletePeer(r.Context(), r.PathValue("id")); err != nil {
			writeErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	handle(assistantwire.A2APeerProbeRoute, owner(func(w http.ResponseWriter, r *http.Request) {
		out, err := d.Probe(r.Context(), r.PathValue("id"))
		reply(w, out, err)
	}))
	handle(assistantwire.A2ATasksRoute, owner(func(w http.ResponseWriter, r *http.Request) {
		q, err := listQuery(r)
		if err != nil {
			writeErr(w, err)
			return
		}
		list, err := d.List(r.Context(), q)
		reply(w, map[string]any{"tasks": list}, err)
	}))
	handle(assistantwire.A2ATaskRoute, owner(func(w http.ResponseWriter, r *http.Request) {
		out, err := d.Get(r.Context(), r.PathValue("id"))
		reply(w, out, err)
	}))
	handle(assistantwire.A2ATaskCancelRoute, owner(func(w http.ResponseWriter, r *http.Request) {
		out, err := d.Cancel(r.Context(), r.PathValue("id"))
		reply(w, out, err)
	}))
	handle(assistantwire.A2ACallbackRoute, func(w http.ResponseWriter, r *http.Request) {
		may, ok := callbackMay(r)
		if !ok {
			writeErr(w, newError(http.StatusForbidden, CodeForbidden, "this credential cannot report on delegated tasks"))
			return
		}
		var in Report
		if !decode(w, r, &in) {
			return
		}
		out, dup, err := d.Callback(r.Context(), r.PathValue("task_id"), in, may)
		reply(w, map[string]any{"protocol": Protocol, "task_id": out.ID, "state": out.State, "duplicate": dup}, err)
	})
	d.registerV1Routes(handle, owner)
	d.registerPairingRoutes(handle, owner)
}

func listQuery(r *http.Request) (ListQuery, error) {
	q := r.URL.Query()
	out := ListQuery{PeerID: q.Get("peer_id")}
	if s := q.Get("state"); s != "" {
		out.States = strings.Split(s, ",")
	}
	if l := q.Get("limit"); l != "" {
		n, err := strconv.Atoi(l)
		if err != nil || n < 1 || n > 500 {
			return out, badRequest("limit must be between 1 and 500")
		}
		out.Limit = n
	}
	if b := q.Get("before"); b != "" {
		t, err := time.Parse(time.RFC3339Nano, b)
		if err != nil {
			return out, badRequest("before must be an RFC 3339 time")
		}
		out.Before = t
	}
	return out, nil
}

func decode(w http.ResponseWriter, r *http.Request, out any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	if err := dec.Decode(out); err != nil && !errors.Is(err, io.EOF) {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			apierr.WriteCode(w, http.StatusRequestEntityTooLarge, "payload_too_large", errors.New("request body exceeds 128 KiB"))
			return false
		}
		writeErr(w, badRequest("invalid JSON request body: "+err.Error()))
		return false
	}
	return true
}

func reply(w http.ResponseWriter, out any, err error) {
	if err != nil {
		writeErr(w, err)
		return
	}
	apierr.WriteJSON(w, out)
}

// personText are the errors a person reads in the web app, by code.
var personText = map[string]string{
	CodeConnectionChanged:   "assistant-a2a.err_connection_changed",
	CodeInvalid:             "assistant-a2a.err_invalid",
	CodeNotFound:            "assistant-a2a.err_not_found",
	CodePeerUnknown:         "assistant-a2a.err_peer_unknown",
	CodePeerDisabled:        "assistant-a2a.err_peer_disabled",
	CodePeerExists:          "assistant-a2a.err_peer_exists",
	CodeIdempotencyConflict: "assistant-a2a.err_idempotency_conflict",
	CodeWrongState:          "assistant-a2a.err_wrong_state",
	CodeRateLimited:         "assistant-a2a.err_rate_limited",
	CodeForbidden:           "assistant-a2a.err_forbidden",
	CodeUnavailable:         "assistant-a2a.err_unavailable",
	CodeCardFailed:          "assistant-a2a.err_card_failed",
	CodeCardChanged:         "assistant-a2a.err_card_changed",
	CodeCardReview:          "assistant-a2a.err_card_review",
	CodeJWSFailed:           "assistant-a2a.err_jws_failed",
	CodeEgressRefused:       "assistant-a2a.err_egress_refused",
	CodeTokenURLUnconfirm:   "assistant-a2a.err_token_url_unconfirmed",
	CodeSchemeUnsupported:   "assistant-a2a.err_scheme_unsupported",
	CodeLeaseMismatch:       "assistant-a2a.err_lease_mismatch",
	CodePairingUnknown:      "assistant-a2a.err_pairing_unknown",
	CodePairingLimited:      "assistant-a2a.err_pairing_limited",
	CodeRefused:             "assistant-a2a.err_refused",
}

func writeErr(w http.ResponseWriter, err error) {
	var e *Error
	if errors.As(err, &e) {
		apierr.WriteCode(w, e.Status, e.Code, i18n.Err(personText[e.Code], i18n.Args{"detail": e.Err.Error()}))
		return
	}
	apierr.Write(w, http.StatusInternalServerError, err)
}
