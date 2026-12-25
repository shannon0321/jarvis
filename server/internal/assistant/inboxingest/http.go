package inboxingest

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/extwire"
)

const (
	roleHeader = "X-Persona-Role"
	maxBody    = 256 << 10 // 256 KiB
)

// RegisterRoutes mounts POST /api/v1/inbox/messages onto handle.
func (d *Domain) RegisterRoutes(handle func(string, http.HandlerFunc)) {
	handle(assistantwire.InboxMessagesRoute, d.handleIngest)
}

func allowedRole(r *http.Request) bool {
	switch r.Header.Get(roleHeader) {
	case "", "full", "scoped", "extension":
		return true
	default:
		return false
	}
}

// speaksFor reports whether the caller may name adapterID: a full device, or a scoped credential of that adapter
// (extwire.ChannelAdapterScope), so one adapter cannot claim another's conversations or trust.
func speaksFor(r *http.Request, adapterID string) bool {
	switch r.Header.Get(roleHeader) {
	case "", "full":
		return true
	case "scoped":
		return slices.Contains(extwire.ChannelAdapters(r.Header.Values(assistantwire.ScopesHeader)), adapterID)
	}
	return false
}

func (d *Domain) handleIngest(w http.ResponseWriter, r *http.Request) {
	if !allowedRole(r) {
		apierr.WriteCode(w, http.StatusForbidden, "forbidden", errors.New("this credential cannot ingest inbox messages"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	var req Request
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			apierr.WriteCode(w, http.StatusRequestEntityTooLarge, "payload_too_large", errors.New("request body exceeds 256 KiB limit"))
			return
		}
		apierr.WriteCode(w, http.StatusBadRequest, "invalid_json", errors.New("invalid JSON request body: "+err.Error()))
		return
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		apierr.WriteCode(w, http.StatusBadRequest, "invalid_json", errors.New("request body must contain a single JSON object"))
		return
	}
	if req.AdapterID != "" && !speaksFor(r, req.AdapterID) {
		apierr.WriteCode(w, http.StatusForbidden, "adapter_not_authorized", errors.New("this credential cannot speak for adapter "+req.AdapterID))
		return
	}

	res, err := d.Ingest(r.Context(), req)
	if err != nil {
		var he *HTTPError
		if errors.As(err, &he) {
			apierr.WriteCode(w, he.Status, he.Code, he.Err)
			return
		}
		apierr.Write(w, http.StatusInternalServerError, err)
		return
	}

	status := http.StatusCreated
	if res.Duplicate {
		status = http.StatusOK
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(res)
}
