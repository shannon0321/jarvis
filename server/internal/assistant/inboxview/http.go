package inboxview

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

const maxBody = 64 << 10

// Stable error codes of the view's routes.
const (
	CodeNotFound = "inbox_item_not_found"
	CodeInvalid  = "inbox_invalid"
)

var (
	errNoItem    = errors.New("no such inbox item")
	errBadCursor = errors.New("before is not a cursor this listing gave")
)

// RegisterRoutes mounts the view's routes (assistantwire inbox_view.go) onto handle. Each is the owner's own.
func (d *Domain) RegisterRoutes(handle func(string, http.HandlerFunc)) {
	owner := func(fn http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !assistantwire.FullRole(r) {
				apierr.WriteCode(w, http.StatusForbidden, "forbidden", errors.New("this credential cannot read the inbox"))
				return
			}
			fn(w, r)
		}
	}
	handle(assistantwire.InboxItemsRoute, owner(d.handleList))
	handle(assistantwire.InboxItemRoute, owner(func(w http.ResponseWriter, r *http.Request) {
		v, ok := d.Get(r.Context(), r.PathValue("id"))
		if !ok {
			writeErr(w, errNoItem)
			return
		}
		apierr.WriteJSON(w, v)
	}))
	handle(assistantwire.InboxItemStateRoute, owner(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Done *bool `json:"done"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		if in.Done == nil {
			writeInvalid(w, "done is required")
			return
		}
		v, err := d.SetDone(r.Context(), r.PathValue("id"), *in.Done)
		if err != nil {
			writeErr(w, err)
			return
		}
		apierr.WriteJSON(w, v)
	}))
	handle(assistantwire.InboxItemMarkRoute, owner(func(w http.ResponseWriter, r *http.Request) {
		var in Mark
		if !readJSON(w, r, &in) {
			return
		}
		v, err := d.Mark(r.Context(), r.PathValue("id"), in, "owner")
		if err != nil {
			writeErr(w, err)
			return
		}
		apierr.WriteJSON(w, v)
	}))
}

func (d *Domain) handleList(w http.ResponseWriter, r *http.Request) {
	q := Query{State: StateOpen, Limit: defaultLimit, Source: r.URL.Query().Get("source"), Before: r.URL.Query().Get("before"),
		AddressedTo: r.URL.Query().Get("addressed_to")}
	if s := r.URL.Query().Get("state"); s != "" {
		if !slices.Contains([]string{StateOpen, StateHandled, StateArchived, StateDone, StateAll}, s) {
			writeInvalid(w, "state must be open, handled, archived, done or all")
			return
		}
		q.State = s
	}
	if a := q.AddressedTo; a != "" && !slices.Contains(addressees, a) {
		writeInvalid(w, "addressed_to must be owner, assistant, both or cc")
		return
	}
	if s := r.URL.Query().Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > maxLimit {
			writeInvalid(w, "limit must be 1 to 200")
			return
		}
		q.Limit = n
	}
	page, err := d.List(r.Context(), q)
	if err != nil {
		writeErr(w, err)
		return
	}
	apierr.WriteJSON(w, page)
}

func readJSON(w http.ResponseWriter, r *http.Request, out any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		writeInvalid(w, "invalid JSON request body: "+err.Error())
		return false
	}
	if dec.Decode(new(any)) != io.EOF {
		writeInvalid(w, "request body must contain a single JSON object")
		return false
	}
	return true
}

func writeInvalid(w http.ResponseWriter, detail string) {
	apierr.WriteCode(w, http.StatusBadRequest, CodeInvalid, i18n.Err("assistant-inboxview.err_invalid", i18n.Args{"detail": detail}))
}

func writeErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errNoItem):
		apierr.WriteCode(w, http.StatusNotFound, CodeNotFound, i18n.Err("assistant-inboxview.err_not_found", nil))
	case errors.Is(err, errBadCursor), errors.Is(err, errInvalidMark):
		writeInvalid(w, err.Error())
	default:
		apierr.WriteCode(w, http.StatusServiceUnavailable, assistantwire.CodeInboxUnavailable, i18n.Err("assistant-inboxview.err_unavailable", nil))
	}
}
