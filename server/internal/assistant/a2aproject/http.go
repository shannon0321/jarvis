package a2aproject

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// The error codes the route answers with (the external A2A routes' codes, assistant/peera2a).
const (
	CodeInvalid     = "a2a_invalid"
	CodeForbidden   = "a2a_forbidden"
	CodeUnavailable = "a2a_unavailable"
)

// RegisterRoutes mounts the projection's route (assistantwire a2a_projection.go) onto handle.
func (d *Domain) RegisterRoutes(handle func(string, http.HandlerFunc)) {
	handle(assistantwire.A2AProjectionsRoute, d.serveList)
}

// serveList answers GET /api/v1/a2a/projections?limit=: a full-access device's request only.
func (d *Domain) serveList(w http.ResponseWriter, r *http.Request) {
	if !assistantwire.FullRole(r) {
		apierr.WriteCode(w, http.StatusForbidden, CodeForbidden, i18n.Err("assistant-a2a.err_forbidden"))
		return
	}
	limit, err := parseLimit(r.URL.Query())
	if err != nil {
		apierr.WriteCode(w, http.StatusBadRequest, CodeInvalid, i18n.Err("assistant-a2a.err_invalid", i18n.Args{"detail": err.Error()}))
		return
	}
	tasks, err := d.List(r.Context(), limit)
	switch {
	case errors.Is(err, ErrUnavailable):
		apierr.WriteCode(w, http.StatusServiceUnavailable, CodeUnavailable, i18n.Err("assistant-a2a.err_unavailable"))
	case err != nil:
		d.logf("a2aproject: list: %v", err)
		apierr.Write(w, http.StatusInternalServerError, err)
	default:
		apierr.WriteJSON(w, Page{Tasks: tasks})
	}
}

// parseLimit reads limit: DefaultLimit when it is absent or empty, else one whole number from 1 to MaxLimit.
func parseLimit(q url.Values) (int, error) {
	values := q["limit"]
	switch {
	case len(values) > 1:
		return 0, errors.New("limit is given more than once")
	case len(values) == 0 || values[0] == "":
		return DefaultLimit, nil
	}
	bad := fmt.Errorf("limit must be a whole number from 1 to %d", MaxLimit)
	s := values[0]
	if len(s) > len(strconv.Itoa(MaxLimit)) || strings.ContainsFunc(s, func(r rune) bool { return r < '0' || r > '9' }) {
		return 0, bad
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > MaxLimit {
		return 0, bad
	}
	return n, nil
}
