package wiring

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// bodyMax bounds what a pause or a dry run sends.
const bodyMax = 8 << 10

// RegisterRoutes mounts the wiring routes (assistantwire wiring.go) onto handle. Each is a full-access device's: an
// extension's token is refused at the hub and here.
func (d *Domain) RegisterRoutes(handle func(string, http.HandlerFunc)) {
	owner := func(fn http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !assistantwire.FullRole(r) {
				apierr.WriteCode(w, http.StatusForbidden, "forbidden", errors.New("this credential cannot read the wiring"))
				return
			}
			fn(w, r)
		}
	}
	handle(assistantwire.WiringRoute, owner(d.handleRead))
	handle(assistantwire.WiringBrickRoute, owner(d.handleBrick))
	handle(assistantwire.WiringTraceRoute, owner(d.handleTrace))
	handle(assistantwire.WiringPauseRoute, owner(d.handlePause))
	handle(assistantwire.WiringDryRunRoute, owner(d.handleDryRun))
	handle(assistantwire.WiringAndroidRoute, owner(d.handleAndroid))
}

func (d *Domain) handleRead(w http.ResponseWriter, r *http.Request) {
	v := r.URL.Query()
	page, limit, err := pageParams(v)
	if err != nil {
		writeError(w, err)
		return
	}
	out, err := d.Read(r.Context(), Query{Section: v.Get("section"), List: v.Get("list"), Kind: v.Get("kind"),
		Role: v.Get("role"), Phase: v.Get("phase"), Search: v.Get("q"), Source: v.Get("source"), Class: v.Get("class"),
		Status: v.Get("status"), Cursor: v.Get("cursor"), Page: page, Limit: limit})
	if err != nil {
		writeError(w, err)
		return
	}
	writeTagged(w, r, out)
}

func (d *Domain) handleAndroid(w http.ResponseWriter, r *http.Request) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	machine := query.Get("machine_id")
	if err != nil || len(query["machine_id"]) > 1 || len(machine) > 128 || strings.ContainsFunc(machine, unicode.IsControl) {
		writeError(w, ErrInvalid)
		return
	}
	out, err := d.androidStatuses(r.Context(), machine)
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	apierr.WriteJSON(w, out)
}

func (d *Domain) handleBrick(w http.ResponseWriter, r *http.Request) {
	v := r.URL.Query()
	page, _, err := pageParams(v)
	if err != nil {
		writeError(w, err)
		return
	}
	out, err := d.Brick(r.Context(), r.PathValue("id"), v.Get("kind"), v.Get("include_lazy") == "1", page)
	if err != nil {
		writeError(w, err)
		return
	}
	writeTagged(w, r, out)
}

func (d *Domain) handleTrace(w http.ResponseWriter, r *http.Request) {
	v := r.URL.Query()
	_, limit, err := pageParams(v)
	q := TraceQuery{Limit: limit, Event: v.Get("event"), RuleID: v.Get("rule_id"), BrickID: v.Get("brick_id"),
		Session: v.Get("session"), CausationID: v.Get("causation_id"), Cursor: v.Get("cursor"),
		Domains: list(v.Get("domain")), Outcomes: list(v.Get("outcome"))}
	for _, f := range []string{q.Event, q.RuleID, q.BrickID, q.Session, q.CausationID, v.Get("domain"), v.Get("outcome")} {
		if len(f) > 4*traceField {
			err = fmt.Errorf("%w: a filter is too long", ErrInvalid)
		}
	}
	if err != nil {
		writeError(w, err)
		return
	}
	out, err := d.TracePage(r.Context(), q)
	if err != nil {
		writeError(w, err)
		return
	}
	writeTagged(w, r, out)
}

func (d *Domain) handlePause(w http.ResponseWriter, r *http.Request) {
	var in assistantwire.WiringPauseRequest
	if err := decodeBody(w, r, &in); err != nil {
		writeError(w, err)
		return
	}
	if in.Target == assistantwire.WiringReloadSource {
		out, err := d.reload(r.Context(), in)
		if err != nil {
			writeError(w, err)
			return
		}
		apierr.WriteJSON(w, out)
		return
	}
	out, err := d.Pause(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	apierr.WriteJSON(w, out)
}

func (d *Domain) handleDryRun(w http.ResponseWriter, r *http.Request) {
	var in assistantwire.WiringDryRunRequest
	if err := decodeBody(w, r, &in); err != nil {
		writeError(w, err)
		return
	}
	var out assistantwire.WiringDryRun
	var err error
	if len(in.MCPImport)+len(in.LegoBundle) != 0 {
		out, err = d.preflight(r.Context(), in)
	} else {
		out, err = d.DryRun(r.Context(), in)
	}
	if err != nil {
		writeError(w, err)
		return
	}
	apierr.WriteJSON(w, out)
}

func decodeBody(w http.ResponseWriter, r *http.Request, out any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, bodyMax))
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: one JSON object", ErrInvalid)
	}
	return nil
}

func pageParams(v url.Values) (page, limit int, err error) {
	for _, p := range []struct {
		name string
		out  *int
	}{{"page", &page}, {"limit", &limit}} {
		if s := v.Get(p.name); s != "" {
			n, err := strconv.Atoi(s)
			if err != nil || n < 1 || n > 10_000 {
				return 0, 0, fmt.Errorf("%w: %s is a positive number", ErrInvalid, p.name)
			}
			*p.out = n
		}
	}
	return page, limit, nil
}

func list(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, ",")
}

// writeTagged answers a read with a weak validator of the very bytes, so a representation the app holds is not sent
// again; it stays private and is checked on every use.
func writeTagged(w http.ResponseWriter, r *http.Request, v any) {
	var body bytes.Buffer
	if err := json.NewEncoder(&body).Encode(v); err != nil {
		writeError(w, fmt.Errorf("%w: %w", ErrUnavailable, err))
		return
	}
	sum := sha256.Sum256(body.Bytes())
	tag := `W/"w1-` + hex.EncodeToString(sum[:16]) + `"`
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "private, no-cache")
	h.Set("ETag", tag)
	if matchesTag(r.Header.Values("If-None-Match"), tag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	_, _ = w.Write(body.Bytes())
}

// matchesTag: an If-None-Match (its values, each a list) names tag by weak comparison, or is "*".
func matchesTag(values []string, tag string) bool {
	opaque := strings.TrimPrefix(tag, "W/")
	for _, v := range values {
		for t := range strings.SplitSeq(v, ",") {
			if t = strings.TrimSpace(t); t == "*" || strings.TrimPrefix(t, "W/") == opaque {
				return true
			}
		}
	}
	return false
}

func writeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalid):
		apierr.WriteCode(w, http.StatusBadRequest, assistantwire.CodeWiringInvalid, err)
	case errors.Is(err, ErrNotFound):
		apierr.WriteCode(w, http.StatusNotFound, assistantwire.CodeWiringNotFound, i18n.Err("assistant-wiring.err_not_found", nil))
	case errors.Is(err, ErrNotPausable):
		apierr.WriteCode(w, http.StatusConflict, assistantwire.CodeWiringNotPausable, i18n.Err("assistant-wiring.err_not_pausable", nil))
	default:
		apierr.WriteCode(w, http.StatusServiceUnavailable, assistantwire.CodeWiringUnavailable, i18n.Err("assistant-wiring.err_unavailable", nil))
	}
}
